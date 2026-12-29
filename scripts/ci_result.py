#!/usr/bin/env python3
"""等 GitHub 上一个提交的检查跑完，没过就说出哪里没过。推送后运行 make ci-result。

  ci_result.py [提交]     不写就是当前提交。只读检查结果和复验记录，不触发重跑。

退出码 0 是通过，1 是没过，2 是查不到结果。
"""
import argparse
import json
import re
import subprocess
import sys
import time
from datetime import datetime, timedelta, timezone
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
BRANCHES = ("main", "release/preview")
FIRST = re.compile(r"(?:INFRA|GO_FAILED)\s+.+|missing test lanes: \[[^\]]+\]|empty test artifact .+")
NO_BUILD = re.compile(r"Artifact not found for name:\s*hub-race-([a-f0-9]{40})\b", re.I)
NO_LANES = re.compile(r"missing test lanes:\s*\[([^\]\r\n]+)\]")
NO_PROGRAM = re.compile(r"Artifact not found for name:[ \t]*browser-program-([a-f0-9]{40})(?=\s|$)", re.I)
NO_PROOFS = re.compile(r"UX_MISSING browser inventory: missing browser proofs for ([a-f0-9]{40}): "
                       r"(browser-proof-[0-4](?:,browser-proof-[0-4])*)(?=\s|$)")
BROWSER_JOB = re.compile(r"browser \(([0-4])\)")
FAILURE = re.compile(r"(UX_(?:FAILED|MISSING) [^\r\n]*|--- FAIL: \S+|panic: test timed out.*|FAIL\t\S+|##\[error\].*)")
# Both program → browser and hub-build → tests can take 20 + 45 minutes.
# The final gate has 5 minutes. Allow another 5 for scheduling and polling.
WAIT_LIMIT = (20 + 45 + 5 + 5) * 60


class Unknown(Exception):
    """查不到结果，原因直接给人看。"""


def gh(*command, timeout=60):
    try:
        done = subprocess.run(["gh", *command], cwd=REPO, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, timeout=timeout)
    except (OSError, subprocess.TimeoutExpired) as error:
        raise Unknown(f"gh 用不了：{error}")
    if done.returncode:
        raise Unknown(done.stderr.strip()[-300:])
    return done.stdout


def latest(commit, branch="main"):
    # 只看推送后的检查。合并请求的检查也挂在这个提交名下，跑的却是它和目标分支合起来的样子。
    try:
        found = json.loads(gh("run", "list", "--workflow", "ci.yml", "--event", "push", "--commit", commit,
                              "--branch", branch, "--limit", "1", "--json", "databaseId,status,conclusion,url"))
    except ValueError as error:
        raise Unknown("GitHub 检查列表不是有效的 JSON") from error
    if not isinstance(found, list) or len(found) > 1:
        raise Unknown("GitHub 检查列表格式不符")
    if not found:
        return None
    run = found[0]
    if (not isinstance(run, dict) or type(run.get("databaseId")) is not int or run["databaseId"] <= 0
            or not isinstance(run.get("url"), str) or not run["url"].strip()
            or run.get("status") not in ("completed", "queued", "in_progress", "waiting", "pending", "requested")
            or (run["status"] == "completed" and (not isinstance(run.get("conclusion"), str) or not run["conclusion"].strip()))):
        raise Unknown("GitHub 检查记录缺少有效的编号、链接、状态或结论")
    return run


def failed(run):
    return bool(run) and run["status"] == "completed" and run["conclusion"] != "success"


def failed_log(run):
    try:
        return gh("run", "view", str(run["databaseId"]), "--log-failed")
    except Unknown:
        return ""


def reasons(log):
    """先说探针或分片给出的原因。预检阻止执行的用例没有业务失败。"""
    priority, rest = {}, {}
    for line in log.splitlines():
        if match := FIRST.search(line):
            priority[match[0]] = None
        elif match := FAILURE.search(line):
            rest[match[1]] = None
    if any(line.startswith("INFRA ") for line in priority):
        rest = {line: None for line in rest if not (line.startswith("UX_FAILED ") and line.endswith("(not run)"))}
    first = sorted(priority, key=lambda text: not text.startswith("INFRA "))
    return "\n".join([*first, *rest][:20])


def verdict(commit, run, log=None):
    """一句结论，没过时带上原因。"""
    if not failed(run):
        return f"{commit[:8]} 在 GitHub 上的检查通过了：{run['url']}"
    how = "" if run["conclusion"] == "failure" else f"（{run['conclusion']}）"
    why = reasons(failed_log(run) if log is None else log)
    return f"{commit[:8]} 在 GitHub 上的检查没有通过{how}：{run['url']}\n{why}".rstrip()


