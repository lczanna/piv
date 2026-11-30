"""Generate Piv's icon set from code.

The glyph is a pivot: two white header bars meeting in an "L" (the row and
column axes of a PivotTable), a curved arrow sweeping from the column header
to the row header (the pivot), and one amber value cell. Tray sizes (<= 24px)
drop the arrow and thicken the shapes so the icon stays legible at 16px.

Writes:
  cmd/piv/assets/piv.ico        16-256px, used for the exe, tray, and shell verb
  cmd/piv/assets/piv-icon.png   512px preview
  cmd/piv/embedded/piv-44.png   Windows 11 context-menu package logos
  cmd/piv/embedded/piv-150.png

Run: uv run --python 3.11 --with pillow python tools/make_icon.py
"""

from __future__ import annotations

import math
from pathlib import Path

from PIL import Image, ImageDraw

ROOT = Path(__file__).resolve().parents[1]
SUPERSAMPLE = 8

TOP = (22, 168, 128)  # #16A880
BOTTOM = (10, 104, 80)  # #0A6850
WHITE = (255, 255, 255, 255)
AMBER = (255, 196, 61, 255)  # #FFC43D


def render(size: int) -> Image.Image:
    s = size * SUPERSAMPLE
    img = Image.new("RGBA", (s, s), (0, 0, 0, 0))

    # Background tile: rounded square with a vertical gradient.
    gradient = Image.new("RGBA", (s, s))
    gd = ImageDraw.Draw(gradient)
    for y in range(s):
        t = y / max(1, s - 1)
        gd.line([(0, y), (s, y)], fill=tuple(int(a + (b - a) * t) for a, b in zip(TOP, BOTTOM)) + (255,))
    mask = Image.new("L", (s, s), 0)
    inset = 0 if size <= 24 else round(s * 0.03)
    ImageDraw.Draw(mask).rounded_rectangle([inset, inset, s - 1 - inset, s - 1 - inset], radius=round(s * 0.22), fill=255)
    img.paste(gradient, (0, 0), mask)

    d = ImageDraw.Draw(img)
    small = size <= 24
    p = lambda f: round(s * f)  # noqa: E731 - fraction of the canvas

    # Header "L": column header across the top, row header down the left.
    lo, bar = (0.18, 0.20) if small else (0.20, 0.15)
    hi = 0.82 if small else 0.80
    radius = p(0.05)
    d.rounded_rectangle([p(lo), p(lo), p(hi), p(lo + bar)], radius=radius, fill=WHITE)
    d.rounded_rectangle([p(lo), p(lo), p(lo + bar), p(hi)], radius=radius, fill=WHITE)

    # Amber value cell in the body.
    if small:
        cell = (0.50, 0.50, 0.78, 0.78)
    else:
        cell = (0.45, 0.45, 0.60, 0.60)
    d.rounded_rectangle([p(cell[0]), p(cell[1]), p(cell[2]), p(cell[3])], radius=p(0.035), fill=AMBER)

    if not small:
        # Pivot arrow: quarter arc from the column header's end to the row
        # header's end, sweeping through the body; arrowhead points back at
        # the row header.
        cx = cy = p(lo + bar)
        width = p(0.06)
        r = p(hi - (lo + bar) - 0.06)  # centerline radius
        start_deg, end_deg = 6, 70
        box = [cx - r - width / 2, cy - r - width / 2, cx + r + width / 2, cy + r + width / 2]
        d.arc(box, start=start_deg, end=end_deg, fill=WHITE, width=width)
        # Round tail cap where the sweep starts (under the column header).
        sa = math.radians(start_deg)
        sx, sy = cx + r * math.cos(sa), cy + r * math.sin(sa)
        d.ellipse([sx - width / 2, sy - width / 2, sx + width / 2, sy + width / 2], fill=WHITE)
        # Arrowhead continuing along the arc's tangent at its end, pointing
        # back toward the row header, with a gap before the bar.
        ea = math.radians(end_deg)
        ex, ey = cx + r * math.cos(ea), cy + r * math.sin(ea)
        tx, ty = -math.sin(ea), math.cos(ea)  # tangent (direction of travel)
        nx, ny = math.cos(ea), math.sin(ea)  # outward normal
        length, half = p(0.13), p(0.085)
        d.polygon(
            [
                (ex + tx * length, ey + ty * length),
                (ex + nx * half, ey + ny * half),
                (ex - nx * half, ey - ny * half),
            ],
            fill=WHITE,
        )

    return img.resize((size, size), Image.LANCZOS)


def main() -> None:
    sizes = [16, 20, 24, 32, 40, 48, 64, 128, 256]
    images = {size: render(size) for size in sizes}
    assets = ROOT / "cmd" / "piv" / "assets"
    embedded = ROOT / "cmd" / "piv" / "embedded"
    images[256].save(assets / "piv.ico", format="ICO", sizes=[(n, n) for n in sizes], append_images=[images[n] for n in sizes[:-1]])
    render(512).save(assets / "piv-icon.png")
    render(44).save(embedded / "piv-44.png")
    render(150).save(embedded / "piv-150.png")
    # Contact sheet for review (not committed).
    sheet = Image.new("RGBA", (sum(sizes) + 10 * len(sizes) + 10, 276), (243, 243, 243, 255))
    x = 10
    for n in sizes:
        sheet.paste(images[n], (x, 10 + (256 - n) // 2), images[n])
        x += n + 10
    out = ROOT / "var" / "tmp"
    out.mkdir(parents=True, exist_ok=True)
    sheet.save(out / "piv-icon-sheet.png")
    dark = Image.new("RGBA", sheet.size, (32, 32, 32, 255))
    dark.alpha_composite(Image.new("RGBA", sheet.size, (0, 0, 0, 0)))
    x = 10
    for n in sizes:
        dark.paste(images[n], (x, 10 + (256 - n) // 2), images[n])
        x += n + 10
    dark.save(out / "piv-icon-sheet-dark.png")
    print("wrote", assets / "piv.ico", "and previews in", out)


if __name__ == "__main__":
    main()
