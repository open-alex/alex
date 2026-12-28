"""Replay failed Linux Go roots in a fresh offline container, never as a release."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import time

from fast import HERE, MODULE, ROOT, go_names, linux_failures


def selection(source):
    folder = source / "linux" if (source / "linux").is_dir() else source
    if folder.is_symlink() or any((folder / name).is_symlink() for name in ("result.json", "gates.json", "go-events.jsonl")):
        raise ValueError("Linux 回执不能是符号链接")
    packages, pending = linux_failures(folder)
    if not packages or not pending:
        raise ValueError("没有可复验的 Linux Go 失败用例，请核对原 Linux 结果")
    commit = json.loads((folder / "result.json").read_text())["commit"]
    gates = json.loads((folder / "gates.json").read_text())
    if not re.fullmatch(r"[0-9a-f]{40}(?:-dirty)?", commit) or gates.get("scope") != "offline":
        raise ValueError("缺失完整 Linux 回归的提交或范围")
    # The failed root can contain passing siblings too. Never silently drop
    # those, or count a parent pass as proof that a failed descendant ran.
    roots = {(pkg, name.partition("/")[0]) for pkg, name in go_names(packages)}
    required, failed = {}, []
    with (folder / "go-events.jsonl").open() as events:
        for line in events:
            row = json.loads(line)
            action, pkg, name = row["Action"], row["Package"], row.get("Test", "")
            if action not in ("pass", "skip", "fail"):
                raise ValueError("原回执包含非终态事件")
            if action == "fail":
                failed.append(name or pkg)
            if (pkg, name.partition("/")[0]) in roots:
                if (pkg, name) in required:
                    raise ValueError("原 Linux 回执中同一用例重复结束")
                required[pkg, name] = action
    if sorted(failed) != sorted(gates["failed"]) or any(required.get(root) != "fail" for root in roots):
        raise ValueError("原 Linux 父项与失败清单不符")
    return {
        "scope": "selected-linux", "source": str(folder), "source_commit": commit,
        "binary_pending": pending["binary"] != "passed",
        "go": {p: sorted(name for pkg, name in required if pkg == MODULE + p[1:]) for p in sorted(packages)},
    }


def git(*args):
    return subprocess.check_output(["git", *args], cwd=ROOT)


def snapshot(dest, source):
    """Copy tracked and unignored worktree inputs, never the .git or evidence trees."""
    before = git("rev-parse", "HEAD").decode().strip()
    paths = git("ls-files", "--cached", "--others", "--exclude-standard", "-z")
    digest = hashlib.sha256()
    for path in sorted(set(filter(None, os.fsdecode(paths).split("\0")))):
        src = ROOT / path
        if src.is_relative_to(source) or src.is_relative_to(ROOT / ".alex-test"):
            continue
        if src.is_symlink() or src.resolve() != src:
            raise ValueError(f"快照不接收符号链接：{path}")
        if not src.exists():  # a tracked deletion
            continue
        if not src.is_file():
            raise ValueError(f"快照中不是普通文件：{path}")
        target = dest / path
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy(src, target)
        digest.update(os.fsencode(path) + b"\0" + str(target.stat().st_mode).encode() + b"\0")
        digest.update(hashlib.sha256(target.read_bytes()).digest())
    if git("rev-parse", "HEAD").decode().strip() != before:
        raise ValueError("生成快照时提交发生变化")
    return before + ("-dirty" if git("status", "--porcelain") else ""), digest.hexdigest()


# Only top-level Go identifiers go into -run. The container has no write
# access to receipts. The host checks both the event stream and exit codes.
BOOT = r"""
useradd -m runner
cp -r /src /work
chown -R runner /work
cd /work
exec setpriv --reuid=runner --regid=runner --clear-groups env -i \
 HOME=/home/runner USER=runner PATH=/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin \
 CI=true GOMAXPROCS="$1" GOCACHE=/cache GOPATH=/home/runner/go \
 GOPROXY=file:///downloads GOSUMDB=off GOVCS='*:off' GOTOOLCHAIN=local \
 python3 -u -c "$2" "$3"
"""

RUNNER = r"""
import json, subprocess, sys
status = 0
for pkg, names in json.loads(sys.argv[1]).items():
    match = "^(" + "|".join(names) + ")$"
    code = subprocess.call(["go", "test", "-mod=readonly", "-race", "-count=1", "-timeout=30m", "-json", "-run", match, pkg])
    print(json.dumps({"Action": "go-exit", "Package": pkg, "Exit": code}), flush=True)
    if code:
        status = 1
