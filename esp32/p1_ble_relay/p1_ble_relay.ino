/*
 * p1_ble_relay : relais Wi-Fi -> BLE pour l'imprimante thermique ToPrint P1.
 *
 * L'ESP32 interroge un serveur HTTPS, recupere un job P1 deja rendu (octets
 * TSPL prets a l'envoi) et le diffuse tel quel a l'imprimante en BLE.
 * La P1 ne fonctionne qu'en BLE (le Bluetooth Classic RFCOMM ne repond pas).
 * Aucun rendu local, aucune bibliotheque QR.
 *
 * Contrat serveur (voir aussi esp32/README.md) :
 *   GET  {SERVER_BASE}/printers/{PRINTER_ID}/pending
 *        Authorization: Bearer <PRINTER_TOKEN>
 *        -> 204 : rien en attente
 *        -> 200 : {"count":n} (n > 0). Ne marque aucun job comme envoye.
 *        Seulement si n > 0, l'ESP32 verifie que l'imprimante BLE est prete,
 *        puis appelle /next. Un job reste donc en attente tant que
 *        l'imprimante est eteinte, hors de portee ou en defaut.
 *   GET  {SERVER_BASE}/printers/{PRINTER_ID}/next
 *        Authorization: Bearer <PRINTER_TOKEN>
 *        -> 204 : pas de job
 *        -> 200 : Content-Type: application/octet-stream
 *                 X-Job-Id: <id>
 *                 Content-Length present (pas de chunked), corps = job P1 complet
 *   POST {SERVER_BASE}/jobs/{id}/ack        (Bearer, Content-Type: application/json)
 *        {"ok":true|false,"status":["paper out",...],"error":"..."}
 *   POST {SERVER_BASE}/jobs/{id}/requeue    (bouton "reimprimer", corps vide)
 *
 * Parametres BLE repris de l'app Go (internal/link/ble.go) et de l'ancienne app
 * Python (desktop/label_studio.py, retiree apres le commit 3ca8fe5, fonction
 * _ble_print), eux-memes issus de TiMini-Print :
 *   - caracteristique d'ecriture : canaux connus d'abord, sinon la premiere
 *     ecrivable hors services standard (1800/1801/180a/180f)
 *   - ecriture sans reponse si la caracteristique le permet
 *   - taille de paquet = max(20, min(180, MTU-3)), 10 ms entre paquets
 *   - 300 ms d'attente puis lecture du statut avant le job, 500 ms apres
 *   - statut : bit0 papier manquant, bit1 capot ouvert, (b&5)==5 batterie
 *     faible, 0xAA saute l'octet suivant
 * Licence d'origine du protocole : TiMini-Print, Apache-2.0.
 *
 * Bibliotheque : NimBLE-Arduino (h2zero) 2.x. Tout ESP32 avec BLE convient.
 */
#include <WiFi.h>
#include <WiFiClientSecure.h>
#include <HTTPClient.h>
#include <NimBLEDevice.h>
#include <time.h>
#include <string.h>

#include "secrets.h"

// ------------------------------------------------------------ Reglages -----
#ifndef POLL_MS
#define POLL_MS 5000            // intervalle d'interrogation du serveur
#endif
#ifndef BLE_IDLE_MS
#define BLE_IDLE_MS 60000       // deconnexion BLE apres inactivite (0 = jamais)
#endif
#ifndef BLE_SCAN_MS
#define BLE_SCAN_MS 6000
#endif
#ifndef NOT_READY_RETRY_MS
#define NOT_READY_RETRY_MS 15000  // nouvel essai quand un job attend et que l'imprimante n'est pas prete
#endif
#ifndef BUTTON_PIN
#define BUTTON_PIN -1           // bouton "reimprimer", vers GND ; -1 = desactive
#endif
#ifndef STATUS_LED_PIN
#ifdef LED_BUILTIN
#define STATUS_LED_PIN LED_BUILTIN
#else
#define STATUS_LED_PIN -1
#endif
#endif
#ifndef STATUS_LED_ACTIVE_HIGH
#define STATUS_LED_ACTIVE_HIGH 1
#endif

