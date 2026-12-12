"""Hardware-free tests for desktop/label_studio.py (needs only Pillow)."""

import asyncio
import json
import sys
import tempfile
import types
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "desktop"))
import label_studio as L  # noqa: E402
from PIL import Image  # noqa: E402

FAKE_QR = [[(x * 7 + y * 3) % 5 < 2 for x in range(29)] for y in range(29)]


class JobFormatTests(unittest.TestCase):
    def test_bits_inverted_msb_first(self):
        im = Image.new("1", (16, 2), 1)
        im.putpixel((0, 0), 0)
        im.putpixel((9, 1), 0)
        job = L.build_job(im, L.Settings())
        self.assertIn(b"BITMAP 0,0,2,2,0,\x7f\xff\xff\xbf\r\n\r\n", job)

    def test_command_order_matches_timiniprint(self):
        im = Image.new("1", (16, 2), 1)
        job = L.build_job(im, L.Settings())
        order = [b"\x10\xff\x10\x03\x02", b"SIZE 2 mm,0.25 mm\r\n", b"DIRECTION 0,0\r\n",
                 b"GAP 3 mm,0 mm\r\n", b"SET RIBBON OFF\r\n", b"DENSITY 9\r\n",
                 b"REFERENCE 0,0\r\n", b"SPEED 6\r\n", b"CLS\r\n", b"BITMAP", b"PRINT 1,1\r\n"]
        pos = [job.index(o) for o in order]
        self.assertEqual(pos, sorted(pos))

    def test_paper_modes(self):
        im = Image.new("1", (8, 8), 1)
        cont = L.build_job(im, L.Settings(paper="continuous"))
        self.assertTrue(cont.startswith(b"\x10\xff\x10\x03\x01"))
        self.assertIn(b"SIZE 1 mm,6 mm\r\n", cont)
        self.assertIn(b"GAP 0 mm,0 mm\r\n", cont)
        self.assertNotIn(b"SPEED", cont)
        bm = L.build_job(im, L.Settings(paper="black_mark"))
        self.assertTrue(bm.startswith(b"\x10\xff\x10\x03\x03"))
        self.assertIn(b"BLINE 3 mm,0 mm\r\n", bm)

    def test_copies_and_density_clamp(self):
        im = Image.new("1", (8, 8), 1)
        job = L.build_job(im, L.Settings(density=99), copies=4)
        self.assertIn(b"DENSITY 15\r\n", job)
        self.assertIn(b"PRINT 1,4\r\n", job)


class RenderTests(unittest.TestCase):
    def test_50x60_label_is_capped_to_head_width(self):
        img = L.render_label("x", "Shelf A-12", L.Settings(), matrix=FAKE_QR)
        self.assertEqual(img.size, (384, 480))
        job = L.build_job(img, L.Settings())
        self.assertIn(b"SIZE 48 mm,60 mm\r\n", job)
        self.assertIn(b"BITMAP 0,0,48,480,0,", job)

    def test_qr_has_quiet_zone(self):
        img = L.render_label("x", "", L.Settings(), matrix=[[True] * 29] * 29)
        bbox = Image.eval(img.convert("L"), lambda v: 255 - v).getbbox()
        module = (bbox[2] - bbox[0]) // 29
        self.assertGreaterEqual(bbox[0], 2 * module)

    def test_too_dense_raises(self):
        with self.assertRaises(ValueError):
            L.render_label("x", "", L.Settings(label_w_mm=10, label_h_mm=10),
                           matrix=[[True] * 177] * 177)


class StatusAndCsvTests(unittest.TestCase):
    def test_decode_status(self):
        self.assertEqual(L.decode_status(bytes([0x00])), [])
        self.assertEqual(L.decode_status(bytes([0xAA, 0x01])), [])  # mode reply ignored
        self.assertEqual(L.decode_status(bytes([0x03, 0x05])),
                         ["cover open", "low battery", "paper out"])

    def test_csv(self):
        with tempfile.TemporaryDirectory() as d:
            p = Path(d) / "b.csv"
            p.write_text("qr;caption;copies\nhttps://a.ch;Box 1;2\nhello;;\n", encoding="utf-8")
            self.assertEqual(L.read_batch_csv(str(p)),
                             [("https://a.ch", "Box 1", 2), ("hello", "", 1)])


