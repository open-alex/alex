#!/usr/bin/env python3
"""开发分支快速上线：定向检查，通过就试装并切换。用法见 docs/release.md 的「快速上线」。

  ship.py --site 登记文件 [--interrupt]

有事在跑时只重启 Hub，任务不打断，节点和在忙的设备空闲后再换；--interrupt 则连节点一起换。

按正式站现在的提交以来的改动选用例。不跑完整回归，也不等 GitHub，那些在合入 main 时跑。
"""
import argparse
import os
import subprocess
import sys

import release


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--site", required=True)
    parser.add_argument("--interrupt", action="store_true", help="打断正式站上还在跑的事")
    args = parser.parse_args()
    dirty = subprocess.run(["git", "status", "--porcelain"], cwd=release.REPO, capture_output=True, text=True, check=True).stdout
    release.require(not dirty.strip(), "有没提交的改动，先提交再上线")
    live = release.commit_of(release.load_site(args.site).program)
    print(f"正式站是 {live[:8]}，按它以来的改动做定向检查。", flush=True)
    evidence = ""
    with subprocess.Popen([sys.executable, "tests/ux/fast.py", "--since", live], cwd=release.REPO, stdout=subprocess.PIPE, text=True,
                          env={**os.environ, "ALEX_KEEP_TEST_BUILD": "1"}) as checks:
        for line in checks.stdout:
            print(line, end="", flush=True)
            if line.startswith("定向检查结果 "):
                evidence = line.split(" ", 1)[1].strip()
    release.require(checks.returncode == 0 and evidence, "定向检查没有通过，没有上线。")
    command = [sys.executable, "-u", "scripts/release.py", "--site", args.site, "--evidence", evidence, "--quick", "apply"]
    return subprocess.call(command + ["--interrupt" if args.interrupt else "--keep-tasks"], cwd=release.REPO)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except release.Stop as error:
        sys.exit(str(error))
