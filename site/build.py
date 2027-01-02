"""Builds the website: one page in two languages, no dependencies.

Run: python3 site/build.py [directory]   (default: site/out)
Text that differs is written as [[English||中文]] in page.html, so both stay side by side.
"""

import re
import shutil
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
PICTURES = HERE.parent / "docs/readme"
PAIR = re.compile(r"\[\[(.*?)\|\|(.*?)\]\]", re.S)


def main(out: Path) -> None:
    if out.exists():
        shutil.rmtree(out)
    shutil.copytree(HERE / "assets", out / "assets")
    page, used = (HERE / "page.html").read_text(), set()
    for number, where in ((1, out), (2, out / "zh")):
        text = PAIR.sub(lambda m: m.group(number), page)
        if "[[" in text or "||" in text:
            raise SystemExit("a pair of texts is not closed in page.html")
        where.mkdir(exist_ok=True)
        (where / "index.html").write_text(text)
        used |= set(re.findall(r'img/([\w.-]+)"', text))
    (out / "img").mkdir()
    for name in sorted(used):
        if name.endswith(".svg") and "-phone." in name:  # these follow the system, but the page is always dark
            text = (PICTURES / name).read_text()
            if (dark := "@media(prefers-color-scheme:dark){") not in text:
                raise SystemExit(f"{name}: no dark half")
            (out / "img" / name).write_text(text.replace(dark, "@media all{"))
        else:
            shutil.copy(PICTURES / name, out / "img" / name)
    (out / ".nojekyll").touch()
    print(f"{out}: 2 pages, {len(used)} pictures, {sum(f.stat().st_size for f in out.rglob('*') if f.is_file()) / 1024:.0f} KB")


if __name__ == "__main__":
    main(Path(sys.argv[1]) if len(sys.argv) > 1 else HERE / "out")
