#!/usr/bin/env python3
"""把回归通过的构建换到正式站和登记的其他设备。用法见 docs/release.md。

  release.py --site 登记文件 --evidence 回归证据目录          只检查和试装
  release.py --site 登记文件 --evidence 回归证据目录 apply    试装通过后切换
  release.py --site 登记文件 --evidence 定向检查目录 --quick apply    开发分支快速上线，见 make ship

没换成不退回旧版：说明原因，留在原地。修好后再跑一次 apply，正式站停着也能换。
被打断了，也是再跑一次同一条命令。这时它已经不能换的话，不换，但先把正式站拉起来。
"""
import argparse
import contextlib
import fcntl
import hashlib
import http.client
import json
import mmap
import os
import plistlib
import re
import shlex
import shutil
import signal
import sqlite3
import ssl
import subprocess
import sys
import tempfile
import time
import urllib.parse
import urllib.request
import zipfile
from pathlib import Path
from types import SimpleNamespace

import ci_result

REPO = Path(__file__).resolve().parent.parent
TABLES = ("chats", "threads", "sessions", "messages", "instructions", "missions", "tasks", "projects", "triggers", "approvals")
DATABASE = ("alex.db-wal", "alex.db")
INTERRUPTS = (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)
INTERRUPTED = SimpleNamespace(by=0, ignored=False)
NO_ANSWER = (OSError, ValueError, KeyError, http.client.HTTPException)
DOMAIN = f"gui/{os.getuid()}"
STOPPING = 30  # 一个服务收到停止后最多这么多秒退干净。launchd 等 20 秒就强杀
ARCH = {"x86_64": "amd64", "aarch64": "arm64"}.get(os.uname().machine, os.uname().machine)
HERE = f"alex-{sys.platform}-{ARCH}"
PLATFORMS = {"alex-darwin-amd64", "alex-darwin-arm64", "alex-linux-amd64", "alex-linux-arm64"}
SIGNED_AS = "io.github.open-alex.alex"  # macOS 按它和证书认程序。改了，每台 Mac 都要重新放行一次
DIRECT = urllib.request.build_opener(urllib.request.ProxyHandler({}))


class Stop(Exception):
    """不能继续，原因直接给人看。"""


def require(ok, message):
    if not ok:
        raise Stop(message)


def say(text):
    # 终端关掉后输出会报错，不能让它打断切换。
    with contextlib.suppress(OSError):
        print(text, flush=True)


def load_site(path):
    path = Path(path).expanduser().resolve()
    require(REPO not in path.parents, "登记文件含本机目录和服务名，请放在仓库外面")
    raw = json.loads(path.read_text())
    absent = [key for key in ("program", "home", "url", "records", "launch_agents", "services", "devices", "wait_seconds") if key not in raw]
    require(not absent, f"登记文件缺 {'、'.join(absent)}")
    site = SimpleNamespace(url=raw["url"].rstrip("/"), services=raw["services"], devices=raw["devices"], wait_seconds=raw["wait_seconds"], remotes=raw.get("remotes") or [], ssh_seconds=raw.get("ssh_seconds", 60), signing=None)
    for key in ("program", "home", "records", "launch_agents"):
        value = Path(raw[key]).expanduser()
        require(value.is_absolute(), f"登记文件里的 {key} 要写完整路径")
        setattr(site, key, value)
    if raw.get("signing"):
        site.signing = Path(raw["signing"]).expanduser()
        require(site.signing.is_absolute(), "登记文件里的 signing 要写完整路径")
        require(sys.platform == "darwin", "只有 macOS 能给程序签名，登记文件里去掉 signing")
    return site


def digest(path):
    with open(path, "rb") as source:
        found = hashlib.sha256()
        for block in iter(lambda: source.read(1 << 20), b""):
            found.update(block)
    return found.hexdigest()


# ---- 被打断 ----
# 关一次窗口可能来两次信号，隔不到一毫秒。处理函数只记下来，不抛异常：抛在收尾的半路，正式站就没人拉；
# 抛在 subprocess 里面，它的锁再也放不开，脚本永远不退。由下面几处自己看有没有被打断，再从那里停下。


def interrupted(number, _):
    INTERRUPTED.by = INTERRUPTED.by or number


def checkpoint():
    if INTERRUPTED.by and not INTERRUPTED.ignored:
        raise SystemExit(f"收到信号 {INTERRUPTED.by}")


@contextlib.contextmanager
def uninterrupted():
    before, INTERRUPTED.ignored = INTERRUPTED.ignored, True
    try:
        yield
    finally:
        INTERRUPTED.ignored = before


def pause(seconds):
    end = time.monotonic() + seconds
    while True:
        checkpoint()
        left = end - time.monotonic()
        if left <= 0:
            return
        time.sleep(min(left, 0.2))


def finish(command, seconds=None, env=None):
    """跑完一个程序。它另开一组：信号会发给脚本的整个组，它不该跟着死，要不要停由这里定。"""
    checkpoint()
    deadline = None if seconds is None else time.monotonic() + seconds
    with subprocess.Popen([str(part) for part in command], env=env, start_new_session=True, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True) as process:
        while True:
            try:
                return SimpleNamespace(stdout=process.communicate(timeout=0.2)[0], returncode=process.returncode)
            except subprocess.TimeoutExpired:
                try:
                    checkpoint()
                    require(deadline is None or time.monotonic() < deadline, f"{seconds} 秒没有回音，可能休眠了")
                except BaseException:
                    process.kill()
                    raise


def run(*command, env=None):
    done = finish(command, env=env)
    require(done.returncode == 0, f"{Path(command[0]).name} {command[1]} {command[2]} 失败：{done.stdout.strip()[-600:]}")
    return done.stdout


def commit_of(program):
    return json.loads(run(program, "version", "--json"))["commit"]


def fetch(base, path):
    with DIRECT.open(base + path, timeout=5) as response:
        return json.load(response)


def place(source, target, clone=False):
    """写完整再换上去：任何时候被打断，target 都是旧的或新的，不会是半份。
    clone 先试 APFS 克隆：内容照样各是各的，改了哪边都不影响另一边，只是没改过的部分在盘上只占一份。"""
    draft = target.with_name(f".{target.name}.release")
    if not (clone and finish(["cp", "-c", source, draft]).returncode == 0):
        with open(source, "rb") as old, open(draft, "wb") as new:
            shutil.copyfileobj(old, new, 1 << 20)
    with open(draft, "rb") as new:
        os.fsync(new.fileno())
    os.chmod(draft, (target if target.exists() else source).stat().st_mode & 0o777)
    os.replace(draft, target)


