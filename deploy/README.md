# Serveur de file d'étiquettes (p1server)

`cmd/p1server` est un serveur HTTP en un seul binaire statique (Go, SQLite pur Go, sans cgo). Les clients (l'app Windows, une page web sur téléphone, un script) y déposent des étiquettes. Le serveur les **rend** (mêmes gabarits, même rendu, même `BuildJob` que l'app de bureau) et garde les octets du job terminé. Le relais ESP32 (`esp32/p1_ble_relay`) vient chercher ces jobs et les envoie à l'imprimante P1 en BLE.

```
app Windows / téléphone  --HTTPS-->  p1server  <--HTTPS (polling)--  ESP32  --BLE-->  P1
```

## Ce qu'il faut
- Une VM Linux (amd64 ou arm64) avec Docker et Docker Compose, ou le binaire seul.
- Un nom de domaine qui pointe vers la VM, pour le certificat HTTPS.
- Les ports **80** et **443** ouverts vers la VM (pare-feu du fournisseur et de la VM).

## 1. DNS
Créer un enregistrement `A` (et `AAAA` si la VM a une IPv6) : `labels.example.com` vers l'adresse publique de la VM. Attendre qu'il se propage (`dig +short labels.example.com`). Let's Encrypt valide le domaine par le port 80 (HTTP-01) : sans DNS correct, le certificat n'est pas émis.

## 2. Jetons
Un jeton par imprimante et un par client (bureau, téléphone...). Au moins 24 caractères, le serveur refuse de démarrer sinon.

```
openssl rand -hex 32     # 64 caractères, à répéter pour chaque jeton
```

- **Jeton d'imprimante** : sert au relais ESP32 uniquement. Il ne donne accès qu'aux points d'accès de **sa** imprimante (`pending`, `next`, `ack` et `requeue` de ses propres jobs).
- **Jeton client** : crée des jobs, gère les gabarits et les réglages d'étiquette. Il ne peut pas se faire passer pour une imprimante.

Les jetons sont comparés en temps constant et ne sont jamais écrits dans le journal.

## 3. Lancer avec Docker Compose
```
git clone <dépôt> && cd label-printer-software
cp deploy/.env.example deploy/.env      # puis éditer : domaine et jetons
docker compose -f deploy/docker-compose.yml --env-file deploy/.env up -d --build
docker compose -f deploy/docker-compose.yml logs -f
```

`deploy/.env` contient les jetons : ne pas le committer, `chmod 600 deploy/.env`.

Variables d'environnement :

