"""
P1 Label Studio - desktop QR label printing for the ToPrint "P1" Bluetooth printer.

Prints directly over Bluetooth Classic (RFCOMM/SPP) or the printer's Windows COM port.
Protocol (TSPL job recipe) recovered by TiMini-Print, Apache-2.0:
https://github.com/Dejniel/TiMini-Print  (protocol/families/toprint_tspl/core.py)

Requirements:  pip install qrcode pillow       (optional, for COM-port mode: pyserial)
Run:           python label_studio.py
"""

from __future__ import annotations

import csv
import json
import os
import re
import socket
import threading
import time
from dataclasses import asdict, dataclass, field
from datetime import datetime
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont

APP_NAME = "P1 Label Studio"
DOTS_PER_MM = 8                      # 203 dpi
HEAD_DOTS = 384                      # P1 print head width (48 mm)
DATA_DIR = Path(os.environ.get("APPDATA", Path.home())) / "P1LabelStudio"
SETTINGS_FILE = DATA_DIR / "settings.json"
HISTORY_FILE = DATA_DIR / "history.json"


# ----------------------------------------------------------------- settings --
@dataclass
class Settings:
    connection: str = "bluetooth"     # "bluetooth" or "com"
    mac: str = ""                     # e.g. "AA:BB:CC:DD:EE:FF"
    channel: int = 1                  # RFCOMM channel (usually 1)
    com_port: str = "COM5"
    label_w_mm: float = 50.0
    label_h_mm: float = 60.0
    gap_mm: float = 3.0
    paper: str = "gap"                # "gap" | "continuous" | "black_mark"
    density: int = 9                  # 0..15
    speed: int = 6
    caption_size: int = 34            # caption font size in dots

    @classmethod
    def load(cls) -> "Settings":
        try:
            data = json.loads(SETTINGS_FILE.read_text(encoding="utf-8"))
            known = {k: v for k, v in data.items() if k in cls.__dataclass_fields__}
            return cls(**known)
        except (OSError, ValueError, TypeError):
            return cls()

    def save(self) -> None:
        DATA_DIR.mkdir(parents=True, exist_ok=True)
        SETTINGS_FILE.write_text(json.dumps(asdict(self), indent=2), encoding="utf-8")

    @property
    def print_w_dots(self) -> int:
        """Printable width: the label width, capped to the 384-dot head."""
        return min(HEAD_DOTS, int(round(self.label_w_mm * DOTS_PER_MM)))

    @property
    def print_h_dots(self) -> int:
        return int(round(self.label_h_mm * DOTS_PER_MM))


# ------------------------------------------------------------------ history --
@dataclass
class HistoryEntry:
    qr: str
    caption: str = ""
    copies: int = 1
    when: str = field(default_factory=lambda: datetime.now().strftime("%Y-%m-%d %H:%M:%S"))
    ok: bool = True


class History:
    def __init__(self) -> None:
        self.entries: list[HistoryEntry] = []
        try:
            raw = json.loads(HISTORY_FILE.read_text(encoding="utf-8"))
            self.entries = [HistoryEntry(**e) for e in raw]
        except (OSError, ValueError, TypeError):
            pass

    def add(self, entry: HistoryEntry) -> None:
        self.entries.insert(0, entry)
        del self.entries[2000:]
        DATA_DIR.mkdir(parents=True, exist_ok=True)
        HISTORY_FILE.write_text(json.dumps([asdict(e) for e in self.entries], indent=1),
                                encoding="utf-8")


# ---------------------------------------------------------------- rendering --
def qr_matrix(text: str) -> list[list[bool]]:
    """QR modules without quiet zone (True = black)."""
    import qrcode
    qr = qrcode.QRCode(error_correction=qrcode.constants.ERROR_CORRECT_M, border=0)
    qr.add_data(text)
    qr.make(fit=True)
    return qr.get_matrix()


def _font(size: int) -> ImageFont.ImageFont:
    for name in ("arialbd.ttf", "arial.ttf", "DejaVuSans-Bold.ttf", "DejaVuSans.ttf"):
        try:
            return ImageFont.truetype(name, size)
        except OSError:
            continue
    return ImageFont.load_default()


def _wrap(draw: ImageDraw.ImageDraw, text: str, font, max_w: int) -> list[str]:
    lines: list[str] = []
    for para in text.splitlines() or [""]:
        words, line = para.split(), ""
        for word in words:
            trial = f"{line} {word}".strip()
            if draw.textlength(trial, font=font) <= max_w:
                line = trial
            else:
                if line:
                    lines.append(line)
                line = word
        lines.append(line)
    return lines