def signed(site, evidence, program, name):
    """给 Mac 程序签上固定的身份，返回签好的那份；没登记 signing，或者不是 Mac 程序，就是原来那份。

    Go 自带的临时签名每次构建都变，macOS 会当成另一个程序，已经允许的文件夹要重新允许。
    检查认的是原来那份的摘要，所以不改它。签名里有时间，再签一次摘要就变，所以签好的留着接着用。"""
    if not site.signing or not name.startswith("alex-darwin-"):
        return program
    folder = evidence / "signed"
    target = folder / f"{name}-{digest(program)[:16]}"
    try:
        chain, certificate = site.signing / "alex-signing.keychain-db", site.signing / "alex-signing.cer.pem"
        leaf = hashlib.sha1(ssl.PEM_cert_to_DER_cert(certificate.read_text())).hexdigest()
        wanted = f'identifier "{SIGNED_AS}" and certificate leaf = H"{leaf}"'
        if not target.exists():
            folder.mkdir(mode=0o700, exist_ok=True)
            # 密码走标准输入，不进进程列表。锁着就去签，系统会弹窗等人。
            opened = subprocess.run(["security", "-i"], input=f'unlock-keychain -p {(site.signing / "unlock").read_text().strip()} "{chain}"\n',
                                    capture_output=True, text=True, timeout=30, start_new_session=True)
            require(opened.returncode == 0, "打不开放私钥的钥匙串")
            with tempfile.TemporaryDirectory(dir=folder) as trial:
                draft = Path(trial) / "alex"
                shutil.copy2(program, draft)
                codesign("--force", "--sign", leaf, "--keychain", chain, "--identifier", SIGNED_AS, "--timestamp=none", draft)
                os.replace(draft, target)
        codesign("--verify", "--strict", f"-R={wanted}", target)
        # 满足这条要求还不够：macOS 记住的是程序自己写的那条，两条要一样。
        require(f"designated => {wanted}" in codesign("--display", "-r-", target).splitlines(), "签出来的身份和证书对不上")
    except (Stop, OSError, ValueError, subprocess.TimeoutExpired) as error:
        raise Stop(f"{name} 没有签好名：{error}。私钥和证书在登记文件的 signing 目录里，做法见 docs/release.md 的「给 Mac 程序签名」")
    return target


def codesign(*arguments):
    done = finish(["codesign", *arguments], 60)
    require(done.returncode == 0, done.stdout.strip()[-300:] or "codesign 没有说原因")
    return done.stdout


def same(site, one, other):
    """是不是同一个程序。签过名的看 CDHash：同一个程序再签一次，摘要会变，它不变。"""
    if digest(one) == digest(other):
        return True
    if not site.signing:
        return False
    found = [re.findall(r"^CDHash=(\w+)$", finish(["codesign", "-dvvv", path], 60).stdout, re.M) for path in (one, other)]
    return bool(found[0]) and found[0] == found[1]


def note(folder, record, **changes):
    record.update(changes)
    draft = folder / "record.tmp"
    with open(draft, "w") as out:
        json.dump(record, out, ensure_ascii=False, indent=2)
        out.flush()
        os.fsync(out.fileno())
    os.replace(draft, folder / "record.json")


def clock():
    return time.strftime("%Y-%m-%d %H:%M:%S")


@contextlib.contextmanager
def locked(path, seconds, message):
    with open(path, "a") as handle:
        deadline = time.monotonic() + seconds
        while True:
            try:
                fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
                break
            except BlockingIOError:
                require(time.monotonic() < deadline, message)
                pause(0.2)
        yield


def hub_stopped(site):
    # Hub 运行时一直占着这把锁。拿到它，才说明数据库确实没有人在写。
    return locked(site.home / ".hub.lock", 30, "Hub 停了 30 秒还没退出")


# ---- 正式站 ----


def launchctl(*command):
    # 另开一组，也不中途停它：命令发出去一半，不知道服务动了没有。
    return subprocess.run(["launchctl", *command], start_new_session=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)


def registered(name):
    found = launchctl("print", f"{DOMAIN}/{name}").returncode
    require(found in (0, 113), f"查不到服务 {name} 的状态")
    return found == 0


def plist(site, name):
    return site.launch_agents / f"{name}.plist"


def data_home(site, name):
    """服务起来后用哪个数据目录。没写就是跟着程序的默认走，换个程序就可能打开一个空库。"""
    found = plistlib.loads(plist(site, name).read_bytes()).get("EnvironmentVariables", {}).get("ALEX_HOME")
    return Path(found).expanduser() if found else None


def same_home(site, name):
    found = data_home(site, name)
    require(found == site.home, f"服务 {name} 的 plist 里 ALEX_HOME 是 {found or '空的'}，登记的数据目录是 {site.home}，起来后会打开另一个库。先改成一样的")


def service(site, name, up):
    """返回这次有没有动它。"""
    if registered(name) == up:
        return False
    done = launchctl("bootstrap", DOMAIN, str(plist(site, name))) if up else launchctl("bootout", f"{DOMAIN}/{name}")
    # bootout 只是受理，名字要过几秒才消失；没消失就 bootstrap 会失败。所以看结果，不看返回码。
    deadline = time.monotonic() + STOPPING
    while registered(name) != up:
        require(time.monotonic() < deadline, f"服务 {name} {'启动' if up else '停止'}失败：{done.stdout.strip()}")
        pause(0.2)
    return True


def start_all(site, started):
    for name in site.services:
        if service(site, name, True):
            started.add(name)


def working(site):
    """有没有事在跑。问不出来也当作有：宁可让节点多等一会儿。"""
    try:
        return bool(look(site).busy)
    except NO_ANSWER:
        return True


def stop_all(site, folder, record, names):
    record["stopping"] = {}
    for name in reversed(names):
        checkpoint()
        # 先记下再停。停到一半断了，拉起来的时候要知道谁正在退出。
        record["stopping"][name] = time.time()
        note(folder, record)
        service(site, name, False)
    note(folder, record, stopping={})


def at_work(node):
    """设备上打断不得的有几件：对话和任务，加上提交、撤回这类要等它收尾的。整理知识这类停了会重做，不算。"""
    return node["ActiveSlots"] + sum(one["count"] for one in node.get("Doing") or [] if one.get("holds"))


