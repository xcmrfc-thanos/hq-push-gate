#!/usr/bin/env python3
"""Render ``docs/assets/*.svg`` into 2x Retina APNG and static PNG assets via headless Chrome."""
from __future__ import annotations

import concurrent.futures
import os
import pathlib
import shutil
import struct
import subprocess
import sys
import tempfile
import zlib

ROOT = pathlib.Path(__file__).resolve().parents[2]
ASSETS = ROOT / "docs" / "assets"
_DEFAULT_MAC_CHROME = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"


def find_chrome() -> str | None:
    """Resolve headless Chrome from ``CHROME_BIN``, ``PATH``, or the default macOS bundle."""
    env_bin = os.environ.get("CHROME_BIN", "").strip()
    if env_bin:
        return env_bin if pathlib.Path(env_bin).exists() else shutil.which(env_bin)
    for candidate in ("google-chrome", "chromium", "chromium-browser"):
        found = shutil.which(candidate)
        if found:
            return found
    if pathlib.Path(_DEFAULT_MAC_CHROME).exists():
        return _DEFAULT_MAC_CHROME
    return None

# (svg_name, out_stem, css_w, css_h, dpr, frames, duration_sec)
# css_w=1200 @ dpr=2 => 2400px 物理像素（Retina 屏 1:1 点对点锐利，且 README 展示比例紧凑不占整屏）
SPECS = [
    ("banner-main.svg", "banner", 1200, 270, 2, 24, 4.0),
    ("pipeline.svg", "pipeline", 1200, 405, 2, 24, 3.6),
    ("architecture.svg", "architecture", 1200, 960, 2, 18, 3.6),
]

PNG_SIG = b"\x89PNG\r\n\x1a\n"


def png_chunk(ctype: bytes, data: bytes) -> bytes:
    crc = zlib.crc32(ctype)
    crc = zlib.crc32(data, crc) & 0xFFFFFFFF
    return struct.pack(">I", len(data)) + ctype + data + struct.pack(">I", crc)


def paeth(a: int, b: int, c: int) -> int:
    p = a + b - c
    pa = abs(p - a)
    pb = abs(p - b)
    pc = abs(p - c)
    if pa <= pb and pa <= pc:
        return a
    if pb <= pc:
        return b
    return c


def decode_png_rgba(path: pathlib.Path, crop_h: int | None = None) -> tuple[int, int, list[bytearray]]:
    raw = path.read_bytes()
    assert raw[:8] == PNG_SIG
    pos = 8
    w = h = bit_depth = color_type = 0
    idat = bytearray()
    while pos < len(raw):
        length = struct.unpack(">I", raw[pos:pos + 4])[0]
        ctype = raw[pos + 4:pos + 8]
        cdata = raw[pos + 8:pos + 8 + length]
        pos += 12 + length
        if ctype == b"IHDR":
            w, h, bit_depth, color_type = struct.unpack(">IIBB", cdata[:10])
        elif ctype == b"IDAT":
            idat.extend(cdata)
        elif ctype == b"IEND":
            break
    assert bit_depth == 8 and color_type in (2, 6), f"unsupported png: depth={bit_depth} ct={color_type}"
    target_h = min(h, crop_h) if crop_h is not None else h
    bpp = 4 if color_type == 6 else 3
    stride = w * bpp
    decomp = zlib.decompress(bytes(idat))
    rows: list[bytearray] = []
    prev = bytearray(stride)
    idx = 0
    for _ in range(target_h):
        ftype = decomp[idx]
        idx += 1
        row = bytearray(decomp[idx:idx + stride])
        idx += stride
        if ftype == 1:
            for i in range(bpp, stride):
                row[i] = (row[i] + row[i - bpp]) & 0xFF
        elif ftype == 2:
            for i in range(stride):
                row[i] = (row[i] + prev[i]) & 0xFF
        elif ftype == 3:
            for i in range(stride):
                a = row[i - bpp] if i >= bpp else 0
                row[i] = (row[i] + ((a + prev[i]) >> 1)) & 0xFF
        elif ftype == 4:
            for i in range(stride):
                a = row[i - bpp] if i >= bpp else 0
                b = prev[i]
                c = prev[i - bpp] if i >= bpp else 0
                row[i] = (row[i] + paeth(a, b, c)) & 0xFF
        prev = row
        if bpp == 4:
            rows.append(row)
        else:
            rgba = bytearray(w * 4)
            rgba[0::4] = row[0::3]
            rgba[1::4] = row[1::3]
            rgba[2::4] = row[2::3]
            rgba[3::4] = b"\xff" * w
            rows.append(rgba)
    return w, target_h, rows


