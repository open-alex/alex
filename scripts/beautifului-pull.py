#!/usr/bin/env python3
"""Maintainer helper: fetch Beautiful UI (https://www.beautifului.dev) registry items into web/src/."""
import json
import pathlib
import sys
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parent.parent
COMP_OUT = ROOT / "web/src/components/beautifui"
STYLE_OUT = ROOT / "web/src/styles"


def pull(name: str) -> None:
    url = f"https://www.beautifului.dev/r/{name}.json"
    with urllib.request.urlopen(url, timeout=20) as r:
        item = json.load(r)
    for f in item.get("files", []):
        content = f["content"]
        fname = pathlib.Path(f["path"]).name
        if fname.endswith(".css") and name == "foundation":
            STYLE_OUT.mkdir(parents=True, exist_ok=True)
            dest = STYLE_OUT / "beautifui-foundation.css"
        else:
            COMP_OUT.mkdir(parents=True, exist_ok=True)
            dest = COMP_OUT / fname
        dest.write_text(content, encoding="utf-8")
        print(f"beautifului: {name} -> {dest.relative_to(ROOT)}")


def main() -> None:
    if len(sys.argv) < 2:
        sys.exit("Usage: python3 scripts/beautifului-pull.py foundation entity-chip value-pill ...")
    for name in sys.argv[1:]:
        pull(name)


if __name__ == "__main__":
    main()
