"""Drawing kit for the animated pictures in the README.

GitHub shows an SVG in a README as a picture: no scripts, nothing loaded from
elsewhere. So each file carries the glyphs it uses and moves with CSS keyframes
only. All parts of one picture share one loop, which keeps them in step.
"""

from __future__ import annotations

import base64
import hashlib
import io
import math
import os
import re
import tempfile
import urllib.request
from functools import lru_cache
from pathlib import Path

# ---------------------------------------------------------------- colours

DARK = dict(
    name="dark", page="#0d1117", ink="#f1f4f8", ink2="#a3adb8", ink3="#76808c", line="#2c343e", hair="#212831",
    card="#131920", raised="#1a212a", chip="#212933", dot="#39434e", wire="#2b343e", shade="#000000",
    blue="#339cff", teal="#2ed3b7", violet="#a08cff", green="#4fd58a", amber="#f3b65b", sun="#f3b65b", red="#ff7d73",
    claude="#e0825f", glow=0.20, tint=0.13, lift=0.0,
)
LIGHT = dict(
    name="light", page="#ffffff", ink="#16191d", ink2="#59636e", ink3="#818b98", line="#d6dce3", hair="#e7ebef",
    card="#ffffff", raised="#ffffff", chip="#f0f3f6", dot="#c3cbd4", wire="#d9dfe6", shade="#1b2733",
    blue="#0285ff", teal="#0aa38b", violet="#6f55f2", green="#1c8f50", amber="#a86400", sun="#f2a31b", red="#d23b35",
    claude="#d97757", glow=0.13, tint=0.08, lift=1.0,
)

# ---------------------------------------------------------------- easing
# Each name is the way a value arrives at a key from the one before it.

LIN = None
HOLD = "step-end"
IO = (0.65, 0.0, 0.35, 1.0)  # travels: leaves gently, arrives gently
OUT = (0.16, 1.0, 0.3, 1.0)  # appears: quick, then settles
IN = (0.55, 0.0, 0.9, 0.45)  # leaves
SOFT = (0.4, 0.0, 0.2, 1.0)
POP = (0.34, 1.5, 0.64, 1.0)  # lands with a little spring
FLOW = (0.5, 0.0, 0.3, 1.0)  # a light along a wire


def bezier(ease, u: float) -> float:
    """How far a cubic-bezier() has come after the share u of its time."""
    if ease is LIN:
        return u
    if ease == HOLD:
        return 0.0 if u < 1 else 1.0
    x1, y1, x2, y2 = ease
    lo, hi = 0.0, 1.0
    for _ in range(40):
        t = (lo + hi) / 2
        x = 3 * (1 - t) ** 2 * t * x1 + 3 * (1 - t) * t * t * x2 + t**3
        lo, hi = (t, hi) if x < u else (lo, t)
    t = (lo + hi) / 2
    return 3 * (1 - t) ** 2 * t * y1 + 3 * (1 - t) * t * t * y2 + t**3


def when(ease, share: float) -> float:
    """The inverse: after which share of its time an easing has come that far."""
    lo, hi = 0.0, 1.0
    for _ in range(40):
        u = (lo + hi) / 2
        lo, hi = (u, hi) if bezier(ease, u) < share else (lo, u)
    return (lo + hi) / 2


# ---------------------------------------------------------------- numbers


def n(v: float, places: int = 2) -> str:
    s = f"{v:.{places}f}".rstrip("0").rstrip(".") if places else f"{v:.0f}"
    if s in ("-0", ""):
        s = "0"
    return s.replace("-0.", "-.") if s.startswith("-0.") else (s[1:] if s.startswith("0.") else s)


# ---------------------------------------------------------------- fonts
# Subsets of open fonts (SIL OFL 1.1, see NOTICE), pinned by commit and digest.

FONTS = {
    "sans": ("ofl/geist/Geist%5Bwght%5D.ttf", "0d11d80dc5c949c0c8e6157fd18d79d6f786c334",
             "73894e0448cae90a92b6c2f8732b7bb9acb7b94c418bff559dad4a18e1de9659"),
    "mono": ("ofl/geistmono/GeistMono%5Bwght%5D.ttf", "48177d4aa431916eb111dd0c75a44bda435a71af",
             "d00e590b8eb3a59acc329b2d044fd143ae935090b7da33199ebee27cc7de8196"),
    "cjk": ("ofl/notosanssc/NotoSansSC%5Bwght%5D.ttf", "a85815a42757630ce188fdad368c2dfc444d4773",
            "a3041811a78c361b1de50f953c805e0244951c21c5bd412f7232ef0d899af0da"),
}
KEEP = Path(os.environ.get("ALEX_README_FONTS") or Path(tempfile.gettempdir()) / "alex-readme-fonts")


