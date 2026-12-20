#!/usr/bin/env python3
"""Generate ExtMover app icon at all required macOS sizes.

Design: teal gradient rounded square with a white external drive glyph
and an arrow pointing right (data moving to external storage).
"""
import os
from PIL import Image, ImageDraw, ImageFont

SIZES = [16, 32, 64, 128, 256, 512, 1024]
OUT_DIR = "App/Assets.xcassets/AppIcon.appiconset"

# Brand colors (matching DesignSystem.swift)
TEAL = (26, 166, 166)       # #1AA6A6
TEAL_DEEP = (15, 115, 128)  # #0F7380
WHITE = (255, 255, 255)


def lerp(a, b, t):
    return tuple(int(a[i] + (b[i] - a[i]) * t) for i in range(3))


def make_icon(size):
    """Render the app icon at the given size (square)."""
    # Render at 4x for antialiasing, then downscale
    ss = 4
    s = size * ss
    img = Image.new("RGBA", (s, s), (0, 0, 0, 0))
    draw = ImageDraw.Draw(img)

    # Rounded rectangle mask
    corner = int(s * 0.22)
    mask = Image.new("L", (s, s), 0)
    mask_draw = ImageDraw.Draw(mask)
    mask_draw.rounded_rectangle([0, 0, s - 1, s - 1], radius=corner, fill=255)

    # Diagonal gradient background (top-left teal -> bottom-right deep teal)
    grad = Image.new("RGBA", (s, s))
    gd = ImageDraw.Draw(grad)
    for y in range(s):
        for x in range(0, s, 4):
            t = (x + y) / (2 * s)
            color = lerp(TEAL, TEAL_DEEP, t)
            gd.rectangle([x, y, x + 4, y + 1], fill=color + (255,))

    img.paste(grad, (0, 0), mask)

    # Draw the drive + arrow glyph in white
    draw = ImageDraw.Draw(img)
    cx, cy = s // 2, s // 2
    u = s / 1024.0  # unit scale based on 1024pt design

    # External drive body (rounded rectangle, horizontal)
    drive_w = int(380 * u)
    drive_h = int(220 * u)
    drive_x = cx - drive_w // 2 - int(40 * u)
    drive_y = cy - drive_h // 2
    draw.rounded_rectangle(
        [drive_x, drive_y, drive_x + drive_w, drive_y + drive_h],
        radius=int(30 * u),
        outline=WHITE,
        width=max(2, int(28 * u)),
    )

    # Drive activity LED (small filled circle on the right side of drive)
    led_r = int(18 * u)
    led_x = drive_x + drive_w - int(50 * u)
    led_y = drive_y + drive_h // 2
    draw.ellipse(
        [led_x - led_r, led_y - led_r, led_x + led_r, led_y + led_r],
        fill=WHITE,
    )

    # Arrow pointing right (data flowing out to external)
    arrow_color = WHITE
    arrow_stroke = max(2, int(28 * u))
    ax_start = cx + int(80 * u)
    ax_end = cx + int(320 * u)
    ay = cy
    # Arrow shaft
    draw.line([ax_start, ay, ax_end - int(60 * u), ay], fill=arrow_color, width=arrow_stroke)
    # Arrow head
    head_size = int(70 * u)
    draw.polygon([
        (ax_end, ay),
        (ax_end - head_size, ay - head_size),
        (ax_end - head_size, ay + head_size),
    ], fill=arrow_color)

    # Downscale with antialiasing
    img = img.resize((size, size), Image.LANCZOS)
    return img


def main():
    os.makedirs(OUT_DIR, exist_ok=True)

    entries = []
    for size in SIZES:
        for scale in (1, 2):
            px = size * scale
            if px > 1024:
                continue
            icon = make_icon(px)
            filename = f"icon_{size}x{size}@{scale}x.png" if scale == 2 else f"icon_{size}x{size}.png"
            icon.save(os.path.join(OUT_DIR, filename))
            entries.append((filename, size, scale))
            print(f"  {filename} ({px}x{px})")

    # Write Contents.json
    import json
    images = []
    for filename, size, scale in entries:
        images.append({
            "filename": filename,
            "idiom": "mac",
            "scale": f"{scale}x",
            "size": f"{size}x{size}",
        })
    contents = {"images": images, "info": {"author": "xcode", "version": 1}}
    with open(os.path.join(OUT_DIR, "Contents.json"), "w") as f:
        json.dump(contents, f, indent=2)
    print(f"\nWrote {len(entries)} icons + Contents.json to {OUT_DIR}")


if __name__ == "__main__":
    main()