def look(site):
    status = fetch(site.url, "/api/v1/status")
    nodes = fetch(site.url, "/api/v1/nodes")["nodes"] or []
    feishu = fetch(site.url, "/api/v1/channels/feishu/status")
    # 没挂在对话上的审批（巡检建议）重启后照样在，不算在跑的事。
    asking = sum(bool(one["SessionID"]) for one in fetch(site.url, "/api/v1/approvals?status=pending")["approvals"] or [])
    slots = status["slot_status"]
    return SimpleNamespace(
        commit=status["version"]["commit"],
        # 三处说的是同一批事，相加会重复算。
        busy=max(slots["active"] + slots["waiting_approval"] + slots["queued"], asking, sum(map(at_work, nodes))),
        online=sorted(node["Name"] for node in nodes if node["Status"] == "online"),
        programs={node["Name"]: node.get("Commit", "") for node in nodes if node["Status"] == "online"},
        feishu=bool(feishu["running"] and not feishu.get("last_error")),
    )


def shortfall(site, commit, devices, feishu):
    """离“换好了”还差什么；不差就返回空。"""
    try:
        now = look(site)
    except NO_ANSWER:
        return None, "Hub 没有响应"
    missing = [name for name in devices if name not in now.online]
    if now.commit != commit:
        return now, f"运行的是 {now.commit[:8]}"
    if missing:
        return now, f"设备 {'、'.join(missing)} 没有连回来"
    if feishu and not now.feishu:
        return now, "飞书没有连上"
    return now, ""


def wait_for(site, commit, seconds, devices=(), feishu=False):
    deadline = time.monotonic() + seconds
    while True:
        now, problem = shortfall(site, commit, devices, feishu)
        if not problem:
            pause(2)  # 隔两秒再看一次，排除刚起来就退出
            now, problem = shortfall(site, commit, devices, feishu)
            if not problem:
                return now
        require(time.monotonic() < deadline, f"等了 {round(seconds)} 秒，{problem}")
        pause(0.5)


def leaving(record, started):
    """有没有服务刚收到停止，还没看到它重新启动。它这时可能还答得上话，过几秒就没了。"""
    return any(name not in started and time.time() < since + STOPPING for name, since in record.get("stopping", {}).items())


def bring_back(site, record, seconds, started, why):
    """让停在半路的正式站带着手上的程序起来。返回起来了没有，和怎么跟人说。started 是已经启动过的服务，这次启动的也记进去。"""
    if leaving(record, started):
        seconds += STOPPING  # 退出要的时间另算，不占起来的时间
    if why and seconds:
        say(f"{why}，最多等 {round(seconds)} 秒。这时按 Ctrl-C 不会中断。")
    try:
        for name in site.services:
            same_home(site, name)
        running, deadline, good = "", time.monotonic() + seconds, None
        while True:
            # 正在退出的服务，名字还在，launchd 不会再启动它。所以边等边看，名字没了就启动，稳住两秒才算站好。
            # 先启动再问版本：问不出来也不耽误站起来，下一轮再问。
            try:
                start_all(site, started)
                running = running or commit_of(site.program)
                problem = shortfall(site, running, site.devices, record.get("feishu"))[1]
            except (Stop, *NO_ANSWER) as error:
                problem = str(error) or type(error).__name__
            if problem:
                good = None
                require(time.monotonic() < deadline, problem)
            elif not good:
                good = time.monotonic()
            elif time.monotonic() > good + 2 and not leaving(record, started):
                break
            pause(0.5)
    except Exception as error:
        return False, f"正式站还没有完全恢复：{error or type(error).__name__}。\n{log_tail(site)}".rstrip()
    if not started:
        return True, f"正式站没有动，运行的是 {running[:8]}。"
    which = {record.get("to"): "，就是要换的那一版，不退回旧版", record.get("from"): "，还是换之前的那一版"}.get(running, "")
    return True, f"正式站已经拉起来，运行的是 {running[:8]}{which}。"


def condition(site, feishu=False):
    """正式站现在好不好，和怎么跟人说。"""
    try:
        running = commit_of(site.program)
        problem = shortfall(site, running, site.devices, feishu)[1]
    except (Stop, *NO_ANSWER) as error:
        problem = str(error)
    return (False, f"现在不正常：{problem}。") if problem else (True, f"运行的是 {running[:8]}。")


def outside_station(site):
    """从正式站自己的对话里发起时，停设备服务会把这个脚本一起停掉，正式站就停在半路。"""
    pid = os.getppid()
    while pid > 1:
        found = finish(["ps", "-ww", "-o", "ppid=,args=", "-p", pid]).stdout.split(None, 1)
        if len(found) != 2:
            return
        require(not found[1].startswith(f"{site.program} "), "不能从正式站自己的对话里运行：停服务时会把这个脚本一起停掉。请在别处的终端里运行")
        pid = int(found[0])


def free_to_switch(site, now, broken, interrupt, keep_tasks):
    outside_station(site)
    if not now:
        return
    require(interrupt or keep_tasks or not now.busy, f"还有 {now.busy} 件事在跑、排队或等审批。可以等它们结束，加 --keep-tasks 只换 Hub、不打断它们，或者加 --interrupt 确认打断")
    absent = [name for name in site.devices if name not in now.online]
    require(broken or not absent, f"设备 {'、'.join(absent)} 现在就不在线，换完没法确认它连得回来")


# ---- Linux 上的检查 ----
# 回归跑在 macOS 上。两边不一样时，只看回归发现不了。Linux 那一份在本机的容器里或 GitHub 上跑。


def in_container(evidence, commit):
    """这个提交在本机的 Linux 容器里怎么样：passed、failed 或 not_run，和原因。"""
    try:
        here = json.loads((evidence / "linux/result.json").read_text())
        result, reason, tested = here["result"], here["reason"], here["commit"]
    except (OSError, ValueError, KeyError, TypeError):
        result = None
    if result not in ("passed", "failed", "not_run"):
        return "not_run", "没有留下结果"
    return (result, reason) if tested == commit else ("not_run", f"跑的是另一个提交 {tested[:8]}")


