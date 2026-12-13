# label-printer-software

Impression d'étiquettes avec QR code sur une imprimante thermique Bluetooth ToPrint P1 (nom Bluetooth `P1_0851`), sans passer par l'app officielle ToPrint.

L'imprimante fonctionne en **BLE**. Le Bluetooth Classic (RFCOMM) direct ne fonctionne pas avec cette P1.

| Dossier | Contenu |
|---|---|
| `cmd/labelstudio` | App Windows en Go (Wails v2) qui se compile en un seul `.exe`. Voir ci-dessous. |
| `cmd/p1server` + `internal/server` | Serveur de file d'étiquettes dans le cloud (un binaire statique). Voir `deploy/README.md`. |
| `esp32/p1_ble_relay` | Relais Wi-Fi vers BLE sur ESP32 : il récupère les jobs du serveur et les envoie à l'imprimante. Voir `esp32/README.md`. |
| `docs/protocol-p1.md` | Protocole complet de l'imprimante. |
| `testdata/golden` | Fichiers de référence des jobs, utilisés par les tests Go. |
| `internal/` | Le cœur (format du job, rendu, file, liaison BLE/RFCOMM/COM, scanner, gabarits), sans interface. |

## Application Windows (`cmd/labelstudio`)

Une seule app, un seul `.exe`. Onglets et fonctions :
- **Types d'étiquettes** : rectangulaires, rondes, étiquettes câble, avec orientation et forme choisies.
- **Gabarits et champs** : un gabarit mélange texte, QR et codes-barres, rempli à partir de champs.
- **Éditeur** de gabarits.
- **Dessin** en niveaux de gris, rendu par dithering pour l'impression.
- **File d'impression** : les étiquettes envoyées sont traitées dans l'ordre.
- **Lot CSV** : une étiquette par ligne, avec séparateurs `;`, virgules ou tabulations.
- **Historique** : chaque impression est enregistrée, avec possibilité de réimprimer.
- **Scanner Bluetooth** : liste les appareils appairés (y compris « Pilote indisponible ») et les imprimantes BLE proches.
- **Imprimante cloud** : envoie les étiquettes au serveur `cmd/p1server`, qui les remet au relais ESP32.

Réglages, historique, gabarits, dessins et compteurs sont enregistrés dans `%APPDATA%\P1LabelStudio`.

## Démarrer

Tests (sans matériel) :

```
go test ./...
```

Compiler l'exe Windows :

```
cd cmd/labelstudio && wails build
```

L'exe est créé dans `cmd/labelstudio/build/bin/P1LabelStudio.exe`.

Avant d'imprimer, fermez ToPrint sur le PC et sur le téléphone : l'imprimante n'accepte qu'une connexion à la fois.

Pour l'appairage, la P1 doit être appairée dans les paramètres Bluetooth de Windows. Le message « Pilote indisponible » peut être ignoré : l'app parle directement à l'imprimante et n'a pas besoin de pilote Windows. Si la connexion directe échoue, vous pouvez passer en **port COM** (Paramètres > Bluetooth > Plus de paramètres Bluetooth > Ports COM, puis le port *sortant* de l'imprimante).

## Notes

- La zone d'impression fait 48 mm (384 points) de large. Une étiquette de 50 mm reçoit donc 48 mm imprimables.
- Le protocole est repris de [TiMini-Print](https://github.com/Dejniel/TiMini-Print) (Apache-2.0).