def font_file(family: str) -> Path:
    where, commit, digest = FONTS[family]
    path = KEEP / f"{family}-{digest[:12]}.ttf"
    if not path.exists():
        KEEP.mkdir(parents=True, exist_ok=True)
        with urllib.request.urlopen(f"https://raw.githubusercontent.com/google/fonts/{commit}/{where}") as reply:
            path.write_bytes(reply.read())
    if hashlib.sha256(path.read_bytes()).hexdigest() != digest:
        raise SystemExit(f"{path} is not the pinned font, delete it and run again")
    return path


def is_cjk(ch: str) -> bool:
    return ord(ch) >= 0x2E80


@lru_cache(maxsize=None)
def shaper(family: str, weight: int):
    import uharfbuzz as hb

    face = hb.Face(font_file(family).read_bytes())
    font = hb.Font(face)
    font.set_variations({"wght": weight})
    return hb, font, face.upem


@lru_cache(maxsize=None)
def advance(run: str, family: str, weight: int) -> float:
    hb, font, upem = shaper(family, weight)
    buf = hb.Buffer()
    buf.add_str(run)
    buf.guess_segment_properties()
    hb.shape(font, buf, {"kern": True, "liga": True})
    if any(g.codepoint == 0 for g in buf.glyph_infos):
        raise SystemExit(f"{family} has no glyph for something in {run!r}")
    return sum(p.x_advance for p in buf.glyph_positions) / upem


def width(text: str, size: float, weight: int = 500, mono: bool = False, track: float = 0) -> float:
    total, run = 0.0, ""
    for ch in text + "\0":
        if ch == "\0" or is_cjk(ch):
            if run:
                total += advance(run, "mono" if mono else "sans", weight) * size
                run = ""
            if ch != "\0":
                total += size
        else:
            run += ch
    return total + track * size * len(text)


@lru_cache(maxsize=None)
def subset(family: str, weight: int, chars: str) -> str:
    key = hashlib.sha256(f"{FONTS[family][2]} {weight} {chars}".encode()).hexdigest()[:24]
    kept = KEEP / f"{key}.woff2"
    if not kept.exists():
        from fontTools import subset as cut
        from fontTools.ttLib import TTFont
        from fontTools.varLib import instancer

        font = TTFont(font_file(family))
        options = cut.Options()
        options.layout_features = ["kern", "liga"]
        options.name_IDs, options.hinting, options.notdef_outline = [], False, False
        options.drop_tables += ["meta", "DSIG", "STAT"]
        cutter = cut.Subsetter(options)
        cutter.populate(text=chars)
        cutter.subset(font)
        font = instancer.instantiateVariableFont(font, {"wght": weight})
        font.flavor = "woff2"
        out = io.BytesIO()
        font.save(out)
        kept.write_bytes(out.getvalue())
    return base64.b64encode(kept.read_bytes()).decode()


PHONE = 380  # width of the pictures for phones, where GitHub leaves about 324 px for them

# ---------------------------------------------------------------- icons
# From Lucide (ISC), the set the app uses. 24 by 24, strokes only.

