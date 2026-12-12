// Copier ce fichier en secrets.h (ignore par git) et remplir les valeurs.
#pragma once

#define WIFI_SSID      "mon-reseau"
#define WIFI_PASSWORD  "mot-de-passe"

// URL de base du serveur, sans "/" final. HTTPS obligatoire (certificat verifie).
#define SERVER_BASE    "https://labels.example.com"
#define PRINTER_ID     "p1-atelier"
#define PRINTER_TOKEN  "remplacer-par-le-jeton"

// Imprimante : prefixe du nom BLE, et adresse MAC optionnelle ("" = recherche par nom).
// Format MAC : "aa:bb:cc:dd:ee:ff"
#define PRINTER_NAME_PREFIX "P1_"
#define PRINTER_MAC         ""

// Certificat racine (PEM) de l'autorite qui a signe le certificat du serveur
// (par exemple ISRG Root X1 pour Let's Encrypt). A remplacer.
static const char ROOT_CA_PEM[] = R"PEM(
-----BEGIN CERTIFICATE-----
REMPLACER_PAR_LE_CERTIFICAT_RACINE
-----END CERTIFICATE-----
)PEM";

// Reglages optionnels (valeurs par defaut dans p1_ble_relay.ino) :
// #define POLL_MS            5000
// #define BLE_IDLE_MS        60000
// #define BUTTON_PIN         0     // -1 = desactive
// #define STATUS_LED_PIN     2     // -1 = desactive