def on_github(evidence, commit):
    """GitHub 上跑完并通过没有，和一句说明。明确没通过就停下：正式站停着也一样，没有开关能放行。"""
    try:
        found = ci_result.latest(commit)
    except ci_result.Unknown as error:
        return False, f"GitHub 上查不到：{error}"
    finally:
        checkpoint()  # gh 被同一个信号打死时，它说的不算
    both = "本机的 Linux 容器里却通过了，两边不一致，先查清原因。" if in_container(evidence, commit)[0] == "passed" else ""
    require(not ci_result.failed(found), found and f"{ci_result.verdict(commit, found)}\n{both}这个提交不能换，加什么开关都一样。修好后换新的提交；确认是 GitHub 那边出了岔子，就在 GitHub 上重跑到通过。")
    if found and found["status"] == "completed":
        return True, f"GitHub 上通过了：{found['url']}"
    return False, "GitHub 上还没跑完" if found else "GitHub 上还没有这个提交"


def on_linux(evidence, commit):
    """这个提交在 Linux 上通过没有，和一句说明。只认本机通过，或者本机没跑而 GitHub 上通过。哪一边跑挂了都直接停下。"""
    result, reason = in_container(evidence, commit)
    require(result != "failed", f"候选提交在本机的 Linux 容器里没有通过：{reason}。详情在证据目录的 linux.log，重跑用 bash tests/linux.sh {evidence / 'linux'}。")
    passed, there = on_github(evidence, commit)
    if result == "passed":
        return True, "Linux：本机跑过，通过。"
    return passed, f"Linux：本机没有跑（{reason}），{there}。"


def seen_on_github(commit):
    """换完以后：看到通过才算发布完。"""
    checkpoint()
    for number in INTERRUPTS:  # 往后没有要收尾的，按了就直接退
        signal.signal(number, signal.SIG_DFL)
    say("在等 GitHub 上的检查跑完。正式站已经换好，这时中断不影响它。")
    try:
        found = ci_result.wait(commit)
    except ci_result.Unknown as error:
        raise Stop(f"正式站已经换好，但没看到 GitHub 上的检查结果：{error}。推送后再跑一次同一条命令，只补这一步。")
    require(not ci_result.failed(found), ci_result.verdict(commit, found) + "\n正式站已经换好，带着这个问题在运行。修好后再发一版。")
    say(ci_result.verdict(commit, found))


# ---- 检查和试装 ----


def browser_run(folder, scope="full"):
    flows = json.loads((folder / "flows.json").read_text())
    require(flows.get("scope") == scope and flows.get("tests") and
            flows.get("failed") == [] and flows.get("missing") == [], "浏览器用例没有全部通过")
    ids = set()
    for test in flows["tests"]:
        case = test.get("id")
        require(isinstance(case, str) and case and case not in ids and
                test.get("attempts") == ["passed"], "浏览器结果重复或未一次通过")
        ids.add(case)
    require((folder / "report/index.html").is_file(), "缺浏览器报告")
    return ids


def candidate(evidence, quick=False):
    """quick 只认定向检查：同一个干净的提交，选中的页面和 Go 用例全部一次通过，其他平台的程序都在。"""
    program = evidence / "alex"
    require(program.is_file(), "证据目录里没有候选程序，跑回归时要设 ALEX_KEEP_TEST_BUILD=1")
    try:
        build = (evidence / "build.log").read_text()
        binary_hash = digest(program)
        require(f"{binary_hash}  bin/alex" in build.splitlines(), "候选程序和构建记录对不上")
        commit = commit_of(program)
        require(re.fullmatch(r"[0-9a-f]{40}", commit) and f"commit={commit})" in build, "候选程序不是从干净的提交构建的")
        if quick:
            require(json.loads((evidence / "timings.json").read_text()).get("exit") == 0, "定向检查没有全部通过")
            browser_run(evidence / "selected", "selected")
            ready, refused = packages(evidence, commit)
            absent = sorted(PLATFORMS - {HERE} - {path.name for path in ready})
            require(not absent, "；".join([f"其他平台的程序不全，缺 {'、'.join(absent)}。设备页要用它们给别的设备换程序", *refused]))
            return program, commit
        local = browser_run(evidence / "local")
        # If this was a dual run, neither a missing second report nor an
        # unrelated MBP build can be mistaken for a successful local run.
        remote_log = evidence / "mbp.log"
        if remote_log.exists() or (evidence / "mbp").exists():
            remote = remote_log.read_text()
            require(f"commit={commit})" in remote and f"{binary_hash}  ../bin/alex" in remote.splitlines(),
                    "两台设备的构建记录对不上")
            require(browser_run(evidence / "mbp") == local, "两台设备的浏览器检查清单不同")
        gates = json.loads((evidence / "gates.json").read_text())
        total = gates.get("tests")
        require(gates.get("scope") == "offline" and type(total) is int and total > 0
                and type(gates.get("ended")) is int and gates["ended"] == total
                and isinstance(gates.get("skipped"), list)
                and all(gates.get(key) == [] for key in ("failed", "missing", "unexpected")),
                "Go 用例没有全部通过")
        require((evidence / "lint.log").read_text().strip() == "0 issues.", "静态检查没有通过")
        score = json.loads((evidence / "candidate.json").read_text())
        require("Eval Compare: PASS" in (evidence / "eval.log").read_text() and
                type(score.get("total_tasks")) is int and score["total_tasks"] > 0 and
                score.get("passed_tasks") == score["total_tasks"] and score.get("security_bypass") == 0,
                "评测没有通过")
    except FileNotFoundError as error:
        raise Stop(f"回归证据不全，缺 {Path(error.filename).name}")
    return program, commit


def database(path):
    """只用来打开副本，或停站后没人在用的库。macOS 自带的 SQLite 不能只读打开刚关好的 WAL 库，所以用读写方式。"""
    return contextlib.closing(sqlite3.connect(f"file:{urllib.parse.quote(str(path))}?mode=rw", uri=True))


def layout(path):
    """库版本和表结构。只看版本号不够：以前加过表，版本号没有变。"""
    with database(path) as db:
        found = dict(db.execute("SELECT type||' '||name, sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%'"))
        found["version"] = int(db.execute("SELECT value FROM system_state WHERE key='schema_version'").fetchone()[0])
        return found


def count_rows(path):
    with database(path) as db:
        present = {name for name, in db.execute("SELECT name FROM sqlite_master WHERE type='table'")}
        return {name: db.execute(f"SELECT count(*) FROM {name}").fetchone()[0] for name in TABLES if name in present}


