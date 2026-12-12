# Protocole de l'imprimante ToPrint « P1 »

Source : TiMini-Print (Apache-2.0), https://github.com/Dejniel/TiMini-Print, commit `41ee284` (2 déc. 2026).
Fichiers d'origine :
- `timiniprint/protocol/families/toprint_tspl/core.py` : recette du job
- `timiniprint/protocol/families/_tspl.py` : encodage BITMAP
- `timiniprint/protocol/families/toprint_control.py` : type de papier et octets d'état
- `timiniprint/data/printer_profiles.json` : profil `toprint_tspl_p1`
- `timiniprint/devices/bluetooth_profiles.py` et `bluetooth_channels.py` : transport BLE

**Rien de ce qui suit n'a encore été vérifié sur l'imprimante réelle.**

## Matériel
- 203 dpi, soit 8 points/mm. Tête de 384 points (48 mm).
- Nom Bluetooth vu chez l'utilisateur : `P1_0851`. Windows l'appaire avec « Pilote indisponible ».
- TiMini privilégie le Bluetooth Classic SPP (`use_spp: true`) et se rabat sur le BLE.

## Transport
| Lien | Paramètres |
|---|---|
| Classic SPP / RFCOMM | canal 1 en général, morceaux de 1024 octets, sans délai |
| BLE | pas d'UUID fixe ; caractéristique d'écriture choisie parmi les canaux UART génériques (ex. `ff02` / notification `ff01`, `ae01` / `ae02`) ; morceaux de 180 octets, 10 ms d'intervalle |

## Job d'impression (TSPL, lignes terminées par `\r\n`)
```
10 FF 10 03 <papier>          papier : 1 continu, 2 étiquettes à gap, 3 marque noire
SIZE <largeur> mm,<hauteur> mm   largeur = largeur du bitmap / 8 ; +5 mm en hauteur en mode continu
DIRECTION 0,0
GAP 3 mm,0 mm                 « BLINE 3 mm,0 mm » pour marque noire ; « GAP 0 mm,0 mm » pour continu
SET RIBBON OFF
DENSITY 9                     0..15 (TiMini : 6 / 9 / 13)
REFERENCE 0,0
SPEED 6                       uniquement en mode étiquettes à gap
CLS
BITMAP 0,0,<octets par ligne>,<hauteur>,0,<données brutes>\r\n\r\n
PRINT 1,<copies>
```

Les données BITMAP sont stockées ligne par ligne, bit de poids fort à gauche (MSB first), et **inversées** : 1 = blanc, 0 = noir.
C'est le même format que `Image.tobytes()` de Pillow en mode « 1 ».
Il existe un mode compressé optionnel, que les deux programmes n'utilisent pas : `BITMAP x,y,wb,h,3,<len>,<zlib>` avec window_bits=10.

## Octets d'état (envoyés spontanément par l'imprimante)
- `0xAA xx` : réponse de mode, à ignorer.
- Tout autre octet est un état :
  - bit0 : plus de papier
  - bit1 : capot ouvert
  - `(b & 0x05) == 0x05` : batterie faible
  - bit4 : en pause
  - bit5 : impression en cours
- Aucun accusé de fin d'impression n'existe.
