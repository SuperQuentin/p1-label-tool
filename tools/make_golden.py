"""Generate golden files for the Go port into testdata/golden/.

Run from the repo root:  python tools/make_golden.py
desktop/label_studio.py is the reference implementation and is imported by path.
"""
import importlib.util
import json
import os
import shutil
import sys
import tempfile
from dataclasses import asdict
from pathlib import Path

from PIL import Image, ImageDraw

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / "testdata" / "golden"

spec = importlib.util.spec_from_file_location("label_studio", ROOT / "desktop" / "label_studio.py")
L = importlib.util.module_from_spec(spec)
sys.modules["label_studio"] = L
spec.loader.exec_module(L)


def write_json(path, obj):
    path.write_text(json.dumps(obj, indent=1, ensure_ascii=False), encoding="utf-8")


def test_pattern(w, h):
    """Deterministic 1-bit pattern: frame, diagonals, filled box, checker patch, one stray pixel."""
    im = Image.new("1", (w, h), 1)
    d = ImageDraw.Draw(im)
    d.rectangle([0, 0, w - 1, h - 1], outline=0)
    d.line([0, 0, w - 1, h - 1], fill=0)
    d.line([0, h - 1, w - 1, 0], fill=0)
    d.rectangle([w // 4, h // 4, w // 4 + 9, h // 4 + 6], fill=0)
    for y in range(h // 2, min(h, h // 2 + 16)):
        for x in range(w // 2, min(w, w // 2 + 16)):
            if (x + y) % 2 == 0:
                im.putpixel((x, y), 0)
    im.putpixel((w - 2, 1), 0)
    return im


# ------------------------------------------------------------------ 1. jobs --
def make_jobs():
    d = OUT / "job"
    d.mkdir(parents=True)
    sizes = [(50, 60), (40, 30), (60, 40), (25.5, 20)]  # 25.5mm = 204 dots (not a multiple of 8)
    variants = []
    for paper in ("gap", "continuous", "black_mark"):
        variants += [
            dict(paper=paper, density=9, speed=6, gap_mm=3.0),
            dict(paper=paper, density=20, speed=4, gap_mm=2.5),
            dict(paper=paper, density=-1, speed=10, gap_mm=2.555),
            dict(paper=paper, density=0, speed=1, gap_mm=0.0),
            dict(paper=paper, density=15, speed=6, gap_mm=1.25),
        ]
    variants.append(dict(paper="bogus", density=9, speed=6, gap_mm=3.0))  # unknown paper -> gap
    cases = []
    n = 0
    for vi, v in enumerate(variants):
        for si, (wmm, hmm) in enumerate(sizes):
            # keep the matrix manageable: all sizes for the first variant per paper, others rotate
            if vi % 5 != 0 and si != vi % len(sizes):
                continue
            for copies in (1, 3):
                s = L.Settings(label_w_mm=wmm, label_h_mm=hmm, **v)
                img = test_pattern(s.print_w_dots, s.print_h_dots)
                name = f"job_{n:03d}"
                img.save(d / f"{name}.png")
                (d / f"{name}.bin").write_bytes(L.build_job(img, s, copies))
                cases.append({"name": name, "settings": asdict(s), "copies": copies,
                              "input": f"{name}.png", "output": f"{name}.bin"})
                n += 1
    # copies edge cases
    for copies in (0, -5):
        s = L.Settings()
        img = test_pattern(s.print_w_dots, s.print_h_dots)
        name = f"job_{n:03d}"
        img.save(d / f"{name}.png")
        (d / f"{name}.bin").write_bytes(L.build_job(img, s, copies))
        cases.append({"name": name, "settings": asdict(s), "copies": copies,
                      "input": f"{name}.png", "output": f"{name}.bin"})
        n += 1
    write_json(d / "manifest.json", cases)
    return len(cases)


# ---------------------------------------------------------------- 2. render --
def make_render():
    d = OUT / "render"
    d.mkdir(parents=True)
    texts = {
        "short_url": "https://a.ch",
        "long_text": "The quick brown fox jumps over the lazy dog. " * 6,
        "unicode": "Étiquette – café üöä 中文 ☃",
        "digits": "0123456789012345",
        "x": "x",
    }
    matrices = {}
    for key, t in texts.items():
        m = L.qr_matrix(t)
        matrices[key] = m
        write_json(d / f"matrix_{key}.json", {"text": t, "size": len(m),
                                              "matrix": [[int(v) for v in r] for r in m]})
    # synthetic matrices from the reference tests
    fake = [[(x * 7 + y * 3) % 5 < 2 for x in range(29)] for y in range(29)]
    write_json(d / "matrix_fake29.json", {"text": "x", "size": 29,
               "matrix": [[int(v) for v in r] for r in fake]})
    matrices["fake29"] = fake
    texts["fake29"] = "x"
    big = [[True] * 177] * 177
    write_json(d / "matrix_big177.json", {"text": "x", "size": 177,
               "matrix": [[1] * 177] * 177})
    matrices["big177"] = big
    texts["big177"] = "x"
    toolong = "Z" * 1500
    m = L.qr_matrix(toolong)
    write_json(d / "matrix_toolong.json", {"text": toolong, "size": len(m),
               "matrix": [[int(v) for v in r] for r in m]})
    matrices["toolong"] = m
    texts["toolong"] = toolong

    sizes = [(50, 60), (40, 30), (60, 40), (30, 30), (25.5, 20), (20, 20)]
    cases = []
    n = 0
    for key in ("short_url", "long_text", "unicode", "digits", "x", "fake29"):
        for wmm, hmm in sizes:
            s = L.Settings(label_w_mm=wmm, label_h_mm=hmm)
            name = f"render_{n:03d}"
            n += 1
            case = {"name": name, "matrix": f"matrix_{key}.json", "qr_text": texts[key],
                    "settings": asdict(s)}
            try:
                img = L.render_label(texts[key], "", s, matrix=matrices[key])
                img.save(d / f"{name}.png")
                case["png"] = f"{name}.png"
            except ValueError as e:
                case["error"] = str(e)
            cases.append(case)
    # explicit error cases
    for key, (wmm, hmm) in (("big177", (10, 10)), ("toolong", (50, 60)), ("long_text", (20, 20))):
        s = L.Settings(label_w_mm=wmm, label_h_mm=hmm)
        name = f"render_{n:03d}"
        n += 1
        case = {"name": name, "matrix": f"matrix_{key}.json", "qr_text": texts[key],
                "settings": asdict(s)}
        try:
            img = L.render_label(texts[key], "", s, matrix=matrices[key])
            img.save(d / f"{name}.png")
            case["png"] = f"{name}.png"
        except ValueError as e:
            case["error"] = str(e)
        cases.append(case)
    write_json(d / "manifest.json", cases)
    # QR encoder comparison: text -> python matrix size
    write_json(d / "qr_sizes.json", {k: len(L.qr_matrix(texts[k]))
                                      for k in ("short_url", "long_text", "unicode", "digits", "x")})
    return len(cases)


# ------------------------------------------------------------- 3. status ----
def make_status():
    inputs = [[], [0x00], [0x01], [0x02], [0x04], [0x05], [0x03, 0x05], [0xAA, 0x01],
              [0xAA], [0xAA, 0xAA, 0x01], [0xAA, 0x01, 0x01], [0x01, 0xAA, 0x03, 0x02],
              [0x10], [0x20], [0x07], [0xFF], [0xAB], [0xAA, 0xAA, 0xAA, 0x02], [0x0D]]
    cases = [{"input_hex": bytes(i).hex(), "output": L.decode_status(bytes(i))} for i in inputs]
    write_json(OUT / "status.json", cases)
    return len(cases)


# ------------------------------------------------------------- 4. parsers ---
def make_parsers():
    PNP = [
        {"FriendlyName": "Intel Bluetooth", "InstanceId": "USB\\VID_8087&PID_0026\\5&1", "Status": "OK"},
        {"FriendlyName": "Microsoft Bluetooth Enumerator", "InstanceId": "BTH\\MS_BTHBRB\\7&1", "Status": "OK"},
        {"FriendlyName": "P1_0851", "InstanceId": "BTHLE\\DEV_C1A2B3D40851\\8&1&0&C1A2B3D40851", "Status": "Error"},
        {"FriendlyName": "P1_0851", "InstanceId": "BTHENUM\\DEV_C1A2B3D40850\\7&1&0&BLUETOOTHDEVICE_C1A2B3D40850", "Status": "OK"},
        {"FriendlyName": "Serial Port", "InstanceId": "BTHENUM\\{00001101-0000-1000-8000-00805F9B34FB}_LOCALMFG&0002\\7&A&0&C1A2B3D40850_C00000000", "Status": "OK"},
    ]
    extra = [
        {"FriendlyName": None, "InstanceId": "bthenum\\dev_aabbccddeeff\\7&1", "Status": "OK"},       # lowercase, no name
        {"FriendlyName": "  Padded  ", "InstanceId": "BTHENUM\\DEV_112233445566\\7&1", "Status": "Unknown"},
        {"FriendlyName": "Dup", "InstanceId": "BTHENUM\\DEV_112233445566\\7&2", "Status": "OK"},       # duplicate key
        {"FriendlyName": "Zero", "InstanceId": "BTHENUM\\DEV_000000000000\\7&1", "Status": "OK"},
        {"FriendlyName": "NoInst", "Status": "OK"},
        {"FriendlyName": "Short", "InstanceId": "BTHENUM\\DEV_1122\\7&1", "Status": "OK"},
    ]
    pnp_inputs = [json.dumps(PNP), json.dumps(PNP[3]), json.dumps(PNP + extra), json.dumps(extra),
                  "", "[]", "{}", "not json", json.dumps([])]
    pnp = []
    for t in pnp_inputs:
        out = [asdict(p) for p in L.parse_pnp_devices(t)]
        pnp.append({"input": t, "output": out})
    write_json(OUT / "pnp.json", pnp)

    P5 = PNP[4]["InstanceId"]
    com_inputs = [
        [("COM5", P5),
         ("COM6", "BTHENUM\\{00001101-0000-1000-8000-00805F9B34FB}_LOCALMFG&0000\\7&A&0&000000000000_00000004"),
         ("COM3", "USB VID:PID=1A86:7523")],
        [],
        [("COM7", "bthenum\\{00001101}_localmfg&0002\\7&a&0&aabbccddeeff_c00000000"),
         ("COM8", "BTHENUM\\DEV_112233445566\\7&1"),
         ("COM9", "BTHENUM\\nothing")],
        [("COM5", P5), ("COM10", P5)],  # later one overwrites
    ]
    com = [{"input": [list(p) for p in i], "output": L.parse_bt_com_ports(i)} for i in com_inputs]
    write_json(OUT / "com_ports.json", com)
    return len(pnp), len(com)


# ------------------------------------------------------------------ 5. CSV ---
def parse_batch_text(text):
    """Pure copy of main()'s nested parse_batch (label_studio.py ~line 698), which is
    not importable; only the Text widget read is replaced by the `text` argument."""
    items = []
    for line in text.splitlines():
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


def make_csv():
    batch_inputs = [
        "", "a", "a;b", "a;b;3", "a;b;0", "a;b;-2", "a;b;x", " https://x.ch ; Box 1 ; 2 \n\n  \n;nothing;1\nlast",
        "a;;5\r\nb;c;d\r\n", "one\ttwo;cap\n", "a;b;c;d;e", "q;é;2 r;s;3", "a;b;+4", "a\rb;c\x0bd\x0ce",
    ]
    batch = [{"input": t, "output": [list(r) for r in parse_batch_text(t)]} for t in batch_inputs]
    write_json(OUT / "batch_text.json", batch)

    csv_inputs = [
        "qr;caption;copies\nhttps://a.ch;Box 1;2\nhello;;\n",
        "qr,caption,copies\nhttps://a.ch,Box 1,2\nhello,,\n",
        "url\thttps://a.ch\nhttps://b.ch\tBox\t3\n",
        "﻿Text;Cap\nabc;def\n",
        "abc,def,5\nxyz,uvw,0\nlmn,opq,zz\n",
        "a;b;2\n\n;skip;1\n  ;skip;1\nc;d;3\n",
        "code;x\nQ1;A\nQ2;B\n",
        "plain\nlines\nhere\n",
        "a;b;3\r\nc;d;4\r\n",
        "x,y\nfoo,bar\nbaz,qux\n",
        "Qr;Cap\nv;w\n",
        "id;note;n\n1;two words;2\n3;four words here;1\n",
    ]
    tmp = Path(tempfile.mkdtemp())
    csvs = []
    try:
        for i, t in enumerate(csv_inputs):
            p = tmp / f"c{i}.csv"
            p.write_bytes(t.encode("utf-8"))
            csvs.append({"input": t, "output": [list(r) for r in L.read_batch_csv(str(p))]})
    finally:
        shutil.rmtree(tmp)
    write_json(OUT / "batch_csv.json", csvs)
    return len(batch), len(csvs)


def main():
    if OUT.exists():
        shutil.rmtree(OUT)
    OUT.mkdir(parents=True)
    print("jobs", make_jobs())
    print("render", make_render())
    print("status", make_status())
    print("parsers", make_parsers())
    print("batch", make_csv())
    print("written to", OUT)


if __name__ == "__main__":
    main()
