#!/usr/bin/env python3
"""等 GitHub 上一个提交的检查跑完，没过就说出哪里没过。推送后运行 make ci-result。

  ci_result.py [提交]     不写就是当前提交

退出码 0 是通过，1 是没过，2 是查不到结果。
"""
import json
import re
import subprocess
import sys
import time
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
FAILURE = re.compile(r"(UX_(?:FAILED|MISSING) [^\r\n]*|--- FAIL: \S+|panic: test timed out.*|FAIL\t\S+|##\[error\].*)")


class Unknown(Exception):
    """查不到结果，原因直接给人看。"""


def gh(*command):
    try:
        done = subprocess.run(["gh", *command], cwd=REPO, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, timeout=60)
    except (OSError, subprocess.TimeoutExpired) as error:
        raise Unknown(f"gh 用不了：{error}")
    if done.returncode:
        raise Unknown(done.stderr.strip()[-300:])
    return done.stdout


def latest(commit):
    # 只看推送后的检查。合并请求的检查也挂在这个提交名下，跑的却是它和目标分支合起来的样子。
    found = json.loads(gh("run", "list", "--workflow", "ci.yml", "--event", "push", "--commit", commit, "--limit", "1", "--json", "databaseId,status,conclusion,url"))
    return found[0] if found else None


def failed(run):
    return bool(run) and run["status"] == "completed" and run["conclusion"] != "success"


def reasons(run):
    """没过的用例、包和步骤。日志取不到不影响结论。"""
    try:
        log = gh("run", "view", str(run["databaseId"]), "--log-failed")
    except Unknown:
        return ""
    return "\n".join(list(dict.fromkeys(match[1] for match in map(FAILURE.search, log.splitlines()) if match))[:20])


def verdict(commit, run):
    """一句结论，没过时带上原因。"""
    if not failed(run):
        return f"{commit[:8]} 在 GitHub 上的检查通过了：{run['url']}"
    how = "" if run["conclusion"] == "failure" else f"（{run['conclusion']}）"
    return f"{commit[:8]} 在 GitHub 上的检查没有通过{how}：{run['url']}\n{reasons(run)}".rstrip()


def wait(commit, appear=0, finish=3600):
    """跑完才返回。appear 是刚推送后等它出现的秒数。"""
    began, run = time.monotonic(), None
    while True:
        try:
            run = latest(commit) or run
        except Unknown:  # 等的途中断一次网不算数
            if not run:
                raise
        if run and run["status"] == "completed":
            return run
        spent = time.monotonic() - began
        if spent >= (finish if run else appear):
            raise Unknown(f"等了 {round(spent / 60)} 分钟还没跑完，{run['url']}" if run else f"{commit[:8]} 还没有推送，或者检查没有开始")
        time.sleep(15 if run else 3)


def main():
    name = sys.argv[1] if len(sys.argv) > 1 else "HEAD"
    found = subprocess.run(["git", "rev-parse", "--verify", name + "^{commit}"], cwd=REPO, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
    commit = found.stdout.strip()
    try:
        if not commit:
            raise Unknown(f"没有 {name} 这个提交")
        run = wait(commit, appear=60)
    except Unknown as error:
        print(f"没看到 GitHub 上的检查结果：{error}", file=sys.stderr)
        return 2
    print(verdict(commit, run))
    return int(failed(run))


if __name__ == "__main__":
    sys.exit(main())