def encode_rgba_sub(rows: list[bytearray], w: int) -> bytes:
    """PNG filter type 1 (Sub) + zlib 压缩（帧 0 基底用）。"""
    raw = bytearray()
    for row in rows:
        raw.append(1)
        if w == 0:
            continue
        raw.extend(row[:4])
        # Fast byte-slice Sub filter
        n = len(row)
        out = bytearray(n - 4)
        for i in range(4, n):
            out[i - 4] = (row[i] - row[i - 4]) & 0xFF
        raw.extend(out)
    return zlib.compress(bytes(raw), level=9)


def encode_rgba_none(rows: list[bytearray]) -> bytes:
    """PNG filter type 0 (None) + zlib level 9（稀疏透明差分帧压缩率极高）。"""
    raw = bytearray()
    for row in rows:
        raw.append(0)
        raw.extend(row)
    return zlib.compress(bytes(raw), level=9)


def diff_bbox_rgba(
    base_rows: list[bytearray],
    cur_rows: list[bytearray],
    w: int,
    h: int,
) -> tuple[int, int, int, int, list[bytearray]]:
    """32-bit 整像素极速求最小变更包围盒并生成透明差分帧。"""
    top, bottom = h, -1
    left, right = w, -1
    changed_indices: list[int] = []
    for y in range(h):
        if base_rows[y] != cur_rows[y]:
            changed_indices.append(y)
            if y < top:
                top = y
            if y > bottom:
                bottom = y
    if bottom < top:
        return 0, 0, 1, 1, [bytearray(4)]

    for y in changed_indices:
        bv = memoryview(base_rows[y]).cast("I")
        cv = memoryview(cur_rows[y]).cast("I")
        for x in range(0, left):
            if bv[x] != cv[x]:
                left = x
                break
        for x in range(w - 1, right, -1):
            if bv[x] != cv[x]:
                right = x
                break

    bw = right - left + 1
    bh = bottom - top + 1
    sub_rows: list[bytearray] = []
    for y in range(top, bottom + 1):
        if base_rows[y] == cur_rows[y]:
            sub_rows.append(bytearray(bw * 4))
            continue
        out = bytearray(bw * 4)
        bv = memoryview(base_rows[y]).cast("I")
        cv = memoryview(cur_rows[y]).cast("I")
        ov = memoryview(out).cast("I")
        for dx in range(bw):
            sx = left + dx
            if bv[sx] != cv[sx]:
                ov[dx] = cv[sx]
        sub_rows.append(out)
    return left, top, bw, bh, sub_rows