ICONS = {
    "web": '<circle cx="12" cy="12" r="10"/><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/><path d="M2 12h20"/>',
    "phone": '<rect width="14" height="20" x="5" y="2" rx="2"/><path d="M12 18h.01"/>',
    "chat": '<path d="M7.9 20A9 9 0 1 0 4 16.1L2 22Z"/>',
    "terminal": '<path d="M12 19h8"/><path d="m4 17 6-6-6-6"/>',
    "laptop": '<path d="M18 5a2 2 0 0 1 2 2v8.526a2 2 0 0 0 .212.897l1.068 2.127a1 1 0 0 1-.9 1.45H3.62a1 1 0 0 1-.9-1.45l1.068-2.127A2 2 0 0 0 4 15.526V7a2 2 0 0 1 2-2z"/><path d="M20.054 15.987H3.946"/>',
    "monitor": '<rect width="20" height="14" x="2" y="3" rx="2"/><path d="M8 21h8M12 17v4"/>',
    "server": '<rect width="20" height="8" x="2" y="2" rx="2"/><rect width="20" height="8" x="2" y="14" rx="2"/><path d="M6 6h.01M6 18h.01"/>',
    "chip": '<path d="M12 20v2M12 2v2M17 20v2M17 2v2M2 12h2M2 17h2M2 7h2M20 12h2M20 17h2M20 7h2M7 20v2M7 2v2"/><rect x="4" y="4" width="16" height="16" rx="2"/><rect x="8" y="8" width="8" height="8" rx="1"/>',
    "check": '<path d="M20 6 9 17l-5-5"/>',
    "cross": '<path d="M18 6 6 18M6 6l12 12"/>',
    "commit": '<circle cx="12" cy="12" r="3"/><path d="M3 12h6M15 12h6"/>',
    "moon": '<path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/>',
    "quote": '<path d="M16 3a2 2 0 0 0-2 2v6a2 2 0 0 0 2 2 1 1 0 0 1 1 1v1a2 2 0 0 1-2 2 1 1 0 0 0-1 1v2a1 1 0 0 0 1 1 6 6 0 0 0 6-6V5a2 2 0 0 0-2-2z"/><path d="M5 3a2 2 0 0 0-2 2v6a2 2 0 0 0 2 2 1 1 0 0 1 1 1v1a2 2 0 0 1-2 2 1 1 0 0 0-1 1v2a1 1 0 0 0 1 1 6 6 0 0 0 6-6V5a2 2 0 0 0-2-2z"/>',
    "pointer": '<path d="M4.037 4.688a.495.495 0 0 1 .651-.651l16 6.5a.5.5 0 0 1-.063.947l-6.124 1.58a2 2 0 0 0-1.438 1.435l-1.579 6.126a.5.5 0 0 1-.947.063z"/>',
    "spark": '<path d="M9.937 15.5A2 2 0 0 0 8.5 14.063l-6.135-1.582a.5.5 0 0 1 0-.962L8.5 9.936A2 2 0 0 0 9.937 8.5l1.582-6.135a.5.5 0 0 1 .963 0L14.063 8.5A2 2 0 0 0 15.5 9.937l6.135 1.581a.5.5 0 0 1 0 .964L15.5 14.063a2 2 0 0 0-1.437 1.437l-1.582 6.135a.5.5 0 0 1-.963 0z"/>',
    "ask": '<circle cx="12" cy="12" r="10"/><path d="M9.09 9a3 3 0 0 1 5.83 1c0 2-3 3-3 3"/><path d="M12 17h.01"/>',
    "plus": '<path d="M5 12h14M12 5v14"/>',
    "list": '<path d="m3 17 2 2 4-4M3 7l2 2 4-4M13 6h8M13 12h8M13 18h8"/>',
    "diff": '<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M9 10h6M12 13V7M9 17h6"/>',
    "note": '<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"/><path d="M14 2v4a2 2 0 0 0 2 2h4M10 9H8M16 13H8M16 17H8"/>',
    "shield": '<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/>',
    "brain": '<path d="M12 5a3 3 0 1 0-5.997.125 4 4 0 0 0-2.526 5.77 4 4 0 0 0 .556 6.588A4 4 0 1 0 12 18Z"/><path d="M12 5a3 3 0 1 1 5.997.125 4 4 0 0 1 2.526 5.77 4 4 0 0 1-.556 6.588A4 4 0 1 1 12 18Z"/><path d="M15 13a4.5 4.5 0 0 1-3-4 4.5 4.5 0 0 1-3 4"/>',
    "eye": '<path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0"/><circle cx="12" cy="12" r="3"/>',
    "wrench": '<path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z"/>',
    "bolt": '<path d="M4 14a1 1 0 0 1-.78-1.63l9.9-10.2a.5.5 0 0 1 .86.46l-1.92 6.02A1 1 0 0 0 13 10h7a1 1 0 0 1 .78 1.63l-9.9 10.2a.5.5 0 0 1-.86-.46l1.92-6.02A1 1 0 0 0 11 14z"/>',
    "up": '<path d="m5 12 7-7 7 7M12 19V5"/>',
    "right": '<path d="M5 12h14M12 5l7 7-7 7"/>',
    "back": '<path d="M9 14 4 9l5-5"/><path d="M4 9h10.5a5.5 5.5 0 0 1 5.5 5.5a5.5 5.5 0 0 1-5.5 5.5H11"/>',
    "clock": '<circle cx="12" cy="12" r="10"/><path d="M12 6v6l4 2"/>',
    "data": '<ellipse cx="12" cy="5" rx="9" ry="3"/><path d="M3 5V19A9 3 0 0 0 21 19V5"/><path d="M3 12A9 3 0 0 0 21 12"/>',
    "lock": '<rect width="18" height="11" x="3" y="11" rx="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/>',
    "folder": '<path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/>',
}

BRANDS = Path(__file__).resolve().parents[3] / "web/src/components/brand/assets"
MARK = "M25.9 9h11.4l11.8 26.2H37l-5.6-12.4-14.3 32.7H5.2Z"  # on a field of 64, with the one point that is left for you

# ---------------------------------------------------------------- one picture


