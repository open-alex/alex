"""Supplementary cross-engine checks in an isolated snapshot."""
import argparse
from collections import Counter
import json
import os
from pathlib import Path
import subprocess
import tempfile

from fast import HERE, ROOT, copy_browser_sources, run, saved_candidate

EXPECTED = {
    "WebKit rereads": 1, "WebKit chat": 1, "WebKit reading": 2, "WebKit work-flow": 5, "WebKit composer-hints": 2,
    "WebKit skin": 2, "WebKit settings": 2, "WebKit restart": 1, "WebKit task-pane": 2,
    "WebKit permission-receipt": 2, "WebKit task-session": 1, "WebKit partial-table": 1, "WebKit-390 words": 1, "WebKit-320 words": 1,
}


def audit(ids):
    expected = {f"{key}.spec.js": n for key, n in EXPECTED.items()}
    if (not isinstance(ids, list) or len(dict(ids)) != len(ids)
            or any(not isinstance(key, str) or not key for key, _ in ids)
            or Counter(file for _, file in ids) != expected):
        raise ValueError("WebKit 项目或用例清单有变化，请核对所有入口")


def check(folder, out, binary):
    ux = folder / "ux"
    copy_browser_sources(ux)
    log = out / "browser.log"
    if run(["npm", "ci", "--prefer-offline", "--no-audit", "--no-fund"], log, ux):
        return 1
    pw = "./node_modules/.bin/playwright"
    if run([pw, "install", "webkit"], log, ux, PLAYWRIGHT_SKIP_BROWSER_GC="1"):
        return 1
    cmd = [pw, "test", "-c", "webkit.config.js"]
    listed = out / "listed.json"
    if run([*cmd, "--list", "--reporter=./browser-inventory.js"], log, ux,
           ALEX_CASE_MANIFEST=str(listed), UX_RESULTS=str(out / "inventory")):
        return 1
    cases = json.loads(listed.read_text())
    audit(cases)
    plan = out / "plan.json"
    plan.write_text(json.dumps({"scope": "webkit", "ids": sorted(dict(cases)),
                                "files": sorted({f.split(" ")[-1] for _, f in cases})}, indent=2))
    status = run(cmd, log, ux, UX_RESULTS=str(out), UX_BIN=str(binary), ALEX_WEBKIT_CASES=str(plan))
    flow = json.loads((out / "flows.json").read_text())
    actual = [(row["id"], row["file"]) for row in flow["tests"]]
    if (flow["scope"] != "selected" or flow["missing"] or sorted(dict(cases).items()) != sorted(actual)):
        raise ValueError("WebKit 用例编号、文件或入口与计划不一致")
    if flow["known"] or flow["failed"] or any(row["attempts"] != ["passed"] for row in flow["tests"]):
        print("UX_FAILED WebKit 未全部一次通过")
        return 1
    return status


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--reuse-from", type=Path)
    args = parser.parse_args()
    for key in (HERE / "offline-vars.txt").read_text().split() + ["ALEX_WEBKIT_CASES", "ALEX_CASE_MANIFEST", "ALEX_UX_STRICT"]:
        os.environ.pop(key, None)
    base = ROOT / ".alex-test"
    base.mkdir(exist_ok=True)
    out = Path(tempfile.mkdtemp(prefix="webkit-", dir=base))
    print("WebKit 补充验收，不作正式回执", out, flush=True)
    try:
        with tempfile.TemporaryDirectory(prefix="alex-webkit-") as scratch:
            folder = Path(scratch)
            if args.reuse_from:
                binary = saved_candidate(args.reuse_from.resolve(), out)
                if not binary:
                    raise ValueError("指定程序不属于本工作树当前干净提交或摘要不符")
                (out / "build.log").write_bytes((args.reuse_from / "build.log").read_bytes())
            else:
                if run(["bash", HERE / "build.sh", folder], out / "build.log"):
                    return 1
                binary = folder / "bin/alex"
            return check(folder, out, binary)
    except (OSError, KeyError, TypeError, ValueError, subprocess.SubprocessError) as err:
        print(f"UX_MISSING WebKit 验收不完整：{err}")
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
