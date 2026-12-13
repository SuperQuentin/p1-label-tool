# label-printer-software

Impression d'étiquettes avec QR code sur une imprimante thermique Bluetooth ToPrint P1 (nom Bluetooth `P1_0851`), sans passer par l'app officielle ToPrint.

L'imprimante fonctionne en **BLE**. Le Bluetooth Classic (RFCOMM) direct ne fonctionne pas avec cette P1.

| Dossier | Contenu |
|---|---|
| `cmd/labelstudio` | App de bureau en Go (Wails v2) pour Windows, Linux et macOS. Voir ci-dessous. |
| `cmd/p1server` + `internal/server` | Serveur de file d'étiquettes dans le cloud (un binaire statique). Voir `deploy/README.md`. |
| `esp32/p1_ble_relay` | Relais Wi-Fi vers BLE sur ESP32 : il récupère les jobs du serveur et les envoie à l'imprimante. Voir `esp32/README.md`. |
| `docs/protocol-p1.md` | Protocole complet de l'imprimante. |
| `testdata/golden` | Fichiers de référence des jobs, utilisés par les tests Go. |
| `internal/` | Le cœur (format du job, rendu, file, liaison BLE/RFCOMM/COM, scanner, gabarits), sans interface. |

## Application de bureau (`cmd/labelstudio`)

Une seule app, un seul exécutable. Onglets et fonctions :
- **Types d'étiquettes** : rectangulaires, rondes, étiquettes câble, avec orientation et forme choisies.
- **Gabarits et champs** : un gabarit mélange texte, QR et codes-barres, rempli à partir de champs.
- **Éditeur** de gabarits.
- **Dessin** en niveaux de gris, rendu par dithering pour l'impression.
- **File d'impression** : les étiquettes envoyées sont traitées dans l'ordre.
- **Lot CSV** : une étiquette par ligne, avec séparateurs `;`, virgules ou tabulations.
- **Historique** : chaque impression est enregistrée, avec possibilité de réimprimer.
- **Scanner Bluetooth** : sous Windows, liste les appareils appairés (y compris « Pilote indisponible ») et les imprimantes BLE proches. Sous Linux et macOS, liste les appareils BLE proches et les ports série.
- **Imprimante cloud** : envoie les étiquettes au serveur `cmd/p1server`, qui les remet au relais ESP32.

Réglages, historique, gabarits, dessins et compteurs sont enregistrés dans le dossier `P1LabelStudio` de la configuration utilisateur : `%APPDATA%\P1LabelStudio` sous Windows, `~/Library/Application Support/P1LabelStudio` sous macOS, `~/.config/P1LabelStudio` sous Linux.

Seul le **BLE** est pris en charge sous Linux et macOS (le mode « Bluetooth direct » RFCOMM est réservé à Windows). Sous macOS, le système cache les adresses MAC : le champ « Adresse Bluetooth » contient alors l'**UUID** de l'appareil (`XXXXXXXX-XXXX-XXXX-XXXX-XXXXXXXXXXXX`). Utilisez **Scan...** qui le remplit. Cet UUID est propre à ce Mac.

## Téléchargements

Les builds sont produits automatiquement par GitHub Actions (workflow `build`) :
- **Releases** : à chaque tag `vX.Y.Z`, une release contient `P1LabelStudio-windows-amd64.zip`, `P1LabelStudio-linux-amd64.tar.gz`, `P1LabelStudio-macos-universal.zip` et le serveur `p1server-linux-amd64` / `p1server-linux-arm64`.
- **Artifacts** : chaque push sur `main` et chaque pull request publie les mêmes fichiers dans l'onglet Actions, sur la page du run (ils expirent après quelques semaines).

Les builds ne sont **pas signés** :
- **Windows** : SmartScreen affiche « Windows a protégé votre ordinateur ». Cliquez sur *Informations complémentaires*, puis *Exécuter quand même*. WebView2 doit être installé (c'est le cas sur Windows 11).
- **macOS** : Gatekeeper refuse l'ouverture. Faites un clic droit sur l'app, *Ouvrir*, puis confirmez. Ou retirez la quarantaine : `xattr -dr com.apple.quarantine P1LabelStudio.app`. Au premier lancement, autorisez l'accès au Bluetooth.
- **Linux** : `tar -xzf P1LabelStudio-linux-amd64.tar.gz`, puis `./P1LabelStudio`. Dépendances d'exécution : GTK 3 et WebKitGTK 4.1 (Debian/Ubuntu : `sudo apt install libgtk-3-0 libwebkit2gtk-4.1-0`) et BlueZ (service `bluetooth` actif). L'imprimante doit être visible de BlueZ : lancez **Scan...** avant d'imprimer.

## Démarrer

Tests (sans matériel) :

```
go test ./...
```

Compiler l'app (sur le système visé) :

```
cd cmd/labelstudio && wails build
```

Le résultat est créé dans `cmd/labelstudio/build/bin/` (`P1LabelStudio.exe`, `P1LabelStudio` ou `P1LabelStudio.app`). Sous Linux, ajoutez `-tags webkit2_41` et installez `build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev`. Les dossiers de `cmd/labelstudio/build` (icônes, `Info.plist` macOS) font partie du dépôt.

Avant d'imprimer, fermez ToPrint sur le PC et sur le téléphone : l'imprimante n'accepte qu'une connexion à la fois.

Pour l'appairage, la P1 doit être appairée dans les paramètres Bluetooth de Windows. Le message « Pilote indisponible » peut être ignoré : l'app parle directement à l'imprimante et n'a pas besoin de pilote Windows. Si la connexion directe échoue, vous pouvez passer en **port COM** (Paramètres > Bluetooth > Plus de paramètres Bluetooth > Ports COM, puis le port *sortant* de l'imprimante).

## Notes

- La zone d'impression fait 48 mm (384 points) de large. Une étiquette de 50 mm reçoit donc 48 mm imprimables.
- Le protocole est repris de [TiMini-Print](https://github.com/Dejniel/TiMini-Print) (Apache-2.0).
