# Relais ESP32 : Wi-Fi vers BLE

`p1_ble_relay/p1_ble_relay.ino` est une imprimante autonome : l'ESP32 interroge un serveur HTTPS, récupère un job P1 **déjà rendu** (octets TSPL prêts à envoyer) et le transmet tel quel à l'imprimante ToPrint P1 en **BLE**. Il n'y a aucun rendu ni QR code sur l'ESP32. Le Bluetooth Classic ne fonctionne pas avec la P1 (test matériel), donc le sketch n'utilise que BLE.

## Matériel
- Tout ESP32 avec BLE : ESP32 classique (WROOM-32), S3, C3, C6. Le Bluetooth Classic n'est plus nécessaire.
- Imprimante ToPrint P1 (nom BLE `P1_xxxx`), allumée et à portée.
- Optionnel : un bouton « réimprimer » et une LED d'état.

## Bibliothèques (Arduino IDE ou arduino-cli)
- Cœur `esp32:esp32` (testé avec 3.0.5).
- `NimBLE-Arduino` de h2zero, version 2.x (testé avec 2.3.7).
- Le reste (`WiFi`, `WiFiClientSecure`, `HTTPClient`) est fourni avec le cœur ESP32.

```
arduino-cli core install esp32:esp32
arduino-cli lib install NimBLE-Arduino
arduino-cli compile -b esp32:esp32:esp32 esp32/p1_ble_relay
arduino-cli compile -b esp32:esp32:esp32c3 esp32/p1_ble_relay
```

## Configuration
1. Copier `p1_ble_relay/secrets.example.h` en `p1_ble_relay/secrets.h` (ignoré par git, ne jamais le committer).
2. Renseigner : `WIFI_SSID`, `WIFI_PASSWORD`, `SERVER_BASE` (https, sans `/` final), `PRINTER_ID`, `PRINTER_TOKEN`.
3. `PRINTER_NAME_PREFIX` (par défaut `P1_`) et `PRINTER_MAC` (optionnel, `aa:bb:cc:dd:ee:ff`). Si la MAC est renseignée, elle prime sur le nom.
4. `ROOT_CA_PEM` : certificat racine de l'autorité qui a signé le certificat du serveur. La vérification TLS est toujours active (`setCACert`, jamais `setInsecure`). L'heure est synchronisée par NTP au démarrage, nécessaire pour valider le certificat.