def render_frame(
    chrome_bin: str,
    svg_text: str,
    css_w: int,
    css_h: int,
    dpr: int,
    t: float,
    out_png: pathlib.Path,
    workdir: pathlib.Path,
    idx: int,
) -> None:
    html = (
        "<!doctype html><html><head><meta charset='utf-8'>"
        "<style>html,body{margin:0;padding:0;overflow:hidden;background:#050814;}"
        f"svg{{display:block;width:{css_w}px;height:{css_h}px;}}</style>"
        f"</head><body>{svg_text}"
        "<script>"
        "const svg=document.querySelector('svg');"
        f"if(svg){{svg.pauseAnimations();svg.setCurrentTime({t:.4f});}}"
        "</script></body></html>"
    )
    html_path = workdir / f"f_{idx:03d}.html"
    prof_dir = workdir / f"prof_{idx:03d}"
    html_path.write_text(html, encoding="utf-8")
    cmd = [
        chrome_bin,
        "--headless=new",
        "--no-sandbox",
        "--hide-scrollbars",
        f"--force-device-scale-factor={dpr}",
        f"--user-data-dir={prof_dir}",
        f"--window-size={css_w},{css_h + 100}",
        f"--screenshot={out_png}",
        html_path.as_uri(),
    ]
    subprocess.run(cmd, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    shutil.rmtree(prof_dir, ignore_errors=True)


def build_apng(
    chrome_bin: str,
    svg_name: str,
    out_stem: str,
    css_w: int,
    css_h: int,
    dpr: int,
    frames: int,
    duration_sec: float,
) -> None:
    svg_path = ASSETS / svg_name
    svg_text = svg_path.read_text(encoding="utf-8")
    phys_w, phys_h = css_w * dpr, css_h * dpr
    delay_ms = int(round((duration_sec / frames) * 1000))

    with tempfile.TemporaryDirectory(prefix=f"apng_{out_stem}_") as tmp:
        workdir = pathlib.Path(tmp)
        pngs = [workdir / f"frame_{i:03d}.png" for i in range(frames)]
        times = [(i * duration_sec) / frames for i in range(frames)]

        print(f"[{out_stem}] rendering {frames} frames ({phys_w}x{phys_h} @ {dpr}x Retina)...")
        with concurrent.futures.ThreadPoolExecutor(max_workers=6) as pool:
            futs = [
                pool.submit(render_frame, chrome_bin, svg_text, css_w, css_h, dpr, times[i], pngs[i], workdir, i)
                for i in range(frames)
            ]
            for f in futs:
                f.result()

        w, h, base_rows = decode_png_rgba(pngs[0], crop_h=phys_h)
        assert (w, h) == (phys_w, phys_h), f"unexpected size {(w, h)} != {(phys_w, phys_h)}"
        base_idat = encode_rgba_sub(base_rows, w)

        static_png = ASSETS / f"{out_stem}.png"
        static_out = bytearray(PNG_SIG)
        static_out.extend(png_chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)))
        static_out.extend(png_chunk(b"IDAT", base_idat))
        static_out.extend(png_chunk(b"IEND", b""))
        static_png.write_bytes(bytes(static_out))

        apng_out = bytearray(PNG_SIG)
        apng_out.extend(png_chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)))
        apng_out.extend(png_chunk(b"acTL", struct.pack(">II", frames, 0)))

        seq = 0
        apng_out.extend(png_chunk(b"fcTL", struct.pack(">IIIIIHHBB", seq, w, h, 0, 0, delay_ms, 1000, 0, 0)))
        seq += 1
        apng_out.extend(png_chunk(b"IDAT", base_idat))

        for i in range(1, frames):
            _, _, cur_rows = decode_png_rgba(pngs[i], crop_h=phys_h)
            x, y, bw, bh, sub_rows = diff_bbox_rgba(base_rows, cur_rows, w, h)
            apng_out.extend(png_chunk(b"fcTL", struct.pack(">IIIIIHHBB", seq, bw, bh, x, y, delay_ms, 1000, 2, 1)))
            seq += 1
            compressed = encode_rgba_none(sub_rows)
            apng_out.extend(png_chunk(b"fdAT", struct.pack(">I", seq) + compressed))
            seq += 1

        apng_out.extend(png_chunk(b"IEND", b""))
        apng_path = ASSETS / f"{out_stem}.apng"
        apng_path.write_bytes(bytes(apng_out))
        print(
            f"[{out_stem}] OK -> {apng_path.name} ({apng_path.stat().st_size / 1024:.0f} KB, {phys_w}x{phys_h}), "
            f"{static_png.name} ({static_png.stat().st_size / 1024:.0f} KB)"
        )


def main() -> int:
    chrome_bin = find_chrome()
    if not chrome_bin:
        print("ERROR: Chrome/Chromium not found (set CHROME_BIN or install Chromium)", file=sys.stderr)
        return 1
    for spec in SPECS:
        build_apng(chrome_bin, *spec)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