def try_serving(program, commit, env):
    """在随机回环端口启动一次，返回从启动到能回答用了几秒。"""
    log = Path(env["HOME"]) / "serve.log"
    started = time.monotonic()
    with open(log, "w") as out:
        hub = subprocess.Popen([str(program), "hub", "serve", "--addr", "127.0.0.1:0", "--local-node=false"], env=env, start_new_session=True, stdout=out, stderr=out)
    try:
        while True:
            address = re.search(r"listening on (http://127\.0\.0\.1:\d+)", log.read_text())
            if address:
                break
            require(hub.poll() is None, f"启动就退出了：{log.read_text().strip()[-600:]}")
            require(time.monotonic() - started < 600, "10 分钟还没启动好")
            pause(0.05)
        require(fetch(address[1], "/api/v1/status")["version"]["commit"] == commit, "运行的提交号不对")
        return round(time.monotonic() - started, 1)
    finally:
        hub.terminate()
        try:
            hub.wait(15)
        except subprocess.TimeoutExpired:
            hub.kill()
            hub.wait()


def rehearse(site, new, commit, trial):
    """拿正式站数据的副本，把候选版本真的装一遍。"""
    bundle = trial / "before.zip"
    # 用新程序备份：它只读。44bb23c5 和更早的旧程序一打开正式库就会重写库版本。
    run(new, "hub", "backup", "--out", bundle, env={**os.environ, "ALEX_HOME": str(site.home)})
    with zipfile.ZipFile(bundle) as archive:
        require(archive.testzip() is None, "备份包损坏")
        archive.extract("alex.db", trial)
    before, counts = layout(trial / "alex.db"), count_rows(trial / "alex.db")

    env = {"PATH": os.environ["PATH"], "HOME": str(trial), "ALEX_HOME": str(trial / "home")}
    started = time.monotonic()
    run(new, "hub", "restore", "--from", bundle, env=env)
    migrate = round(time.monotonic() - started, 1)
    start = try_serving(new, commit, env)
    copy = trial / "home/alex.db"
    after, counts_after = layout(copy), count_rows(copy)
    lost = [name for name in counts if counts_after.get(name, 0) < counts[name]]
    require(not lost, f"新版打开后 {'、'.join(lost)} 的记录变少了")
    return {
        "schema": [before["version"], after["version"]],
        "changes": sorted(name for name in {**before, **after} if name != "version" and before.get(name) != after.get(name)),
        "rows": counts, "migrate_seconds": migrate, "start_seconds": start,
        "limit_seconds": round(max(site.wait_seconds, 4 * (migrate + start))),
    }


def check(site, evidence, last, keep, interrupt, without_linux, quick, keep_tasks):
    program, commit = candidate(evidence, quick)
    program = signed(site, evidence, program, HERE)
    for path in packages(evidence, commit)[0]:  # 别的平台的也先签好：签不了就现在停，正式站还没有动
        signed(site, evidence, path, path.name)
    try:
        now = look(site)
    except NO_ANSWER:
        now = None
    # 上次没换成，或者站点停着：这次就是来修的，不能再要求它先恢复正常。
    broken = not now or last.get("phase") in ("switching", "failed")
    require(not site.program.is_symlink(), "登记的程序是个链接，请登记真实文件")
    for name in site.services:
        require(plist(site, name).is_file() and (broken or registered(name)), f"服务 {name} 没有在运行，或者找不到它的 plist，先核对登记文件")
        same_home(site, name)
    installed = commit_of(site.program)
    require(broken or installed == now.commit, "正式站运行的版本和磁盘上的程序不一样，先查清楚再发布")
    if same(site, program, site.program) and not (broken and shortfall(site, commit, site.devices, last.get("feishu"))[1]):
        say(f"正式站已经是 {commit[:8]}，不用换。")
        return None
    ancestor = finish(["git", "-C", REPO, "merge-base", "--is-ancestor", installed, commit])
    require(ancestor.returncode == 0, f"候选提交 {commit[:8]} 不包含正式站现在的提交 {installed[:8]}，换过去会丢掉已经上线的改动")
    proven, linux = (True, "快速上线：只做过定向检查。完整回归、Linux 和 GitHub 检查在合入 main 时跑。") if quick else on_linux(evidence, commit)
    if not proven and without_linux:
        linux += "没有 Linux 的结果，加了 --without-linux，照样换。"
    elif not proven:
        linux += f"没有 Linux 的结果就不会换：推送后等 GitHub 跑完，或者在本机补跑 bash tests/linux.sh {evidence / 'linux'}；急着修就加 --without-linux。"
        require(not keep, linux)
    if keep:
        free_to_switch(site, now, broken, interrupt, keep_tasks)

    try:
        folder = Path(tempfile.mkdtemp(prefix=f"{time.strftime('%Y%m%d-%H%M%S')}-{commit[:8]}-", dir=site.records))
    except OSError as error:
        raise Stop(f"记录目录写不进去：{error}")
    new, trial = folder / "alex.new", folder / "trial"
    record = {"phase": "checking", "from": installed, "to": commit, "started_at": clock(), "linux": linux, "quick": quick, "feishu": last["feishu"] if broken and "feishu" in last else bool(now and now.feishu)}
    note(folder, record)
    passed = False
    try:
        trial.mkdir()
        shutil.copy2(program, new)
        found = record["trial"] = rehearse(site, new, commit, trial)
        if keep:
            if not quick:
                on_github(evidence, commit)  # 试装期间，检查可能已经挂了
            os.replace(trial / "before.zip", folder / "before.zip")
            # The Hub can verify the snapshot still exists without reading the site configuration.
            with contextlib.suppress(OSError):
                with tempfile.NamedTemporaryFile(mode="w", dir=site.home, delete=False) as target:
                    target.write(str(folder / "before.zip"))
                    marker = Path(target.name)
                marker.replace(site.home / ".last-release-snapshot")
        passed = True
    except Exception as error:
        record["reason"] = str(error)
        raise Stop(f"试装{'通过了，但不能换' if 'trial' in record else '没有通过'}：{error}")
    finally:
        shutil.rmtree(trial, ignore_errors=True)
        if not (keep and passed):
            new.unlink(missing_ok=True)
        note(folder, record, phase="checked" if passed else "refused")

    schema, stop = found["schema"], round(found["migrate_seconds"] + found["start_seconds"]) + 10
    say(f"从 {installed[:8]} 换到 {commit[:8]}。" + ("" if now else "正式站现在没有响应，这次换上去让它恢复。"))
    if schema[0] == schema[1] and not found["changes"]:
        say(f"数据库：不变，第 {schema[0]} 版。")
    else:
        say(f"数据库：会改，第 {schema[0]} 版 → 第 {schema[1]} 版，变化：{'、'.join(found['changes']) or '只改版本号'}。")
    say(linux)
    say(f"试装：打开数据副本用 {found['migrate_seconds']} 秒，启动用 {found['start_seconds']} 秒。")
    say(f"切换：预计停站约 {stop} 秒，最多等 {found['limit_seconds']} 秒。")
    say("主要表行数：" + "、".join(f"{name} {count}" for name, count in found["rows"].items()) + "。")
    if now:
        say(f"在线设备：{'、'.join(now.online) or '没有'}。")
        if now.busy:
            say(f"现在有 {now.busy} 件事在跑、排队或等审批。")
    say(f"记录：{folder / 'record.json'}")
    return folder, record


