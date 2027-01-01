#!/usr/bin/env python3
"""开发分支快速上线：定向检查，通过就试装并切换。用法见 docs/release.md 的「快速上线」。

  ship.py --site 登记文件 [--interrupt] [--pages-later "本人点名的原话"]

有事在跑时只重启 Hub，任务不打断，节点和在忙的设备空闲后再换；--interrupt 则连节点一起换。

按正式站现在的提交以来的改动选用例。不跑完整回归，也不等 GitHub，那些在合入 main 时跑。
没通过的单独复跑一次，页面用例逐个跑、超时放宽到三倍，免得机器忙被当成改坏了；
这次过了就照常上线，名字写在以“偶发”开头的行里。

--pages-later 只在本人点名某个改动先上时用：页面只跑核心的几组，其余上线后补。服务端用例、结构检查、
构建和试装一样不少。换好以后打印一行 PAGES_LATER，写着提交和欠的页面文件，由队列补跑。
"""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys

import release


def check(*selection, **extra):
    """跑一遍定向检查，返回退出码和证据目录。"""
    evidence = ""
    with subprocess.Popen([sys.executable, "tests/ux/fast.py", *selection], cwd=release.REPO, stdout=subprocess.PIPE, text=True,
                          env={**os.environ, "ALEX_KEEP_TEST_BUILD": "1", **extra}) as checks:
        for line in checks.stdout:
            print(line, end="", flush=True)
            if line.startswith("定向检查结果 "):
                evidence = line.split(" ", 1)[1].strip()
    return checks.returncode, evidence


def failed_names(evidence):
    names = []
    pages = evidence / "selected/flows.json"
    if pages.is_file():
        names += [f'{row["file"]} › {row.get("title", row["id"])}' for row in json.loads(pages.read_text())["failed"]]
    events = evidence / "go-events.jsonl"
    if events.is_file():
        rows = map(json.loads, events.read_text().splitlines())
        names += sorted({f'{row["Package"].rsplit("/", 1)[-1]} {row["Test"]}' for row in rows if row["Action"] == "fail" and row.get("Test")})
    return names


def complete(again, first):
    """复跑的目录只有复跑到的东西：同一提交的程序、其他平台的程序和没重跑的页面结果从第一轮带过去。"""
    for name in ("alex", "build.log", "releases", "selected"):
        source, target = first / name, again / name
        if source.exists() and not target.exists():
            (shutil.copytree if source.is_dir() else shutil.copy2)(source, target)


def checked(live, pages_later=False):
    """证据目录，和推迟到上线以后的页面文件。"""
    code, evidence = check("--since", live, *["--pages-later"] * pages_later)
    # 复跑的目录只记复跑到的，推迟了哪些只有第一轮知道。
    later = json.loads((Path(evidence) / "plan.json").read_text()).get("pages_later", []) if evidence else []
    if code == 1 and evidence:
        first = Path(evidence)
        names = failed_names(first)
        print("有没通过的，单独复跑一次。", flush=True)
        code, evidence = check("--failed-from", str(first), ALEX_UX_PATIENT="1")
        if code == 0 and evidence:
            complete(Path(evidence), first)
            for name in names or [f"没认出名字，见 {first}"]:
                print(f"偶发（单独复跑通过）：{name}", flush=True)
    release.require(code == 0 and evidence, "定向检查没有通过，没有上线。")
    return evidence, later


def owed(program, commit, later):
    """换上了就欠着这些页面。后面别的设备没更新成也一样欠，所以看站上是哪个提交，不看退出码。"""
    if later and release.commit_of(program) == commit:
        print("PAGES_LATER " + json.dumps({"commit": commit, "specs": later}), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--site", required=True)
    parser.add_argument("--interrupt", action="store_true", help="打断正式站上还在跑的事")
    parser.add_argument("--pages-later", metavar="原话", help="本人点名先上时他说的话，只用来确认有人点名，不写进日志")
    args = parser.parse_args()
    if args.pages_later is not None:
        release.require(args.pages_later.strip(), "--pages-later 要写本人点名先上的原话，空着不算。没有点名就照常 make ship")
        for name in ("PAGES_LATER", "MAKEFLAGS", "MAKEOVERRIDES", "MFLAGS"):  # make 会经它们把原话传给每个子进程
            os.environ.pop(name, None)
        print("本人点名先上：页面只跑核心的几组，其余上线后补。", flush=True)
    dirty = subprocess.run(["git", "status", "--porcelain"], cwd=release.REPO, capture_output=True, text=True, check=True).stdout
    release.require(not dirty.strip(), "有没提交的改动，先提交再上线")
    program = release.load_site(args.site).program
    live = release.commit_of(program)
    print(f"正式站是 {live[:8]}，按它以来的改动做定向检查。", flush=True)
    evidence, later = checked(live, args.pages_later is not None)
    command = [sys.executable, "-u", "scripts/release.py", "--site", args.site, "--evidence", evidence, "--quick", "apply"]
    code = subprocess.call(command + ["--interrupt" if args.interrupt else "--keep-tasks"], cwd=release.REPO)
    owed(program, release.commit_of(Path(evidence) / "alex"), later)
    return code


if __name__ == "__main__":
    try:
        sys.exit(main())
    except release.Stop as error:
        sys.exit(str(error))