// Valeurs copiees de l'app Go / Python.
static const uint32_t BLE_CONNECT_TIMEOUT_MS = 20000;
static const size_t   BLE_MAX_CHUNK = 180;
static const size_t   BLE_MIN_CHUNK = 20;
static const uint16_t BLE_DEFAULT_MTU = 23;
static const uint32_t BLE_CHUNK_GAP_MS = 10;
static const uint32_t BLE_STATUS_WAIT_MS = 300;
static const uint32_t BLE_POST_JOB_MS = 500;

static const uint32_t HTTP_TIMEOUT_MS = 15000;
static const uint32_t BODY_STALL_MS = 10000;
static const uint32_t WIFI_CONNECT_MS = 15000;
static const uint32_t WIFI_BACKOFF_MAX_MS = 60000;
static const uint32_t ERROR_LED_HOLD_MS = 10000;

struct JobResult {
  bool ok = false;
  uint8_t status = 0;
  String error;
};

// Resultat d'un cycle d'interrogation (declare avant les fonctions : prototypes auto de l'IDE).
enum PollResult { POLL_IDLE, POLL_HANDLED, POLL_NOT_READY };

// ----------------------------------------------------------------- LED -----
enum LedState { LED_IDLE, LED_WIFI_DOWN, LED_NO_PRINTER, LED_PRINTING, LED_ERROR };
// 16 creneaux de 125 ms (cycle de 2 s), bit = allume.
static const uint16_t LED_PATTERN[] = {
  0x0001,  // idle : flash bref toutes les 2 s
  0x5555,  // Wi-Fi absent : clignotement rapide
  0x0005,  // imprimante introuvable : double flash
  0xFFFF,  // impression : fixe
  0x0015,  // erreur : triple flash
};

static bool wifiUp = false;
static bool printerMissing = false;
static bool printing = false;
static uint32_t errorUntil = 0;

static void ledWrite(bool on) {
  if (STATUS_LED_PIN < 0) return;
  digitalWrite(STATUS_LED_PIN, (on == (bool)STATUS_LED_ACTIVE_HIGH) ? HIGH : LOW);
}

static LedState currentLed() {
  if (!wifiUp) return LED_WIFI_DOWN;
  if (printing) return LED_PRINTING;
  if ((int32_t)(errorUntil - millis()) > 0) return LED_ERROR;
  if (printerMissing) return LED_NO_PRINTER;
  return LED_IDLE;
}

static void flagError() { errorUntil = millis() + ERROR_LED_HOLD_MS; }

// ------------------------------------------------------------- Bouton ------
static volatile bool buttonEvent = false;
static bool btnStable = true;       // niveau stable (true = relache, pull-up)
static bool btnRaw = true;
static uint32_t btnChangeAt = 0;

static void buttonPoll() {
  if (BUTTON_PIN < 0) return;
  bool raw = digitalRead(BUTTON_PIN) != LOW ? true : false;
  uint32_t now = millis();
  if (raw != btnRaw) { btnRaw = raw; btnChangeAt = now; }
  if (raw != btnStable && now - btnChangeAt >= 50) {
    btnStable = raw;
    if (!btnStable) buttonEvent = true;   // front descendant = appui
  }
}

// Appele dans toutes les attentes : LED + bouton.
static void pump() {
  ledWrite((LED_PATTERN[currentLed()] >> ((millis() / 125) & 15)) & 1);
  buttonPoll();
}

static void waitMs(uint32_t ms) {
  uint32_t t0 = millis();
  while (millis() - t0 < ms) { pump(); delay(5); }
}

// ------------------------------------------------------------- Statut ------
// Meme logique que p1.DecodeStatus. Retourne un masque et ecrit les messages
// dans l'ordre alphabetique (comme la version Go, qui trie).
enum { ST_COVER = 1, ST_LOWBAT = 2, ST_PAPER = 4 };

static uint8_t decodeStatus(const uint8_t* d, size_t n) {
  uint8_t m = 0;
  bool skip = false;
  for (size_t i = 0; i < n; i++) {
    uint8_t b = d[i];
    if (skip) { skip = false; continue; }
    if (b == 0xAA) { skip = true; continue; }
    if (b & 0x01) m |= ST_PAPER;
    if (b & 0x02) m |= ST_COVER;
    if ((b & 0x05) == 0x05) m |= ST_LOWBAT;
  }
  return m;
}