sys.exit(status)
"""


def audit(out, plan, codes):
    expected = go_names(plan["go"])
    roots = {key for key in expected if "/" not in key[1]}
    packages = {key[0] for key in roots}
    started, ended, rejects = set(), set(), set()
    with (out / "go.log").open() as stream, (out / "go-events.jsonl").open("x") as events:
        for line in stream:
            row = json.loads(line)
            action, pkg, name = row["Action"], row.get("Package"), row.get("Test", "")
            if action == "go-exit":
                if pkg not in plan["go"] or pkg in codes or type(row["Exit"]) is not int:
                    raise ValueError("Go 退出记录错包或重复")
                codes[pkg] = row["Exit"]
                continue
            if action == "build-fail":
                raise ValueError("Go 编译失败")
            if action not in ("start", "run", "pass", "fail", "skip"):
                continue
            key = (pkg, name)
            if pkg not in packages or (name and (pkg, name.partition("/")[0]) not in roots):
                raise ValueError("执行了计划之外的 Go 包或顶层用例")
            if action in ("start", "run"):
                if key in started or (action == "start") != (name == ""):
                    raise ValueError("Go 启动事件无效或重复")
                started.add(key)
                continue
            if key not in started or key in ended:
                raise ValueError("Go 用例没有启动或重复结束")
            ended.add(key)
            print(json.dumps({"Action": action, "Package": pkg, "Test": name}, ensure_ascii=False), file=events)
            if action != "pass":
                rejects.add(key)
    missing = (expected | started | {(pkg, "") for pkg in packages}) - ended
    if missing or rejects or codes != dict.fromkeys(plan["go"], 0):
        raise ValueError(f"Go 回执不完整或有失败，缺失 {len(missing)}，失败或跳过 {len(rejects)}，请核对 go.log")
    return len(ended) - len(packages)


def execute(source, out, plan, timing):
    image = plan["image"]
    if (not shutil.which("container") or subprocess.call(["container", "system", "status"], stdout=subprocess.DEVNULL)
            or subprocess.call(["container", "image", "inspect", image], stdout=subprocess.DEVNULL)):
        print(f"Linux 未运行，请核对已启动的 container 服务及本机 {image} 镜像")
        return 3
    env = dict(os.environ, GOPROXY="off", GOTOOLCHAIN="local", GOSUMDB="off")
    modules = subprocess.check_output(["go", "env", "GOMODCACHE"], cwd=ROOT, env=env, text=True).strip()
    downloads = Path(modules) / "cache/download"
    if not downloads.is_absolute() or not downloads.is_dir():
        print("Linux 未运行，缺少本机 Go 模块缓存")
        return 3
    cache = Path(os.environ.get("ALEX_LINUX_CACHE") or Path.home() / "Library/Caches/alex-linux-go").resolve()
    if any(cache.is_relative_to(p) or p.is_relative_to(cache) for p in (ROOT, source, downloads)):
        raise ValueError("构建缓存不能与源码、回执或依赖缓存重叠")
    cache.mkdir(parents=True, exist_ok=True)
    cpus = max(2, min(5, ((os.cpu_count() or 1) + 2) // 3))
    roots = {pkg: [name for name in names if "/" not in name] for pkg, names in plan["go"].items()}
    with tempfile.TemporaryDirectory(prefix="alex-linux-retry-") as tmp:
        src = Path(tmp) / "src"
        plan["commit"], plan["snapshot_sha256"] = snapshot(src, source)
        (out / "plan.json").write_text(json.dumps(plan, ensure_ascii=False, indent=2))
        name = "alex-" + out.name
        args = ["container", "run", "--rm", "--name", name, "--network", "none", "--no-dns", "--progress", "none",
                "-c", str(cpus), "-m", "8G", "-v", f"{src}:/src:ro", "-v", f"{downloads}:/downloads:ro", "-v", f"{cache}:/cache",
                image, "bash", "-ec", BOOT, "retry", str(cpus), RUNNER, json.dumps(roots)]
        with (out / "go.log").open("xb") as log, (out / "container.log").open("xb") as diagnostics:
            timing["container_exit"] = subprocess.call(args, stdout=log, stderr=diagnostics)
    timing["packages"] = {}
    timing["passed"] = audit(out, plan, timing["packages"])
    if timing["container_exit"] != 0:
        raise ValueError(f"容器退出码 {timing['container_exit']}，请核对 container.log")
    if plan["binary_pending"]:
        print("原 Linux 发布程序或离线评测仍需单独核验")
        return 3
    print(f"Linux 定向复验通过，共 {timing['passed']} 个父项及子项，不替代整轮验收")
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path)
    source = parser.parse_args().source.resolve()
    for key in (HERE / "offline-vars.txt").read_text().split():
        os.environ.pop(key, None)
    base = ROOT / ".alex-test"
    failures = (OSError, ValueError, KeyError, TypeError, AttributeError, subprocess.CalledProcessError)
    try:
        if base.is_symlink() or base.resolve().is_relative_to(source):
            raise ValueError("定向回执必须独立于原回归目录")
        plan = selection(source)
        version = re.search(r"^go ([0-9.]+)$", (ROOT / "go.mod").read_text(), re.M)
        plan["image"] = "golang:" + version[1] + "-trixie"
        base.mkdir(exist_ok=True)
        out = Path(tempfile.mkdtemp(prefix="fast-linux-", dir=base))
    except failures as err:
        parser.error(f"无法安全复验 Linux：{err}")
    print("Linux 定向复验，不作发布证据", out, flush=True)
    for pkg, names in plan["go"].items():
        print(pkg, " ".join(name for name in names if "/" not in name), flush=True)
    (out / "plan.json").write_text(json.dumps(plan, ensure_ascii=False, indent=2))
    timing = {}
    began = time.monotonic()
    try:
        status = execute(source, out, plan, timing)
    except failures as err:
        print("Linux 定向复验失败", err)
        status = 1
    timing.update(exit=status, seconds=round(time.monotonic() - began, 3))
    (out / "timings.json").write_text(json.dumps(timing, indent=2))
    print("Linux 定向复验结果", out)
    return status


if __name__ == "__main__":
    raise SystemExit(main())
