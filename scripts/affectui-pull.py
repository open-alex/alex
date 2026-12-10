#!/usr/bin/env python3
"""Pull clean React components from the affectUI registry into web/src/components/affect/.

Usage:
  python3 scripts/affectui-pull.py agent-trail approval-card running-now
  python3 scripts/affectui-pull.py --verify-headers

Authentication:
  Reads token from $AFFECTUI_TOKEN or ~/.config/affectui/token (never committed).
  Prepends and verifies the official affectUI Pro / MIT license header required by
  https://www.affectui.com/license for public open-source application repositories.
"""

from __future__ import annotations

import argparse
import json
import os
import pathlib
import sys
import urllib.error
import urllib.request

REGISTRY_BASE = "https://www.affectui.com/r"
PRO_HEADER = (
    "/* affectUI Pro – licensed under https://www.affectui.com/license, "
    "not under this project's open-source license. Don't copy it out of this project. */\n"
)
MIT_HEADER = (
    "/* affectUI (MIT) – https://www.affectui.com, MIT License, "
    "Copyright (c) 2026 Florian Höller (adfects); "
    "full text: https://github.com/flohoeller/affectui/blob/main/LICENSE */\n"
)
PRO_HEADER_MARKER = "affectUI Pro – licensed under https://www.affectui.com/license"
MIT_HEADER_MARKER = "affectUI (MIT) – https://www.affectui.com"
DEFAULT_OUT_DIR = pathlib.Path(__file__).resolve().parent.parent / "web" / "src" / "components" / "affect"


def load_token() -> str:
    env_tok = os.environ.get("AFFECTUI_TOKEN", "").strip()
    if env_tok:
        return env_tok
    token_path = pathlib.Path.home() / ".config" / "affectui" / "token"
    if token_path.is_file():
        tok = token_path.read_text(encoding="utf-8").strip()
        if tok:
            return tok
    raise SystemExit("Missing affectUI token: set AFFECTUI_TOKEN or create ~/.config/affectui/token")


def pascal_name(slug: str) -> str:
    return "".join(part.capitalize() for part in slug.split("-") if part)


def is_free_mit_item(url: str) -> bool:
    """Return True if the registry item is publicly accessible without a Pro token."""
    req = urllib.request.Request(url, headers={"User-Agent": "alex-affectui-pull/1.0"})
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            return resp.status == 200
    except urllib.error.HTTPError:
        return False


def ensure_header(content: str, license_kind: str) -> str:
    head = content[:600]
    if PRO_HEADER_MARKER in head or MIT_HEADER_MARKER in head:
        return content
    header = MIT_HEADER if license_kind == "mit" else PRO_HEADER
    return header + content


def pull_slug(slug: str, token: str, out_dir: pathlib.Path, style: str, license_mode: str) -> list[pathlib.Path]:
    suffix = f"-{style}.json" if style else ".json"
    url = f"{REGISTRY_BASE}/{slug}{suffix}"
    if license_mode == "auto":
        license_kind = "mit" if is_free_mit_item(url) else "pro"
    else:
        license_kind = license_mode

    req = urllib.request.Request(
        url,
        headers={
            "Authorization": f"Bearer {token}",
            "User-Agent": "alex-affectui-pull/1.0",
        },
    )
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            payload = json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as exc:
        raise SystemExit(f"Failed to fetch {url}: HTTP {exc.code}") from exc

    files = payload.get("files") or []
    if not files:
        raise SystemExit(f"Registry item {slug!r} returned no files")

    out_dir.mkdir(parents=True, exist_ok=True)
    written: list[pathlib.Path] = []
    for idx, entry in enumerate(files):
        content = entry.get("content", "")
        if not content:
            continue
        content = ensure_header(content, license_kind)
        if len(files) == 1:
            filename = f"{pascal_name(slug)}.tsx"
        else:
            raw_path = entry.get("path") or f"{pascal_name(slug)}_{idx}.tsx"
            filename = pathlib.Path(raw_path).name
        dest = out_dir / filename
        dest.write_text(content, encoding="utf-8")
        written.append(dest)
    return written


def verify_headers(out_dir: pathlib.Path) -> int:
    if not out_dir.exists():
        return 0
    bad: list[str] = []
    for path in sorted(out_dir.glob("*.tsx")):
        head = path.read_text(encoding="utf-8")[:600]
        if PRO_HEADER_MARKER not in head and MIT_HEADER_MARKER not in head:
            bad.append(str(path))
    if bad:
        print("Missing official affectUI license header in:", file=sys.stderr)
        for item in bad:
            print(f"  - {item}", file=sys.stderr)
        return 1
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description="Pull affectUI components into Alex.")
    parser.add_argument("slugs", nargs="*", help="affectUI registry slugs (e.g. agent-trail approval-card)")
    parser.add_argument("--style", default="clean", help="Registry variant suffix (default: clean)")
    parser.add_argument("--license", choices=["auto", "pro", "mit"], default="auto")
    parser.add_argument("--out-dir", type=pathlib.Path, default=DEFAULT_OUT_DIR)
    parser.add_argument("--verify-headers", action="store_true", help="Verify all files in out-dir keep official license headers")
    args = parser.parse_args()

    if args.verify_headers:
        return verify_headers(args.out_dir)

    if not args.slugs:
        parser.error("Provide at least one slug or --verify-headers")

    token = load_token()
    for slug in args.slugs:
        paths = pull_slug(slug, token, args.out_dir, args.style, args.license)
        for p in paths:
            print(f"wrote {p} ({p.stat().st_size / 1024:.1f} KB)")
    return verify_headers(args.out_dir)


if __name__ == "__main__":
    raise SystemExit(main())
