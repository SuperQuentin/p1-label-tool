# label-printer-software

Logiciels pour imprimer des étiquettes avec QR code sur une imprimante thermique Bluetooth **ToPrint P1** (nom Bluetooth `P1_0851`), sans passer par l'app officielle ToPrint.

## Contenu
- `desktop/label_studio.py` : app Windows (tkinter). Elle imprime directement en Bluetooth Classic (RFCOMM), en BLE (`bleak`) ou par port COM. Fonctions : un QR à partir d'un texte ou d'une URL, légende sous le QR, impression en lot depuis un CSV, historique avec réimpression, scanner Bluetooth. Réglages et historique : `%APPDATA%\P1LabelStudio`.
- `esp32/p1_qr_printer/p1_qr_printer.ino` : imprimante autonome. L'ESP32 interroge une URL en Wi-Fi et imprime le QR en Bluetooth Classic SPP. **Ne fonctionne pas avec la P1, qui ne répond qu'en BLE** : le sketch est à porter en BLE.
- `docs/protocol-p1.md` : protocole complet de l'imprimante. **À lire avant de toucher à l'encodage.**
- `tests/test_label_studio.py` : tests sans matériel (rendu, octets du job, CSV, scanner, BLE simulé).

## Commandes
```
pip install -r desktop/requirements.txt
python desktop/label_studio.py
python -m unittest discover -s tests -v
```
Les tests n'ont besoin que de Pillow. `qrcode`, `bleak` et tkinter ne sont pas requis.

## Règles
- Le format du job (ordre des commandes, bits inversés 1 = blanc, `\r\n`) vient de TiMini-Print, et les tests le vérifient octet par octet. Ne pas le modifier sans référence précise dans le dépôt TiMini.
- La largeur imprimable est limitée à 384 points (48 mm). L'étiquette de l'utilisateur fait 50 × 60 mm.
- Le QR est dessiné avec un nombre entier de points par module, et une marge d'au moins 2 modules autour.
- Garder le code d'impression et de rendu (`render_label`, `build_job`, `PrinterLink`, les parseurs) séparé de l'interface (`main()`), pour qu'il reste testable sans tkinter.
- Licence d'origine du protocole : TiMini-Print, Apache-2.0. Garder la mention.

## État au 12.12.2026
- Premier test sur la vraie imprimante : la P1_0851 fonctionne en **BLE**. Le Bluetooth Classic (RFCOMM direct) ne fonctionne pas.
- Windows affiche « Pilote indisponible » pour la P1. Ce n'est pas bloquant, car l'app parle directement à l'imprimante. Le scanner liste les appareils sans pilote (requête PnP sur `BTH*`, sans filtre de classe).
- Côté ESP32 : le sketch actuel imprime en Bluetooth Classic SPP, ce que la P1 n'accepte pas. Il faut le passer en client BLE (NimBLE). Ensuite, un ESP32-S3 ou C3 convient aussi. La partie cloud (file de jobs) reste à faire : voir le plan, phase 4.
