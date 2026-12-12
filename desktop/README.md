# P1 Label Studio

A Windows desktop app that prints QR labels straight to a ToPrint P1 Bluetooth printer. You don't need ToPrint or TiMini to use it.

## Setup (one time)
1. Install Python 3.10 or newer from python.org. During setup, tick "Add Python to PATH".
2. Pair the P1 in Windows Bluetooth settings.
3. Double-click **Start P1 Label Studio.bat**. The first run installs `qrcode`, `pillow`, `pyserial` and `bleak`.
4. Open the **Printer & label** tab and click **Scan...**. Wait about 10 seconds. The scanner lists every Bluetooth device paired with Windows, including ones marked "driver unavailable", plus BLE printers nearby that aren't paired. Printers named like "P1" are listed first. Pick yours and click **Use selected**. The connection type (Classic or BLE) is set for you.
   Then click **Save & test print**.

**"Driver unavailable" in Windows:** you can ignore it. The app talks to the printer directly and doesn't need a Windows driver.

If the printer appears twice, once as Classic and once as BLE, try **Classic** first. If the test print fails, choose the BLE entry.
If direct Bluetooth doesn't connect, switch the connection to **COM port**. To find the port number: Settings > Bluetooth > More Bluetooth settings > COM Ports, then use the *Outgoing* port listed for the printer.

Close ToPrint on your PC and phone before printing. The printer accepts only one connection at a time.

## Features
- **Single label:** type text or a URL, add an optional caption under the QR, set the number of copies, and see a live preview.
- **Batch:** put one label per line as `content ; caption ; copies`, or load a CSV with the columns `qr, caption, copies`. Commas, semicolons and tabs all work as separators.
- **History:** every print is logged with its result. You can reprint a selection, open an entry in the editor, or export the history to CSV.
- **Settings:** label size (default 50 × 60 mm), gap, paper type, density and speed.

## Notes
- The print head is 48 mm (384 dots) wide, so a 50 mm label gets a 48 mm printable area.
- Settings and history are saved in `%APPDATA%\P1LabelStudio`.
- The protocol is based on TiMini-Print (Apache-2.0): https://github.com/Dejniel/TiMini-Print
