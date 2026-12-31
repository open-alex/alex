#!/usr/bin/env python3
"""列出可以清理的发布快照，只看不删。

  snapshots.py --site 登记文件

每次上线在 records 里留一份切换前的数据。要留的：最近 20 份，每天的最后一份，Hub 记着的那一份，
没有顺利换完的，和记录读不出来的。其余列出来，删不删由人定。
"""
import argparse
import json
from pathlib import Path
import sys

import release

RECENT = 20


def size(folder):
    return sum(file.stat().st_blocks * 512 for file in folder.rglob("*") if file.is_file())


def spare(records, marked):
    """返回 (留下的, 可以清理的)，都从旧到新。没有数据的记录不算，它们不占地方。"""
    kept = sorted((folder for folder in records.iterdir() if (folder / "before.zip").exists() or (folder / "original").exists()), key=lambda folder: folder.name)
    last = {folder.name[:8]: folder for folder in kept}  # 名字以日期和时刻开头
    keep = {*kept[-RECENT:], *last.values(), marked}
    for folder in kept:
        try:
            done = json.loads((folder / "record.json").read_text())["phase"] == "done"
        except (OSError, ValueError, KeyError, TypeError):
            done = False
        if not done:
            keep.add(folder)
    return [folder for folder in kept if folder in keep], [folder for folder in kept if folder not in keep]


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--site", required=True)
    site = release.load_site(parser.parse_args().site)
    marker = site.home / ".last-release-snapshot"
    kept, old = spare(site.records, Path(marker.read_text().strip()).parent if marker.is_file() else None)
    for folder in old:
        print(f"{size(folder) / 1e6:8.0f} MB  {folder}")
    print(f"可以清理 {len(old)} 份，{sum(map(size, old)) / 1e9:.1f} GB；留下 {len(kept)} 份，{sum(map(size, kept)) / 1e9:.1f} GB。只是列出来，没有删任何东西。")
    print("克隆出来的数据库按全量算，和正式库共用的部分删掉也腾不出来。")


if __name__ == "__main__":
    try:
        main()
    except release.Stop as error:
        sys.exit(str(error))