def details(commit, run, *, first=False, branch="main"):
    """只给命令行补充说明。旧版 gh 没有 attempt 字段时仍使用完整检查的结论。"""
    fields = "databaseId,headSha,headBranch,event,status,conclusion,attempt,createdAt,updatedAt,jobs"
    attempt = ["--attempt", "1"] if first else []
    try:
        info = json.loads(gh("run", "view", str(run["databaseId"]), *attempt, "--json", fields, timeout=10))
    except (Unknown, ValueError):
        return {}
    # 从列表读到完成后，有人可能又开始了一轮。不同提交或未完成的明细不能混入。
    if (not isinstance(info, dict) or info.get("databaseId") != run["databaseId"]
            or info.get("event") != "push" or info.get("headBranch") != branch or info.get("headSha") != commit
            or info.get("status") != "completed" or not info.get("conclusion")
            or type(info.get("attempt")) is not int or info["attempt"] < 1
            or (first and info["attempt"] != 1) or (not first and info.get("conclusion") != run["conclusion"])):
        return {}
    if not isinstance(info.get("jobs"), list):
        info["jobs"] = []
    return info


def elapsed(start, info):
    """从首次排队到这一轮最后一个任务结束的时间。并行任务不累加。"""
    def parse(value):
        return datetime.fromisoformat(value.replace("Z", "+00:00"))

    try:
        ends = [parse(job["completedAt"]) for job in info.get("jobs", []) if isinstance(job, dict) and job.get("completedAt")]
        end = max(ends) if ends else parse(info["updatedAt"])
        seconds = int((end - parse(start)).total_seconds())
    except (KeyError, ValueError, TypeError, AttributeError):
        return "未知"
    minutes, rest = divmod(seconds, 60)
    return f"{minutes}分{rest:02d}秒" if seconds >= 0 else "未知"


def missing_artifacts(commit, log, jobs):
    """只认本次日志明确报缺的依赖。失败任务自己会重建的产物除外。"""
    names = {j["name"] for j in jobs if isinstance(j.get("name"), str)}
    rebuilt = "hub-build" in names
    if not rebuilt and commit in NO_BUILD.findall(log):
        return "Hub 测试程序"
    missing = {lane for group in NO_LANES.findall(log) for lane in re.findall(r"'(?:events-)?(rest|\d+)'", group)}
    missing.update(re.findall(r"empty test artifact (?:\S*/)?events-(rest|\d+)/events\.jsonl", log))
    if not missing or not names:
        return ""
    # 矩阵的工件从 0 编号，页面上的 hub 1/4 从 1 编号。
    if names & {"rest", "tests (rest)"}:
        missing.discard("rest")
    if rebuilt:
        missing &= {"rest"}
    for name in names:
        if match := re.fullmatch(r"tests \(hub (\d+)/\d+\)", name):
            missing.discard(str(int(match[1]) - 1))
    return "分片记录 " + "、".join("events-" + lane for lane in sorted(missing)) if missing else ""


def browser_repair(commit, log, jobs, direct):
    """只为重跑失败任务仍无法补齐的浏览器工件寻找上游。"""
    if "program" in direct:
        return None
    program = commit in NO_PROGRAM.findall(log)
    missing = {proof for sha, group in NO_PROOFS.findall(log) if sha == commit for proof in group.split(",")}
    for name in direct:
        if match := BROWSER_JOB.fullmatch(name):
            missing.discard("browser-proof-" + match[1])
    if not program and not missing:
        return None

    # A single lost proof can be replaced by its successful browser job.
    # The program job rebuilds every browser job, but no unrelated Go lane.
    reason = "浏览器候选程序" if program else "浏览器回执 " + "、".join(sorted(missing))
    target = "program"
    if not program and len(missing) == 1 and not direct:
        target = "browser (" + next(iter(missing)).removeprefix("browser-proof-") + ")"
    if all(BROWSER_JOB.fullmatch(name) for name in direct):
        producers = [job for job in jobs if isinstance(job, dict) and job.get("name") == target
                     and job.get("conclusion") == "success"]
        if len(producers) == 1:
            number = producers[0].get("databaseId")
            if type(number) is int and number > 0:
                return reason, target, number
    return reason, None, None


def past_retention(start):
    try:
        began = datetime.fromisoformat(start.replace("Z", "+00:00"))
        return datetime.now(timezone.utc) - began >= timedelta(days=1)
    except (ValueError, TypeError, AttributeError):
        return False


def billing_hold(info):
    """Only GitHub's check annotation can establish a billing refusal."""
    # A failed job with no steps has no runner log. Probe one such job from
    # this verified attempt. Never classify a test's output as a billing issue.
    for job in info.get("jobs", []):
        if not isinstance(job, dict) or job.get("steps") != [] or job.get("conclusion") not in ("failure", "startup_failure"):
            continue
        number = job.get("databaseId")
        if type(number) is not int or number <= 0:
            continue
        try:
            notes = json.loads(gh("api", f"repos/{{owner}}/{{repo}}/check-runs/{number}/annotations", timeout=10))
        except (Unknown, ValueError):
            return False
        if not isinstance(notes, list):
            return False
        for note in notes:
            if not isinstance(note, dict) or note.get("annotation_level") != "failure":
                continue
            message = str(note.get("message", "")).casefold()
            if "job was not started" in message and ("account payments" in message or "spending limit" in message):
                return True
        return False
    return False


