"""Draws the iCast icon in one of three styles and writes icast.png + icast.ico.

    python make_icon.py chip      a microchip with a phone at its core   (default)
    python make_icon.py cast      a neon phone sending cast-signal arcs
    python make_icon.py hex       a hexagon badge with a terminal prompt
    python make_icon.py previews  write all three to assets/options/ for comparison

After changing the style run `bash build.sh` to rebuild the executables with it.
"""
import math
import sys
from pathlib import Path

from PIL import Image, ImageDraw, ImageFilter, ImageFont

S = 1024  # draw large, downsample for smooth edges
here = Path(__file__).parent
CYAN, VIOLET, GREEN = (0, 229, 255), (140, 82, 255), (57, 255, 136)
STROKE = 34


def lerp(a, b, t):
    return tuple(round(x + (y - x) * t) for x, y in zip(a, b))


def ramp(a, b):
    """Colour ramp from top-left (a) to bottom-right (b)."""
    small = Image.new("RGB", (64, 64))
    for y in range(64):
        for x in range(64):
            small.putpixel((x, y), lerp(a, b, (x + y) / 126))
    return small.resize((S, S), Image.BILINEAR).convert("RGBA")


def background():
    col = Image.new("RGB", (1, S))
    for y in range(S):
        col.putpixel((0, y), lerp((10, 14, 30), (4, 5, 12), y / (S - 1)))
    img = col.resize((S, S)).convert("RGBA")
    grid = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    g = ImageDraw.Draw(grid)
    step = S // 12
    for i in range(1, 12):
        g.line((i * step, 0, i * step, S), fill=(90, 140, 255, 20), width=2)
        g.line((0, i * step, S, i * step), fill=(90, 140, 255, 20), width=2)
    return Image.alpha_composite(img, grid)


def neon(mask, a=CYAN, b=VIOLET):
    """Colour a white-on-black line mask and give it a glow."""
    colours = ramp(a, b)
    lines = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    lines.paste(colours, (0, 0), mask)
    glow = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    glow.paste(colours, (0, 0), mask.filter(ImageFilter.GaussianBlur(26)).point(lambda v: min(255, int(v * 1.6))))
    return Image.alpha_composite(glow, lines)


def phone(d, x0, y0, w, h, stroke=STROKE):
    d.rounded_rectangle((x0, y0, x0 + w, y0 + h), round(w * 0.22), outline=255, width=stroke)
    nw, hw = round(w * 0.30), round(w * 0.36)
    d.rounded_rectangle((x0 + (w - nw) // 2, y0 + stroke + 26, x0 + (w + nw) // 2, y0 + stroke + 48), 11, fill=255)
    d.rounded_rectangle((x0 + (w - hw) // 2, y0 + h - stroke - 44, x0 + (w + hw) // 2, y0 + h - stroke - 28), 8, fill=255)


def style_cast():
    mask = Image.new("L", (S, S), 0)
    d = ImageDraw.Draw(mask)
    ox, oy = round(S * 0.17), round(S * 0.83)
    d.ellipse((ox - 30, oy - 30, ox + 30, oy + 30), fill=255)
    for r in (120, 215, 310):
        d.arc((ox - r, oy - r, ox + r, oy + r), start=270, end=360, fill=255, width=STROKE)
    px, py, pw, ph = round(S * 0.44), round(S * 0.17), round(S * 0.36), round(S * 0.66)
    d.rounded_rectangle((px - 46, py - 46, px + pw + 46, py + ph + 46), round(pw * 0.22) + 46, fill=0)  # gap around phone
    phone(d, px, py, pw, ph)
    return neon(mask)


def style_chip():
    mask = Image.new("L", (S, S), 0)
    d = ImageDraw.Draw(mask)
    a, b = round(S * 0.24), round(S * 0.76)  # chip body
    d.rounded_rectangle((a, a, b, b), 70, outline=255, width=STROKE)
    # pins on all four sides
    for i in range(5):
        p = a + 78 + i * (b - a - 156) // 4
        for x0, y0, x1, y1 in [(p, a - 110, p, a - 6), (p, b + 6, p, b + 110), (a - 110, p, a - 6, p), (b + 6, p, b + 110, p)]:
            d.line((x0, y0, x1, y1), fill=255, width=26)
            ex, ey = (x0, y0) if (x0 < a or y0 < a) else (x1, y1)
            d.ellipse((ex - 22, ey - 22, ex + 22, ey + 22), fill=255)
    # the phone at the core
    pw, ph = round(S * 0.17), round(S * 0.31)
    phone(d, (S - pw) // 2, (S - ph) // 2, pw, ph, stroke=24)
    # corner marker, as printed on real chips
    d.ellipse((a + 44, a + 44, a + 84, a + 84), fill=255)
    return neon(mask)


def style_hex():
    mask = Image.new("L", (S, S), 0)
    d = ImageDraw.Draw(mask)
    c, r = S / 2, S * 0.37
    pts = [(c + r * math.cos(math.radians(60 * i - 90)), c + r * math.sin(math.radians(60 * i - 90))) for i in range(6)]
    d.line(pts + [pts[0], pts[1]], fill=255, width=STROKE, joint="curve")
    for x, y in pts:  # nodes on the corners
        d.ellipse((x - 30, y - 30, x + 30, y + 30), fill=255)
    font = None
    for name in ("consolab.ttf", "cour.ttf", "DejaVuSansMono-Bold.ttf"):
        try:
            font = ImageFont.truetype(name, 250)
            break
        except OSError:
            continue
    text = ">_"
    box = d.textbbox((0, 0), text, font=font)
    d.text((c - (box[2] - box[0]) / 2 - box[0], c - (box[3] - box[1]) / 2 - box[1]), text, font=font, fill=255)
    return neon(mask, GREEN, CYAN)


STYLES = {"chip": style_chip, "cast": style_cast, "hex": style_hex}


def render(style):
    tile_mask = Image.new("L", (S, S), 0)
    ImageDraw.Draw(tile_mask).rounded_rectangle((0, 0, S - 1, S - 1), round(S * 0.22), fill=255)
    icon = Image.alpha_composite(background(), STYLES[style]())
    final = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    final.paste(icon, (0, 0), tile_mask)
    return final


if __name__ == "__main__":
    style = sys.argv[1] if len(sys.argv) > 1 else "chip"
    if style == "previews":
        out = here / "options"
        out.mkdir(exist_ok=True)
        for name in STYLES:
            render(name).resize((256, 256), Image.LANCZOS).save(out / f"{name}.png")
        print("wrote", ", ".join(f"options/{n}.png" for n in STYLES))
    elif style in STYLES:
        img = render(style)
        img.resize((256, 256), Image.LANCZOS).save(here / "icast.png")
        img.save(here / "icast.ico", sizes=[(16, 16), (24, 24), (32, 32), (48, 48), (64, 64), (128, 128), (256, 256)])
        print(f"wrote icast.png and icast.ico ({style})")
    else:
        sys.exit(f"unknown style {style!r}; choose from {', '.join(STYLES)} or previews")
