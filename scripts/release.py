#!/usr/bin/env python3
"""把回归通过的构建换到正式站。用法和恢复步骤见 docs/release.md。

  release.py --site 登记文件 --evidence 回归证据目录          只检查和试装
  release.py --site 登记文件 --evidence 回归证据目录 apply    试装通过后切换
  release.py --site 登记文件 recover                         收拾中断的切换：能换完就换完，不能就退回
  release.py --site 登记文件 rollback                        退回最近一次还在用的切换

退回要停站。还有事在跑时，recover 和 rollback 会先说明再停下，加 --interrupt 才打断它们。
"""
import argparse
import contextlib
import fcntl
import hashlib
import http.client
import json
import os
import re
import shutil
import signal
import sqlite3
import subprocess
import sys
import tempfile
import time
import urllib.parse
import urllib.request
import zipfile
from pathlib import Path
from types import SimpleNamespace

REPO = Path(__file__).resolve().parent.parent
TABLES = ("chats", "threads", "sessions", "messages", "instructions", "missions", "tasks", "projects", "triggers", "approvals")
UNFINISHED = ("stopping", "switching", "rolling_back")
DATABASE = ("alex.db-wal", "alex.db")
INTERRUPTS = (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)
NO_ANSWER = (OSError, ValueError, KeyError, http.client.HTTPException)
TAKEN_OVER = "退回前的版本已经接手过，请核对结果"
DOMAIN = f"gui/{os.getuid()}"
DIRECT = urllib.request.build_opener(urllib.request.ProxyHandler({}))


class Stop(Exception):
    """不能继续，原因直接给人看。"""


def require(ok, message):
    if not ok:
        raise Stop(message)


def say(text):
    # 终端关掉后输出会报错，不能让它打断退回。
    with contextlib.suppress(OSError):
        print(text, flush=True)


def load_site(path):
    path = Path(path).expanduser().resolve()
    require(REPO not in path.parents, "登记文件含本机目录和服务名，请放在仓库外面")
    raw = json.loads(path.read_text())
    absent = [key for key in ("program", "home", "url", "records", "launch_agents", "services", "devices", "wait_seconds") if key not in raw]
    require(not absent, f"登记文件缺 {'、'.join(absent)}")
    site = SimpleNamespace(url=raw["url"].rstrip("/"), services=raw["services"], devices=raw["devices"], wait_seconds=raw["wait_seconds"])
    for key in ("program", "home", "records", "launch_agents"):
        value = Path(raw[key]).expanduser()
        require(value.is_absolute(), f"登记文件里的 {key} 要写完整路径")
        setattr(site, key, value)
    return site


def digest(path):
    with open(path, "rb") as source:
        found = hashlib.sha256()
        for block in iter(lambda: source.read(1 << 20), b""):
            found.update(block)
    return found.hexdigest()