// Ajoute les noms a "out" sous forme de tableau JSON (sans crochets) ou texte.
static String statusNames(uint8_t m, const char* sep, const char* quote) {
  String s;
  auto add = [&](const char* name) {
    if (s.length()) s += sep;
    s += quote; s += name; s += quote;
  };
  if (m & ST_COVER) add("cover open");
  if (m & ST_LOWBAT) add("low battery");
  if (m & ST_PAPER) add("paper out");
  return s;
}

// Octets recus par notification, vides par takeStatus().
static portMUX_TYPE statusMux = portMUX_INITIALIZER_UNLOCKED;
static uint8_t notifyBuf[64];
static size_t notifyLen = 0;

static void onNotify(NimBLERemoteCharacteristic*, uint8_t* data, size_t len, bool) {
  portENTER_CRITICAL(&statusMux);
  for (size_t i = 0; i < len && notifyLen < sizeof(notifyBuf); i++) notifyBuf[notifyLen++] = data[i];
  portEXIT_CRITICAL(&statusMux);
}

static uint8_t takeStatus() {
  uint8_t copy[sizeof(notifyBuf)];
  size_t n;
  portENTER_CRITICAL(&statusMux);
  n = notifyLen; memcpy(copy, notifyBuf, n); notifyLen = 0;
  portEXIT_CRITICAL(&statusMux);
  return decodeStatus(copy, n);
}

// --------------------------------------------------------------- BLE -------
static const char* const BLE_WRITERS[] = {
  "0000ae01-0000-1000-8000-00805f9b34fb", "0000ae3b-0000-1000-8000-00805f9b34fb",
  "0000ae81-0000-1000-8000-00805f9b34fb", "0000ff02-0000-1000-8000-00805f9b34fb",
  "0000ff02-c243-40b9-ac41-a10ba3ad5d1a", "0000ab01-0000-1000-8000-00805f9b34fb",
  "49535343-8841-43f4-a8d4-ecbe34729bb3",
};
static const char* const BLE_READERS[] = {
  "0000ae02-0000-1000-8000-00805f9b34fb", "0000ff01-0000-1000-8000-00805f9b34fb",
  "0000ff01-c243-40b9-ac41-a10ba3ad5d1a", "0000ff03-0000-1000-8000-00805f9b34fb",
  "0000ff03-c243-40b9-ac41-a10ba3ad5d1a", "0000ae04-0000-1000-8000-00805f9b34fb",
  "0000ae3c-0000-1000-8000-00805f9b34fb", "0000ab03-0000-1000-8000-00805f9b34fb",
  "49535343-1e4d-4bd9-ba61-23c647249616",
};

static bool inList(const char* const* list, size_t n, const std::string& uuid) {
  for (size_t i = 0; i < n; i++) if (uuid == list[i]) return true;
  return false;
}
#define IN_LIST(arr, uuid) inList(arr, sizeof(arr) / sizeof(arr[0]), uuid)

static std::string uuid128(const NimBLEUUID& u) {
  NimBLEUUID c = u;
  c.to128();
  std::string s = c.toString();
  for (auto& ch : s) ch = tolower(ch);
  return s;
}

static NimBLEClient* bleClient = nullptr;
static NimBLERemoteCharacteristic* bleWriter = nullptr;
static bool bleWriteNoResp = false;
static size_t bleChunk = BLE_MIN_CHUNK;
static NimBLEAddress bleAddr;
static bool bleAddrKnown = false;
static uint32_t bleLastUse = 0;

static bool bleConnected() { return bleClient && bleClient->isConnected() && bleWriter; }

static void bleDisconnect(const char* why) {
  if (bleClient && bleClient->isConnected()) {
    Serial.printf("[ble] deconnexion (%s)\n", why);
    bleClient->disconnect();
  }
  bleWriter = nullptr;
}

static bool nameMatches(const std::string& name) {
  size_t n = strlen(PRINTER_NAME_PREFIX);
  return n > 0 && name.size() >= n && name.compare(0, n, PRINTER_NAME_PREFIX) == 0;
}

