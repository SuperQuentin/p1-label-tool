# label-printer-software

Logiciels pour imprimer des étiquettes avec QR code sur une imprimante thermique Bluetooth **ToPrint P1** (nom Bluetooth `P1_0851`), sans passer par l'app officielle ToPrint.

## Contenu
- `cmd/labelstudio` : app Windows en Go (Wails v2, un seul `.exe`, interface HTML/JS sans npm dans `frontend/`). Elle imprime en BLE, en Bluetooth Classic (RFCOMM) ou par port COM, ou envoie les étiquettes au serveur cloud. Onglets : étiquette (gabarit + champs), lot CSV, éditeur de gabarits, dessin en niveaux de gris, file d'impression, historique, réglages (type d'étiquette, calibration). Réglages, historique, gabarits, dessins et compteurs : `%APPDATA%\P1LabelStudio`.
- `internal/` : le cœur, sans interface.
  - `p1` : réglages, historique, `BuildJob`, `DecodeStatus`.
  - `render` : QR, formes, dithering, éléments.
  - `labeltypes` : catalogue des étiquettes.
  - `templates` : gabarits, champs, compteurs.
  - `queue` : file d'impression.
  - `link` : BLE, RFCOMM, COM.
  - `scan` : scanner Bluetooth.
  - `batch`, `drawing`, `cloud` (client du serveur), `server`.
- `cmd/p1server` + `internal/server` : serveur de file d'étiquettes dans le cloud (un binaire statique, SQLite pur Go). Il rend les étiquettes et remet les octets du job au relais ESP32. Déploiement et API : `deploy/README.md`.
- `esp32/p1_ble_relay/p1_ble_relay.ino` : relais Wi-Fi → BLE (NimBLE, tout ESP32 avec BLE). Il interroge `/pending`, se connecte à l'imprimante, puis télécharge le job sur `/next` et l'envoie tel quel. Secrets dans `secrets.h` (ignoré par git). Voir `esp32/README.md`.
- `desktop/label_studio.py` + `tests/` : ancienne app Python, gardée comme référence jusqu'à ce que l'exe Go ait imprimé la même étiquette sur la vraie P1. `tools/make_golden.py` en tire `testdata/golden/`.
- `docs/protocol-p1.md` : protocole complet de l'imprimante. **À lire avant de toucher à l'encodage.**

## Commandes
```
go test ./...
go test -race ./...
cd cmd/labelstudio && wails build        # -> build/bin/P1LabelStudio.exe (Wails CLI v2.16.0)
GOOS=linux CGO_ENABLED=0 go build ./cmd/p1server
python tools/make_golden.py              # régénère les fichiers de référence depuis l'app Python
```
`go.mod` reste en `go 1.25.0` : épingler les dépendances dont la dernière version exige Go 1.26 (x/image, x/text, Wails 2.16, modernc sqlite 1.56).

## Règles
- Le format du job (ordre des commandes, bits inversés 1 = blanc, `\r\n`) vient de TiMini-Print, et les tests le vérifient octet par octet contre `testdata/golden`. Ne pas modifier `p1.BuildJob` sans référence précise dans le dépôt TiMini.
- La largeur imprimable est limitée à 384 points (48 mm). Tout nouveau contenu passe par le rendu (bitmap 1 bit), jamais par le format du job.
- Le QR et les codes-barres sont dessinés avec un nombre entier de points par module. Le QR garde une marge d'au moins 2 modules autour.
- Rien n'est imprimé hors de la forme de l'étiquette (masque rond, coins arrondis, faces des étiquettes câble).
- Garder la logique dans `internal/`, testable sans Wails. `cmd/labelstudio/app.go` ne fait que relier l'interface au cœur.
- Le serveur doit rester compilable en `CGO_ENABLED=0` pour Linux, sans Wails ni code Windows dans ses imports.
- Pas de nouvel essai automatique d'un job déjà envoyé : un échec est signalé, jamais réimprimé tout seul (pour éviter les doublons).
- Licence d'origine du protocole : TiMini-Print, Apache-2.0. Garder la mention.

## État au 13.12.2026
- La P1_0851 fonctionne en **BLE**. Le Bluetooth Classic (RFCOMM direct) ne fonctionne pas.
- Windows affiche « Pilote indisponible » pour la P1. Ce n'est pas bloquant, car l'app parle directement à l'imprimante.
- Phases 1 à 4 du plan faites dans le code (port Go, types d'étiquettes, gabarits, éditeur, dessin, file, serveur, relais ESP32). Elles ne sont pas encore testées sur le matériel. À vérifier :
  - l'impression depuis l'exe Go ;
  - l'étiquette de calibration (centrage des étiquettes étroites) ;
  - le sens du rouleau câble 25×38+40 ;
  - l'ESP32 en BLE ;
  - le déploiement du serveur.
- Quand l'exe Go aura imprimé comme l'app Python : supprimer `desktop/` et `tests/`, garder `tools/` et `testdata/`.
