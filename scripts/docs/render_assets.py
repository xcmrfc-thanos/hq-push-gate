#!/usr/bin/env python3
"""将 docs/assets/*.svg 渲染为 1600px 高清动效 APNG 与静态 PNG（Gitee / GitHub 双原生支持）。

实现原理（零第三方依赖，仅用本机 Chrome + Python 标准库）：
1. 通过 HTML 包装器同步调用 `svg.pauseAnimations(); svg.setCurrentTime(t)` 精确定格每一帧，
   避免实时录屏丢帧或抖动；
2. 帧 0 完整写入 IDAT（真彩色无损，消除 128 色量化色带）；
3. 帧 1..N 与帧 0 做像素差分，将不变像素置为全透明并使用 APNG `DISPOSE_OP_PREVIOUS` + `BLEND_OP_OVER`，
   兼顾 1600px 真彩画质与极致文件体积（通常 < 2MB）。
"""
from __future__ import annotations

import concurrent.futures
import pathlib
import shutil
import struct
import subprocess
import sys
import tempfile
import zlib

ROOT = pathlib.Path(__file__).resolve().parents[2]
ASSETS = ROOT / "docs" / "assets"
CHROME = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"

SPECS = [
    # (svg_name, out_stem, width, height, frames, duration_sec)
    ("banner-main.svg", "banner", 1600, 440, 32, 4.0),
    ("pipeline.svg", "pipeline", 1600, 540, 30, 3.6),
    ("architecture.svg", "architecture", 1600, 1280, 24, 3.6),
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


def decode_png_rgba(path: pathlib.Path) -> tuple[int, int, list[bytearray]]:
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
    bpp = 4 if color_type == 6 else 3
    stride = w * bpp
    decomp = zlib.decompress(bytes(idat))
    rows: list[bytearray] = []
    prev = bytearray(stride)
    idx = 0
    for _ in range(h):
        ftype = decomp[idx]
        idx += 1
        row = bytearray(decomp[idx:idx + stride])
        idx += stride
        if ftype == 1:  # Sub
            for i in range(bpp, stride):
                row[i] = (row[i] + row[i - bpp]) & 0xFF
        elif ftype == 2:  # Up
            for i in range(stride):
                row[i] = (row[i] + prev[i]) & 0xFF
        elif ftype == 3:  # Average
            for i in range(stride):
                a = row[i - bpp] if i >= bpp else 0
                row[i] = (row[i] + ((a + prev[i]) >> 1)) & 0xFF
        elif ftype == 4:  # Paeth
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
    return w, h, rows


def encode_rgba_sub(rows: list[bytes | bytearray], w: int) -> bytes:
    """PNG filter type 1 (Sub) + zlib 压缩，极适合深色渐变与稀疏透明差分帧。"""
    raw = bytearray()
    for row in rows:
        raw.append(1)  # filter Sub
        if w == 0:
            continue
        raw.extend(row[:4])
        # Vectorized via bytes slice difference in pure Python is fast enough on cropped rects
        mv = memoryview(row)
        out = bytearray(len(row) - 4)
        for i in range(4, len(row)):
            out[i - 4] = (mv[i] - mv[i - 4]) & 0xFF
        raw.extend(out)
    return zlib.compress(bytes(raw), level=9)


def encode_rgba_none(rows: list[bytes | bytearray]) -> bytes:
    """PNG filter type 0 (None) + zlib level 9：对大量全零透明差分像素压缩极快且压缩率极高。"""
    raw = bytearray()
    for row in rows:
        raw.append(0)
        raw.extend(row)
    return zlib.compress(bytes(raw), level=9)


def diff_bbox_rgba(base_rows: list[bytearray], cur_rows: list[bytearray], w: int, h: int) -> tuple[int, int, int, int, list[bytearray]]:
    """计算 cur 相对 base 的最小变更包围盒，并将盒内未变像素置为透明 (0,0,0,0)。"""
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

    # 在变更行内精确求左右边界
    for y in changed_indices:
        br = base_rows[y]
        cr = cur_rows[y]
        # 找最左不同像素
        for x in range(0, left):
            o = x * 4
            if br[o:o + 4] != cr[o:o + 4]:
                left = x
                break
        # 找最右不同像素
        for x in range(w - 1, right, -1):
            o = x * 4
            if br[o:o + 4] != cr[o:o + 4]:
                right = x
                break

    bw = right - left + 1
    bh = bottom - top + 1
    sub_rows: list[bytearray] = []
    x0 = left * 4
    x1 = (right + 1) * 4
    for y in range(top, bottom + 1):
        br = base_rows[y]
        cr = cur_rows[y]
        if br == cr:
            sub_rows.append(bytearray(bw * 4))
            continue
        out = bytearray(bw * 4)
        for dx in range(bw):
            src_o = x0 + dx * 4
            if br[src_o:src_o + 4] != cr[src_o:src_o + 4]:
                dst_o = dx * 4
                out[dst_o:dst_o + 4] = cr[src_o:src_o + 4]
        sub_rows.append(out)
    return left, top, bw, bh, sub_rows


def render_frame(svg_text: str, width: int, height: int, t: float, out_png: pathlib.Path, workdir: pathlib.Path, idx: int) -> None:
    html = (
        "<!doctype html><html><head><meta charset='utf-8'>"
        "<style>html,body{margin:0;padding:0;overflow:hidden;background:#05080F;}"
        f"svg{{display:block;width:{width}px;height:{height}px;}}</style>"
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
        CHROME,
        "--headless=new",
        "--no-sandbox",
        "--hide-scrollbars",
        "--force-device-scale-factor=1",
        f"--user-data-dir={prof_dir}",
        # macOS headless Chrome 窗口底部约 28~40px 偶发瓦片回绕：额外增加 120px 底部安全边距后精确裁切
        f"--window-size={width},{height + 120}",
        f"--screenshot={out_png}",
        html_path.as_uri(),
    ]
    subprocess.run(cmd, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    shutil.rmtree(prof_dir, ignore_errors=True)


def build_apng(svg_name: str, out_stem: str, width: int, height: int, frames: int, duration_sec: float) -> None:
    svg_path = ASSETS / svg_name
    svg_text = svg_path.read_text(encoding="utf-8")
    delay_ms = int(round((duration_sec / frames) * 1000))

    with tempfile.TemporaryDirectory(prefix=f"apng_{out_stem}_") as tmp:
        workdir = pathlib.Path(tmp)
        pngs = [workdir / f"frame_{i:03d}.png" for i in range(frames)]
        times = [(i * duration_sec) / frames for i in range(frames)]

        print(f"[{out_stem}] rendering {frames} frames ({width}x{height})...")
        with concurrent.futures.ThreadPoolExecutor(max_workers=6) as pool:
            futs = [
                pool.submit(render_frame, svg_text, width, height, times[i], pngs[i], workdir, i)
                for i in range(frames)
            ]
            for f in futs:
                f.result()

        w, full_h, raw_base_rows = decode_png_rgba(pngs[0])
        assert w == width and full_h >= height, f"unexpected size {(w, full_h)} vs {(width, height)}"
        h = height
        base_rows = raw_base_rows[:h]
        base_idat = encode_rgba_sub(base_rows, w)

        # 帧 0 裁切后保存为精确 width×height 静态高清 PNG
        static_png = ASSETS / f"{out_stem}.png"
        static_out = bytearray(PNG_SIG)
        static_out.extend(png_chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)))
        static_out.extend(png_chunk(b"IDAT", base_idat))
        static_out.extend(png_chunk(b"IEND", b""))
        static_png.write_bytes(bytes(static_out))

        apng_out = bytearray(PNG_SIG)
        # IHDR: 8-bit RGBA (color_type=6)
        apng_out.extend(png_chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)))
        # acTL: num_frames, num_plays=0 (infinite loop)
        apng_out.extend(png_chunk(b"acTL", struct.pack(">II", frames, 0)))

        seq = 0
        # Frame 0: full base image, DISPOSE_OP_NONE (0), BLEND_OP_SOURCE (0)
        apng_out.extend(png_chunk(b"fcTL", struct.pack(">IIIIIHHBB", seq, w, h, 0, 0, delay_ms, 1000, 0, 0)))
        seq += 1
        apng_out.extend(png_chunk(b"IDAT", base_idat))

        # Frame 1..N: delta against Frame 0, DISPOSE_OP_PREVIOUS (2) + BLEND_OP_OVER (1)
        for i in range(1, frames):
            _, _, raw_cur_rows = decode_png_rgba(pngs[i])
            cur_rows = raw_cur_rows[:h]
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
            f"[{out_stem}] OK -> {apng_path.name} ({apng_path.stat().st_size / 1024:.0f} KB), "
            f"{static_png.name} ({static_png.stat().st_size / 1024:.0f} KB)"
        )


def main() -> int:
    if not pathlib.Path(CHROME).exists():
        print(f"ERROR: Chrome not found at {CHROME}", file=sys.stderr)
        return 1
    for spec in SPECS:
        build_apng(*spec)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