static bool bleScan() {
  Serial.printf("[ble] recherche de l'imprimante (%s)...\n",
                strlen(PRINTER_MAC) ? PRINTER_MAC : PRINTER_NAME_PREFIX "*");
  NimBLEScan* scan = NimBLEDevice::getScan();
  scan->setActiveScan(true);   // le nom est souvent dans la reponse de scan
  scan->setInterval(100);
  scan->setWindow(99);
  scan->clearResults();
  NimBLEScanResults res = scan->getResults(BLE_SCAN_MS, false);
  std::string wantMac = PRINTER_MAC;
  for (auto& ch : wantMac) ch = tolower(ch);
  for (int i = 0; i < res.getCount(); i++) {
    const NimBLEAdvertisedDevice* d = res.getDevice(i);
    std::string addr = d->getAddress().toString();
    for (auto& ch : addr) ch = tolower(ch);
    bool hit = wantMac.empty() ? nameMatches(d->getName()) : (addr == wantMac);
    if (!hit) continue;
    Serial.printf("[ble] trouve : %s (%s) RSSI %d\n", d->getName().c_str(), addr.c_str(), d->getRSSI());
    bleAddr = d->getAddress();
    bleAddrKnown = true;
    scan->clearResults();
    return true;
  }
  scan->clearResults();
  return false;
}

// Choisit les canaux comme PickBLEChannels / pick_ble_channels.
static bool bleDiscover(String& err) {
  NimBLERemoteCharacteristic* w = nullptr; bool wKnown = false;
  NimBLERemoteCharacteristic* n = nullptr; bool nKnown = false;
  for (NimBLERemoteService* svc : bleClient->getServices(true)) {
    std::string su = uuid128(svc->getUUID());
    if (su.rfind("00001800-", 0) == 0 || su.rfind("00001801-", 0) == 0 ||
        su.rfind("0000180a-", 0) == 0 || su.rfind("0000180f-", 0) == 0) continue;
    for (NimBLERemoteCharacteristic* ch : svc->getCharacteristics(true)) {
      std::string cu = uuid128(ch->getUUID());
      if (ch->canWrite() || ch->canWriteNoResponse()) {
        bool known = IN_LIST(BLE_WRITERS, cu);
        if (!w || (known && !wKnown)) { w = ch; wKnown = known; }
      }
      if (ch->canNotify() || ch->canIndicate()) {
        bool known = IN_LIST(BLE_READERS, cu);
        if (!n || (known && !nKnown)) { n = ch; nKnown = known; }
      }
    }
  }
  if (!w) { err = "no writable BLE characteristic"; return false; }
  bleWriter = w;
  bleWriteNoResp = w->canWriteNoResponse();
  Serial.printf("[ble] ecriture : %s (%s)\n", uuid128(w->getUUID()).c_str(),
                bleWriteNoResp ? "sans reponse" : "avec reponse");
  portENTER_CRITICAL(&statusMux); notifyLen = 0; portEXIT_CRITICAL(&statusMux);
  if (n) {
    if (n->subscribe(n->canNotify(), onNotify, true)) {
      Serial.printf("[ble] notifications : %s\n", uuid128(n->getUUID()).c_str());
    } else {
      Serial.println("[ble] abonnement refuse, statut indisponible");
    }
  } else {
    Serial.println("[ble] pas de canal de notification, statut indisponible");
  }
  uint16_t mtu = bleClient->getMTU();
  if (mtu == 0) mtu = BLE_DEFAULT_MTU;
  int c = (int)mtu - 3;
  if (c > (int)BLE_MAX_CHUNK) c = BLE_MAX_CHUNK;
  if (c < (int)BLE_MIN_CHUNK) c = BLE_MIN_CHUNK;
  bleChunk = c;
  Serial.printf("[ble] MTU %u, paquets de %u octets\n", mtu, (unsigned)bleChunk);
  return true;
}