| Variable | Défaut | Rôle |
|---|---|---|
| `P1_PRINTER_TOKENS` | (obligatoire) | `idImprimante:jeton,...`. Les identifiants sont les imprimantes que le serveur connaît. |
| `P1_CLIENT_TOKENS` | (obligatoire) | `nom:jeton,...` |
| `P1_DOMAIN` | vide | Si défini : HTTPS direct (Let's Encrypt, ports 443 et 80). Sinon HTTP simple sur `P1_ADDR`. |
| `P1_ADDR` | `:8080` | Adresse d'écoute en HTTP simple (sans `P1_DOMAIN`). |
| `P1_DATA_DIR` | `/data` | Base SQLite (`p1server.db`) et certificats (`certs/`). |
| `P1_ACK_TIMEOUT_MIN` | `10` | Un job « envoyé » sans accusé de réception au bout de ce délai passe en échec (« no ack »). Il n'est **pas** renvoyé, pour éviter une double impression. |
| `P1_RETENTION_DAYS` | `30` | Les jobs terminés (imprimés ou en échec) sont supprimés après ce délai. |
| `P1_TIMEZONE` | `UTC` | Fuseau pour `{date}` et `{time}` des gabarits (par exemple `Europe/Zurich`). La date est celle du moment où l'étiquette est mise en file. |

Vérifier : `curl https://labels.example.com/healthz` répond `ok`. Le premier accès HTTPS peut prendre quelques secondes (émission du certificat). Le certificat est conservé dans `/data/certs` et renouvelé automatiquement.

L'image tourne avec l'utilisateur `nonroot` (65532). Avec un dossier monté au lieu du volume nommé, lui donner la main : `sudo chown 65532:65532 /chemin/data`.

## 4. Sans Docker
```
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o p1server ./cmd/p1server   # arm64 : GOARCH=arm64
```
Copier le binaire sur la VM et le lancer avec un utilisateur dédié (exemple `systemd`) :

```
[Service]
User=p1server
EnvironmentFile=/etc/p1server.env          # chmod 600, mêmes variables que ci-dessus
Environment=P1_DATA_DIR=/var/lib/p1server
ExecStart=/usr/local/bin/p1server
AmbientCapabilities=CAP_NET_BIND_SERVICE   # pour 80 et 443 sans root
Restart=on-failure
```

## 5. Derrière un reverse proxy
Si la VM héberge déjà un proxy (Caddy, nginx, Traefik) qui gère le HTTPS, ne pas définir `P1_DOMAIN`. Le serveur écoute alors en HTTP simple sur `P1_ADDR` (`:8080`) et affiche un avertissement au démarrage : **ne jamais l'exposer directement à Internet dans ce mode**, les jetons passeraient en clair. Publier le port seulement en local (`127.0.0.1:8080:8080`).

Caddy :
```
labels.example.com {
    reverse_proxy 127.0.0.1:8080
}
```
nginx : `proxy_pass http://127.0.0.1:8080;` avec `client_max_body_size 2m;`.

## 6. Sauvegardes
Tout l'état est dans `/data` : `p1server.db` (jobs, gabarits, réglages d'imprimante, compteurs) et `certs/`. La base est en mode WAL : copier le fichier à chaud peut donner une copie incohérente. Avec Docker (l'image distroless n'a pas de shell), arrêter brièvement le serveur puis archiver le volume :

```
docker compose -f deploy/docker-compose.yml stop
docker run --rm -v label-printer-software_p1data:/data -v "$PWD":/backup alpine tar czf /backup/p1data-$(date +%F).tgz -C /data .
docker compose -f deploy/docker-compose.yml start
```
(le nom du volume est `<dossier du projet>_p1data`, voir `docker volume ls`.) Sans Docker, `sqlite3 /var/lib/p1server/p1server.db ".backup /sauvegarde/p1server.db"` fait une copie cohérente à chaud. Sauvegarder `certs/` évite de redemander des certificats après une restauration (Let's Encrypt limite le nombre d'émissions).

## 7. Utiliser le serveur
- **Page web** : `https://labels.example.com/`. Saisir un jeton client une fois (gardé dans le navigateur). Choisir l'imprimante et le modèle, remplir les champs, aperçu, mise en file, liste des travaux avec « Réimprimer ».
- **App Windows** : réglages, connexion « Cloud printer », adresse du serveur (https), jeton client, identifiant de l'imprimante. Le jeton est enregistré **en clair** dans `%APPDATA%\P1LabelStudio\settings.json`. Le bouton « Push my label settings to the server printer » envoie le type d'étiquette, l'orientation, le décalage, la densité... au profil de l'imprimante sur le serveur : c'est avec ce profil que le serveur rend les étiquettes. Les dessins et l'étiquette de calibration ne s'impriment que depuis le PC.
- **ESP32** : dans `secrets.h`, `SERVER_BASE` = `https://labels.example.com`, `PRINTER_ID` et `PRINTER_TOKEN` d'une entrée de `P1_PRINTER_TOKENS`, `ROOT_CA_PEM` = ISRG Root X1 (Let's Encrypt). Voir `esp32/README.md`.

## 8. API (JSON sauf mention)
Authentification : `Authorization: Bearer <jeton>`. `401` jeton absent ou inconnu, `403` jeton valide mais sans droit sur cette ressource.