def report(commit, run, branch="main"):
    """保留首轮失败的线索。只给复验命令提示，从不发起重跑。"""
    current = details(commit, run, branch=branch)
    held = failed(run) and billing_hold(current)
    # A mixed attempt can still have actual test failures to report.
    no_steps = held and all(isinstance(job, dict) and job.get("steps") == [] for job in current["jobs"])
    log = failed_log(run) if failed(run) and not no_steps else ""
    print(verdict(commit, run, log), flush=True)
    count = current.get("attempt", 0)
    first = details(commit, run, first=True, branch=branch) if count > 1 else current
    start = first.get("createdAt") or current.get("createdAt")
    if current:
        print(f"共 {count} 轮，首轮耗时 {elapsed(start, first)}，总耗时 {elapsed(start, current)}（含排队及复验间隔）")
    if failed(run) or count > 1:
        result = "未通过" if failed(first) else "通过" if first else "结果未取得"
        print(f"首轮{result}  {run['url'].rstrip('/')}/attempts/1")

    def show_failed(label, info):
        jobs = [j for j in info.get("jobs", []) if isinstance(j, dict)
                and j.get("conclusion") in ("failure", "timed_out", "cancelled", "startup_failure", "action_required")]
        for job in jobs:
            name = job.get("name") or "未命名任务"
            kind = "分片" if name == "rest" or str(name).startswith("tests (") or BROWSER_JOB.fullmatch(str(name)) else "任务"
            print(f"{label}未通过的{kind}  {name}  {job.get('url', '')}".rstrip())
        return jobs

    if count > 1:
        show_failed("首轮", first)
    if failed(run):
        jobs = show_failed("本轮", current)
        if held:
            print("GitHub 因账单限制未启动作业。请账号所有者在 Billing & plans 核实付款状态和支出上限，恢复后再复验。")
            return
        direct = [job for job in jobs if job.get("name") != "gates"]
        missing = missing_artifacts(commit, log, jobs)
        names = [str(j.get("name")) for j in direct]
        if not missing and (repair := browser_repair(commit, log, current.get("jobs", []), names)):
            missing, producer, number = repair
            if number:
                print(f"本次检查缺少所需工件（{missing}）。可用 gh run rerun --job {number} 复验 {producer} 和依赖它的检查。")
                return
        if missing:
            print(f"本次检查缺少所需工件（{missing}），只复验失败任务不能补齐。可用 gh run rerun {run['databaseId']} 重跑整次检查。")
            return
        if current and past_retention(start):
            print("首次排队已超过 1 天，Hub 测试程序、浏览器候选程序和分片记录只保留 1 天，复验时可能已过期。")
        # gates 依赖所有上游任务，重跑失败的分片会连带重跑汇总。
        job_id = direct[0].get("databaseId") if len(direct) == 1 else None
        target = f"--job {job_id}" if type(job_id) is int and job_id > 0 else f"{run['databaseId']} --failed"
        print(f"若确认是临时故障，可用 gh run rerun {target} 只复验失败任务和依赖它的检查。")


def wait(commit, appear=0, finish=WAIT_LIMIT, *, branch="main"):
    """跑完才返回。appear 是刚推送后等它出现的秒数。"""
    began, run = time.monotonic(), None
    last_seen, next_message = None, 0
    while True:
        try:
            run = latest(commit, branch) or run
        except Unknown:  # 等的途中断一次网不算数
            if not run:
                raise
        if run and run["status"] == "completed":
            return run
        spent = time.monotonic() - began
        if run and (run["status"] != last_seen or spent >= next_message):
            last_seen, next_message = run["status"], spent + 300
            phase = {"queued": "排队中", "in_progress": "检查中", "waiting": "等待中"}.get(last_seen, "尚未结束")
            print(f"{commit[:8]} 最近状态为{phase}，本机已等 {int(spent // 60)} 分钟。{run['url']}",
                  flush=True, file=sys.stderr)
        if spent >= (finish if run else appear):
            raise Unknown(f"已等 {round(spent / 60)} 分钟，仍未取得最终结论，请稍后再查 {run['url']}" if run else f"{commit[:8]} 还没有推送，或者检查没有开始")
        time.sleep(15 if run else 3)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("commit", nargs="?", default="HEAD")
    parser.add_argument("--branch", choices=BRANCHES, default="main")
    args = parser.parse_args()
    name = args.commit
    found = subprocess.run(["git", "rev-parse", "--verify", name + "^{commit}"], cwd=REPO, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
    commit = found.stdout.strip()
    try:
        if not commit:
            raise Unknown(f"没有 {name} 这个提交")
        run = wait(commit, appear=60, branch=args.branch)
    except Unknown as error:
        print(f"没看到 GitHub 上的检查结果：{error}", file=sys.stderr)
        return 2
    report(commit, run, args.branch)
    return int(failed(run))


if __name__ == "__main__":
    sys.exit(main())