# ---- 切换 ----


def wait_for_upgrades(site):
    """换 Hub 会切断传包。等当前升级结束，已经停掉的 Hub 仍按原流程恢复。"""
    deadline = time.monotonic() + 3600  # 与 Hub 的 programLimit 一致
    waiting = False
    while True:
        checkpoint()
        try:
            nodes = fetch(site.url, "/api/v1/nodes")["nodes"] or []
        except NO_ANSWER:
            require(not waiting, "设备升级途中失去联系，未切换 Hub")
            return
        running = [n["Name"] for n in nodes if (n.get("Upgrade") or {}).get("state") == "running"]
        if not running:
            return
        if not waiting:
            say("等设备升级结束再切换 Hub：" + "、".join(running))
            waiting = True
        require(time.monotonic() < deadline, "设备升级一小时仍没结束，未切换 Hub")
        pause(2)


def about_to_switch(site, folder, record):
    size = sum((site.home / name).stat().st_size for name in DATABASE if (site.home / name).exists())
    require(shutil.disk_usage(site.records).free > 3 * size + (1 << 30), "磁盘剩余空间不够再留一份数据库")
    note(folder, record, phase="switching", stopped_at=clock())


def without_switching(site, folder, last, apply):
    """这次不换，返回怎么跟人说正式站的情况。上一次停站后断在半路的话，先让它带着手上的程序起来，别停在那里等人。

    folder 是上一次的记录在哪里。记录坏了就是空的：不知道换到了哪里，也当作断在半路。"""
    half = last.get("phase") == "switching"
    fine, now = condition(site, half and last.get("feishu"))
    if not half:
        return f"正式站没有动，{now}"
    broke = "上一次换到一半就断了" if folder else "不知道上一次换到了哪里"
    stopping = leaving(last, ())
    if not apply:
        if fine and not stopping:
            return f"正式站没有动，{now}"
        return f"{broke}，正式站{'刚收到停止，可能马上会停' if fine else '停在半路'}，{now}这次只做检查，没有动它。加 apply 再运行一次：能换就接着换完，不能换也会先把它拉起来。"
    limit = last.get("trial", {}).get("limit_seconds", site.wait_seconds)
    why = f"{broke}，正式站停在半路，先把它拉起来" if not fine else "正式站刚收到过停止，先看它会不会停" if stopping else ""
    started = set()
    back, tells = bring_back(site, last, limit, started, why)
    if back and folder:
        with contextlib.suppress(OSError):  # 记不下来，下次再看一遍
            note(folder, last, phase="failed", reason=f"{broke}，正式站后来{'拉了起来' if started else '是正常的'}", finished_at=clock())
    return tells if back and not started else f"{broke}。{tells}"


def switch(site, folder, record, keep_tasks):
    limit, ends, started, placed = record["trial"]["limit_seconds"], None, set(), False
    # 执行任务的进程挂在节点服务下面。只停 Hub（登记里的第一个服务），在跑的任务照常做完，结果等新 Hub 起来后收。
    spared = site.services[1:] if keep_tasks and working(site) else []
    try:
        stop_all(site, folder, record, site.services[:len(site.services) - len(spared)])
        with hub_stopped(site):
            # 只用来救写坏的数据，不用来退版本。
            original = folder / "original"
            original.mkdir()
            for name in DATABASE:
                checkpoint()
                if (site.home / name).exists():
                    place(site.home / name, original / name, clone=True)
            layout(original / "alex.db")
            place(folder / "alex.new", site.program)
            placed = True
        start_all(site, started)
        ends = time.monotonic() + limit
        try:
            now = wait_for(site, record["to"], limit, site.devices, record["feishu"])
        except Stop:
            if not spared:
                raise
            # 旧节点接不上新 Hub（比如两边的协议变了）：只好连它一起换，上面的任务会断。
            say(f"不重启节点换不成，连 {'、'.join(spared)} 一起重启。")
            for name in spared:
                launchctl("kickstart", "-k", f"{DOMAIN}/{name}")
            spared = []
            ends = time.monotonic() + limit
            now = wait_for(site, record["to"], limit, site.devices, record["feishu"])
    except BaseException as error:
        # 哪怕换到一半，也先让站点带着手上的程序起来，别停在那里等人。
        # 再按一次 Ctrl-C、磁盘写满记不了账，都不能挡在它前面。
        with uninterrupted():
            reason = str(error) or type(error).__name__
            # 新版已经等足时间还起不来的，不再多等一轮。
            left = limit if ends is None else max(0, ends - time.monotonic())
            back, tells = bring_back(site, record, left, started, f"{reason}。先让正式站起来")
            with contextlib.suppress(OSError):
                # 还没全部启动过、站也没起来的，仍然算断在半路，下次运行再去拉。
                note(folder, record, phase="switching" if ends is None and not back else "failed", reason=reason, finished_at=clock())
        what, advice = ("换到一半断了", "再运行一次同一条命令就会接着换完。") if isinstance(error, SystemExit) else ("没有换成", "查清原因、修好并跑过回归后，再运行一次 apply，正式站停着也能换。")
        kept = f"\n切换前的数据库在 {folder / 'original'}，只在新版写坏数据时用。" if (folder / "original/alex.db").exists() else ""
        raise Stop(f"{what}：{reason}。{'' if back else '没有退回旧版。' if placed else '新程序还没放上去。'}{tells}\n{advice}{kept}")
    note(folder, record, phase="done", finished_at=clock())
    (folder / "alex.new").unlink()
    say(f"已换到 {record['to'][:8]}。在线设备：{'、'.join(now.online)}。")
    for name in spared:
        say(f"有事在跑，{name} 没有重启，任务没有打断。它还是原来的程序，空闲后运行 launchctl kickstart -k {DOMAIN}/{name} 换上新的。")
    say(f"切换前的数据库和备份留在 {folder}，确认没问题后可以删掉，里面有私人数据。")