class Scene:
    def __init__(self, w: int, h: int, dur: float, theme: dict, lang: str, poster: float, says: str):
        self.w, self.h, self.dur, self.c, self.lang, self.poster, self.says = w, h, dur, theme, lang, poster, says
        self.frames: dict[str, str] = {}  # name -> keyframes. Named after what they do, so two scenes can share them
        self.glyphs: dict[tuple[str, int], set[str]] = {}
        self.defs: dict[str, str] = {}
        self.body: list[str] = []
        self.seams: list[str] = []

    @property
    def zh(self) -> bool:
        return self.lang == "zh"

    def say(self, zh: str, en: str) -> str:
        return zh if self.lang == "zh" else en

    def add(self, *parts: str) -> None:
        self.body.extend(parts)

    # ---- movement

    CSS = {
        "opacity": lambda v: f"opacity:{n(v, 3)}",
        "move": lambda v: f"transform:translate({n(v[0])}px,{n(v[1])}px)",
        "scale": lambda v: f"transform:scale({n(v, 3)})",
        "turn": lambda v: f"transform:rotate({n(v)}deg)",
        "wide": lambda v: f"transform:scaleX({n(v, 4)})",
        "tall": lambda v: f"transform:scaleY({n(v, 4)})",
        "dash": lambda v: f"stroke-dashoffset:{n(v)}",
        "fill": lambda v: f"fill:{v}",
        "stroke": lambda v: f"stroke:{v}",
    }

    def at(self, keys, t: float):
        keys = [k if len(k) == 3 else (*k, SOFT) for k in keys]
        if t <= keys[0][0]:
            return keys[0][1]
        for (t0, v0, _), (t1, v1, ease) in zip(keys, keys[1:]):
            if t <= t1:
                if t1 == t0:
                    return v1
                u = bezier(ease, (t - t0) / (t1 - t0))
                if isinstance(v0, tuple):
                    return tuple(a + (b - a) * u for a, b in zip(v0, v1))
                if isinstance(v0, str):
                    return v1 if u >= 0.5 else v0
                return v0 + (v1 - v0) * u
        return keys[-1][1]

    def track(self, prop: str, keys) -> tuple[str, str]:
        """Registers the keyframes. Returns their name and the look at the poster time."""
        css = self.CSS[prop]
        keys = [k if len(k) == 3 else (*k, SOFT) for k in keys]
        for (a, *_), (b, *_) in zip(keys, keys[1:]):
            if b < a:
                raise SystemExit(f"keys out of order: {prop} {keys}")
        if keys[-1][0] > self.dur + 1e-6 or keys[0][0] < 0:
            raise SystemExit(f"key outside of the loop of {self.dur}s: {prop} {keys}")
        if keys[0][1] != keys[-1][1] and prop != "dash":
            self.seams.append(f"{prop}: {keys[0][1]} at the start, {keys[-1][1]} at the end")
        if keys[0][0] > 0:
            keys.insert(0, (0, keys[0][1], LIN))
        if keys[-1][0] < self.dur:
            keys.append((self.dur, keys[-1][1], LIN))
        out = []
        for i, (t, v, _) in enumerate(keys):
            rule = css(v)
            if i + 1 < len(keys) and keys[i + 1][1] != v:
                ease = keys[i + 1][2]
                if ease == HOLD:
                    rule += ";animation-timing-function:step-end"
                elif ease is not LIN:
                    rule += f";animation-timing-function:cubic-bezier({','.join(n(x, 3) for x in ease)})"
            out.append(f"{n(t / self.dur * 100, 3)}%{{{rule}}}")
        text = "".join(out)
        name = "k" + hashlib.sha256(text.encode()).hexdigest()[:6]
        if self.frames.setdefault(name, text) != text:
            raise SystemExit("two tracks have the same name")
        return name, css(self.at(keys, self.poster))

    def live(self, **tracks) -> str:
        """Attributes for an element that moves. One transform per element."""
        names, looks = [], []
        for prop, keys in tracks.items():
            if keys is None:
                continue
            name, look = self.track(prop, keys)
            names.append(name)
            looks.append(look)
        if not names:
            return ""
        return f' style="animation-name:{",".join(names)};{";".join(looks)}"'

    def g(self, *parts: str, x: float = 0, y: float = 0, opacity=None, move=None, scale=None, turn=None, dim: float | None = None) -> str:
        """A group at (x, y). Scale and turn work about that point."""
        body = "".join(parts)
        if turn is not None:
            body = f"<g{self.live(turn=turn)}>{body}</g>"
        if scale is not None:
            body = f"<g{self.live(scale=scale, opacity=None if move is not None else opacity)}>{body}</g>"
        if move is not None or opacity is not None and scale is None:
            body = f"<g{self.live(move=move, opacity=opacity)}>{body}</g>"
        if x or y or dim is not None:
            where = f' transform="translate({n(x)} {n(y)})"' if x or y else ""
            pale = f' opacity="{n(dim)}"' if dim is not None else ""
            body = f"<g{where}{pale}>{body}</g>"
        return body

    # ---- shapes

    def rect(self, x, y, w, h, r=0, fill="none", line=None, lw=1.0, alpha=None, live="") -> str:
        out = f'<rect x="{n(x)}" y="{n(y)}" width="{n(w)}" height="{n(h)}"'
        if r:
            out += f' rx="{n(r)}"'
        out += f' fill="{fill}"'
        if line:
            out += f' stroke="{line}"' + (f' stroke-width="{n(lw)}"' if lw != 1 else "")
        if alpha is not None:
            out += f' opacity="{n(alpha)}"'
        return out + live + "/>"

    def disc(self, x, y, r, fill="none", line=None, lw=1.0, alpha=None, live="") -> str:
        out = f'<circle cx="{n(x)}" cy="{n(y)}" r="{n(r)}" fill="{fill}"'
        if line:
            out += f' stroke="{line}" stroke-width="{n(lw)}"'
        if alpha is not None:
            out += f' opacity="{n(alpha)}"'
        return out + live + "/>"

    def path(self, d, line=None, lw=1.5, fill="none", alpha=None, cap=None, dash=None, live="") -> str:
        out = f'<path d="{d}" fill="{fill}"'
        if line:
            out += f' stroke="{line}" stroke-width="{n(lw)}"'
        if cap:
            out += f' stroke-linecap="{cap}" stroke-linejoin="round"'
        if dash:
            out += f' stroke-dasharray="{dash}"'
        if alpha is not None:
            out += f' opacity="{n(alpha)}"'
        return out + live + "/>"

    def card(self, x, y, w, h, r=14, fill=None, line=None) -> str:
        """A card with a hairline. In light mode it also casts a soft shadow, made of plain shapes."""
        c = self.c
        out = ""
        if c["lift"]:
            for grow, down, alpha in ((5, 7, 0.022), (3, 4, 0.03), (1, 2, 0.04)):
                out += self.rect(x - grow + 1, y - grow + 1 + down, w + 2 * grow - 2, h + 2 * grow - 2, r + grow, c["shade"], alpha=alpha)
        return out + self.rect(x + 0.5, y + 0.5, w - 1, h - 1, r, fill or c["card"], line or c["line"])

    def text(self, x, y, s, size=15.0, weight=500, fill=None, anchor="start", mono=False, track=0.0, live="") -> str:
        family = "mono" if mono else "sans"
        for ch in s:
            if ch != " " or not mono:
                self.glyphs.setdefault(("cjk" if is_cjk(ch) else family, weight), set()).add(ch)
        if anchor == "middle":
            x -= width(s, size, weight, mono, track) / 2
        elif anchor == "end":
            x -= width(s, size, weight, mono, track)
        out = f'<text x="{n(x)}" y="{n(y)}" class="{"m" if mono else "s"}{weight // 100}" font-size="{n(size)}" fill="{fill or self.c["ink"]}"'
        if track:
            out += f' letter-spacing="{n(track * size)}"'
        safe = s.replace("&", "&amp;").replace("<", "&lt;")
        return out + live + f">{safe}</text>"

    def wide(self, s, size=15.0, weight=500, mono=False, track=0.0) -> float:
        return width(s, size, weight, mono, track)

    def icon(self, name, x, y, size=18.0, line=None, lw=1.75) -> str:
        """An icon with its centre at (x, y)."""
        k = size / 24
        self.defs.setdefault("i-" + name, f'<g id="i-{name}">{ICONS[name]}</g>')
        return (f'<use href="#i-{name}" transform="translate({n(x - size / 2)} {n(y - size / 2)}) scale({n(k, 3)})" fill="none" '
                f'stroke="{line or self.c["ink2"]}" stroke-width="{n(lw / k)}" stroke-linecap="round" stroke-linejoin="round"/>')

    def brand(self, name, x, y, size=22.0) -> str:
        """The mark of an executor, as the app shows it."""
        if name == "antigravity":  # its blurs would be painted again in every frame
            d = "M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z"
            spots = (("a", 6.5, 1.5, 10, "#f9c21a"), ("b", 1, 11, 10, "#13b36a"), ("c", 19.5, 5.5, 10, "#f8504a"))
            self.defs.setdefault("ag", "".join(
                f'<radialGradient id="ag{k}" gradientUnits="userSpaceOnUse" cx="{x0}" cy="{y0}" r="{r}"><stop stop-color="{col}"/><stop offset=".35" stop-color="{col}" stop-opacity=".85"/><stop offset="1" stop-color="{col}" stop-opacity="0"/></radialGradient>'
                for k, x0, y0, r, col in spots) + f'<g id="b-antigravity"><path d="{d}" fill="#3a86ff"/>' + "".join(f'<path d="{d}" fill="url(#ag{k})"/>' for k, *_ in spots) + "</g>")
        else:
            raw = re.sub(r"<!--.*?-->", "", (BRANDS / f"{name}.svg").read_text(), flags=re.S)
            inner = re.search(r"<svg[^>]*>(.*)</svg>", raw, re.S).group(1)
            inner = re.sub(r">\s+<", "><", inner.strip())
            self.defs.setdefault("b-" + name, f'<g id="b-{name}">{inner}</g>')
        k = size / 24
        return f'<use href="#b-{name}" transform="translate({n(x - size / 2)} {n(y - size / 2)}) scale({n(k, 3)})"/>'

    def mark(self, x, y, size=28.0, ink="#ffffff") -> str:
        """Alex's own mark, without a ground."""
        return (f'<g transform="translate({n(x - size / 2)} {n(y - size / 2)}) scale({n(size / 64, 4)})"><path d="{MARK}" fill="{ink}" stroke="{ink}" stroke-width="1.6" stroke-linejoin="round"/>'
                + '<circle cx="52" cy="48.7" r="7.6" fill="#339cff"/></g>')

    def tile(self, x, y, size=28.0) -> str:
        """The mark as an icon: on a dark ground in both themes."""
        return self.rect(x - size / 2, y - size / 2, size, size, size * 0.24, "#10151e", "#2f3845") + self.mark(x, y, size * 0.74)

    def chip(self, x, y, s, size=12.5, color=None, fill=None, line=None, mono=True, pad=8.0, h=22.0) -> tuple[str, float]:
        """A label with its left edge at x and its middle at y. Returns it with its width."""
        w = width(s, size, 500, mono) + 2 * pad
        return (self.rect(x, y - h / 2, w, h, h * 0.32, fill or self.c["chip"], line)
                + self.text(x + pad, y + size * 0.355, s, size, 500, color or self.c["ink2"], mono=mono)), w

    def glow(self, name, x, y, rx, ry, color, alpha, live="") -> str:
        self.defs.setdefault("g-" + name, f'<radialGradient id="g-{name}"><stop stop-color="{color}" stop-opacity="{n(alpha, 3)}"/>'
                             f'<stop offset=".45" stop-color="{color}" stop-opacity="{n(alpha * 0.42, 3)}"/><stop offset="1" stop-color="{color}" stop-opacity="0"/></radialGradient>')
        return f'<ellipse cx="{n(x)}" cy="{n(y)}" rx="{n(rx)}" ry="{n(ry)}" fill="url(#g-{name})"{live}/>'

    def dots(self, x0, y0, x1, y1, step=24, r=0.9, cx=None, cy=None, reach=None) -> str:
        """A dot grid that fades out around (cx, cy), so that the picture has no edge."""
        cx, cy = cx if cx is not None else (x0 + x1) / 2, cy if cy is not None else (y0 + y1) / 2
        rx, ry = reach or ((x1 - x0) / 2, (y1 - y0) / 2)
        rows: dict[int, list[str]] = {}
        y = y0
        while y <= y1:
            x = x0
            while x <= x1:
                far = math.hypot((x - cx) / rx, (y - cy) / ry)
                step_of = round(max(0.0, 1 - far) ** 0.8 * 8)
                if step_of:
                    rows.setdefault(step_of, []).append(f"M{n(x)} {n(y)}h0")
                x += step
            y += step
        return "".join(f'<path d="{"".join(p)}" stroke="{self.c["dot"]}" stroke-width="{n(2 * r)}" stroke-linecap="round" opacity="{n(k / 8)}"/>' for k, p in sorted(rows.items()))

    # ---- things that travel

    def comet(self, wire: "Wire", start: float, land: float, color: str, seg: float = 70, w: float = 2.0, stay: tuple[float, float] | None = None, rest: float = 0.5) -> str:
        """A light that leaves at start and reaches the end of the wire at land. With stay
        the wire keeps its colour until stay[0] and has lost it by stay[1]."""
        L = wire.length
        seg = min(seg, L * 0.8)
        end = start + (land - start) / when(FLOW, L / (L + seg))
        out = ""
        if stay:
            out += self.path(wire.d, color, w * 0.8, dash=f"{n(L + seg)} {n(L + seg + 9)}", live=self.live(
                dash=[(start, L + seg + 2), (end, 0, FLOW), (self.dur, L + seg + 2, HOLD)],
                opacity=[(start, 0, LIN), (start + 0.02, rest, LIN), (stay[0], rest, LIN), (stay[1], 0, SOFT)]))
        show = [(start, 0, LIN), (start + 0.02, 1, LIN), (end - 0.02, 1, LIN), (end, 0, LIN)]
        for part, thick, alpha in ((0.42, w + 7, 0.16), (1.0, w, 0.35), (0.62, w, 0.55), (0.3, w + 0.8, 1.0)):
            s = seg * part
            out += f'<g opacity="{n(alpha)}">' + self.path(wire.d, color, thick, cap="round", dash=f"{n(s)} {n(L + 2 * seg + 9)}", live=self.live(
                dash=[(start, s + 1), (end, s - (L + seg), FLOW), (self.dur, s + 1, HOLD)], opacity=show)) + "</g>"
        return out

    def lit(self, x, y, w, h, r, color, a, b, fade=0.4) -> str:
        """The light on a card, on from a to b."""
        return self.g(self.rect(x + 1, y + 1, w - 2, h - 2, r - 1, color, alpha=0.13 if self.c["name"] == "dark" else 0.08),
                      self.rect(x + 0.5, y + 0.5, w - 1, h - 1, r, line=color, lw=1.25), opacity=self.seen(a, b, 0.16, fade))

    def tick(self, x, y, a, b, color, r=9.0, sign="check") -> str:
        """A round check mark that pops up at a and leaves at b."""
        return self.g(self.disc(0, 0, r, color), self.icon(sign, 0, 0.2, r * 1.32, "#ffffff", 2.4), x=x, y=y,
                      scale=[(a, 0.2), (a + 0.38, 1, POP), (self.dur, 0.2, HOLD)], opacity=self.seen(a, b, 0.06, 0.28))

    @staticmethod
    def seen(a, b, into=0.25, out=0.25, full=1.0):
        """Opacity of something that is there from a to b."""
        return [(a, 0, LIN), (a + into, full, SOFT), (b, full, LIN), (b + out, 0, SOFT)]

    @staticmethod
    def hidden(a, b, into=0.3, out=0.4, full=1.0, low=0.0):
        """The opposite: something that steps back from a to b."""
        return [(0, full, LIN), (a, full, LIN), (a + into, low, SOFT), (b, low, LIN), (b + out, full, SOFT)]

    def enter(self, part, a, b, x=0.0, y=0.0, by=(0, 9), into=0.25, out=0.25) -> str:
        """Something that slides into place at a and fades at b."""
        return self.g(part, x=x, y=y, move=[(a, by), (a + 0.42, (0, 0), OUT), (self.dur, by, HOLD)], opacity=self.seen(a, b, into, out))

    def clip(self, name, x, y, w, h, r=0.0) -> str:
        self.defs[name] = f'<clipPath id="{name}"><rect x="{n(x)}" y="{n(y)}" width="{n(w)}" height="{n(h)}" rx="{n(r)}"/></clipPath>'
        return f'clip-path="url(#{name})"'

    def ring(self, x, y, t, color, r=16.0, w=1.6, long=0.7) -> str:
        """What a landing looks like: a ring that opens once and is gone."""
        return self.g(self.disc(0, 0, r, line=color, lw=w), x=x, y=y,
                      scale=[(t, 0.35), (t + long, 1.5, OUT), (self.dur, 0.35, HOLD)],
                      opacity=[(t, 0, LIN), (t + 0.03, 0.85, LIN), (t + long, 0, SOFT)])

    def typed(self, x, y, s, size, weight, start, pace, gone, fill=None, bunch=1) -> tuple[str, float, str]:
        """Text that is typed. Returns it with the time of the last key and its caret."""
        out, stops, t = "", [], start
        for i in range(0, len(s), bunch):
            piece = s[i:i + bunch]
            px = x + width(s[:i], size, weight)
            if piece.strip():
                out += self.text(px, y, piece, size, weight, fill, live=self.live(opacity=[(0, 0, LIN), (t, 1, HOLD), (gone, 1, LIN), (gone + 0.25, 0, SOFT)]))
            stops.append((t, x + width(s[:i + bunch], size, weight)))
            t += pace * len(piece)
        moves = [(0, (x, 0), LIN), *[(a, (b, 0), HOLD) for a, b in stops], (gone + 0.25, (x, 0), HOLD)]
        return out, stops[-1][0], moves

    # ---- the file

    def render(self) -> str:
        return self.file(self.w, self.h, self.says, "".join(self.defs.values()), "".join(self.body))

    def both(self, dark: "Scene") -> str:
        """One file with both themes, for phones. It follows the page it is on, or in
        Safari the system. The sheet below has the colour of a GitHub page, so it only
        shows, and keeps everything legible, where the two are not the same."""
        defs, parts = {}, []
        for scene, name in ((self, "lt"), (dark, "dk")):
            body = "".join(scene.body)
            for key, text in scene.defs.items():
                if defs.setdefault(key, text) == text:
                    continue
                for tag in re.findall(r'id="([^"]+)"', text):
                    text, body = (s.replace(f'id="{tag}"', f'id="{tag}-k"').replace(f"#{tag})", f"#{tag}-k)").replace(f'"#{tag}"', f'"#{tag}-k"') for s in (text, body))
                defs[key + "-k"] = text
            parts.append(f'<g class="{name}">{scene.rect(0, 0, scene.w, scene.h, 18, scene.c["page"])}{body}</g>')
        self.frames.update(dark.frames)
        for font, chars in dark.glyphs.items():
            self.glyphs.setdefault(font, set()).update(chars)
        return self.file(self.w, self.h, self.says, "".join(defs.values()), "".join(parts), ".dk{display:none}@media(prefers-color-scheme:dark){.lt{display:none}.dk{display:inline}}")

    def file(self, w: int, h: int, says: str, defs: str, body: str, more: str = "") -> str:
        faces = ""
        for (family, weight), chars in sorted(self.glyphs.items()):
            code = {"sans": "Ag", "mono": "Am", "cjk": "Ac"}[family]
            faces += (f"@font-face{{font-family:{code};font-weight:{weight};src:url(data:font/woff2;base64,"
                      f"{subset(family, weight, ''.join(sorted(chars)))}) format('woff2')}}")
        weights = sorted({w for _, w in self.glyphs})
        fonts = "".join(
            f".s{w // 100}{{font-family:Ag,Ac,-apple-system,'Segoe UI','PingFang SC','Microsoft YaHei',sans-serif;font-weight:{w}}}"
            f".m{w // 100}{{font-family:Am,Ac,ui-monospace,Menlo,Consolas,monospace;font-weight:{w}}}" for w in weights)
        moving = "".join(f"@keyframes {name}{{{text}}}" for name, text in self.frames.items())
        style = (faces + fonts + "text{white-space:pre}" + f"[style]{{animation-duration:{n(self.dur)}s;animation-iteration-count:infinite;animation-timing-function:linear}}"
                 + moving + "@media (prefers-reduced-motion:reduce){[style]{animation:none!important}}" + more)
        says = says.replace("&", "&amp;").replace("<", "&lt;").replace('"', "&quot;")
        return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {w} {h}" width="{w}" height="{h}" role="img" aria-label="{says}">'
                f"<style>{style}</style><defs>{defs}</defs>{body}</svg>\n")


