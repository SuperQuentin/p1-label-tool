# label-printer-software

Impression d'étiquettes avec QR code sur une imprimante thermique Bluetooth ToPrint P1.

| Dossier | Contenu |
|---|---|
| `desktop/` | **P1 Label Studio** : app Windows pour imprimer en direct (QR, légende, lots CSV, historique, scanner Bluetooth). Voir `desktop/README.md`. |
| `esp32/` | Sketch pour un ESP32 qui récupère des jobs dans le cloud et les imprime en autonome. |
| `docs/` | Protocole de l'imprimante. |
| `tests/` | Tests sans matériel : `python -m unittest discover -s tests -v` |

Le protocole est repris de [TiMini-Print](https://github.com/Dejniel/TiMini-Print) (Apache-2.0).
