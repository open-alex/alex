# /// script
# requires-python = ">=3.12"
# dependencies = ["fonttools==4.69.1", "brotli>=1.1", "uharfbuzz==0.57.0"]
# ///
"""Draws the animated pictures of the README. Run: uv run docs/readme/src/build.py [name ...]"""

import base64
import re
import sys
import xml.dom.minidom
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from devices import devices  # noqa: E402
from cloud import cloud  # noqa: E402
from hero import hero  # noqa: E402
from know import know  # noqa: E402
from models import models  # noqa: E402
from plan import plan  # noqa: E402
from route import route  # noqa: E402
from kit import DARK, LIGHT, is_cjk, subset  # noqa: E402
from loop import loop  # noqa: E402
from choose import select  # noqa: E402
from way import way  # noqa: E402

SCENES = {"hero": hero, "cloud": cloud, "way": way, "select": select, "know": know, "route": route, "devices": devices, "models": models, "loop": loop, "plan": plan}
OUT = Path(__file__).resolve().parents[1]


def write(name: str, text: str, seams: list[str]) -> None:
    xml.dom.minidom.parseString(text)  # a browser shows nothing of a file that is not well formed
    (OUT / name).write_text(text)
    print(f"{name:26} {len(text) / 1024:4.0f} KB")
    for seam in seams:
        print("  the loop does not close:", seam)


NIGHT = {"hero", "cloud", "way", "plan"}  # scenes that bring their own background: one file serves both themes


def heads() -> None:
    """The heavy Chinese of the website's headings: only the characters they use."""
    site = OUT.parents[1] / "site"
    page = (site / "page.html").read_text()
    words = re.findall(r"<h[12]>.*?</h[12]>|class=\"cloud\"><b>.*?</b>", page, re.S)
    chars = "".join(sorted({ch for ch in "".join(words) if is_cjk(ch)}))
    (site / "assets/heads.woff2").write_bytes(base64.b64decode(subset("cjk", 900, chars)))
    print(f"heads.woff2: {len(chars)} characters")


def main(names: list[str]) -> None:
    if names == ["heads"]:
        return heads()
    for name in names or SCENES:
        for lang in ("en", "zh"):
            if name in NIGHT:
                for phone in (False, True):
                    scene = SCENES[name](DARK, lang, phone)
                    write(f"{name}{'-phone' if phone else ''}.{lang}.svg", scene.render(), scene.seams)
                continue
            for theme in (LIGHT, DARK):
                scene = SCENES[name](theme, lang)
                write(f"{name}.{lang}.{theme['name']}.svg", scene.render(), scene.seams)
            light, dark = (SCENES[name](theme, lang, phone=True) for theme in (LIGHT, DARK))
            write(f"{name}-phone.{lang}.svg", light.both(dark), light.seams + dark.seams)


if __name__ == "__main__":
    main(sys.argv[1:])
