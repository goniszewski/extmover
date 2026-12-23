#!/usr/bin/env python3
"""Regenerate the ExtMover app icon from the canonical SVG source.

Source: docs/assets/icon.svg (full-bleed; macOS applies its own squircle
mask, so the SVG background must fill the whole canvas).

Outputs:
  - macos/App/Assets.xcassets/AppIcon.appiconset/  (Xcode asset catalog
    PNGs + Contents.json)
  - macos/App/Extmover.icns                        (the icon the bundle
    actually uses, via CFBundleIconFile in App/Info.plist)

Requires macOS tools: qlmanage (SVG rasterization) and iconutil (.icns).
Run from anywhere:  python3 macos/scripts/generate_icon.py
"""
import json
import os
import shutil
import subprocess
import sys
import tempfile

SCRIPT_DIR = os.path.dirname(os.path.abspath(__file__))
MACOS_DIR = os.path.dirname(SCRIPT_DIR)
REPO_ROOT = os.path.dirname(MACOS_DIR)

SOURCE_SVG = os.path.join(REPO_ROOT, "docs", "assets", "icon.svg")
APPICONSET_DIR = os.path.join(MACOS_DIR, "App", "Assets.xcassets", "AppIcon.appiconset")
ICNS_OUT = os.path.join(MACOS_DIR, "App", "Extmover.icns")

# Pixel sizes to rasterize from the SVG.
PIXEL_SIZES = [16, 32, 64, 128, 256, 512, 1024]

# Xcode asset catalog entries: (point size, scale) -> pixel size.
CATALOG_ENTRIES = [
    (16, 1), (16, 2), (32, 1), (32, 2), (64, 1), (64, 2),
    (128, 1), (128, 2), (256, 1), (256, 2), (512, 1), (512, 2),
]

# iconutil .iconset entries: filename -> pixel size.
ICNS_ENTRIES = [
    ("icon_16x16.png", 16),
    ("icon_16x16@2x.png", 32),
    ("icon_32x32.png", 32),
    ("icon_32x32@2x.png", 64),
    ("icon_128x128.png", 128),
    ("icon_128x128@2x.png", 256),
    ("icon_256x256.png", 256),
    ("icon_256x256@2x.png", 512),
    ("icon_512x512.png", 512),
    ("icon_512x512@2x.png", 1024),
]


def render_sizes(workdir):
    """Rasterize the SVG at every needed pixel size; returns {px: png_path}."""
    rendered = {}
    for px in PIXEL_SIZES:
        out_dir = os.path.join(workdir, str(px))
        os.makedirs(out_dir, exist_ok=True)
        subprocess.run(
            ["qlmanage", "-t", "-s", str(px), "-o", out_dir, SOURCE_SVG],
            check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
        )
        png = os.path.join(out_dir, os.path.basename(SOURCE_SVG) + ".png")
        if not os.path.exists(png):
            sys.exit(f"error: qlmanage did not produce {png}")
        rendered[px] = png
        print(f"  rendered {px}x{px}")
    return rendered


def write_appiconset(rendered):
    os.makedirs(APPICONSET_DIR, exist_ok=True)
    images = []
    for size, scale in CATALOG_ENTRIES:
        px = min(size * scale, 1024)
        filename = f"icon_{size}x{size}@{scale}x.png" if scale == 2 else f"icon_{size}x{size}.png"
        shutil.copyfile(rendered[px], os.path.join(APPICONSET_DIR, filename))
        images.append({"filename": filename, "idiom": "mac",
                       "scale": f"{scale}x", "size": f"{size}x{size}"})
        print(f"  appiconset: {filename} ({px}x{px})")
    # 1024 master (1x only).
    shutil.copyfile(rendered[1024], os.path.join(APPICONSET_DIR, "icon_1024x1024.png"))
    images.append({"filename": "icon_1024x1024.png", "idiom": "mac",
                   "scale": "1x", "size": "1024x1024"})
    contents = {"images": images, "info": {"author": "xcode", "version": 1}}
    with open(os.path.join(APPICONSET_DIR, "Contents.json"), "w") as f:
        json.dump(contents, f, indent=2)
    print(f"  wrote Contents.json ({len(images)} images)")


def write_icns(rendered, workdir):
    iconset = os.path.join(workdir, "Extmover.iconset")
    os.makedirs(iconset, exist_ok=True)
    for filename, px in ICNS_ENTRIES:
        shutil.copyfile(rendered[px], os.path.join(iconset, filename))
    subprocess.run(["iconutil", "-c", "icns", iconset, "-o", ICNS_OUT], check=True)
    print(f"  wrote {ICNS_OUT}")


def main():
    if not os.path.exists(SOURCE_SVG):
        sys.exit(f"error: source SVG not found: {SOURCE_SVG}")
    for tool in ("qlmanage", "iconutil"):
        if shutil.which(tool) is None:
            sys.exit(f"error: required tool not found: {tool}")
    with tempfile.TemporaryDirectory() as workdir:
        rendered = render_sizes(workdir)
        write_appiconset(rendered)
        write_icns(rendered, workdir)
    print("\nIcon regenerated from docs/assets/icon.svg")


if __name__ == "__main__":
    main()