static bool bleEnsure(String& err) {
  if (bleConnected()) return true;
  bleWriter = nullptr;
  if (!bleClient) {
    bleClient = NimBLEDevice::createClient();
    bleClient->setConnectTimeout(BLE_CONNECT_TIMEOUT_MS);
  }
  for (int attempt = 0; attempt < 2; attempt++) {
    if (!bleAddrKnown && !bleScan()) {
      printerMissing = true;
      err = "printer not found";
      return false;
    }
    Serial.println("[ble] connexion...");
    if (bleClient->connect(bleAddr, true, false, true)) {
      if (!bleDiscover(err)) { bleDisconnect("canaux"); return false; }
      printerMissing = false;
      bleLastUse = millis();
      return true;
    }
    Serial.println("[ble] connexion echouee");
    bleAddrKnown = false;   // l'adresse a peut-etre change : nouveau scan
  }
  printerMissing = true;
  err = "printer connection failed";
  return false;
}

// ------------------------------------------------------------ Reseau -------
static String lastJobId;
static uint32_t wifiNextTry = 0;
static uint32_t wifiBackoff = 2000;
static bool timeSynced = false;

static bool ensureWifi() {
  if (WiFi.status() == WL_CONNECTED) {
    if (!wifiUp) { wifiUp = true; wifiBackoff = 2000; }
    return true;
  }
  wifiUp = false;
  if ((int32_t)(millis() - wifiNextTry) < 0) return false;
  Serial.printf("[wifi] connexion a %s...\n", WIFI_SSID);
  WiFi.disconnect();
  WiFi.mode(WIFI_STA);
  WiFi.begin(WIFI_SSID, WIFI_PASSWORD);
  uint32_t t0 = millis();
  while (WiFi.status() != WL_CONNECTED && millis() - t0 < WIFI_CONNECT_MS) { pump(); delay(20); }
  if (WiFi.status() == WL_CONNECTED) {
    Serial.printf("[wifi] connecte, IP %s\n", WiFi.localIP().toString().c_str());
    wifiUp = true;
    wifiBackoff = 2000;
    return true;
  }
  Serial.printf("[wifi] echec, nouvel essai dans %lu s\n", (unsigned long)(wifiBackoff / 1000));
  wifiNextTry = millis() + wifiBackoff;
  wifiBackoff = min<uint32_t>(wifiBackoff * 2, WIFI_BACKOFF_MAX_MS);
  return false;
}

// TLS verifie les dates du certificat : il faut une heure valide.
static bool ensureTime() {
  if (timeSynced) return true;
  configTime(0, 0, "pool.ntp.org", "time.google.com");
  uint32_t t0 = millis();
  while (time(nullptr) < 1700000000 && millis() - t0 < 10000) { pump(); delay(50); }
  timeSynced = time(nullptr) >= 1700000000;
  Serial.println(timeSynced ? "[ntp] heure synchronisee" : "[ntp] echec de synchronisation");
  return timeSynced;
}

static void prepareClient(WiFiClientSecure& c) {
  c.setCACert(ROOT_CA_PEM);       // verification du serveur, jamais setInsecure()
  c.setTimeout(HTTP_TIMEOUT_MS);
}

static String url(const String& path) { return String(SERVER_BASE) + path; }

static bool postJson(const String& path, const String& body, int* codeOut = nullptr) {
  WiFiClientSecure client;
  prepareClient(client);
  HTTPClient http;
  http.setTimeout(HTTP_TIMEOUT_MS);
  http.setReuse(false);
  if (!http.begin(client, url(path))) { Serial.println("[http] begin a echoue"); return false; }
  http.addHeader("Authorization", String("Bearer ") + PRINTER_TOKEN);
  http.addHeader("Content-Type", "application/json");
  int code = http.POST(body);
  if (codeOut) *codeOut = code;
  http.end();
  return code >= 200 && code < 300;
}

static void sendAck(const String& id, bool ok, uint8_t status, const String& error) {
  String body = String("{\"ok\":") + (ok ? "true" : "false") + ",\"status\":[" +
                statusNames(status, ",", "\"") + "]";
  if (error.length()) body += String(",\"error\":\"") + error + "\"";
  body += "}";
  for (int i = 0; i < 3; i++) {    // l'ack est idempotent cote serveur
    int code = 0;
    if (postJson("/jobs/" + id + "/ack", body, &code)) {
      Serial.printf("[ack] job %s envoye (%s)\n", id.c_str(), body.c_str());
      return;
    }
    Serial.printf("[ack] echec HTTP %d (essai %d/3)\n", code, i + 1);
    waitMs(2000);
  }
  Serial.println("[ack] abandon : le serveur ne connait pas le resultat");
}