| Requête | Jeton | Rôle |
|---|---|---|
| `GET /healthz` | aucun | `ok` |
| `GET /` | aucun | page web |
| `POST /jobs` `{printer, template, fields, copies}` | client | Rend et met en file. `template` = nom ou gabarit complet (objet). `400` avec le message si l'étiquette ne rentre pas. Répond `{"ids":[...]}`. |
| `POST /preview` (mêmes champs) | client | PNG de l'étiquette (un pixel par point). Ne consomme pas de numéro. |
| `GET /jobs?printer=&status=&limit=` | client | Liste (plus récents d'abord). |
| `DELETE /jobs/{id}` | client | Supprime un job `pending` uniquement. |
| `POST /jobs/{id}/requeue` | client, ou l'imprimante propriétaire | Copie d'un job `done` ou `failed`, en `pending`. |
| `GET /printers` | client | Imprimantes connues. |
| `GET` / `PUT /printers/{id}/settings` | client | Réglages d'étiquette du profil de l'imprimante. |
| `GET /templates`, `GET /templates/{nom}/fields` | client | Gabarits (intégrés + les vôtres) et leurs champs. |
| `PUT` / `DELETE /templates/{nom}` | client | Gabarits personnalisés, validés comme dans l'app. Les gabarits intégrés sont en lecture seule. Une image se fournit en base64 (`data`), jamais par chemin. |
| `GET /printers/{id}/pending` | cette imprimante | `200 {"count":n}` ou `204`. Ne marque rien comme envoyé. |
| `GET /printers/{id}/next` | cette imprimante | `204`, ou `200 application/octet-stream` avec `X-Job-Id` et `Content-Length` ; le job passe à `sent`. |
| `POST /jobs/{id}/ack` `{ok, status, error}` | imprimante propriétaire | `done` ou `failed`. Pas de nouvel essai automatique. |

États d'un job : `pending` -> `sent` -> `done` ou `failed`.

### Compteurs `{counter}`
Les numéros sont gérés par le serveur (un compteur par gabarit) et comptent comme sur l'app de bureau : un numéro n'est consommé que si l'étiquette a été imprimée. Concrètement :
- chaque copie d'un gabarit à compteur est un job séparé, avec son propre numéro ;
- le numéro est choisi à la mise en file : il suit le dernier numéro **confirmé** (ack `ok`) et les numéros déjà pris par des jobs en attente ou envoyés ;
- le compteur n'avance que lorsque le job est acquitté `ok`. Un job en échec ne consomme rien : si rien d'autre n'a suivi, son numéro est réutilisé par la prochaine étiquette ;
- un job « no ack » (imprimé peut-être, sans confirmation) ne consomme pas non plus son numéro : vérifier l'étiquette sortie. Si l'ack arrive plus tard avec `ok:true`, le job passe à `done` et le numéro est consommé ;
- une réimpression (requeue) garde son numéro.

### Si un ack se perd
Le relais réessaie l'ack 3 fois. Passé le délai `P1_ACK_TIMEOUT_MIN`, le job devient `failed` avec l'erreur « no ack » et n'est jamais renvoyé. C'est volontaire : mieux vaut une étiquette manquante (visible, réimprimable) qu'une étiquette en double.

## 9. Sécurité, à savoir
- HTTPS obligatoire pour l'app et l'ESP32 (le serveur en HTTP simple n'est prévu que derrière un proxy).
- Limites de taille : 2 Mo pour les jobs, gabarits et aperçus, 64 Ko pour le reste ; 500 jobs en attente au plus par imprimante.
- Pas de limitation de débit intégrée : pour freiner les essais de jetons, la placer dans le reverse proxy ou le pare-feu (fail2ban sur les `401` du journal).
- Changer un jeton : modifier la variable, `docker compose up -d`, mettre à jour l'app / `secrets.h`.
