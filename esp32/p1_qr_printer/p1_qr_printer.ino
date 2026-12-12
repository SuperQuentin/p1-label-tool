/*
 * ESP32 -> ToPrint "P1" label printer bridge (standalone, cloud-polled QR printing)
 *
 * Protocol recovered from TiMini-Print (Apache-2.0, github.com/Dejniel/TiMini-Print):
 *   timiniprint/protocol/families/toprint_tspl/core.py   (job recipe)
 *   timiniprint/protocol/families/_tspl.py               (BITMAP encoding)
 *   timiniprint/protocol/families/toprint_control.py     (paper cmd + status byte)
 *
 * Board: ORIGINAL ESP32 (WROOM-32 / DevKitC). It must be the classic ESP32,
 *        because the P1 prefers Bluetooth Classic SPP, which S2/S3/C3/C6 lack.
 * Arduino IDE: Tools > Partition Scheme > "Huge APP (3MB No OTA)"  (WiFi + BT is big)
 * Library:     "QRCode" by Richard Moore (ricmoo)
 *
 * UNTESTED ON HARDWARE - prototype starting point.
 */

#include <WiFi.h>
#include <WiFiClientSecure.h>
#include <HTTPClient.h>
#include <BluetoothSerial.h>
#include "qrcode.h"

// ---------------- configuration ----------------
const char* WIFI_SSID     = "your-ssid";
const char* WIFI_PASS     = "your-password";
// GET -> 200 + body = text to encode as QR, or 204 when there is no job.
// The server should mark a job as delivered once it has returned it.
const char* JOB_URL       = "https://example.com/printer/next-job?id=printer-1";
const uint32_t POLL_MS    = 5000;

// Printer Bluetooth MAC (see Windows: Bluetooth device > Properties, or a BT scanner app)
uint8_t PRINTER_MAC[6]    = {0x00, 0x00, 0x00, 0x00, 0x00, 0x00};

// Label geometry at 203 dpi = 8 dots/mm. P1 head is 384 dots (48 mm) wide.
const int LABEL_W_MM = 40;
const int LABEL_H_MM = 30;
const int GAP_MM     = 3;     // gap between die-cut labels
const int DENSITY    = 9;     // 0..15  (TiMini defaults: low 6 / mid 9 / high 13)
const int SPEED      = 6;     // TiMini default for P1
// ------------------------------------------------

const int W_DOTS = LABEL_W_MM * 8;          // 320
const int H_DOTS = LABEL_H_MM * 8;          // 240
const int ROW_BYTES = (W_DOTS + 7) / 8;     // 40
static uint8_t bitmap[ROW_BYTES * H_DOTS];  // 9600 bytes, 1 bit per dot

BluetoothSerial SerialBT;

// ---------- raster ----------
// ToPrint P1 uses TSPL BITMAP mode 0 with INVERTED bits: 1 = white, 0 = black.
// Rows are MSB-first (leftmost dot = bit 7).
void clearBitmap() { memset(bitmap, 0xFF, sizeof(bitmap)); }

inline void setBlack(int x, int y) {
  if (x < 0 || y < 0 || x >= W_DOTS || y >= H_DOTS) return;
  bitmap[y * ROW_BYTES + (x >> 3)] &= ~(0x80 >> (x & 7));
}

bool renderQr(const char* text) {
  static uint8_t qrData[qrcode_getBufferSize(10)];
  QRCode qr;
  int version = 0;
  for (int v = 1; v <= 10; v++) {             // smallest version that fits
    if (qrcode_initText(&qr, qrData, v, ECC_MEDIUM, text) == 0) { version = v; break; }
  }
  if (!version) return false;

  const int quiet = 4;                         // QR quiet zone, in modules
  int modules = qr.size + 2 * quiet;
  int scale = min(W_DOTS, H_DOTS) / modules;   // whole dots per module = crisp output
  if (scale < 2) return false;                 // too dense for this label
  int ox = (W_DOTS - qr.size * scale) / 2;
  int oy = (H_DOTS - qr.size * scale) / 2;

  clearBitmap();
  for (int my = 0; my < qr.size; my++)
    for (int mx = 0; mx < qr.size; mx++)
      if (qrcode_getModule(&qr, mx, my))
        for (int dy = 0; dy < scale; dy++)
          for (int dx = 0; dx < scale; dx++)
            setBlack(ox + mx * scale + dx, oy + my * scale + dy);
  return true;
}