// ------------------------------------------------------------- Job ---------
// L'imprimante est prete : BLE connecte, statut lu avant d'appeler /next.
// Un job reste ainsi en attente cote serveur si l'imprimante est absente ou en defaut.
static bool printerReady(String& err, uint8_t& status) {
  status = 0;
  if (!bleEnsure(err)) return false;
  waitMs(BLE_STATUS_WAIT_MS);
  status = takeStatus();
  if (status) {
    err = "printer not ready: " + statusNames(status, ", ", "");
    return false;
  }
  return true;
}

// Envoie "len" octets du flux en paquets. Pas de relance automatique.
// Le BLE est deja connecte et le statut verifie (printerReady).
static JobResult streamJob(WiFiClient* stream, int len) {
  JobResult r;
  if (!bleConnected()) { r.error = "ble link lost"; return r; }

  uint8_t buf[BLE_MAX_CHUNK];
  int remaining = len;
  printing = true;
  while (remaining > 0) {
    size_t want = min<size_t>(bleChunk, remaining);
    size_t got = 0;
    uint32_t t0 = millis();
    while (got < want && millis() - t0 < BODY_STALL_MS) {
      int n = stream->readBytes(buf + got, want - got);
      if (n > 0) { got += n; t0 = millis(); }
      else if (!stream->connected() && !stream->available()) break;
      pump();
    }
    if (got == 0) { r.error = "http body truncated"; break; }
    if (!bleConnected() || !bleWriter->writeValue(buf, got, !bleWriteNoResp)) {
      r.error = "ble write failed (link lost)";
      break;
    }
    remaining -= got;
    waitMs(BLE_CHUNK_GAP_MS);
  }
  printing = false;
  if (remaining > 0 && r.error.length() == 0) r.error = "incomplete job";
  if (r.error.length()) {
    Serial.printf("[job] interrompu, %d octets non envoyes\n", remaining);
    if (!bleConnected()) bleWriter = nullptr;
    return r;
  }
  waitMs(BLE_POST_JOB_MS);
  r.status = takeStatus();
  r.ok = true;
  bleLastUse = millis();
  return r;
}

// GET /pending : combien de jobs attendent. Ne marque rien comme envoye.
// Retourne 0 (204, rien), n > 0 (200 {"count":n}) ou -1 (erreur).
static int pendingCount() {
  WiFiClientSecure client;
  prepareClient(client);
  HTTPClient http;
  http.setTimeout(HTTP_TIMEOUT_MS);
  http.setReuse(false);
  if (!http.begin(client, url(String("/printers/") + PRINTER_ID + "/pending"))) {
    Serial.println("[http] begin a echoue");
    flagError();
    return -1;
  }
  http.addHeader("Authorization", String("Bearer ") + PRINTER_TOKEN);
  int code = http.GET();
  int n = -1;
  if (code == 204) {
    n = 0;
  } else if (code == 200) {
    String body = http.getString();           // {"count":n}
    int i = body.indexOf(':');
    n = i >= 0 ? body.substring(i + 1).toInt() : 1;
    if (n <= 0) n = 1;                        // 200 veut dire "au moins un job"
  } else {
    Serial.printf("[http] GET pending -> %d (%s)\n", code, code < 0 ? HTTPClient::errorToString(code).c_str() : "");
    flagError();
  }
  http.end();
  return n;
}