class ScannerTests(unittest.TestCase):
    PNP = [
        {"FriendlyName": "Intel Bluetooth", "InstanceId": "USB\\VID_8087&PID_0026\\5&1", "Status": "OK"},
        {"FriendlyName": "Microsoft Bluetooth Enumerator", "InstanceId": "BTH\\MS_BTHBRB\\7&1", "Status": "OK"},
        {"FriendlyName": "P1_0851", "InstanceId": "BTHLE\\DEV_C1A2B3D40851\\8&1&0&C1A2B3D40851",
         "Status": "Error"},  # "Pilote indisponible"
        {"FriendlyName": "P1_0851", "InstanceId":
         "BTHENUM\\DEV_C1A2B3D40850\\7&1&0&BLUETOOTHDEVICE_C1A2B3D40850", "Status": "OK"},
        {"FriendlyName": "Serial Port", "InstanceId":
         "BTHENUM\\{00001101-0000-1000-8000-00805F9B34FB}_LOCALMFG&0002\\7&A&0&C1A2B3D40850_C00000000",
         "Status": "OK"},
    ]

    def test_driverless_devices_listed(self):
        found = L.parse_pnp_devices(json.dumps(self.PNP))
        self.assertEqual([(p.name, p.mac, p.kind) for p in found], [
            ("P1_0851", "C1:A2:B3:D4:08:51", "BLE"),
            ("P1_0851", "C1:A2:B3:D4:08:50", "Classic"),
        ])
        self.assertTrue(all(p.looks_like_p1 for p in found))

    def test_single_object_json(self):
        self.assertEqual(len(L.parse_pnp_devices(json.dumps(self.PNP[3]))), 1)

    def test_com_ports(self):
        ports = [
            ("COM5", self.PNP[4]["InstanceId"]),
            ("COM6", "BTHENUM\\{00001101-0000-1000-8000-00805F9B34FB}_LOCALMFG&0000\\7&A&0&000000000000_00000004"),
            ("COM3", "USB VID:PID=1A86:7523"),
        ]
        self.assertEqual(L.parse_bt_com_ports(ports), {"C1:A2:B3:D4:08:50": "COM5"})


class BleTests(unittest.TestCase):
    @staticmethod
    def services():
        c = lambda u, p: types.SimpleNamespace(uuid=u, properties=p)  # noqa: E731
        s = lambda u, cs: types.SimpleNamespace(uuid=u, characteristics=cs)  # noqa: E731
        return [
            s("00001800-0000-1000-8000-00805f9b34fb", [c("00002a00-0000-1000-8000-00805f9b34fb", ["read", "write"])]),
            s("0000ff00-0000-1000-8000-00805f9b34fb", [
                c("0000ff01-0000-1000-8000-00805f9b34fb", ["notify"]),
                c("0000ff02-0000-1000-8000-00805f9b34fb", ["write-without-response", "write"]),
            ]),
        ]

    def test_channel_selection(self):
        w, n, no_resp = L.pick_ble_channels(self.services())
        self.assertTrue(w.uuid.startswith("0000ff02"))
        self.assertTrue(n.uuid.startswith("0000ff01"))
        self.assertTrue(no_resp)

    def _fake_bleak(self, status_byte, sent):
        svcs = self.services()

        class Client:
            def __init__(self, *_a, **_k):
                self.services, self.mtu_size = svcs, 185

            async def __aenter__(self):
                return self

            async def __aexit__(self, *_a):
                return None

            async def start_notify(self, ch, cb):
                cb(ch, bytes([status_byte]))

            async def write_gatt_char(self, ch, data, response):
                sent.append(len(data))

        return types.SimpleNamespace(BleakClient=Client)

    def test_ble_print_chunks_whole_job(self):
        sent = []
        sys.modules["bleak"] = self._fake_bleak(0x00, sent)
        try:
            s = L.Settings(connection="ble", mac="C1:A2:B3:D4:08:51")
            job = L.build_job(L.render_label("x", "cap", s, matrix=FAKE_QR), s)
            L.PrinterLink().print_jobs(s, [job])
        finally:
            sys.modules.pop("bleak", None)
        self.assertEqual(sum(sent), len(job))
        self.assertLessEqual(max(sent), 180)

    def test_ble_paper_out_blocks_print(self):
        sent = []
        sys.modules["bleak"] = self._fake_bleak(0x01, sent)
        try:
            s = L.Settings(connection="ble", mac="C1:A2:B3:D4:08:51")
            with self.assertRaises(L.PrinterError):
                L.PrinterLink().print_jobs(s, [b"x"])
        finally:
            sys.modules.pop("bleak", None)
        self.assertEqual(sent, [])


if __name__ == "__main__":
    unittest.main()