// ---------- printer ----------
void sendStr(const char* s) { SerialBT.write((const uint8_t*)s, strlen(s)); }

void sendBytes(const uint8_t* p, size_t n) {
  const size_t CHUNK = 1024;                   // TiMini stream chunk size for P1 over SPP
  for (size_t i = 0; i < n; i += CHUNK) {
    SerialBT.write(p + i, min(CHUNK, n - i));
    delay(2);
  }
}

// Status: each unsolicited byte is a status; 0xAA prefixes a 2-byte mode reply.
// bit0 paper out, bit1 cover open, (raw & 0x05)==0x05 low battery,
// bit4 paused, bit5 printing.
uint8_t lastStatus = 0;
bool awaitingMode = false;
void pollStatus() {
  while (SerialBT.available()) {
    uint8_t b = SerialBT.read();
    if (awaitingMode) { awaitingMode = false; continue; }
    if (b == 0xAA)    { awaitingMode = true;  continue; }
    lastStatus = b;
    Serial.printf("printer status 0x%02X\n", b);
  }
}
bool printerReady() {
  pollStatus();
  if (lastStatus & 0x01) { Serial.println("paper out");  return false; }
  if (lastStatus & 0x02) { Serial.println("cover open"); return false; }
  return true;
}

bool ensurePrinter() {
  if (SerialBT.connected()) return true;
  Serial.println("connecting to printer...");
  return SerialBT.connect(PRINTER_MAC);
}

void printLabel() {
  char line[64];
  // Paper type: 0x10 0xFF 0x10 0x03 + {1 plain/continuous, 2 gap label, 3 black mark}
  const uint8_t paperGap[] = {0x10, 0xFF, 0x10, 0x03, 0x02};
  sendBytes(paperGap, sizeof(paperGap));

  snprintf(line, sizeof(line), "SIZE %d mm,%d mm\r\n", LABEL_W_MM, LABEL_H_MM); sendStr(line);
  sendStr("DIRECTION 0,0\r\n");
  snprintf(line, sizeof(line), "GAP %d mm,0 mm\r\n", GAP_MM); sendStr(line);
  sendStr("SET RIBBON OFF\r\n");
  snprintf(line, sizeof(line), "DENSITY %d\r\n", DENSITY); sendStr(line);
  sendStr("REFERENCE 0,0\r\n");
  snprintf(line, sizeof(line), "SPEED %d\r\n", SPEED); sendStr(line);
  sendStr("CLS\r\n");
  snprintf(line, sizeof(line), "BITMAP 0,0,%d,%d,0,", ROW_BYTES, H_DOTS); sendStr(line);
  sendBytes(bitmap, sizeof(bitmap));
  sendStr("\r\n\r\n");
  sendStr("PRINT 1,1\r\n");
}

// ---------- cloud ----------
String fetchJob() {
  WiFiClientSecure client;
  client.setInsecure();                        // PROTOTYPE ONLY: add setCACert() for production
  HTTPClient http;
  if (!http.begin(client, JOB_URL)) return "";
  int code = http.GET();
  String body = (code == 200) ? http.getString() : "";
  http.end();
  body.trim();
  return body;
}

void setup() {
  Serial.begin(115200);
  WiFi.begin(WIFI_SSID, WIFI_PASS);
  while (WiFi.status() != WL_CONNECTED) { delay(300); Serial.print('.'); }
  Serial.println("\nWiFi ok");

  SerialBT.begin("qr-bridge", true);           // true = master: ESP32 opens the SPP link
  ensurePrinter();
}

void loop() {
  static uint32_t last = 0;
  pollStatus();
  if (millis() - last < POLL_MS) return;
  last = millis();

  if (WiFi.status() != WL_CONNECTED) { WiFi.reconnect(); return; }
  String job = fetchJob();
  if (job.isEmpty()) return;

  Serial.printf("job: %s\n", job.c_str());
  if (!renderQr(job.c_str()))  { Serial.println("QR too long for label"); return; }
  if (!ensurePrinter())        { Serial.println("printer not reachable"); return; }
  if (!printerReady())         return;
  printLabel();
}