// Un cycle d'interrogation : /pending d'abord, puis (seulement s'il y a un job et que
// l'imprimante est prete) /next et l'envoi BLE.
static PollResult pollOnce() {
  int waiting = pendingCount();
  if (waiting <= 0) return POLL_IDLE;

  String notReady;
  uint8_t preStatus = 0;
  if (!printerReady(notReady, preStatus)) {
    Serial.printf("[job] %d en attente, imprimante pas prete : %s\n", waiting, notReady.c_str());
    if (preStatus) flagError();               // papier, capot, batterie ; l'absence a deja son motif LED
    return POLL_NOT_READY;
  }

  String id;
  JobResult res;
  {
    WiFiClientSecure client;
    prepareClient(client);
    HTTPClient http;
    http.setTimeout(HTTP_TIMEOUT_MS);
    http.setReuse(false);
    const char* hdrs[] = {"X-Job-Id"};
    http.collectHeaders(hdrs, 1);
    if (!http.begin(client, url(String("/printers/") + PRINTER_ID + "/next"))) {
      Serial.println("[http] begin a echoue");
      flagError();
      return POLL_IDLE;
    }
    http.addHeader("Authorization", String("Bearer ") + PRINTER_TOKEN);
    int code = http.GET();
    if (code == 204) { http.end(); return POLL_IDLE; }   // pris entre-temps ou supprime
    if (code != 200) {
      Serial.printf("[http] GET next -> %d (%s)\n", code, code < 0 ? HTTPClient::errorToString(code).c_str() : "");
      flagError();
      http.end();
      return POLL_IDLE;
    }
    id = http.header("X-Job-Id");
    int len = http.getSize();
    Serial.printf("[job] id=%s, %d octets\n", id.c_str(), len);
    if (id.length() == 0) {
      Serial.println("[job] en-tete X-Job-Id absent : job ignore (impossible d'acquitter)");
      flagError();
      http.end();
      return POLL_IDLE;
    }
    if (len <= 0) {
      res.error = "missing Content-Length";
    } else {
      res = streamJob(http.getStreamPtr(), len);
    }
    http.end();
  }
  lastJobId = id;
  if (res.ok) {
    Serial.printf("[job] %s imprime (statut: %s)\n", id.c_str(),
                  res.status ? statusNames(res.status, ", ", "").c_str() : "ok");
  } else {
    Serial.printf("[job] %s ECHEC : %s\n", id.c_str(), res.error.c_str());
    flagError();
  }
  sendAck(id, res.ok, res.status, res.error);
  return POLL_HANDLED;
}

static void handleButton() {
  if (!buttonEvent) return;
  buttonEvent = false;
  if (lastJobId.length() == 0) { Serial.println("[btn] aucun job a reimprimer"); return; }
  Serial.printf("[btn] reimpression du job %s\n", lastJobId.c_str());
  int code = 0;
  if (postJson("/jobs/" + lastJobId + "/requeue", "", &code)) {
    Serial.println("[btn] job remis en file");
  } else {
    Serial.printf("[btn] requeue refuse (HTTP %d)\n", code);
    flagError();
  }
}

// ---------------------------------------------------------- Principal ------
static uint32_t nextPoll = 0;

void setup() {
  Serial.begin(115200);
  delay(300);
  Serial.println();
  Serial.println("=== p1_ble_relay ===");
  if (STATUS_LED_PIN >= 0) { pinMode(STATUS_LED_PIN, OUTPUT); ledWrite(false); }
  if (BUTTON_PIN >= 0) pinMode(BUTTON_PIN, INPUT_PULLUP);
  NimBLEDevice::init("p1-relay");
  NimBLEDevice::setPower(3);
  WiFi.mode(WIFI_STA);
  WiFi.setAutoReconnect(true);
}

void loop() {
  pump();
  if (!ensureWifi()) { delay(20); return; }
  if (!ensureTime()) { waitMs(2000); return; }

  if (buttonEvent) {
    handleButton();
    nextPoll = 0;            // le job remis en file est repris tout de suite
  }
  if ((int32_t)(millis() - nextPoll) >= 0) {
    PollResult r = pollOnce();
    nextPoll = millis() + (r == POLL_HANDLED ? 500 : r == POLL_NOT_READY ? NOT_READY_RETRY_MS : POLL_MS);
  }
  if (BLE_IDLE_MS > 0 && bleConnected() && millis() - bleLastUse > BLE_IDLE_MS) {
    bleDisconnect("inactivite");   // economise la batterie de l'imprimante
  }
  delay(10);
}