def log_tail(site):
    try:
        path = plistlib.loads(plist(site, site.services[0]).read_bytes())["StandardErrorPath"]
        return "Hub 日志最后几行：\n" + "\n".join(Path(path).read_text(errors="replace").splitlines()[-12:]) + "\n"
    except (OSError, KeyError, plistlib.InvalidFileException):
        return ""


def update_device(site, device, program, commit, interrupt):
    """经 SSH 换另一台设备上的程序。断在哪一步都能重跑。"""
    name, target, host = device["name"], device["program"], device["ssh"]
    node = next((node for node in fetch(site.url, "/api/v1/nodes")["nodes"] or [] if node["Name"] == name), None)
    require(node, "Alex 不认识这台设备，先核对登记文件")
    if node["Status"] == "online" and node.get("Commit") == commit:
        return False
    require(interrupt or not at_work(node), "上面还有事在跑，等它结束再跑一次 apply")

    def over(command, *rest, seconds):
        # 对方合上盖子时连接不会断，只是再也没有回音。
        options = [part for one in ("BatchMode=yes", "ConnectTimeout=8", "ServerAliveInterval=5", "ServerAliveCountMax=3") for part in ("-o", one)]
        done = finish([command, *options, *rest], seconds)
        require(done.returncode == 0, done.stdout.strip()[-300:] or "SSH 连不上")
        return done.stdout.strip()

    def remote(script):
        return over("ssh", host, script, seconds=site.ssh_seconds)

    require(remote("uname -sm") == " ".join(os.uname()[i] for i in (0, 4)), "系统或芯片不同，不能用同一个程序")
    service = f"gui/$(id -u)/{shlex.quote(device['service'])}"
    home = remote(f"launchctl print {service} | sed -n 's/^[[:space:]]*ALEX_HOME => //p'")
    require(home, "上面的服务没有在运行，或者它的 plist 没写 ALEX_HOME，换上去会找不到这台设备的登记信息")
    remote(f"test -d {shlex.quote(home)} || {{ echo {shlex.quote('服务写的数据目录 ' + home + ' 不存在')}; exit 1; }}")
    draft = f"{target}.release"
    over("scp", "-q", str(program), f"{host}:{draft}", seconds=10 * site.ssh_seconds)
    require(remote(f"shasum -a 256 {shlex.quote(draft)}").split()[0] == digest(program), "送过去的程序不完整")
    remote(f"chmod 700 {shlex.quote(draft)} && mv {shlex.quote(draft)} {shlex.quote(target)} && launchctl kickstart -k {service}")
    deadline = time.monotonic() + 60
    while look(site).programs.get(name) != commit:
        require(time.monotonic() < deadline, "换完 60 秒还没有带着新版连回来")
        pause(0.5)
    return True


def update_devices(site, program, commit, interrupt, quick, keep_tasks):
    if site.remotes and not quick:
        try:
            run = ci_result.latest(commit)
        except ci_result.Unknown:
            run = None
        require(not ci_result.failed(run), "这个提交在 GitHub 上没有通过，其他设备不更新。")
    left = []
    for device in site.remotes:
        try:
            if keep_tasks and not interrupt:
                node = next((node for node in fetch(site.url, "/api/v1/nodes")["nodes"] or [] if node["Name"] == device["name"]), None)
                if node and at_work(node) and node.get("Commit") != commit:
                    say(f"{device['name']}：上面有事在跑，这次不换，空闲后再运行一次 apply。")
                    continue
            changed = update_device(site, device, program, commit, interrupt)
            say(f"{device['name']}：{'已更新到' if changed else '已经是'} {commit[:8]}。")
        except (Stop, *NO_ANSWER) as error:
            left.append(f"{device['name']} 没有更新：{error}")
    require(not left, "；".join(left) + "。正式站不受影响，再跑一次 apply 只补没更新的设备。")


BASES_PER_PLATFORM = 8


def remember_bases(site, placed, commit):
    """按已发布的完整提交保留设备升级基线。缓存失败不能挡住全量升级。"""
    folder = site.home / "releases"
    if not re.fullmatch(r"[0-9a-f]{40}", commit) or folder.is_symlink():
        return
    # 同平台升级用 Hub 自身的程序，其他平台只认此次实际放好的包。
    programs = {name: folder / name for name in placed}
    programs.setdefault(HERE, site.program)
    priority = {}
    try:
        for node in fetch(site.url, "/api/v1/nodes")["nodes"] or []:
            if isinstance(node, dict) and isinstance(node.get("Commit"), str):
                key = node["Commit"]
                priority[key] = max(priority.get(key, 0), 2 if node.get("Status") == "online" else 1)
    except (*NO_ANSWER, TypeError):
        pass  # 取不到设备清单时仍可按时间保留。
    for name, program in programs.items():
        if not re.fullmatch(r"alex-(?:darwin|linux)-(?:amd64|arm64)", name):
            continue
        prefix = name + ".base-"
        try:
            if program.is_symlink() or not program.is_file() or not 0 < program.stat().st_size <= (96 << 20):
                continue
            folder.mkdir(mode=0o700, exist_ok=True)
            dest = folder / (prefix + commit)
            if dest.is_symlink() or dest.exists() and not dest.is_file():
                continue
            saved = []
            for path in folder.glob(prefix + "*"):
                key = path.name[len(prefix):]
                if key != commit and re.fullmatch(r"[0-9a-f]{40}", key) and not path.is_symlink() and path.is_file():
                    saved.append((priority.get(key, 0), path.stat().st_mtime_ns, path))
            with tempfile.TemporaryDirectory(dir=folder) as tmp:
                link = Path(tmp) / "base"
                # 不能用硬链接：macOS 会把在跑的程序认成另一个名字，已经允许的文件夹又要重新允许。
                place(program, link, clone=True)
                # 先腾出名额。旧文件不可移除时不再增加缓存。
                for _, _, path in sorted(saved, reverse=True)[BASES_PER_PLATFORM - 1:]:
                    path.unlink()
                os.replace(link, dest)
        except OSError as error:
            say(f"{name} 差分基线未能更新：{error}。仍可全量升级。")