class Wire:
    """A cubic curve with its length."""

    def __init__(self, *points: tuple[float, float]):
        self.points = points
        p = [f"{n(x)} {n(y)}" for x, y in points]
        self.d = f"M{p[0]}" + "".join(f"C{p[i]} {p[i + 1]} {p[i + 2]}" for i in range(1, len(p), 3))
        self.length = 0.0
        last = points[0]
        for i in range(1, len(points), 3):
            p0, p1, p2, p3 = points[i - 1], points[i], points[i + 1], points[i + 2]
            for k in range(1, 65):
                t = k / 64
                at = tuple((1 - t) ** 3 * a + 3 * (1 - t) ** 2 * t * b + 3 * (1 - t) * t * t * c + t**3 * d for a, b, c, d in zip(p0, p1, p2, p3))
                self.length += math.dist(last, at)
                last = at

    @classmethod
    def across(cls, x0, y0, x1, y1, bend=0.5) -> "Wire":
        d = (x1 - x0) * bend
        return cls((x0, y0), (x0 + d, y0), (x1 - d, y1), (x1, y1))

    @classmethod
    def down(cls, x0, y0, x1, y1, bend=0.55) -> "Wire":
        d = (y1 - y0) * bend
        return cls((x0, y0), (x0, y0 + d), (x1, y1 - d), (x1, y1))

    @classmethod
    def bend(cls, *corners: tuple[float, float], r=12.0) -> "Wire":
        """Straight runs with round corners."""
        points = [corners[0]]

        def straight(to):
            a = points[-1]
            points.extend([tuple(p + (q - p) * k for p, q in zip(a, to)) for k in (1 / 3, 2 / 3)] + [to])

        for before, corner, after in zip(corners, corners[1:], corners[2:]):
            into = tuple(q + (p - q) * min(1, r / math.dist(before, corner)) for p, q in zip(before, corner))
            out = tuple(q + (p - q) * min(1, r / math.dist(after, corner)) for p, q in zip(after, corner))
            straight(into)
            points.extend([tuple(p + (q - p) * 0.55 for p, q in zip(into, corner)), tuple(p + (q - p) * 0.55 for p, q in zip(out, corner)), out])
        straight(corners[-1])
        return cls(*points)