Réglages optionnels (à définir dans `secrets.h` avant l'inclusion, sinon valeurs par défaut du sketch) :

| Macro | Défaut | Rôle |
|---|---|---|
| `POLL_MS` | 5000 | intervalle d'interrogation |
| `BLE_IDLE_MS` | 60000 | déconnexion BLE après inactivité (0 = jamais), pour économiser la batterie de l'imprimante |
| `BLE_SCAN_MS` | 6000 | durée du scan BLE |
| `NOT_READY_RETRY_MS` | 15000 | délai avant de réessayer quand un job attend et que l'imprimante n'est pas prête |
| `BUTTON_PIN` | -1 | GPIO du bouton, -1 = désactivé |
| `STATUS_LED_PIN` | `LED_BUILTIN` | GPIO de la LED, -1 = désactivée |
| `STATUS_LED_ACTIVE_HIGH` | 1 | 0 si la LED s'allume à l'état bas |

## Contrat du serveur
Authentification : `Authorization: Bearer <PRINTER_TOKEN>` sur toutes les requêtes.

**Jobs en attente** (appel léger, appelé à chaque interrogation)
```
GET {SERVER_BASE}/printers/{PRINTER_ID}/pending
```
- `204` : rien en attente.
- `200` : `{"count":n}` avec `n > 0`. Cet appel ne marque aucun job comme envoyé.

Seulement quand `n > 0`, l'ESP32 connecte le BLE et vérifie que l'imprimante est prête, puis appelle `/next`. Un job reste donc `pending` sur le serveur tant que l'imprimante est éteinte, hors de portée, sans papier ou capot ouvert (nouvel essai toutes les 15 s, `NOT_READY_RETRY_MS`).

**Prochain job**
```
GET {SERVER_BASE}/printers/{PRINTER_ID}/next
```
- `204` : pas de job.
- `200` : `Content-Type: application/octet-stream`, en-tête `X-Job-Id: <id>`, corps = job P1 complet. `Content-Length` obligatoire (pas de `Transfer-Encoding: chunked`). Le corps est diffusé directement vers le BLE sans être mis en mémoire (buffer de 180 octets).
- Le serveur considère le job comme « remis » (`sent`) dès le 200. L'ESP32 ne réessaie jamais seul (pas de double impression). Sans ack dans les `P1_ACK_TIMEOUT_MIN` minutes (10 par défaut), le serveur le passe en échec « no ack » sans le renvoyer.
- Le serveur de ce dépôt est `cmd/p1server` (voir `deploy/README.md`).

**Acquittement**
```
POST {SERVER_BASE}/jobs/{id}/ack
{"ok":true,"status":[],"error":""}
```
`ok` vaut `false` en cas d'échec : imprimante introuvable, papier manquant, capot ouvert, BLE perdu en cours de job, corps HTTP tronqué. `status` liste `"paper out"`, `"cover open"`, `"low battery"` ; `error` n'est présent qu'en cas d'échec. L'ESP32 réessaie l'ack 3 fois.

**Réimpression** (bouton)
```
POST {SERVER_BASE}/jobs/{lastId}/requeue
```
Corps vide. Le serveur crée une **copie** du job (terminé ou en échec) en `pending` ; elle revient au prochain `pending` / `next`. L'original ne change pas.

## Déroulement
1. Wi-Fi (reconnexion avec attente croissante, 2 s à 60 s), puis NTP.
2. Interrogation de `/pending`. Sans job (`204`), le BLE n'est pas ouvert.
3. Sur `200` : connexion BLE paresseuse (scan par MAC ou préfixe de nom, découverte des caractéristiques, abonnement aux notifications), attente de 300 ms, lecture du statut. Imprimante absente, papier manquant, capot ouvert ou batterie faible : **aucun appel à `/next`**, le job reste en attente et on réessaie plus tard.
4. Imprimante prête : `GET /next` (le job passe à `sent`), puis envoi.
5. Envoi en paquets de `max(20, min(180, MTU-3))` octets, 10 ms entre paquets, écriture sans réponse si la caractéristique le permet. Attente de 500 ms, lecture du statut, ack.
6. Si le BLE tombe en cours de job : ack `ok:false`, pas de nouvel essai. Le BLE se reconnecte avant le job suivant.

Les paramètres BLE (UUID connus, choix des caractéristiques, tailles, délais, décodage du statut) reproduisent `internal/link/ble.go` et `internal/p1/job.go`, eux-mêmes issus de TiMini-Print (Apache-2.0).

## LED d'état
Cycle de 2 s.

| Motif | Signification |
|---|---|
| un flash bref | tout va bien, en attente |
| clignotement rapide | Wi-Fi absent |
| double flash | imprimante introuvable ou connexion BLE échouée |
| allumée fixe | impression en cours |
| triple flash (10 s) | dernière opération en erreur (HTTP, job refusé ou échoué) |

## Bouton « réimprimer »
Définir `BUTTON_PIN` (par exemple 4). Câblage : une borne du bouton sur le GPIO, l'autre sur GND. Le `INPUT_PULLUP` interne suffit, pas de résistance externe. Anti-rebond de 50 ms. Un appui envoie `requeue` pour le dernier job traité depuis le démarrage.

## Journal série
115200 bauds, messages préfixés `[wifi]`, `[ntp]`, `[ble]`, `[job]`, `[ack]`, `[btn]`, `[http]`.