def run(*command, env=None):
    done = subprocess.run([str(part) for part in command], env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    require(done.returncode == 0, f"{Path(command[0]).name} {command[1]} {command[2]} 失败：{done.stdout.strip()[-600:]}")
    return done.stdout


def commit_of(program):
    return json.loads(run(program, "version", "--json"))["commit"]


def fetch(base, path):
    with DIRECT.open(base + path, timeout=5) as response:
        return json.load(response)


def place(source, target):
    """写完整再换上去：任何时候被打断，target 都是旧的或新的，不会是半份。"""
    draft = target.with_name(f".{target.name}.release")
    with open(source, "rb") as old, open(draft, "wb") as new:
        shutil.copyfileobj(old, new, 1 << 20)
        new.flush()
        os.fsync(new.fileno())
    os.chmod(draft, (target if target.exists() else source).stat().st_mode & 0o777)
    os.replace(draft, target)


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
                time.sleep(0.2)
        yield


def hub_stopped(site):
    # Hub 运行时一直占着这把锁。拿到它，才说明数据库确实没有人在写。
    return locked(site.home / ".hub.lock", 30, "Hub 停了 30 秒还没退出")


# ---- 正式站 ----


def launchctl(*command):
    # 终端按 Ctrl-C 会发给整个进程组。它在退回途中被打断，服务就停在那里，所以另开一组。
    return subprocess.run(["launchctl", *command], start_new_session=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)


def registered(name):
    found = launchctl("print", f"{DOMAIN}/{name}").returncode
    require(found in (0, 113), f"查不到服务 {name} 的状态")
    return found == 0


def plist(site, name):
    return site.launch_agents / f"{name}.plist"


def service(site, name, up):
    if registered(name) == up:
        return
    done = launchctl("bootstrap", DOMAIN, str(plist(site, name))) if up else launchctl("bootout", f"{DOMAIN}/{name}")
    # bootout 只是受理，名字要过几秒才消失；没消失就 bootstrap 会失败。所以看结果，不看返回码。
    deadline = time.monotonic() + 30
    while registered(name) != up:
        require(time.monotonic() < deadline, f"服务 {name} {'启动' if up else '停止'}失败：{done.stdout.strip()}")
        time.sleep(0.2)


def start_all(site):
    for name in site.services:
        service(site, name, True)


def stop_all(site):
    for name in reversed(site.services):
        service(site, name, False)


def look(site):
    status = fetch(site.url, "/api/v1/status")
    nodes = fetch(site.url, "/api/v1/nodes")["nodes"] or []
    feishu = fetch(site.url, "/api/v1/channels/feishu/status")
    slots = status["slot_status"]
    return SimpleNamespace(
        commit=status["version"]["commit"],
        # 三处说的是同一批事，相加会重复算。
        busy=max(slots["active"] + slots["waiting_approval"] + slots["queued"], status["pending_approvals"], sum(node["ActiveSlots"] for node in nodes)),
        online=sorted(node["Name"] for node in nodes if node["Status"] == "online"),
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
            time.sleep(2)  # 隔两秒再看一次，排除刚起来就退出
            now, problem = shortfall(site, commit, devices, feishu)
            if not problem:
                return now
        require(time.monotonic() < deadline, f"等了 {round(seconds)} 秒，{problem}")
        time.sleep(0.5)


def outside_station(site):
    """从正式站自己的对话里发起时，停设备服务会把这个脚本一起停掉，正式站就停在半路。"""
    pid = os.getppid()
    while pid > 1:
        found = subprocess.run(["ps", "-ww", "-o", "ppid=,args=", "-p", str(pid)], stdout=subprocess.PIPE, text=True).stdout.split(None, 1)
        if len(found) != 2:
            return
        require(not found[1].startswith(f"{site.program} "), "不能从正式站自己的对话里运行：停服务时会把这个脚本一起停掉。请在别处的终端里运行，正式站没有动")
        pid = int(found[0])


def free_to_switch(site, now):
    outside_station(site)
    require(not now.busy, "还有事情在跑、排队或等审批，正式站没有动")
    absent = [name for name in site.devices if name not in now.online]
    require(not absent, f"设备 {'、'.join(absent)} 现在就不在线，换完没法确认它连得回来，正式站没有动")


def free_to_roll_back(site, folder, record, interrupt):
    """停了站才发现退不成就晚了，所以先看清楚。"""
    needed = ["alex.previous"] + (["original/alex.db"] if record.get("original") and record.get("data") != "restored" else [])
    absent = [name for name in needed if not (folder / name).is_file()]
    require(not absent, f"{folder} 里的 {'、'.join(absent)} 不在了，没有它退不回去，正式站没有动")
    try:
        busy = look(site).busy
    except NO_ANSWER:
        return
    require(interrupt or not busy, f"还有 {busy} 件事在跑、排队或等审批，退回会打断它们，正式站没有动。可以等它们结束，或者加 --interrupt 确认打断")
    if busy:
        say(f"会打断 {busy} 件在跑、排队或等审批的事。")


# ---- 检查和试装 ----


def candidate(evidence):
    program = evidence / "alex"
    require(program.is_file(), "证据目录里没有候选程序，跑回归时要设 ALEX_KEEP_TEST_BUILD=1")
    try:
        build = (evidence / "build.log").read_text()
        require(f"{digest(program)}  bin/alex" in build, "候选程序和构建记录对不上")
        commit = commit_of(program)
        require(re.fullmatch(r"[0-9a-f]{40}", commit) and f"commit={commit})" in build, "候选程序不是从干净的提交构建的")
        flows = json.loads((evidence / "local/flows.json").read_text())
        require(flows["tests"] and not flows["failed"] and not flows["missing"], "浏览器用例没有全部通过")
        require((evidence / "local/report/index.html").is_file(), "缺浏览器报告")
        gates = json.loads((evidence / "gates.json").read_text())
        require(not gates["failed"] and not gates["missing"] and set(gates["skipped"]) <= {"TestScenariosLive"}, "Go 用例没有全部通过")
        require("0 issues." in (evidence / "lint.log").read_text(), "静态检查没有通过")
        score = json.loads((evidence / "candidate.json").read_text())
        require("Eval Compare: PASS" in (evidence / "eval.log").read_text() and score["passed_tasks"] == score["total_tasks"] and not score["security_bypass"], "评测没有通过")
    except FileNotFoundError as error:
        raise Stop(f"回归证据不全，缺 {Path(error.filename).name}")
    return program, commit


def database(path):
    """只用来打开副本，或停站后没人在用的库。macOS 自带的 SQLite 不能只读打开刚关好的 WAL 库，所以用读写方式。"""
    return contextlib.closing(sqlite3.connect(f"file:{urllib.parse.quote(str(path))}?mode=rw", uri=True))


def rows(db, query, *values):
    found = db.execute(query, values)
    names = [column[0] for column in found.description]
    return [dict(zip(names, row)) for row in found]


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


def due(path, seconds):
    limit = time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime(time.time() + seconds))
    with database(path) as db:
        return rows(db, "SELECT * FROM triggers WHERE enabled=1 AND paused_by_restore=0 AND kind NOT IN ('event','webhook')"
                    " AND next_run_at NOT LIKE '0001-%' AND substr(next_run_at,1,19)<=? ORDER BY name", limit)


def try_serving(program, commit, env):
    """在随机回环端口启动一次，返回从启动到能回答用了几秒。"""
    log = Path(env["HOME"]) / "serve.log"
    started = time.monotonic()
    with open(log, "w") as out:
        hub = subprocess.Popen([str(program), "hub", "serve", "--addr", "127.0.0.1:0", "--local-node=false"], env=env, stdout=out, stderr=out)
    try:
        while True:
            address = re.search(r"listening on (http://127\.0\.0\.1:\d+)", log.read_text())
            if address:
                break
            require(hub.poll() is None, f"启动就退出了：{log.read_text().strip()[-600:]}")
            require(time.monotonic() - started < 600, "10 分钟还没启动好")
            time.sleep(0.05)
        require(fetch(address[1], "/api/v1/status")["version"]["commit"] == commit, "运行的提交号不对")
        return round(time.monotonic() - started, 1)
    finally:
        hub.terminate()
        try:
            hub.wait(15)
        except subprocess.TimeoutExpired:
            hub.kill()
            hub.wait()


def rehearse(site, new, commit, running, trial):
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
    changes = sorted(name for name in {**before, **after} if name != "version" and before.get(name) != after.get(name))
    # 从试装目录里启动，中途被杀后才认得出它是试装留下的。
    old = trial / "alex"
    shutil.copy2(site.program, old)
    try:
        try_serving(old, running, env)
        reopens = True
    except Stop:
        reopens = False
    require(reopens or before != after, "表结构没有变，旧版却打不开新版用过的数据库，坏了退不回来")
    limit = max(site.wait_seconds, 4 * (migrate + start))
    return {
        "schema": [before["version"], after["version"]], "changes": changes, "rows": counts,
        "migrate_seconds": migrate, "start_seconds": start, "limit_seconds": round(limit),
        "old_version_reopens": reopens,
        # 切换时跑起来的定时，遇上连数据一起退，这次的结果就只剩在搁置的库里。
        "due_soon": [row["name"] for row in due(trial / "alex.db", 2 * limit + 60) if row["kind"] != "condition"] if before != after else [],
    }


def check(site, evidence, keep):
    program, commit = candidate(evidence)
    try:
        now = look(site)
    except OSError:
        raise Stop(f"正式站 {site.url} 没有响应，先让它恢复正常再发布")
    require(not site.program.is_symlink(), "登记的程序是个链接，请登记真实文件")
    for name in site.services:
        require(registered(name) and plist(site, name).is_file(), f"服务 {name} 没有在运行，或者找不到它的 plist，先核对登记文件")
    require(commit_of(site.program) == now.commit, "正式站运行的版本和磁盘上的程序不一样，先查清楚再发布")
    if digest(program) == digest(site.program):
        say(f"正式站已经是 {commit[:8]}，不用换。")
        return None
    ancestor = subprocess.run(["git", "-C", str(REPO), "merge-base", "--is-ancestor", now.commit, commit], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    require(ancestor.returncode == 0, f"候选提交 {commit[:8]} 不包含正式站现在的提交 {now.commit[:8]}，换过去会丢掉已经上线的改动")
    if keep:
        free_to_switch(site, now)

    folder = Path(tempfile.mkdtemp(prefix=f"{time.strftime('%Y%m%d-%H%M%S')}-{commit[:8]}-", dir=site.records))
    new, trial = folder / "alex.new", folder / "trial"
    record = {"phase": "checking", "from": now.commit, "to": commit, "started_at": clock()}
    note(folder, record)
    passed = False
    try:
        trial.mkdir()
        shutil.copy2(program, new)
        found = rehearse(site, new, commit, now.commit, trial)
        record.update(trial=found, new_sha256=digest(new), feishu=now.feishu)
        if keep:
            os.replace(trial / "before.zip", folder / "before.zip")
        passed = True
    except Exception as error:
        record["reason"] = str(error)
        raise Stop(f"试装没有通过，正式站没有动：{error}")
    finally:
        shutil.rmtree(trial, ignore_errors=True)
        if not (keep and passed):
            new.unlink(missing_ok=True)
        note(folder, record, phase="checked" if passed else "refused")

    schema, stop = found["schema"], round(found["migrate_seconds"] + found["start_seconds"]) + 10
    say(f"从 {now.commit[:8]} 换到 {commit[:8]}。")
    if schema[0] == schema[1] and not found["changes"]:
        say(f"数据库：不变，第 {schema[0]} 版。")
    else:
        say(f"数据库：会改，第 {schema[0]} 版 → 第 {schema[1]} 版，变化：{'、'.join(found['changes']) or '只改版本号'}。")
    say(f"试装：打开数据副本用 {found['migrate_seconds']} 秒，启动用 {found['start_seconds']} 秒。")
    say(f"切换：预计停站约 {stop} 秒，最多等 {found['limit_seconds']} 秒，不成就退回。")
    say("主要表行数：" + "、".join(f"{name} {count}" for name, count in found["rows"].items()) + "。")
    say(f"在线设备：{'、'.join(now.online) or '没有'}。只更换登记的这几个服务，其他设备要各自更新。")
    if now.busy:
        say(f"现在有 {now.busy} 件事在跑、排队或等审批，要等它们结束才能切换。")
    if found["due_soon"]:
        say(f"定时「{'」「'.join(found['due_soon'])}」马上要跑，要等它跑完才能切换。")
    say(f"记录：{folder / 'record.json'}")
    return folder, record


# ---- 切换和退回 ----


def switch(site, folder, record):
    try:
        require(not record["trial"]["due_soon"], "有定时马上要跑，这次又会改数据库，等它跑完再切换")
        free_to_switch(site, look(site))
        size = sum((site.home / name).stat().st_size for name in DATABASE if (site.home / name).exists())
        require(shutil.disk_usage(site.records).free > 3 * size + (1 << 30), "磁盘剩余空间不够再留一份数据库，正式站没有动")
        place(site.program, folder / "alex.previous")
    except BaseException:
        for path in folder.iterdir():
            if path.name != "record.json":
                path.unlink()
        raise
    note(folder, record, phase="stopping", stopped_at=clock())
    try:
        stop_all(site)
        with hub_stopped(site):
            original = folder / "original"
            original.mkdir()
            for name in DATABASE:
                if (site.home / name).exists():
                    place(site.home / name, original / name)
            layout(original / "alex.db")
            note(folder, record, phase="switching", original=True)
            place(folder / "alex.new", site.program)
    except BaseException as error:
        give_up(site, folder, record, error)
    finish(site, folder, record)


def finish(site, folder, record, in_use=False):
    try:
        start_all(site)
        now = wait_for(site, record["to"], record["trial"]["limit_seconds"], site.devices, record["feishu"])
        note(folder, record, phase="done", finished_at=clock())
    except BaseException as error:
        if in_use:
            raise Stop(f"新版在运行，但是{error}。它可能已经用了一阵，没有自动退回：处理好再运行 recover，或者运行 rollback 退回")
        give_up(site, folder, record, error)
    say(f"已换到 {record['to'][:8]}。在线设备：{'、'.join(now.online)}。")
    say(f"旧程序、停站时的数据库和备份留在 {folder}，确认没问题后可以整个删掉。")


def give_up(site, folder, record, error):
    roll_back(site, folder, record, f"新版没有换成，{str(error) or type(error).__name__}")
    raise Stop("这次没有换成。")


def roll_back(site, folder, record, reason):
    # 退到一半不再理会中断。不能用 SIG_IGN：子进程会继承，拉起的服务就收不到停止信号。
    for number in INTERRUPTS:
        signal.signal(number, lambda *_: None)
    say(f"正在退回：{reason}。")
    try:
        note(folder, record, phase="rolling_back", reason=reason)
        stop_all(site)
        with hub_stopped(site):
            # 先换程序，再换数据库。旧程序打不开新库，停在两步之间时电脑重启也不要紧；反过来，新版会把刚换回的旧库又升一次级。
            if digest(site.program) != digest(folder / "alex.previous"):
                place(folder / "alex.previous", site.program)
            # 没留下原始库，说明新版还没有启动过，数据没人动过。
            if record.get("original") and record.get("data") != "restored" and database_changed(site, folder, record):
                put_back_database(site, folder, record)
        start_all(site)
        # 旧版是最后的退路，多等一会儿；设备没回来不算退回失败，再停一次站也叫不回它。
        now = wait_for(site, record["from"], max(60, record["trial"]["limit_seconds"]))
    except BaseException as error:
        raise Stop(f"退回没有完成：{error}。正式站现在可能停着，处理后再运行 recover，它会接着退。记录：{folder}")
    note(folder, record, phase="rolled_back", finished_at=clock())
    say(f"已退回 {record['from'][:8]}。")
    if record.get("data"):
        say(f"数据库换回停站时的原样。{record['stopped_at']} 到 {record['finished_at']} 之间写入的内容没有自动放回，留在 {'、'.join(str(folder / name) for name in record['set_aside'])}。")
        for line in record["settled"]:
            say(line)
    else:
        say("数据库没有变化，期间写入的内容都在。")
    absent = [name for name in site.devices if name not in now.online]
    if absent:
        say(f"设备 {'、'.join(absent)} 还没有连回来，请单独查看。")


def database_changed(site, folder, record):
    if record.get("data") == "restoring":
        return True
    try:
        return layout(site.home / "alex.db") != layout(folder / "original/alex.db")
    except (sqlite3.Error, TypeError):
        return True


def put_back_database(site, folder, record):
    # 中途被杀会整个重来，新版的库可能已经挪走了。
    moved, ready = folder / "set-aside-1/alex.db", folder / "ready"
    shutil.rmtree(ready, ignore_errors=True)
    ready.mkdir()
    settled = settle(folder / "original/alex.db", moved if moved.exists() else site.home / "alex.db", ready / "alex.db")
    asides = record.get("set_aside") or ["set-aside-1"]
    moving = [name for name in ("alex.db-shm", *DATABASE) if (site.home / name).exists()]
    if any((folder / asides[-1] / name).exists() for name in moving):
        asides = [*asides, f"set-aside-{len(asides) + 1}"]
    note(folder, record, data="restoring", set_aside=asides, settled=settled)
    (folder / asides[-1]).mkdir(exist_ok=True)
    for name in moving:
        shutil.move(str(site.home / name), str(folder / asides[-1] / name))
    place(ready / "alex.db", site.home / "alex.db")
    note(folder, record, data="restored")
    shutil.rmtree(ready, ignore_errors=True)


def settle(original, later, ready):
    """复制一份原始库。里面还写着“要做”、新版其实已经做过的事，照新版的结果标好，旧版启动后才不会再做一遍。"""
    with database(original) as old, contextlib.closing(sqlite3.connect(ready)) as copy:
        old.backup(copy)
    try:
        runs, replies, orders = done_by_new_version(ready, later)
        sure = True
    except sqlite3.Error:
        # 新版改动了这几张表，或者把库写坏了。对不上时宁可停下来问，不冒重做的险。
        runs = [{**row, "enabled": 0} for row in due(ready, 0)]
        with database(ready) as db:
            replies = rows(db, "SELECT id,'needs_review' AS status FROM outbox WHERE status='pending'")
            orders = rows(db, "SELECT id FROM instructions WHERE status='pending'")
        sure = False
    waits = [{**row, "reason": TAKEN_OVER} for row in runs if row["kind"] == "condition"]
    orders = [{**row, "reason": TAKEN_OVER} for row in orders]
    with database(ready) as db:
        with db:
            db.executemany("UPDATE triggers SET enabled=:enabled,next_run_at=:next_run_at,last_run_at=:last_run_at,run_count=:run_count WHERE id=:id", runs)
            db.executemany("DELETE FROM trigger_runs WHERE trigger_id=:id", runs)
            db.executemany("UPDATE outbox SET status=:status WHERE id=:id", replies)
            db.executemany(
                "UPDATE mission_workspace SET control_json=json_set(control_json,'$.phase','review','$.asked',json('true'),'$.detail',:reason,'$.wait_id','')"
                " WHERE json_extract(nullif(control_json,''),'$.wait_id')=:id", waits)
            db.executemany("UPDATE tasks SET status='blocked',report_summary=:reason WHERE id=(SELECT json_extract(item,'$.advance.task_id') FROM instructions WHERE id=:id)", orders)
            db.executemany(
                "UPDATE instructions SET item=json_replace(json_set(item,'$.status','needs_review','$.restored',json('true'),'$.error',:reason),'$.advance.state','needs_review')"
                " WHERE id=:id", orders)
        db.execute("PRAGMA journal_mode=DELETE")  # 收成一个文件，换上去才是一步
    lines = []
    names = "".join(f"「{row['name']}」" for row in runs if row["kind"] != "condition")
    if names:
        lines.append(f"定时{names}" + ("在新版里已经跑过、停用或删掉了，旧版不会补跑。" if sure else "到过点，查不出新版跑没跑过，先停用了，核对后再打开。"))
    if waits or orders:
        lines.append(f"事项里有 {len(waits) + len(orders)} 个等待或指令，{'新版已经接手' if sure else '查不出新版接手没有'}，标成了待核对，不会自动再做。")
    unsure = sum(row["status"] == "needs_review" for row in replies)
    if unsure:
        lines.append(f"有 {unsure} 条飞书回复查不出发没发出，标成了待核对，不会自动补发。")
    return lines


def done_by_new_version(ready, later):
    with database(ready) as db:
        db.execute("ATTACH ? AS later", (f"file:{urllib.parse.quote(str(later))}?mode=rw",))
        return (
            rows(db, "SELECT t.id,t.name,t.kind,ifnull(n.enabled,0) AS enabled,ifnull(n.next_run_at,t.next_run_at) AS next_run_at,"
                 "ifnull(n.last_run_at,t.last_run_at) AS last_run_at,ifnull(n.run_count,t.run_count) AS run_count"
                 " FROM main.triggers t LEFT JOIN later.triggers n ON n.id=t.id"
                 " WHERE t.enabled=1 AND t.paused_by_restore=0 AND t.kind NOT IN ('event','webhook')"
                 " AND (n.id IS NULL OR n.enabled=0 OR n.run_count>t.run_count OR n.coalesced_count>t.coalesced_count) ORDER BY t.name"),
            rows(db, "SELECT t.id,ifnull(n.status,'needs_review') AS status FROM main.outbox t LEFT JOIN later.outbox n ON n.id=t.id WHERE t.status='pending'"),
            rows(db, "SELECT t.id FROM main.instructions t LEFT JOIN later.instructions n ON n.id=t.id WHERE t.status='pending' AND ifnull(n.status,'')<>'pending'"),
        )


def recover(site, folder, record, interrupt):
    outside_station(site)
    if record["phase"] == "switching" and digest(site.program) == record["new_sha256"]:
        finish(site, folder, record, in_use=not shortfall(site, record["to"], (), False)[1])
    else:
        free_to_roll_back(site, folder, record, interrupt)
        roll_back(site, folder, record, record.get("reason") or "上次切换中断了")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--site", required=True, help="本机登记文件，放在仓库外；格式见 scripts/release.example.json")
    parser.add_argument("--evidence", type=Path, help="make regression 的证据目录")
    parser.add_argument("--interrupt", action="store_true", help="退回时打断还在跑的事")
    parser.add_argument("action", nargs="?", choices=("check", "apply", "recover", "rollback"), default="check")
    args = parser.parse_args()
    if args.action in ("check", "apply") and not args.evidence:
        parser.error("需要 --evidence")
    os.umask(0o077)

    def interrupted(number, _):
        raise SystemExit(f"收到信号 {number}")

    for number in INTERRUPTS:
        signal.signal(number, interrupted)
    site = load_site(args.site)
    site.records.mkdir(mode=0o700, parents=True, exist_ok=True)
    with locked(site.records / ".lock", 0, "另一个发布正在进行"):
        records = [(path.parent, json.loads(path.read_text())) for path in sorted(site.records.glob("*/record.json"))]
        for folder, record in records:
            if record["phase"] == "checking":  # 试装时被强杀，留下了私人数据的副本和开着它的 Hub
                subprocess.run(["pkill", "-KILL", "-f", re.escape(f"{folder}/") + r"(alex\.new|trial/alex) hub "])
                shutil.rmtree(folder)
        folder, record = next((entry for entry in reversed(records) if entry[1]["phase"] in (*UNFINISHED, "done")), (None, {"phase": ""}))
        unfinished = record["phase"] in UNFINISHED
        if args.action == "recover":
            if unfinished:
                recover(site, folder, record, args.interrupt)
            else:
                say("没有中断的切换。")
            return
        if args.action == "rollback":
            require(folder, "没有可以退回的切换")
            require(unfinished or digest(site.program) == record["new_sha256"], "正式站现在的程序不是最近那次换上的，不能照那份记录退回")
            outside_station(site)
            free_to_roll_back(site, folder, record, args.interrupt)
            roll_back(site, folder, record, "手动退回")
            return
        require(not unfinished, "上次切换停在半路，先运行 recover 收拾好")
        checked = check(site, args.evidence.resolve(), args.action == "apply")
        if not checked:
            return
        if args.action == "apply":
            switch(site, *checked)
        else:
            say("只做了检查和试装，正式站没有动。确认后加 apply 切换。")


if __name__ == "__main__":
    try:
        main()
    except Stop as error:
        sys.exit(str(error))
    except (OSError, ValueError, KeyError, sqlite3.Error) as error:
        sys.exit(f"没有做成：{type(error).__name__} {error}")