def render_label(qr_text: str, caption: str, s: Settings, matrix=None) -> Image.Image:
    """Return a 1-bit image (0 = black) exactly the printable size of the label."""
    w, h = s.print_w_dots, s.print_h_dots
    img = Image.new("1", (w, h), 1)
    draw = ImageDraw.Draw(img)
    margin = 2 * DOTS_PER_MM

    # caption block (bottom)
    cap_lines: list[str] = []
    cap_h = 0
    font = None
    if caption.strip():
        size = s.caption_size
        while size >= 14:
            font = _font(size)
            cap_lines = _wrap(draw, caption.strip(), font, w - 2 * margin)
            line_h = int(size * 1.2)
            cap_h = line_h * len(cap_lines)
            if cap_h <= h * 0.35:
                break
            size -= 2
        cap_lines = cap_lines[:4]
        cap_h = int(size * 1.2) * len(cap_lines)

    # QR: whole dots per module for crisp edges, centred in remaining space
    modules = matrix if matrix is not None else qr_matrix(qr_text)
    n = len(modules)
    area_h = h - cap_h - 2 * margin - (margin if cap_h else 0)
    area_w = w - 2 * margin
    scale = max(1, min(area_w, area_h) // (n + 4))   # keep >= 2 modules of white border
    if scale < 2:
        raise ValueError("QR content too long for this label size")
    qr_px = n * scale
    ox = (w - qr_px) // 2
    oy = margin + (area_h - qr_px) // 2
    for y, row in enumerate(modules):
        for x, black in enumerate(row):
            if black:
                draw.rectangle([ox + x * scale, oy + y * scale,
                                ox + (x + 1) * scale - 1, oy + (y + 1) * scale - 1], fill=0)

    if cap_lines and font is not None:
        line_h = cap_h // len(cap_lines)
        y = h - margin - cap_h
        for line in cap_lines:
            tw = draw.textlength(line, font=font)
            draw.text(((w - tw) / 2, y), line, font=font, fill=0)
            y += line_h
    return img


# ----------------------------------------------------------------- protocol --
_PAPER_BYTE = {"continuous": 1, "gap": 2, "black_mark": 3}


def _fmt_mm(v: float) -> str:
    return f"{v:.2f}".rstrip("0").rstrip(".") or "0"


def build_job(img: Image.Image, s: Settings, copies: int = 1) -> bytes:
    """ToPrint P1 TSPL job (same order as TiMini-Print's build_p1_job)."""
    img = img.convert("1")
    w, h = img.size
    row_bytes = (w + 7) // 8
    # PIL mode "1" packs MSB-first with 1 = white, which is exactly the P1's
    # inverted BITMAP mode 0 convention (1 = white / no heat, 0 = black).
    bits = img.tobytes()
    assert len(bits) == row_bytes * h

    def cmd(text: str) -> bytes:
        return text.encode("ascii") + b"\r\n"

    paper = s.paper if s.paper in _PAPER_BYTE else "gap"
    job = bytearray(b"\x10\xff\x10\x03" + bytes([_PAPER_BYTE[paper]]))
    height_extra = 5.0 if paper == "continuous" else 0.0
    job += cmd(f"SIZE {_fmt_mm(w / DOTS_PER_MM)} mm,{_fmt_mm(h / DOTS_PER_MM + height_extra)} mm")
    job += cmd("DIRECTION 0,0")
    sensor = "BLINE" if paper == "black_mark" else "GAP"
    gap = 0 if paper == "continuous" else s.gap_mm
    job += cmd(f"{sensor} {_fmt_mm(gap)} mm,0 mm")
    job += cmd("SET RIBBON OFF")
    job += cmd(f"DENSITY {max(0, min(15, int(s.density)))}")
    job += cmd("REFERENCE 0,0")
    if paper == "gap":
        job += cmd(f"SPEED {int(s.speed)}")
    job += cmd("CLS")
    job += f"BITMAP 0,0,{row_bytes},{h},0,".encode("ascii") + bits + b"\r\n\r\n"
    job += cmd(f"PRINT 1,{max(1, int(copies))}")
    return bytes(job)


def decode_status(data: bytes) -> list[str]:
    """Unsolicited status bytes; 0xAA prefixes a 2-byte mode reply."""
    errors: set[str] = set()
    skip = False
    for b in data:
        if skip:
            skip = False
            continue
        if b == 0xAA:
            skip = True
            continue
        if b & 0x01:
            errors.add("paper out")
        if b & 0x02:
            errors.add("cover open")
        if b & 0x05 == 0x05:
            errors.add("low battery")
    return sorted(errors)


# ---------------------------------------------------------------- transport --
class PrinterError(Exception):
    pass


class PrinterLink:
    """One open connection, reused across prints. Thread-safe."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._sock = None
        self._serial = None
        self._key = None

    def _open(self, s: Settings) -> None:
        key = (s.connection, s.mac, s.channel, s.com_port)
        if key == self._key and (self._sock or self._serial):
            return
        self.close()
        if s.connection == "com":
            try:
                import serial  # pyserial
            except ImportError as e:
                raise PrinterError("COM mode needs: pip install pyserial") from e
            self._serial = serial.Serial(s.com_port, 115200, timeout=0.2, write_timeout=20)
        else:
            if not hasattr(socket, "AF_BLUETOOTH"):
                raise PrinterError("This Python build has no Bluetooth sockets; use COM mode.")
            if not s.mac:
                raise PrinterError("Set the printer's Bluetooth address in Settings.")
            sock = socket.socket(socket.AF_BLUETOOTH, socket.SOCK_STREAM, socket.BTPROTO_RFCOMM)
            sock.settimeout(15)
            try:
                sock.connect((s.mac, int(s.channel)))
            except OSError as e:
                sock.close()
                raise PrinterError(f"Could not connect to {s.mac}: {e}") from e
            self._sock = sock
        self._key = key

    def _read_available(self, wait: float) -> bytes:
        end, out = time.time() + wait, bytearray()
        while time.time() < end:
            try:
                if self._sock:
                    self._sock.settimeout(0.1)
                    chunk = self._sock.recv(64)
                    if not chunk:
                        raise PrinterError("Printer closed the connection")
                else:
                    chunk = self._serial.read(64)
            except (socket.timeout, TimeoutError):
                chunk = b""
            out += chunk
        return bytes(out)

    def _write(self, data: bytes) -> None:
        for i in range(0, len(data), 1024):
            part = data[i:i + 1024]
            if self._sock:
                self._sock.settimeout(20)
                self._sock.sendall(part)
            else:
                self._serial.write(part)
                self._serial.flush()

    def print_jobs(self, s: Settings, jobs: list[bytes], progress=None) -> None:
        if s.connection == "ble":
            with self._lock:
                self.close()
                import asyncio
                asyncio.run(_ble_print(s, jobs, progress))
            return
        with self._lock:
            for attempt in (1, 2):                    # one reconnect on a stale link
                try:
                    self._open(s)
                    for i, job in enumerate(jobs):
                        errors = decode_status(self._read_available(0.3))
                        if errors:
                            raise PrinterError("Printer not ready: " + ", ".join(errors))
                        self._write(job)
                        if progress:
                            progress(i + 1, len(jobs))
                        time.sleep(0.4)
                    return
                except PrinterError:
                    raise
                except OSError as e:
                    self.close()
                    if attempt == 2:
                        raise PrinterError(f"Connection lost: {e}") from e

    def close(self) -> None:
        for obj in (self._sock, self._serial):
            try:
                if obj:
                    obj.close()
            except OSError:
                pass
        self._sock = self._serial = self._key = None


# ------------------------------------------------------------------ scanner --
@dataclass
class FoundPrinter:
    name: str
    mac: str                      # "AA:BB:CC:DD:EE:FF"
    kind: str = "Classic"         # "Classic" | "BLE"
    com_port: str = ""
    connected: bool = False
    paired: bool = True

    @property
    def looks_like_p1(self) -> bool:
        return "P1" in self.name.upper()


_MAC_RE = re.compile(r"(?:DEV_|&)([0-9A-F]{12})(?:[\\_]|$)", re.IGNORECASE)


def _fmt_mac(raw12: str) -> str:
    raw12 = raw12.upper()
    return ":".join(raw12[i:i + 2] for i in range(0, 12, 2))


def parse_pnp_devices(json_text: str) -> list[FoundPrinter]:
    """Parse `Get-PnpDevice -Class Bluetooth | ConvertTo-Json` output."""
    try:
        data = json.loads(json_text or "[]")
    except ValueError:
        return []
    if isinstance(data, dict):
        data = [data]
    found: dict[str, FoundPrinter] = {}
    for dev in data:
        inst = str(dev.get("InstanceId") or "")
        name = str(dev.get("FriendlyName") or "").strip()
        up = inst.upper()
        if not (up.startswith("BTHENUM\\DEV_") or up.startswith("BTHLE\\DEV_")):
            continue                              # skip radios, services, enumerators
        m = _MAC_RE.search(up)
        if not m or m.group(1) == "0" * 12:
            continue
        mac = _fmt_mac(m.group(1))
        kind = "BLE" if up.startswith("BTHLE") else "Classic"
        key = f"{mac}/{kind}"
        if key not in found:
            found[key] = FoundPrinter(name or mac, mac, kind,
                                      connected=str(dev.get("Status")) == "OK")
    return list(found.values())


def parse_bt_com_ports(ports) -> dict[str, str]:
    """{MAC: 'COMx'} for outgoing Bluetooth serial ports. ports: (device, hwid) pairs."""
    out: dict[str, str] = {}
    for device, hwid in ports:
        up = str(hwid).upper()
        if "BTHENUM" not in up:
            continue
        m = _MAC_RE.search(up)
        if m and m.group(1) != "0" * 12:          # all zeros = incoming port
            out[_fmt_mac(m.group(1))] = device
    return out


def scan_printers() -> list[FoundPrinter]:
    """Bluetooth devices paired with Windows, P1-like names first."""
    import subprocess
    import sys
    if sys.platform != "win32":
        raise PrinterError("The Bluetooth scanner works on Windows only.")
    # No -Class filter: a printer with "driver unavailable" is not in the Bluetooth class.
    ps = ("Get-PnpDevice -ErrorAction SilentlyContinue | "
          "Where-Object { $_.InstanceId -like 'BTH*' } | "
          "Select-Object FriendlyName,InstanceId,Status | ConvertTo-Json -Compress")
    try:
        res = subprocess.run(
            ["powershell", "-NoProfile", "-NonInteractive", "-Command", ps],
            capture_output=True, text=True, timeout=30,
            creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0),
        )
    except (OSError, subprocess.TimeoutExpired) as e:
        raise PrinterError(f"Could not list Bluetooth devices: {e}") from e
    printers = parse_pnp_devices(res.stdout)
    try:
        from serial.tools import list_ports
        com = parse_bt_com_ports((p.device, p.hwid) for p in list_ports.comports())
    except ImportError:
        com = {}
    for p in printers:
        if p.kind == "Classic":
            p.com_port = com.get(p.mac, "")
    # Nearby BLE devices (paired or not), if bleak is installed
    known = {(p.mac, p.kind) for p in printers}
    for p in scan_ble_nearby():
        if (p.mac, "BLE") not in known:
            printers.append(p)
    printers.sort(key=lambda p: (not p.looks_like_p1, p.kind != "Classic", p.name.lower()))
    return printers


# ---------------------------------------------------------------------- BLE --
# Generic BLE "UART" channels used by these printers (from TiMini-Print's
# devices/bluetooth_channels.py). ToPrint TSPL over BLE: 180-byte chunks, 10 ms apart.
BLE_WRITERS = {
    "0000ae01-0000-1000-8000-00805f9b34fb", "0000ae3b-0000-1000-8000-00805f9b34fb",
    "0000ae81-0000-1000-8000-00805f9b34fb", "0000ff02-0000-1000-8000-00805f9b34fb",
    "0000ff02-c243-40b9-ac41-a10ba3ad5d1a", "0000ab01-0000-1000-8000-00805f9b34fb",
    "49535343-8841-43f4-a8d4-ecbe34729bb3",
}
BLE_READERS = {
    "0000ae02-0000-1000-8000-00805f9b34fb", "0000ff01-0000-1000-8000-00805f9b34fb",
    "0000ff01-c243-40b9-ac41-a10ba3ad5d1a", "0000ff03-0000-1000-8000-00805f9b34fb",
    "0000ff03-c243-40b9-ac41-a10ba3ad5d1a", "0000ae04-0000-1000-8000-00805f9b34fb",
    "0000ae3c-0000-1000-8000-00805f9b34fb", "0000ab03-0000-1000-8000-00805f9b34fb",
    "49535343-1e4d-4bd9-ba61-23c647249616",
}
_STD_SERVICES = ("00001800-", "00001801-", "0000180a-", "0000180f-")


def pick_ble_channels(services) -> tuple[object, object | None, bool]:
    """Return (write_char, notify_char_or_None, write_without_response)."""
    writers, notifiers = [], []
    for svc in services:
        if str(svc.uuid).lower().startswith(_STD_SERVICES):
            continue
        for ch in svc.characteristics:
            props = set(ch.properties)
            uid = str(ch.uuid).lower()
            if props & {"write", "write-without-response"}:
                writers.append((uid not in BLE_WRITERS, ch))
            if props & {"notify", "indicate"}:
                notifiers.append((uid not in BLE_READERS, ch))
    if not writers:
        raise PrinterError("No writable Bluetooth LE channel found on this printer.")
    writers.sort(key=lambda t: t[0])
    notifiers.sort(key=lambda t: t[0])
    w = writers[0][1]
    return w, (notifiers[0][1] if notifiers else None), "write-without-response" in w.properties


async def _ble_print(s: Settings, jobs: list[bytes], progress=None) -> None:
    try:
        from bleak import BleakClient
    except ImportError as e:
        raise PrinterError("Bluetooth LE mode needs: pip install bleak") from e
    if not s.mac:
        raise PrinterError("Select the printer first (Printer & label > Scan...).")
    import asyncio
    received = bytearray()
    try:
        async with BleakClient(s.mac, timeout=20) as client:
            writer, notifier, no_resp = pick_ble_channels(client.services)
            if notifier is not None:
                try:
                    await client.start_notify(notifier, lambda _c, d: received.extend(d))
                except Exception:  # noqa: BLE001 - status is optional
                    notifier = None
            chunk = max(20, min(180, (client.mtu_size or 23) - 3))
            for i, job in enumerate(jobs):
                await asyncio.sleep(0.3)
                errors = decode_status(bytes(received))
                received.clear()
                if errors:
                    raise PrinterError("Printer not ready: " + ", ".join(errors))
                for off in range(0, len(job), chunk):
                    await client.write_gatt_char(writer, job[off:off + chunk], response=not no_resp)
                    await asyncio.sleep(0.01)
                if progress:
                    progress(i + 1, len(jobs))
                await asyncio.sleep(0.5)
    except PrinterError:
        raise
    except Exception as e:  # noqa: BLE001 - bleak raises many types
        raise PrinterError(f"Bluetooth LE error: {e}") from e


def scan_ble_nearby(seconds: float = 6.0) -> list[FoundPrinter]:
    try:
        from bleak import BleakScanner
    except ImportError:
        return []
    import asyncio
    try:
        devices = asyncio.run(BleakScanner.discover(timeout=seconds))
    except Exception:  # noqa: BLE001 - Bluetooth off, no adapter...
        return []
    out = []
    for d in devices:
        if d.name:
            out.append(FoundPrinter(d.name, d.address.upper(), "BLE", paired=False))
    return out


def read_batch_csv(path: str) -> list[tuple[str, str, int]]:
    """CSV with columns qr[,caption[,copies]] - header row optional."""
    rows: list[tuple[str, str, int]] = []
    with open(path, newline="", encoding="utf-8-sig") as f:
        sample = f.read(4096)
        f.seek(0)
        try:
            dialect = csv.Sniffer().sniff(sample, delimiters=",;\t")
        except csv.Error:
            dialect = csv.excel
        for i, row in enumerate(csv.reader(f, dialect)):
            if not row or not row[0].strip():
                continue
            if i == 0 and row[0].strip().lower() in ("qr", "url", "text", "data", "code"):
                continue
            caption = row[1].strip() if len(row) > 1 else ""
            try:
                copies = max(1, int(row[2])) if len(row) > 2 and row[2].strip() else 1
            except ValueError:
                copies = 1
            rows.append((row[0].strip(), caption, copies))
    return rows


# ---------------------------------------------------------------------- GUI --
def main() -> None:
    import tkinter as tk
    from tkinter import filedialog, messagebox, ttk
    from PIL import ImageTk

    settings = Settings.load()
    history = History()
    link = PrinterLink()

    root = tk.Tk()
    root.title(APP_NAME)
    root.geometry("900x640")
    root.minsize(780, 560)
    style = ttk.Style()
    if "vista" in style.theme_names():
        style.theme_use("vista")

    status = tk.StringVar(value="Ready")
    preview_ref: dict[str, ImageTk.PhotoImage] = {}

    def show_preview(canvas: tk.Label, qr: str, caption: str) -> None:
        if not qr.strip():
            canvas.configure(image="", text="Preview")
            return
        try:
            img = render_label(qr, caption, settings)
        except Exception as e:  # noqa: BLE001 - show any rendering problem
            canvas.configure(image="", text=str(e))
            return
        disp = img.convert("L")
        scale = min(1.0, 420 / disp.height)
        disp = disp.resize((int(disp.width * scale), int(disp.height * scale)), Image.NEAREST)
        framed = Image.new("L", (disp.width + 2, disp.height + 2), 160)
        framed.paste(disp, (1, 1))
        photo = ImageTk.PhotoImage(framed)
        preview_ref[str(canvas)] = photo
        canvas.configure(image=photo, text="")

    def run_print(items: list[tuple[str, str, int]], on_done=None) -> None:
        """items: (qr, caption, copies). Runs in a worker thread."""
        try:
            jobs = [build_job(render_label(q, c, settings), settings, n) for q, c, n in items]
        except Exception as e:  # noqa: BLE001
            messagebox.showerror(APP_NAME, f"Could not build label: {e}")
            return

        def progress(i, total):
            root.after(0, status.set, f"Printing {i}/{total}...")

        def worker():
            ok, err = True, ""
            try:
                link.print_jobs(settings, jobs, progress)
            except PrinterError as e:
                ok, err = False, str(e)
            except Exception as e:  # noqa: BLE001
                ok, err = False, f"Unexpected error: {e}"

            def finish():
                for q, c, n in items:
                    history.add(HistoryEntry(q, c, n, ok=ok))
                refresh_history()
                if ok:
                    status.set(f"Printed {len(items)} label(s)")
                else:
                    status.set("Print failed")
                    messagebox.showerror(APP_NAME, err)
                if on_done:
                    on_done()
            root.after(0, finish)

        status.set("Connecting...")
        threading.Thread(target=worker, daemon=True).start()

    nb = ttk.Notebook(root)
    nb.pack(fill="both", expand=True, padx=8, pady=(8, 0))

    # ---- Single label tab
    single = ttk.Frame(nb, padding=10)
    nb.add(single, text="  Single label  ")
    left = ttk.Frame(single)
    left.pack(side="left", fill="both", expand=True)
    ttk.Label(left, text="QR content (text or URL)").pack(anchor="w")
    qr_text = tk.Text(left, height=5, wrap="word", font=("Segoe UI", 10))
    qr_text.pack(fill="x", pady=(2, 10))
    ttk.Label(left, text="Caption under the QR (optional)").pack(anchor="w")
    cap_var = tk.StringVar()
    ttk.Entry(left, textvariable=cap_var, font=("Segoe UI", 10)).pack(fill="x", pady=(2, 10))
    row = ttk.Frame(left)
    row.pack(fill="x")
    ttk.Label(row, text="Copies").pack(side="left")
    copies_var = tk.IntVar(value=1)
    ttk.Spinbox(row, from_=1, to=99, width=5, textvariable=copies_var).pack(side="left", padx=6)
    print_btn = ttk.Button(left, text="Print label")
    print_btn.pack(anchor="w", pady=14)
    single_prev = tk.Label(single, text="Preview", bg="#e8e8e8", width=40)
    single_prev.pack(side="right", fill="y", padx=(12, 0))

    def update_single(*_):
        show_preview(single_prev, qr_text.get("1.0", "end").strip(), cap_var.get())

    def do_single_print():
        qr = qr_text.get("1.0", "end").strip()
        if not qr:
            messagebox.showinfo(APP_NAME, "Enter the QR content first.")
            return
        try:
            n = max(1, int(copies_var.get()))
        except (tk.TclError, ValueError):
            n = 1
        run_print([(qr, cap_var.get().strip(), n)])

    print_btn.configure(command=do_single_print)
    qr_text.bind("<KeyRelease>", update_single)
    cap_var.trace_add("write", update_single)

    # ---- Batch tab
    batch = ttk.Frame(nb, padding=10)
    nb.add(batch, text="  Batch (CSV / list)  ")
    btop = ttk.Frame(batch)
    btop.pack(fill="x")
    ttk.Label(btop, text="One label per line:  content ; caption ; copies   - or load a CSV "
                         "(columns qr, caption, copies)").pack(side="left")
    batch_body = ttk.Frame(batch)
    batch_body.pack(fill="both", expand=True, pady=6)
    batch_text = tk.Text(batch_body, wrap="none", font=("Consolas", 10))
    batch_text.pack(side="left", fill="both", expand=True)
    batch_prev = tk.Label(batch_body, text="Preview of first label", bg="#e8e8e8", width=40)
    batch_prev.pack(side="right", fill="y", padx=(12, 0))
    bbtns = ttk.Frame(batch)
    bbtns.pack(fill="x")

    def parse_batch() -> list[tuple[str, str, int]]:
        items = []
        for line in batch_text.get("1.0", "end").splitlines():
            parts = [p.strip() for p in line.split(";")]
            if not parts or not parts[0]:
                continue
            cap = parts[1] if len(parts) > 1 else ""
            try:
                n = max(1, int(parts[2])) if len(parts) > 2 and parts[2] else 1
            except ValueError:
                n = 1
            items.append((parts[0], cap, n))
        return items

    def update_batch(*_):
        items = parse_batch()
        if items:
            show_preview(batch_prev, items[0][0], items[0][1])
            status.set(f"{len(items)} label(s), {sum(i[2] for i in items)} print(s) in batch")
        else:
            show_preview(batch_prev, "", "")

    def load_csv():
        path = filedialog.askopenfilename(filetypes=[("CSV / text", "*.csv *.txt"), ("All", "*.*")])
        if not path:
            return
        try:
            rows = read_batch_csv(path)
        except (OSError, UnicodeDecodeError) as e:
            messagebox.showerror(APP_NAME, f"Could not read file: {e}")
            return
        batch_text.delete("1.0", "end")
        batch_text.insert("1.0", "\n".join(f"{q} ; {c} ; {n}" for q, c, n in rows))
        update_batch()

    def do_batch_print():
        items = parse_batch()
        if not items:
            messagebox.showinfo(APP_NAME, "The batch is empty.")
            return
        if messagebox.askyesno(APP_NAME, f"Print {sum(i[2] for i in items)} label(s)?"):
            run_print(items)

    ttk.Button(bbtns, text="Load CSV...", command=load_csv).pack(side="left")
    ttk.Button(bbtns, text="Print all", command=do_batch_print).pack(side="left", padx=8)
    batch_text.bind("<KeyRelease>", update_batch)

    # ---- History tab
    hist = ttk.Frame(nb, padding=10)
    nb.add(hist, text="  History  ")
    cols = ("when", "qr", "caption", "copies", "result")
    tree = ttk.Treeview(hist, columns=cols, show="headings", selectmode="extended")
    for c, w in zip(cols, (140, 360, 200, 60, 70)):
        tree.heading(c, text=c.capitalize())
        tree.column(c, width=w, anchor="w")
    tree.pack(fill="both", expand=True)
    hbtns = ttk.Frame(hist)
    hbtns.pack(fill="x", pady=(6, 0))

    def refresh_history():
        tree.delete(*tree.get_children())
        for i, e in enumerate(history.entries):
            tree.insert("", "end", iid=str(i),
                        values=(e.when, e.qr, e.caption, e.copies, "OK" if e.ok else "Failed"))

    def selected_entries():
        return [history.entries[int(i)] for i in tree.selection()]

    def reprint():
        sel = selected_entries()
        if sel:
            run_print([(e.qr, e.caption, e.copies) for e in sel])

    def edit_selected():
        sel = selected_entries()
        if sel:
            qr_text.delete("1.0", "end")
            qr_text.insert("1.0", sel[0].qr)
            cap_var.set(sel[0].caption)
            nb.select(single)
            update_single()

    def export_history():
        path = filedialog.asksaveasfilename(defaultextension=".csv", filetypes=[("CSV", "*.csv")])
        if path:
            with open(path, "w", newline="", encoding="utf-8-sig") as f:
                wr = csv.writer(f)
                wr.writerow(["when", "qr", "caption", "copies", "ok"])
                for e in history.entries:
                    wr.writerow([e.when, e.qr, e.caption, e.copies, e.ok])
            status.set(f"Exported history to {path}")

    ttk.Button(hbtns, text="Reprint selected", command=reprint).pack(side="left")
    ttk.Button(hbtns, text="Open in editor", command=edit_selected).pack(side="left", padx=8)
    ttk.Button(hbtns, text="Export CSV...", command=export_history).pack(side="left")
    tree.bind("<Double-1>", lambda _e: edit_selected())

    # ---- Settings tab
    sett = ttk.Frame(nb, padding=14)
    nb.add(sett, text="  Printer & label  ")
    fields: dict[str, tk.Variable] = {}

    def add_field(r, label, key, var, width=22, hint=""):
        ttk.Label(sett, text=label).grid(row=r, column=0, sticky="w", pady=4)
        ttk.Entry(sett, textvariable=var, width=width).grid(row=r, column=1, sticky="w", padx=8)
        if hint:
            ttk.Label(sett, text=hint, foreground="#666").grid(row=r, column=2, sticky="w")
        fields[key] = var

    conn_var = tk.StringVar(value=settings.connection)
    ttk.Label(sett, text="Connection").grid(row=0, column=0, sticky="w", pady=4)
    cf = ttk.Frame(sett)
    cf.grid(row=0, column=1, columnspan=2, sticky="w", padx=8)
    ttk.Radiobutton(cf, text="Bluetooth (direct)", value="bluetooth", variable=conn_var).pack(side="left")
    ttk.Radiobutton(cf, text="Bluetooth LE", value="ble", variable=conn_var).pack(side="left", padx=10)
    ttk.Radiobutton(cf, text="COM port", value="com", variable=conn_var).pack(side="left")
    add_field(1, "Printer Bluetooth address", "mac", tk.StringVar(value=settings.mac))

    def open_scanner():
        win = tk.Toplevel(root)
        win.title("Select printer")
        win.geometry("640x340")
        win.transient(root)
        win.grab_set()
        info = tk.StringVar(value="Scanning Bluetooth devices (about 10 s)...")
        ttk.Label(win, textvariable=info, padding=(10, 8)).pack(fill="x")
        cols = ("name", "mac", "kind", "com", "state")
        tv = ttk.Treeview(win, columns=cols, show="headings", selectmode="browse")
        for c, label, w in zip(cols, ("Name", "Address", "Type", "COM port", "State"),
                               (200, 150, 70, 80, 90)):
            tv.heading(c, text=label)
            tv.column(c, width=w, anchor="w")
        tv.tag_configure("p1", font=("Segoe UI", 9, "bold"))
        tv.pack(fill="both", expand=True, padx=10)
        found: list[FoundPrinter] = []

        def fill(result):
            if not win.winfo_exists():
                return
            tv.delete(*tv.get_children())
            if isinstance(result, Exception):
                info.set(str(result))
                return
            found[:] = result
            for i, p in enumerate(found):
                tv.insert("", "end", iid=str(i), tags=("p1",) if p.looks_like_p1 else (),
                          values=(p.name, p.mac, p.kind, p.com_port or "-",
                                  "Connected" if p.connected else ("Paired" if p.paired else "Nearby")))
            if found:
                tv.selection_set("0")
                info.set(f"{len(found)} device(s) found. Printer must be on and not connected to a phone.")
            else:
                info.set("Nothing found. Turn the printer on, disconnect it from your phone, then Rescan.")

        def scan():
            info.set("Scanning Bluetooth devices (about 10 s)...")

            def worker():
                try:
                    result = scan_printers()
                except Exception as e:  # noqa: BLE001
                    result = e
                root.after(0, fill, result)
            threading.Thread(target=worker, daemon=True).start()

        def use_selected(*_):
            sel = tv.selection()
            if not sel:
                return
            p = found[int(sel[0])]
            conn_var.set("ble" if p.kind == "BLE" else ("bluetooth" if conn_var.get() == "ble"
                                                         else conn_var.get()))
            fields["mac"].set(p.mac)
            if p.com_port:
                fields["com_port"].set(p.com_port)
            save_settings()
            status.set(f"Selected {p.name} ({p.mac})")
            win.destroy()

        btns = ttk.Frame(win, padding=10)
        btns.pack(fill="x")
        ttk.Button(btns, text="Use selected", command=use_selected).pack(side="right")
        ttk.Button(btns, text="Rescan", command=scan).pack(side="right", padx=8)
        ttk.Button(btns, text="Pair a new device...",
                   command=lambda: os.startfile("ms-settings:bluetooth")).pack(side="left")
        tv.bind("<Double-1>", use_selected)
        scan()

    ttk.Button(sett, text="Scan...", command=open_scanner).grid(row=1, column=2, sticky="w")
    add_field(2, "RFCOMM channel", "channel", tk.StringVar(value=str(settings.channel)), 6,
              "usually 1")
    add_field(3, "COM port", "com_port", tk.StringVar(value=settings.com_port), 10,
              "only for COM mode (outgoing port of the paired printer)")
    add_field(4, "Label width (mm)", "label_w_mm", tk.StringVar(value=str(settings.label_w_mm)), 8,
              "printable width is capped at 48 mm (print head)")
    add_field(5, "Label height (mm)", "label_h_mm", tk.StringVar(value=str(settings.label_h_mm)), 8)
    add_field(6, "Gap between labels (mm)", "gap_mm", tk.StringVar(value=str(settings.gap_mm)), 8)
    paper_var = tk.StringVar(value=settings.paper)
    ttk.Label(sett, text="Paper type").grid(row=7, column=0, sticky="w", pady=4)
    ttk.Combobox(sett, textvariable=paper_var, values=["gap", "continuous", "black_mark"],
                 width=14, state="readonly").grid(row=7, column=1, sticky="w", padx=8)
    add_field(8, "Density (0-15)", "density", tk.StringVar(value=str(settings.density)), 6,
              "higher = darker")
    add_field(9, "Speed", "speed", tk.StringVar(value=str(settings.speed)), 6)
    add_field(10, "Caption size (dots)", "caption_size",
              tk.StringVar(value=str(settings.caption_size)), 6)

    def save_settings():
        try:
            settings.connection = conn_var.get()
            settings.paper = paper_var.get()
            settings.mac = fields["mac"].get().strip().upper().replace("-", ":")
            settings.com_port = fields["com_port"].get().strip()
            settings.channel = int(fields["channel"].get())
            settings.label_w_mm = float(fields["label_w_mm"].get().replace(",", "."))
            settings.label_h_mm = float(fields["label_h_mm"].get().replace(",", "."))
            settings.gap_mm = float(fields["gap_mm"].get().replace(",", "."))
            settings.density = max(0, min(15, int(fields["density"].get())))
            settings.speed = int(fields["speed"].get())
            settings.caption_size = max(10, int(fields["caption_size"].get()))
        except ValueError:
            messagebox.showerror(APP_NAME, "Please check the numbers in the settings.")
            return
        settings.save()
        link.close()
        update_single()
        update_batch()
        status.set("Settings saved")

    def test_print():
        save_settings()
        run_print([("P1 Label Studio test", "Test print", 1)])

    sb = ttk.Frame(sett)
    sb.grid(row=11, column=0, columnspan=3, sticky="w", pady=14)
    ttk.Button(sb, text="Save", command=save_settings).pack(side="left")
    ttk.Button(sb, text="Save & test print", command=test_print).pack(side="left", padx=8)
    ttk.Label(sett, foreground="#666", justify="left", text=(
        "Tip: pair the printer in Windows Bluetooth settings first, and close ToPrint on your PC "
        "and phone -\nthe printer accepts only one connection at a time.\n"
        "Find the address in Device Manager > Bluetooth > (printer) > Properties > Details > "
        "'Bluetooth device address'."
    )).grid(row=12, column=0, columnspan=3, sticky="w")

    ttk.Label(root, textvariable=status, anchor="w", padding=(10, 4)).pack(fill="x")
    refresh_history()
    if not settings.mac and settings.connection == "bluetooth":
        nb.select(sett)

    def on_close():
        link.close()
        root.destroy()

    root.protocol("WM_DELETE_WINDOW", on_close)
    root.mainloop()


if __name__ == "__main__":
    main()
