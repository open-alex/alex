"""Recheck the failed IDs on the original second Mac, outside release evidence."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import tempfile
import time

from fast import HERE, ROOT, copy_browser_sources, run, saved_candidate


def require(ok, message):
    if not ok:
        raise ValueError(message)


def stamp(log, remote=False):
    require(log.is_file() and not log.is_symlink(), f"缺失构建记录 {log}")
    # mbp.sh emits the host, Node and Go versions immediately before the
    # executable identity. Retain only a fingerprint of the host in the plan.
    header = r"([^\n]+)\nv\d+\.[^\n]+\ngo version [^\n]+\n" if remote else "()"
    path = r"\.\./bin/alex" if remote else "bin/alex"
    matches = re.findall("^" + header + r"alex ([\d.]+) \(protocol=(\d+), commit=([0-9a-f]{40}(?:-dirty)?)\)\n"
                         r"([0-9a-f]{64})  " + path + "$", log.read_text(), re.M)
    require(len(matches) == 1, f"无法唯一核对程序版本和摘要 {log}")
    host, version, protocol, commit, digest = matches[0]
    return {"version": version, "protocol": protocol, "commit": commit, "sha256": digest}, hashlib.sha256(host.encode()).hexdigest()


def receipt(path, scope):
    require(path.is_file() and not path.is_symlink(), f"缺失 MBP 用例回执 {path}")
    flow = json.loads(path.read_text())
    tests = flow["tests"]
    require(flow["scope"] == scope and flow["missing"] == flow["known"] == [] and isinstance(tests, list) and tests,
            "MBP 回执为空、范围不符或有未解决的缺项")
    seen, failed = {}, []
    for row in tests:
        key, name = row["id"], row["file"]
        require(re.fullmatch("[a-f0-9]{20}-[a-f0-9]{20}", key) and key not in seen and
                re.fullmatch(r"(?:(?:域名|有量) )?[a-zA-Z0-9_-]+\.spec\.js", name) and
                isinstance(row["attempts"], list) and row["known"] == [], "MBP 用例 ID、入口或执行记录无效")
        seen[key] = name
        if row["attempts"] != ["passed"]:
            failed.append(row)
    require(flow["failed"] == failed, "MBP 失败清单与实际执行记录不符")
    return seen, {row["id"]: row["file"] for row in failed}


def selection(source):
    require(not (source / "mbp").is_symlink(), "原回执不能是符号链接")
    original, _ = stamp(source / "build.log")
    remote, peer = stamp(source / "mbp.log", True)
    require(original == remote, "原双机提交或程序摘要不符")
    _, failed = receipt(source / "mbp/flows.json", "full")
    require(failed, "原 MBP 没有待复验的失败项")
    specs = sorted({name.split(" ")[-1] for name in failed.values()})
    require(all((HERE / f).is_file() and not (HERE / f).is_symlink() for f in specs), "原 MBP 用例已移除")
    return {"scope": "selected-mbp", "failed_from": str(source), "original": original,
            "host_sha256": peer, "specs": specs, "id_files": failed}


def execute(folder, out, plan, source, reuse, times):
    log = out / "build.log"
    binary = saved_candidate(reuse or source, out)
    if binary:
        log.write_bytes(((reuse or source) / "build.log").read_bytes())
        (folder / "bin").mkdir()
        shutil.copy(binary, folder / "bin/alex")
    else:
        require(not reuse, "指定的复用程序与当前干净提交或摘要不符")
        require(run(["bash", HERE / "build.sh", folder], log) == 0, "构建失败")
        if os.environ.get("ALEX_KEEP_TEST_BUILD") == "1":
            shutil.copy(folder / "bin/alex", out / "alex")
    candidate, _ = stamp(log)
    head = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True, cwd=ROOT).strip()
    require(candidate["commit"] in (head, head + "-dirty") and
            candidate["sha256"] == hashlib.sha256((folder / "bin/alex").read_bytes()).hexdigest(),
            "当前提交或程序摘要不符")
    plan.update(candidate=candidate, binary="retained" if binary else "rebuild")
    (out / "plan.json").write_text(json.dumps(plan, ensure_ascii=False, indent=2))

    ux = folder / "ux"
    copy_browser_sources(ux)
    shutil.copyfile(HERE / "offline-vars.txt", ux / "offline-vars.txt")
    require(run(["npm", "ci", "--prefer-offline", "--no-audit", "--no-fund"], out / "npm.log", ux) == 0,
            "无法准备锁定的 Playwright 依赖")
    ids, tag = sorted(plan["id_files"]), secrets.token_hex(16)
    # These inputs travel in the private snapshot, never in an SSH command.
    (ux / "retry-host").write_text(plan["host_sha256"])
    (ux / "retry-binary").write_text(candidate["sha256"] + "  bin/alex\n")
    (ux / "retry-files").write_text(" ".join(plan["specs"]))
    (ux / "retry-match").write_text("/(" + "|".join(map(re.escape, plan["specs"])) + ")$")
    (ux / "retry-ids").write_text(json.dumps(ids))
    (ux / "retry.json").write_text(json.dumps({"status": "failed", "failedTests": ids}))
    (ux / "retry-tag").write_text(tag)
    results = out / "mbp"
    with (out / "mbp.log").open("x") as log:
        times["remote_exit"] = subprocess.call(["bash", HERE / "mbp.sh", results, "--retry"], cwd=folder,
                                              stdin=subprocess.DEVNULL, stdout=log, stderr=subprocess.STDOUT)
    require(times["remote_exit"] == 0, "MBP 执行或回传失败，请核对 mbp.log")
    observed, peer = stamp(out / "mbp.log", True)
    require(peer == plan["host_sha256"] and observed == candidate and (results / "retry-tag").read_text() == tag,
            "MBP 主机、程序或本次执行标识不符")
    actual, failed = receipt(results / "flows.json", "selected")
    require(actual == plan["id_files"] and not failed, "MBP 实际 ID 或入口与计划不符，或未全部一次通过")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path)
    parser.add_argument("--reuse-from", type=Path)
    args = parser.parse_args()
    for key in (HERE / "offline-vars.txt").read_text().split():
        os.environ.pop(key, None)
    source, base = args.source.resolve(), ROOT / ".alex-test"
    errors = (ValueError, TypeError, KeyError, OSError, subprocess.SubprocessError)
    try:
        require(not base.is_symlink() and not base.resolve().is_relative_to(source), "不能写入原回归目录")
        plan = selection(source)
        base.mkdir(exist_ok=True)
        out = Path(tempfile.mkdtemp(prefix="fast-mbp-", dir=base))
    except errors as err:
        parser.error(f"无法安全复验 MBP：{err}")
    print(f"仅在原 MBP 复验 {len(plan['id_files'])} 项，不作发布证据", out, flush=True)
    (out / "plan.json").write_text(json.dumps(plan, ensure_ascii=False, indent=2))
    times, began = {}, time.monotonic()
    try:
        with tempfile.TemporaryDirectory(prefix="alex-mbp-retry-") as scratch:
            execute(Path(scratch), out, plan, source, args.reuse_from.resolve() if args.reuse_from else None, times)
    except errors as err:
        print("UX_MISSING MBP 复验未通过", err)
        status = 1
    else:
        status = 0
        print("MBP 定向复验通过，不替代双机整轮验收")
    times.update(exit=status, seconds=round(time.monotonic() - began, 3))
    (out / "timings.json").write_text(json.dumps(times, indent=2))
    print("MBP 定向复验结果", out)
    return status


if __name__ == "__main__":
    raise SystemExit(main())