def packages(evidence, commit):
    """证据目录里这个提交给各平台造的程序，和不能用的各是为什么。"""
    ready, refused = [], []
    needle = commit.encode()
    source = evidence / "releases"
    for path in sorted(source.iterdir()) if source.is_dir() else ():
        if path.name not in PLATFORMS:
            continue
        if path.is_symlink() or not path.is_file():
            refused.append(f"{path.name} 不是普通文件")
            continue
        found = False
        with open(path, "rb") as program:
            if os.fstat(program.fileno()).st_size:
                with mmap.mmap(program.fileno(), 0, access=mmap.ACCESS_READ) as view:
                    found = view.find(needle) >= 0
        if not found:
            refused.append(f"{path.name} 不是 {commit[:8]} 造的")
            continue
        ready.append(path)
    return ready, refused


def stage_packages(site, evidence, commit):
    """设备页要给别的平台的设备换程序，总台手里得有同一提交造的那个平台的。
    回归保留候选时一并造好，放在证据目录的 releases 里；这里放进 $ALEX_HOME/releases，总台按提交号和平台认，用到时才核对。
    没放进去的原因写在返回的第二个列表里：证据里压根没有的只是提醒，有但对不上的算没做成。"""
    source = evidence / "releases"
    if not source.is_dir():
        return [], [], "证据目录里没有其他平台的程序，设备页暂时不能给别的平台的设备换程序。下次跑回归时设 ALEX_KEEP_TEST_BUILD=1，或在同一提交运行 make build-releases 放进 " + str(site.home / "releases")
    placed, refused = packages(evidence, commit)
    if not placed:
        return [], refused, ""
    target = site.home / "releases"
    target.mkdir(mode=0o700, exist_ok=True)
    for path in placed:
        current, source = target / path.name, signed(site, evidence, path, path.name)
        # 保留上一个平台包供差分，重试同一版不能冲掉它。做不到仍可发全量。
        with contextlib.suppress(OSError):
            if not current.is_symlink() and current.is_file() and not same(site, current, source):
                with tempfile.TemporaryDirectory(dir=target) as folder:
                    prior = Path(folder) / "previous"
                    os.link(current, prior, follow_symlinks=False)
                    os.replace(prior, target / (path.name + ".previous"))
        place(source, current)
        os.chmod(current, 0o700)
    return [path.name for path in placed], refused, ""


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--site", required=True, help="本机登记文件，放在仓库外；格式见 scripts/release.example.json")
    parser.add_argument("--evidence", type=Path, required=True, help="make regression 的证据目录")
    parser.add_argument("--interrupt", action="store_true", help="打断还在跑、排队或等审批的事")
    parser.add_argument("--keep-tasks", action="store_true", help="有事在跑时也换：只重启 Hub，节点进程和在忙的其他设备空闲后再换")
    parser.add_argument("--without-linux", action="store_true", help="没有 Linux 上的结果也换，只用于急修。明确没通过的不放行")
    parser.add_argument("--quick", action="store_true", help="开发分支快速上线：只认定向检查，不等 GitHub 和 Linux。试装、备份和回读照旧")
    parser.add_argument("action", nargs="?", choices=("check", "apply"), default="check")
    args = parser.parse_args()
    os.umask(0o077)

    for number in INTERRUPTS:
        signal.signal(number, interrupted)
    site, evidence, apply = load_site(args.site), args.evidence.resolve(), args.action == "apply"
    try:
        site.records.mkdir(mode=0o700, parents=True, exist_ok=True)
        (site.records / ".lock").open("a").close()
    except OSError as error:
        raise Stop(f"记录目录写不进去：{error}。没有它不能换，也不能接着换。\n正式站没有动，{condition(site)[1]}")
    with locked(site.records / ".lock", 0, "另一个发布正在进行"):
        last, halfway, unread = {}, None, ""
        for path in sorted(site.records.glob("*/record.json"), key=lambda path: path.stat().st_mtime):
            try:
                record = json.loads(path.read_text())
                phase = record["phase"]
            except (OSError, ValueError, KeyError, TypeError) as error:
                last, halfway = {"phase": "switching"}, None
                unread = f"上一次发布的记录 {path} 坏了，读不出来：{type(error).__name__} {error}。\n把文件夹 {path.parent} 整个移到 {site.records} 外面，再运行一次同一条命令。里面可能有换之前的数据库，先别删。"
                continue
            if phase == "checking":  # 试装时被强杀，留下了私人数据的副本和开着它的 Hub
                subprocess.run(["pkill", "-KILL", "-f", re.escape(f"{path.parent}/") + r"alex\.new hub "])
                shutil.rmtree(path.parent)
            elif phase in ("switching", "failed", "done"):
                last, halfway, unread = record, path.parent, ""
        try:
            require(not unread, unread)
            checked = check(site, evidence, last, apply, args.interrupt, args.without_linux, args.quick, args.keep_tasks)
            if apply and checked:
                if args.keep_tasks and not args.interrupt:
                    wait_for_upgrades(site)
                about_to_switch(site, *checked)
        except BaseException as error:
            with uninterrupted():
                left = without_switching(site, halfway, last, apply)
            if isinstance(error, Stop):
                raise Stop(f"{error}\n{left}")
            say(left)
            raise
        if not apply:
            say(f"只做了检查和试装，确认后加 apply 切换。{without_switching(site, halfway, last, apply)}")
            return
        if checked:
            switch(site, *checked, args.keep_tasks and not args.interrupt)
        elif last.get("phase") == "switching":
            note(halfway, last, phase="done", finished_at=clock())
        program, commit = candidate(evidence, args.quick)
        program = signed(site, evidence, program, HERE)
        left = []
        try:
            update_devices(site, program, commit, args.interrupt, args.quick, args.keep_tasks)
        except Stop as error:
            left.append(str(error))
        # 换完了再备安装包：备不成不影响正式站，只是设备页暂时没有别的平台的程序可给。
        try:
            placed, refused, absent = stage_packages(site, evidence, commit)
            remember_bases(site, placed, commit)
        except OSError as error:
            placed, refused, absent = [], [f"放不进 {site.home / 'releases'}：{error}"], ""
        if placed:
            say(f"设备页可以给别的平台的设备换程序了：{'、'.join(placed)} 已放进 {site.home / 'releases'}。")
        if absent:
            say(absent)
        if refused:
            left.append("没有备好设备安装包：" + "；".join(refused) + "。设备页暂时不能给这些平台的设备换程序。")
    if not args.quick:
        try:
            seen_on_github(commit)
        except Stop as error:
            left.append(str(error))
    require(not left, "\n".join(left))


if __name__ == "__main__":
    try:
        main()
    except Stop as error:
        sys.exit(str(error))
    except (OSError, ValueError, KeyError, sqlite3.Error) as error:
        sys.exit(f"没有做成：{type(error).__name__} {error}")
