"""Focused offline checks. Results are deliberately separate from a release receipt."""
import argparse
from concurrent.futures import ThreadPoolExecutor
from functools import cache
import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import shutil
import subprocess
import sys
import tempfile
import time

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent
# These files run with the fake device and a real browser over the owner entry.
CI = {"owner-https", "task-sync", "task-pane", "queue-status", "mission-review", "table-reader", "availability", "feishu-day"}
MANAGED = "docs/design/prototypes/managed.html"
LARK_FIXTURE = ("plugins/larkagentx/source.py", "plugins/larkagentx/test_source.py", "plugins/messages-example/source.py")
# Shared inputs still need the core flows when an unrelated, more specific
# edit is saved in the same batch. Feature-specific helpers stay focused.
SHARED = {"tests/ux/" + name for name in (
    "fixture.js", "fixture-db.js", "device.js", "seed.js", "browser-health.js",
    "playwright.config.js", "required.js", "package.json", "package-lock.json",
)}
# These are first checks for changed paths, not a substitute for the full run.
FEATURE_FLOWS = {
    r"/(?:hub/(?:desk(?:_tools)?|reception)|store/desk|protocol/desk)(?:_test)?[.]go|/home/desk[.]tsx|/deskcard[.]tsx": {"front-desk"},
    r"/hub/missions_http[.]go|/(?:taskpane|itemspage|talk|chatpage)[.]tsx": {"mission-autonomy", "task-pane", "task-session"},
    r"/useprofilefield[.]ts$": {"settings", "meet", "restart"},
    r"/home/useplace[.]ts$": {"timeline", "chat-smooth", "reading", "phone-reading"},
    r"/(?:decide/(?:route[.]go|cases[.]json)|hub/(?:assessment_route|router|classifier)[_.])": {"classifier"},
    r"flow-?dialog|agent-(?:tree|fleet)|/parallel(?:_test)?[.]go|/(?:talktop|talk|chatpage)[.]tsx|/hub/(?:threads_http|origin)[.]go": {"work-flow"},
    r"/(?:usechatstream|useevents)[.]ts$": {"stream", "rereads"},
    r"/(?:usagecost[.]ts|health/(?:use|csv)[.]|kit/(?:chart|plot)[.]|(?:contextusagering|execsheet|settings/executors)[.]tsx)": {"usage", "usage-work"},
    r"/(?:usechatstream|livetail|talk|process|runpart|doingrow|usedeskparts|answerrow)[.]tsx?$|/store/store_draft[.]go$": {"live-tail", "phone-reading"},
    r"/(?:store_telemetry|usage_work|claude_usage|budget|hub/(?:rsi|budget_rsi_litestream|intake)|adapter/pi|protocol/adapter|node/(?:daemon|ask_once|outsider))(?:_test)?[.]go": {"usage", "usage-work"},
    r"/(?:hub/(?:missions_http|timeline)|store/(?:store_mission|mission_run|timeline))(?:_test)?[.]go|/(?:taskoutcome|missionreply|markdownmessage|answer|answerrow|resultrow|words|talk|tablereader)[.]tsx": {"partial-table"},
    r"/(?:chat|lib)/composer[.]tsx|/chatpage[.]tsx": {"composer", "composer-hints"},
    r"/(?:skin[.]css|skin[.]ts)$": {"skin"},
    r"/(?:lib/permission[.]ts|adapter/(?:agy|permission|claude)(?:_test)?[.]go|hub/permission(?:_note)?(?:_test)?[.]go|chat/composer[.]tsx)$": {"permission-receipt"},
    r"/adapter/(?:permission|claude)(?:_test)?[.]go$": {"mobile-composer"},
    r"/(?:hub/(?:quota_relay|limit_wait)|node/limits)(?:_test)?[.]go": {"limits"},
    r"/(?:hub/(?:uncommitted|uncommitted_desk|project_delivery)|node/project_job)(?:_test)?[.]go": {"uncommitted"},
    r"/shell/(?:shell|commandpalette)[.]tsx": {"palette"},
    r"/lib/appearance[.]ts": {"appearance"},
    r"/shell/(?:pane\w*|splititems|tabstrip|tabs|usetabdrag|usefiling)[.]|/chatpage[.]tsx": {"panes"},
    r"/lib/aside[.]ts|/hub/fork[.]go|/chatpage[.]tsx": {"aside"},
    r"/chat/composer[.]tsx|/styles/look/(?:phone|ours)[.]css": {"mobile-composer"},
    r"/meet(?:[_./-]|portrait)": {"meet", "work-flow"},
    r"/(?:hub/(?:rsi|patrol_(?:review|receipt|http)|turn_end)|store/patrol_(?:mission|failures|receipt))(?:_test)?[.]go|/health/patrol[.]tsx|/lib/workstatus[.]ts": {"patrol"},
    r"/(?:elsewhere|device_return)(?:_test)?[.]go": {"no-device"},
    r"/hub/(?:pursue\w*|pursuit_view|goal_command)[.]go|/store/pursuit[.]go|/items/(?:goalbar|rounds|usepursuit)[.]": {"continue-trial"},
    r"/(?:spare_repo(?:_test)?[.]go|projectspares[.]tsx)": {"project-spares"},
    r"/(?:hub/(?:reconcile|delivery|kept_answer|chat_progress)|store/(?:store_tool_runs|store_chat))(?:_test)?[.]go": {"away"},
    r"/approvals?-?(?:card|content|request|answer)[.]tsx?$": {"approval-card", "claude-approval"},
    r"/terminal/|/terminal[.]go|/node_terminal[.]go|/hub/detach[.]go|/chat/(?:webterminal|takeover|talktop)[.]tsx": {"web-terminal", "takeover"},
    r"/browser(?:_test)?[.]go|/internal/browser/|/components/browser/|/cmd_browser[.]go": {"browser"},
    r"nodeupgrade|nodeversion|device_update": {"device-works", "node-upgrade", "node-version"},
    r"device_(?:upkeep|doing)|node/works|protocol/activity": {"device-works"},
    r"nodecapacity|node_resources|/resources_(?:linux|darwin)|/cgroup|/slots[._]|node_slots": {"slots", "stop", "takeover"},
}
AREAS = {
    **FEATURE_FLOWS,
    r"/(?:products?|results?)(?:page|row|detail|view|_test)?[.](?:go|tsx|css)|/commit_facts|/publishing[.]go": {"products", "results"},
    r"/hand_in(?:_test)?[.]go|/projects/setup[.]tsx|/products?[.]tsx|/commit_facts|/store/products[.]go": {"hand-in"},
    r"/home/homenotices[.]tsx|/failure_reason[.]go": {"chat", "timeline-place"},
    r"/(?:devicesessions|outsidepage|projectsessions)[.]tsx|/useoutside[.]ts|/device_sessions(?:_test)?[.]go|/history/": {"device-sessions"},
    r"/nodes/(?:noderestart|pairing|pairnodedialog)|device_restart|/node_(?:service|keeper|login)": {"node-restart", "pairing"},
    r"/components/items/|/itemspage[.]tsx|/lib/(?:items|itemwords|useitems|useitemacts)[.]": {"items", "progress", "results", "owner-rows"},
    r"mission|reached|queue.status|ownerlist|task-?pane|taskoutcome": {"mission-review", "task-pane", "queue-status"},
    r"task-?pane|/(?:hub|store)/topic[._]|/timeline\.go|/overviewpage\.tsx": {"topic-tasks"},
    r"topic[-_]?notes|topicmenu": {"topic-notes", "daily"},
    r"/(?:topicmenu|talktop|usepin|toast)[.]tsx?": {"session-acts", "topics", "pins"},
    r"topicmenu|thread_(?:project|title)|decide/project|/hub/layout[.]go|/shell/(?:tree|twigs|usefiling)[.]": {"filing", "names"},
    r"thread_project|/hub/(?:filing|projects)[.]go|/store/projects[.]go|/shell/(?:tree|filed)[.]|/pages/(?:projectfiling|deleteproject)[.]": {"project-filing"},
    r"/shell/useprojecttalk[.]ts": {"project-talk", "tree"},
    r"daily": {"daily"},
    r"knowledge|archive_(?:reply|results)|sag2/(?:store|governance)": {"archive-results", "knowledge"},
    r"/split[._]|routequestion|styles/look/ours\.css": {"split", "split-routes"},
    r"styles/look/ours\.css": {"choices", "handover", "task-pane", "wait-origin"},
    r"waitcontext|wait_origin|progress_waits|owner_request|/(?:wake|delivery)\.go": {"wait-origin"},
    r"quota_relay|limit_wait|/(?:takeover|handoff|turn_end|mission_run)\.go": {"limits"},
    # Who goes on when an executor or its model cannot be used, and what the owner reads about it.
    r"/hub/(?:takeover|handoff|circuit|failure_reason|refused_model|model_(?:silent|defaults|choice)|tiers)(?:_test)?[.]go|/adapter/failure(?:_test)?[.]go|/modelrefused[.]tsx": {"executors", "next-executor"},
    r"project_delivery|uncommitted|check_wakeup|commit_word": {"uncommitted"},
    r"useevents|usechatstream": {"rereads", "stream", "reading", "conversation"},
    r"/home/(?:answerrow|doingrow|left)[.]": {"chat-smooth", "timeline-summary"},
    r"/shell/(?:tabstrip|navigation)[.]": {"tabs", "appearance"},
    # One more page moves the others along on every menu, the bar of a phone included.
    r"/shell/pages[.]ts": {"phone", "navigation-project", "tabs", "progress", "skin"},
    r"chat|timeline|useevents|thread|followup": {"task-sync", "chat-smooth"},
    r"useevents|/groups\.tsx|group_owner|group_run|feishu_access": {"feishu-access"},
    r"/settings/(?:feishu\w*|notice|personal)[.]|/messagespage[.]|/pages/messages/|/hub/messenger[.]": {"channels", "feishu-access", "owner-notice", "feishu-ok"},
    r"/settings/bot\w*[.]": {"profiles"},
    r"clipboard|markdown|table|home/reading\.css": {"table-reader", "markdown"},
    # Images that cannot be rendered use the same file control as Markdown links.
    r"devicefile|file-reference|filetypeicon|markdownmessage|components/preview/|/turn_file[.]go": {"pictures", "executors", "markdown", "file-preview"},
    r"/(?:use)?composer\.|styles/look/ours\.css": {"composer", "mobile-composer"},
    r"chat/(?:answer|matter|tablereader)\.|home/reading\.css": {"reading"},
    r"home/reading\.css": {"conversation", "chat-smooth"},
    r"/(?:skin|appearance)": {"skin"},
    # The page of a proposal is a program of its own, in the same colors.
    r"/src/review/|/hub/plan|/(?:skin|appearance|tokens|usediagram)": {"plans"},
    r"telemetry|execsheet|settings/executors": {"usage-work"},
    r"/pages/health/|kit/(?:chart|plot)[.]|/hub/health": {"health"},
    r"/pages/health/daily[.]": {"daily"},
    r"/health/use[.]|kit/(?:chart|plot)[.]|/shell/frame[.]tsx|/usagecost[.]ts": {"workspace"},
    r"assistant[_-]?identity|managed_instructions": {"assistant-identity"},
    r"settings|personal|profile": {"settings"},
    r"approval|permission": {"permission"},
    r"/settings/assistant[.]": {"permission", "feishu-day", "availability"},
    r"availability|/tiers[.]go|settings/(?:tiers|executors)|useRunner|runtime_config|/node_hub[.]go": {"availability"},
    r"/model-picker[.]tsx|/(?:chat/composer|chat/userunner|lib/choice)[.]tsx?": {"model-picker", "availability"},
    r"permission|availability|runtime_config|/adapter/(?:codex|claude)[.]go": {"feishu-day"},
    r"permission|followup|/lib/composer\.": {"followup"},
    r"worktree|copy|copies": {"copy"},
    r"shell/|palette|menu": {"palette", "menu"},
    r"trigger|schedule|automation": {"automations"},
    r"project": {"projects"},
    r"access|login|auth": {"owner-https"},
    r"/webui/embed[.]go|/loadlater[.]tsx|web/(?:vite[.]config[.]ts|index[.]html)": {"old-tab", "light"},
    # Who loads a part on demand: the command line, the picture of who did what, a file.
    r"/(?:chatpage|flowdialog|preview/(?:filepreview|shown|pdf))[.]tsx": {"old-tab"},
}


def changed_spec(path):
    source = ROOT / path
    if source.parent != HERE or not source.is_file() or source.is_symlink():
        raise SystemExit(f"UX_MISSING 页面用例已删除、改名或不可用：{path}")
    return source.name.removesuffix(".spec.js")


def ci_specs(base):
    """Keep the unconditional CI checks. A missing comparison can only add work."""
    if base is None:
        return CI
    feature_specs = {"managed-preview"}.union(*FEATURE_FLOWS.values())
    if re.fullmatch(r"[0-9a-f]{40}", base):
        diff = subprocess.run(["git", "diff", "--name-only", "--no-renames", "-z", base, "HEAD", "--"],
                              cwd=ROOT, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
        if diff.returncode == 0:
            selected = CI.copy()
            for file in os.fsdecode(diff.stdout).split("\0"):
                if file.startswith("tests/ux/") and file.endswith(".spec.js"):
                    # The source rules are additive. An edited spec never
                    # needs a second entry in a hand-maintained allowlist.
                    selected.add(changed_spec(file))
                elif file in LARK_FIXTURE:
                    selected.add("feishu-access")
                elif file == MANAGED:
                    selected.add("managed-preview")
                elif file == "tests/ux/decider.js":
                    selected.add("classifier")
                elif file.startswith(("web/src/", "internal/")):
                    for pattern, specs in FEATURE_FLOWS.items():
                        if re.search(pattern, file, re.I):
                            selected.update(specs)
            return selected
    print("无法核对变更基准，保留核心与关联检查并纳入全部页面测试文件", flush=True)
    return CI | feature_specs | {changed_spec(str(path.relative_to(ROOT))) for path in HERE.glob("*.spec.js")}


def changed(since=None):
    def paths(*args):
        return set(filter(None, subprocess.check_output(["git", *args], cwd=ROOT).decode().split("\0")))

    if since:
        return paths("diff", "--name-only", "--no-renames", "-z", since, "HEAD", "--")
    dirty = paths("diff", "--name-only", "--no-renames", "-z", "HEAD", "--") | paths("ls-files", "-z", "--others", "--exclude-standard")
    return dirty or paths("diff-tree", "--root", "-r", "-m", "--no-commit-id", "--name-only", "--no-renames", "-z", "HEAD")


# Only control-plane edits can omit a product build. Unknown changes and
# shared browser fixtures keep the normal fallback. Never apply this shortcut
# to the GitHub release binary, a requested spec or a receipt-based retry.
CI_FILES = {
    ".github/workflows/ci.yml", "Makefile", "tests/linux.sh", "scripts/ci_result.py",
    *("tests/ux/" + file for file in (
        "watch.js", "fast.py", "evidence.py", "web_cache.py", "linux-retry.py", "browser_batches.py", "browser-costs.json", "browser-inventory.js", "listed.js", "go-tests.sh", "go-names.py", "hub-costs.json",
        "gates.py", "gate-audit.mjs", "run.sh", "mbp.sh", "mbp_retry.py", "offline-vars.txt",
    )),
}


def check_script(path):
    return path in CI_FILES or (path.startswith("tests/checks/") and path.endswith(".go"))


def watched(batch):
    if (not isinstance(batch, dict) or not isinstance(batch.get("discover"), bool)
            or not isinstance(batch.get("paths"), list)):
        raise ValueError("监听变更清单格式不符")
    files = set()
    for path in batch["paths"]:
        if (not isinstance(path, str) or "\0" in path or path.startswith("-")
                or any(p in ("", ".", "..") for p in path.split("/"))):
            raise ValueError("监听路径无效")
        files.add(path)
    if batch["discover"] or not files:
        files.update(changed())
    return files


def own_tag(source):
    """A tag of our own that a file asks for. A plain `go test` leaves the file out, so a name
    from it never runs and would count as failed every time."""
    found = re.search(r"(?m)^//go:build (\w+)[ \t]*$", source)
    return found[1] if found and found[1] not in ("unix", "linux", "darwin", "windows", "race") else ""


@cache
def go_source():
    return runpy.run_path(str(HERE / "go-names.py"))


def tests_of(source):
    names = go_source()
    return {name for name in names["TEST"].findall(names["ASIDE"].sub(" ", source.read_text())) if name != "TestMain"}


def check_also(wanted, files, packages):
    """What the release queue saw fail in a batch before, whichever change was behind it: x.spec.js or
    ./internal/node:TestName. Adds to the selection and never narrows it. What is gone is only named.
    Returns the packages that were to be vetted as a whole, which naming a test would end."""
    whole = set()
    for item in wanted.split():
        package, _, name = item.partition(":")
        folder = ROOT / package
        if re.fullmatch(r"[a-zA-Z0-9_-]+[.]spec[.]js", item):
            found = (HERE / item).is_file() and not (HERE / item).is_symlink()
            if found:
                files.add(item.removesuffix(".spec.js"))
        else:
            found = bool(re.fullmatch(r"[.](?:/[a-zA-Z0-9_-]+)+", package)) and any(
                name in tests_of(source) for source in folder.glob("*_test.go") if not own_tag(source.read_text()))
            if found and package != "./tests/checks":  # that one always runs as a whole
                if packages.get(package) in (set(), HUB_UNPAIRED if package == HUB else set()):
                    whole.add(package)
                packages.setdefault(package, set()).add(name)
            elif found:
                packages.setdefault(package, set())
        print(("另外加查：" if found else "ALEX_CHECK_ALSO 里的这项不存在，没有加：") + item, flush=True)
    return whole


def plan(paths):
    files, packages = set(), {}
    for path in sorted(paths):
        source = ROOT / path
        if path.startswith("tests/ux/") and path.endswith(".spec.js"):
            files.add(changed_spec(path))
            continue
        if path in SHARED:
            files.update(CI)
        if path in LARK_FIXTURE:
            files.add("feishu-access")
        if path == MANAGED:
            files.add("managed-preview")
        if path == "tests/ux/decider.js":
            files.add("classifier")
        if path == "tests/ux/route-width.js":
            files.update({"split", "split-routes"})
        if path == "tests/ux/card-width.js":
            files.update({"choices", "handover", "task-pane", "wait-origin"})
        if path == "tests/ux/topic-device.js":
            files.update({"topic-tasks", "topic-notes", "topic-advice"})
        if path == "tests/ux/demo-device.js":
            files.update({"conversation", "skin"})
        if path == "tests/ux/git-tool.js":
            files.add("copy")
        if path == "tests/ux/go-seed.js":
            files.update({"hosted", "uncommitted"})
        # A draft changes hands between the store, a returning device and
        # Feishu. Neither package's same-name file covers that boundary.
        if path in ("internal/hub/reconcile.go", "internal/hub/chat_progress.go", "internal/hub/turn_end.go",
                    "internal/store/store_chat.go", "internal/store/store_draft.go", "internal/store/store_tool_runs.go"):
            packages.setdefault("./internal/hub", set()).update({
                "TestHalfAnAnswerStays", "TestAnswersDoNotRunTogether",
                "TestTheAnswerOutlivesTheDeviceProgram", "TestOrphanNoticeAndTurnSettleTogether",
            })
        if path in ("internal/hub/meet_read.go", "internal/hub/meet.go", "internal/store/store_core.go"):
            packages.setdefault("./internal/hub", set()).update({
                "TestMeetingRefusedSkippedOrLeftAlone", "TestMeetingExpiryAndNoticeCommitTogether",
            })
        if path == "internal/store/storetest/storetest.go":
            packages.setdefault("./internal/store", set()).add("TestEmptyTestStoresAreIndependent")
        if path in ("internal/hub/intake.go", "internal/protocol/adapter.go", "internal/node/daemon.go"):
            packages.setdefault("./internal/hub", set()).add("TestUsageCostPresenceFromDevice")
        # The tools a turn is given are written in these packages and compared
        # with the kept lists in the adapter package.
        if path.startswith(("internal/protocol/", "internal/mcpshim/")) and path.endswith(".go"):
            packages.setdefault("./internal/adapter", set()).add("TestBuiltinListsGolden")
        # A release, a refused one and one with work going on, each on a station of its own.
        if path in ("scripts/release.py", "scripts/ship.py", "scripts/snapshots.py"):
            packages.setdefault("./scripts", set()).update({
                "TestReleaseQuicklyOnFocusedChecks", "TestReleaseBadVersionStaysAndTheFixFollows", "TestReleaseKeepsTasksRunning",
                "TestTheKeptDatabaseIsWholeAndItsOwn", "TestSnapshotsThatCanGoAreOnlyListed",
            })
            packages.setdefault("./tests/checks", set()).add("TestShipNeedsTheProgramsOfEveryPlatform")
        if path in ("internal/adapter/claude_usage.go", "internal/adapter/pi.go"):
            packages.setdefault("./internal/adapter", set()).update({"TestNativeCostPresence", "TestClaudeZeroInputUsage"})
        if path.endswith(".go"):
            pkg = "./" + str(source.parent.relative_to(ROOT))
            tests = source if path.endswith("_test.go") else source.with_name(source.stem + "_test.go")
            focus = packages.setdefault(pkg, set())
            # The source audit covers entry points across files, including
            # a new helper without its own test or a removed call site.
            if pkg == "./internal/hub" and not path.endswith("_test.go"):
                focus.update(HUB_UNPAIRED)
            if tests.is_file():
                if tag := own_tag(tests.read_text()):
                    print(f"没有跑 {tests.relative_to(ROOT)}：它要编译标签 {tag}")
                else:
                    focus.update(tests_of(tests))
        if path.startswith(("tests/checks/", ".github/workflows/")) or path.endswith((".py", ".sh", "required.js", "Makefile")):
            packages["./tests/checks"] = set()
        if path.startswith(("web/", "internal/")):
            for pattern, specs in AREAS.items():
                if re.search(pattern, path, re.I):
                    files.update(specs)
    # What looks at all sources comes on top of this selection. It says nothing
    # about the change itself, so it never stands in for the fallback.
    if any(path.startswith(("web/src/", "internal/")) for path in paths):
        # The second one: every sentence has its English, whichever file says it.
        for place in ("internal/archtest", "internal/say"):
            for source in (ROOT / place).glob("*_test.go"):
                packages.setdefault("./" + place, set()).update(tests_of(source))
    styles = {"style-cost"} if any(re.match(r"web/(?:src/.*[.]css$|scripts/look)", path) for path in paths) else set()
    return (files or CI) | styles, packages


MODULE = "github.com/open-alex/alex"


def go_names(packages):
    """The identities a focused run must account for, including literal subtests."""
    names = set()
    for pkg, tests in packages.items():
        if not pkg.startswith("./") or not isinstance(tests, (list, set)):
            raise ValueError("Go 检查清单格式不符")
        for name in tests:
            if not isinstance(name, str) or not name:
                raise ValueError("Go 用例名称无效")
            names.add((MODULE + pkg[1:], name))
    return names


def allowed_skips(log, skipped):
    """Only an initial selection may contain optional, platform-specific checks.
    Reuse the release gate's exact rules, including its check of the reason.
    Never infer an exception from the test name or a bare 'skip' in the receipt.
    """
    if not skipped or not log.is_file():
        return set()
    rows, seen = [], set()
    with log.open() as lines:
        for line in lines:
            try:
                row = json.loads(line)
            except ValueError:
                continue
            if not isinstance(row, dict) or row.get("Action") not in ("output", "skip"):
                continue
            key = row.get("Package"), row.get("Test")
            if key not in skipped:
                continue
            if row["Action"] == "skip":
                rows.append(json.dumps({"Action": "listed", "Package": key[0], "Test": key[1]}) + "\n")
                seen.add(key)
            rows.append(line)
    if seen != skipped:
        return set()
    with tempfile.TemporaryDirectory(prefix="alex-skips-") as tmp:
        args = [sys.executable, HERE / "gates.py", tmp, "--part"]
        if sys.platform == "linux" and not shutil.which("pi"):
            args.extend(["--without", "TestPiNativeLoopback"])
        audit = subprocess.run(args, input="".join(rows), text=True, stdout=subprocess.DEVNULL)
        if audit.returncode == 0:
            return skipped
        # A broken fixture must not force an unrelated optional live check
        # into the explicit retry. Only separate them on a complete audit.
        report = Path(tmp) / "gates.json"
        if audit.returncode == 1 and report.is_file():
            data = json.loads(report.read_text())
            if (data["unexpected"] and not data["failed"] and not data["missing"]
                    and data["ended"] == data["tests"] == len(skipped)):
                return {key for key in skipped if key[1] not in data["unexpected"]}
        return set()


def failed_from(source):
    """Only take file and test names from receipts. Never take paths or commands."""
    files = set()
    expected, required_ids = set(), {}
    missing_files = False
    # A focused run records the plan before building. A build or npm failure
    # can leave no selected/ directory, even when Go also failed.
    plan_path = source / "plan.json"
    previous = json.loads(plan_path.read_text()) if plan_path.is_file() else {"specs": []}
    if previous.get("scope") == "selected-mbp":
        raise ValueError("MBP 定向结果不作为本机复验依据，请指定原回归根目录")
    if previous.get("scope") == "selected-linux":
        raise ValueError("Linux 定向结果不作为本机复验依据，请指定原回归根目录")
    if not isinstance(previous["specs"], list):
        raise ValueError(f"{plan_path} 缺少页面清单")
    timing = source / "timings.json"
    timings = json.loads(timing.read_text()) if timing.is_file() else None
    # A retry takes the program that is there and builds no other. A page that
    # failed next to this must not explain it away.
    if (timings or {}).get("platforms", {}).get("exit"):
        raise ValueError(f"其他平台的程序没有编成，复验补不上，改好后从头再跑。看 {source / 'platforms.log'}")
    if (timings or {}).get("lint", {}).get("exit"):
        raise ValueError(f"静态检查没有过，再跑也一样，改好后从头再跑。看 {source / 'lint.log'}")
    retry_ci = False
    if previous.get("ci_check"):
        retry_ci = timings is None or timings["ci_check"]["exit"] != 0
    needs_ui = bool(previous["specs"]) or (source / "browser.log").exists()
    if (source / "build.log").exists() and not any((source / end / "flows.json").is_file() for end in ("local", "mbp")):
        needs_ui = True
    for folder in ("local", "mbp", "selected"):
        path = source / folder / "flows.json"
        if not path.is_file():
            if path.parent.exists() or (source / (folder + ".log")).exists() or (folder == "selected" and needs_ui):
                raise ValueError(f"{path} 缺失，无法核对该端的失败用例")
            continue
        data = json.loads(path.read_text())
        scope = "selected" if folder == "selected" else "full"
        if data.get("not_started"):
            raise ValueError(f"{path} 上轮清单不对，没有开跑：{'、'.join(data['missing'])}。再跑还是这样，改好用例或 required.js 后从头跑")
        if data.get("scope") != scope or not all(isinstance(data[key], list) for key in ("failed", "missing", "tests")):
            raise ValueError(f"{path} 范围或格式不符")
        if not data["tests"] and not data["failed"] and not data["missing"]:
            raise ValueError(f"{path} 没有执行记录，请核对浏览器预检和启动日志")
        seen = {row["id"]: row["file"] for row in data["tests"]}
        if len(seen) != len(data["tests"]) or any(not isinstance(i, str) or not i.strip() for i in seen):
            raise ValueError(f"{path} 用例 ID 缺失或重复")
        rows = data["failed"] + [r for r in data["tests"] if r["attempts"] != ["passed"]]
        if folder == "selected":
            # A reporter can mark siblings green when a required test was
            # renamed or removed. Do not then silently retry only Go.
            absent = set(previous.get("required_ids", [])) - seen.keys()
            if absent:
                raise ValueError(f"{path} 缺失上轮复验用例 ID {sorted(absent)}")
            planned = previous.get("id_files", {})
            if ((previous.get("browser_scope") == "ids" and seen != planned)
                    or any(seen.get(key) != value for key, value in planned.items())):
                raise ValueError(f"{path} 上轮复验的用例、文件或入口不符")
            # An explicitly missing file can be retried. An entry that vanished
            # silently is not proof it passed, even if its sibling did.
            accounted = set(seen.values()) | set(data["missing"])
            lost = set(previous.get("required_files", [])) - accounted
            lost |= set(previous["specs"]) - {file.rsplit(" ", 1)[-1] for file in accounted}
            if lost:
                raise ValueError(f"{path} 缺失上轮计划的页面或入口 {sorted(lost)}")
            if timings is not None and not rows and not data["missing"]:
                if timings["browser"]["exit"] != 0:
                    raise ValueError(f"{path} 浏览器失败但没有可定位的用例，不能只复验 Go")
        missing_files |= bool(data["missing"])
        for row in rows:
            if not isinstance(row.get("id"), str) or not row["id"].strip():
                raise ValueError(f"{path} 缺少失败用例的 ID")
            if required_ids.setdefault(row["id"], row["file"]) != row["file"]:
                raise ValueError(f"{path} 同一用例 ID 指向不同入口或文件")
        for name in [row["file"] for row in rows] + data["missing"]:
            match = re.fullmatch(r"(?:(?:域名|有量) )?([A-Za-z0-9_][A-Za-z0-9_-]*)\.spec\.js", name)
            if not match:
                raise ValueError(f"{path} 无法定位页面用例 {name!r}")
            files.add(match[1])
            expected.add(name)

    # Audit each lane before merging. A local failure must not explain a
    # missing Linux result (or vice versa), even for the same package and test.
    standalone = source.name == "linux" and (source / "result.json").is_file()
    packages = {} if standalone else go_failures(source, previous, timings)
    linux = source if standalone else source / "linux"
    pending = previous.get("linux_pending")
    if (timings or {}).get("linux", {}).get("status") == "pending" and not pending:
        raise ValueError(f"{plan_path} 缺失待复验的 Linux 清单")
    if linux.exists() or (source / "linux.log").exists():
        other, pending = linux_failures(linux)
        for pkg, names in other.items():
            packages.setdefault(pkg, set()).update(names)
    if pending:
        # A second local retry carries the platform obligation forward. It
        # does not follow any path in an earlier plan or redo local passes.
        roots = sorted({f"{pkg} {name.partition('/')[0]}" for pkg, name in go_names(pending["go"])})
        for root in roots:
            print("Linux 失败用例", root, flush=True)
        if pending["binary"] == "failed":
            print("Linux 发布程序或离线评测失败", flush=True)
        print("Linux 仍需另行复验，本机结果不能证明 Linux 通过", flush=True)
        if roots:
            print("仅复验 Linux 失败的 Go 用例可用 make regression-failed-linux FROM=原回归目录", flush=True)
    if not files and not packages and not retry_ci and not pending:
        raise ValueError("没有可定位的失败用例，请指定含浏览器或 Go 失败回执的回归根目录")
    # A missing file has no reliable ID inventory. Keep the original per-file
    # minimums for the whole retry, including older reporter formats.
    exact = bool(required_ids) and not missing_files and all(
        re.fullmatch(r"[0-9a-f]{20}-[0-9a-f]{20}", key) for key in required_ids)
    return files, packages, expected, required_ids, exact, retry_ci, pending


def linux_failures(folder):
    result = folder / "result.json"
    if not result.is_file():
        raise ValueError(f"缺失 Linux 结果 {result}，请先核对是否已完成")
    data = json.loads(result.read_text())
    state, tests, binary = data.get("result"), data.get("tests"), data.get("binary")
    if state == tests == binary == "not_run" and not (folder / "gates.json").exists():
        print("原回归 Linux 未运行，需核对 GitHub 结果", flush=True)
        return {}, None
    if (tests not in ("passed", "failed") or binary not in ("passed", "failed")
            or state != ("passed" if tests == binary == "passed" else "failed")):
        raise ValueError(f"Linux 结果不完整或矛盾，请核对 {result} 和 linux.log")
    if not (folder / "go-events.jsonl").is_file() or not (folder / "gates.json").is_file():
        raise ValueError(f"Linux 缺失 Go 回执，请核对 {folder} 的 go-events.jsonl 和 gates.json")
    try:
        packages = go_failures(folder, {}, None)
    except (OSError, ValueError, TypeError, KeyError, AttributeError) as err:
        raise ValueError(f"Linux Go 回执无法核对：{err}") from err
    if bool(packages) != (tests == "failed"):
        raise ValueError(f"Linux 失败用例与 {result} 不符，请核对 linux.log")
    if state == "passed":
        return {}, None
    return packages, {"source": str(folder), "go": {p: sorted(t) for p, t in packages.items()}, "binary": binary}


def go_failures(source, previous, timings):
    packages, failed, package_failures = {}, set(), set()
    events = source / "go-events.jsonl"
    gates = source / "gates.json"
    full = gates.is_file()
    ended, skipped_names = set(), []
    go_plan = previous.get("go", {})
    required = go_names(go_plan)
    observed, skipped = set(), set()
    if events.is_file():
        completed = False
        with events.open() as records:
            for line in records:
                row = json.loads(line)
                completed |= row["Action"] in ("pass", "fail", "skip")
                key = (row.get("Package"), row.get("Test"))
                if full and key[1] and row["Action"] == "skip":
                    skipped_names.append(key[1])
                if full and key[1] and "/" not in key[1] and row["Action"] in ("pass", "fail", "skip"):
                    if key in ended:
                        raise ValueError(f"{events} 上轮 Go 用例重复结束 {key}")
                    ended.add(key)
                if key in required and row["Action"] == "skip":
                    skipped.add(key)
                if key in required and row["Action"] in ("pass", "fail"):
                    if key in observed:
                        raise ValueError(f"{events} 上轮 Go 用例重复结束 {key}")
                    observed.add(key)
                if row["Action"] != "fail":
                    continue
                pkg, name = row["Package"], row.get("Test", "")
                rel = pkg.removeprefix(MODULE + "/")
                if (pkg == rel or not re.fullmatch(r"[a-zA-Z0-9_-]+(?:/[a-zA-Z0-9_-]+)*", rel)
                        or not (ROOT / rel).is_dir() or (ROOT / rel).resolve() != ROOT / rel):
                    raise ValueError(f"无法定位项目内的 Go 包 {pkg!r}")
                failed.add(name or pkg)
                if not name:
                    package_failures.add("./" + rel)
                    continue
                top, separator, child = name.partition("/")
                # Go preserves slashes in a subtest label, including consecutive
                # and trailing slashes. Only the top-level name goes to -run.
                if (not re.fullmatch(r"(?:Test|Fuzz)\w*", top) or top == "TestMain"
                        or (separator and not child.strip("/ ")) or re.search(r"[\x00-\x1f\x7f]", name)):
                    raise ValueError(f"无法定位 Go 测试 {name!r}")
                packages.setdefault("./" + rel, set()).update((top, name))
        if not completed:
            raise ValueError(f"{events} 中没有完成的 Go 测试记录")
    if not previous.get("failed_from") and previous.get("scope") != "selected":
        observed.update(allowed_skips(source / "go.log", skipped - observed))
    if required - observed:
        raise ValueError(f"{events} 缺失上轮 Go 检查结果 {sorted(required - observed)}")
    # Vet and whole-package checks have no named cases. Their success still
    # needs proof. A nonzero exit with only passes cannot be retried as UI-only.
    if go_plan:
        result = (timings or {}).get("go", {})
        codes = result.get("packages", {})
        unproved = [pkg for pkg, tests in go_plan.items() if not tests and codes.get(pkg) != 0]
        unexplained = any(code != 0 and pkg not in packages for pkg, code in codes.items())
        if unexplained or (result.get("exit") != 0 and (not packages or unproved)):
            raise ValueError("上轮 Go 检查缺少完整通过回执，请先核对 go.log 并单独复验")
    if full:
        data = json.loads(gates.read_text())
        # gates.py also reports a named gate as missing when the test that
        # owns it ran and failed. Resolve only explicit, observed failures.
        missing = set(data["missing"])
        if missing:
            names = json.loads(subprocess.check_output([sys.executable, HERE / "gates.py", "--list-test-gates"]))
            for name in failed.intersection(data["failed"]):
                if name in names:
                    missing.discard(names[name])
        unknown = (set(data["failed"]) ^ failed) | missing | set(data["unexpected"])
        if (unknown or not data["tests"] or data["tests"] != data["ended"] or len(ended) != data["ended"]
                or sorted(skipped_names) != sorted(data.get("skipped", []))
                or data.get("scope", "offline") != "offline"):
            raise ValueError(f"Go 回执不完整或有无法定位的失败，请核对 {gates} 和 {events} {sorted(unknown)!r}")
    elif (source / "go.log").exists() and not (source / "plan.json").exists():
        raise ValueError(f"缺失本机 Go 完整回执，请核对 {gates} 和 {events}")
    elif not events.exists() and (source / "go.log").exists():
        if re.search(r"(?m)^(?:FAIL\b|.*--- FAIL:)", (source / "go.log").read_text()):
            raise ValueError(f"Go 检查未通过但没有 {events}，请按 go.log 单独复验")
    if lost := package_failures - packages.keys():
        raise ValueError(f"Go 仅有包级失败，请检查编译日志并单独复验 {sorted(lost)}")
    return packages


def saved_candidate(source, out):
    """Reuse only this checkout's retained binary. Validate a private copy before running it."""
    binary, log = source / "alex", source / "build.log"
    if (source.parent != ROOT / ".alex-test" or not re.fullmatch(r"regression-\d{8}-\d{6}\.[A-Za-z0-9]+|fast-(?:mbp-)?[a-z0-9_]{8}", source.name)
            or any(not f.is_file() or f.is_symlink() for f in (binary, log))):
        return None
    try:
        def git(*args):
            return subprocess.check_output(["git", *args], cwd=ROOT, text=True).strip()
        head = git("rev-parse", "HEAD")
        if git("status", "--porcelain", "--untracked-files=normal"):
            return None
        text = log.read_text()
        commits = re.findall(r"^alex [\d.]+ \(protocol=\d+, commit=([^)]+)\)$", text, re.M)
        sums = re.findall(r"^([a-f0-9]{64})  bin/alex$", text, re.M)
        if commits != [head] or len(sums) != 1:
            return None
        raw = binary.read_bytes()
        if hashlib.sha256(raw).hexdigest() != sums[0]:
            return None
        # Inspect the Go build stamp without executing the old program. A
        # matching text log alone is not sufficient to run an arbitrary file.
        copy = out / "alex"
        copy.write_bytes(raw)
        metadata = subprocess.check_output(["go", "version", "-m", copy], text=True, stderr=subprocess.DEVNULL)
        stamp = re.escape(MODULE + "/internal/version.Commit=" + head)
        if ("\tpath\t" + MODULE + "/cmd/alex" not in metadata.splitlines()
                or not re.search(stamp + r'(?=[\s"]|$)', metadata)):
            copy.unlink()
            return None
        copy.chmod(0o700)
        print(f"复用已核验构建 {head} {sums[0]}", flush=True)
        return copy
    except (OSError, UnicodeError, subprocess.CalledProcessError):
        return None


def run(command, log, cwd=ROOT, **env):
    print("+", " ".join(map(str, command)), flush=True)
    with log.open("a") as output, subprocess.Popen(command, cwd=cwd, env={**os.environ, **env},
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, errors="replace") as job:
        for line in job.stdout:
            output.write(line)
            output.flush()
            print(line, end="", flush=True)
        return job.wait()


def copy_browser_sources(ux):
    ux.mkdir()
    for source in [*HERE.glob("*.js"), *HERE.glob("package*.json"), ROOT / "docs/design/prototypes/managed.html",
                   ROOT / "internal/decide/cases.json"]:
        shutil.copyfile(source, ux / source.name)
    # The isolated browser checkout has no parent repository. Ship only the
    # offline Python inputs, including on retries sent to another device.
    if (ux / "feishu-access.spec.js").is_file():
        for path in LARK_FIXTURE:
            to = ux / Path(path).relative_to("plugins")
            to.parent.mkdir(exist_ok=True)
            shutil.copyfile(ROOT / path, to)


def platforms(root, out):
    """The programs for the other devices. No page needs them, but no release goes without."""
    if run(["bash", HERE / "build.sh", root, "--platforms"], out / "platforms.log"):
        print("其他平台的程序没有编成，看", out / "platforms.log", flush=True)
        return 1
    if (root / "platform-releases").is_dir():
        shutil.copytree(root / "platform-releases", out / "releases")
    return 0


# Each of these three can be taken back on its own. GitHub keeps two workers, one file at a time and its recordings.
PAGE_WORKERS = 8  # a page test mostly waits: measured on ten cores, where ten workers were hardly faster
BUSY_LOAD = 12  # with more than this going on before we start, pages time out for no fault of their own
WITHIN_A_FILE = True  # every case has a Hub, a home and a browser page of its own
RECORD_FIRST_RUN = False  # video and trace cost a quarter of the time. What fails is recorded when it runs again


def page_run(load, again):
    """How the pages run: options for Playwright and its environment. load is from before our own build and Go tests."""
    if os.environ.get("ALEX_UX_PATIENT"):
        return ["--workers=1"], {}
    if os.environ.get("GITHUB_ACTIONS") == "true":
        # Two cores for two pages, each with a Hub of its own. Slow is not broken, so they get the time of a second look.
        return ["--workers=2"], {"ALEX_UX_PATIENT": "1"}
    cores = os.cpu_count() or 2
    workers = PAGE_WORKERS if cores >= 10 else max(2, cores // 4)
    if load > BUSY_LOAD:
        workers = min(4, workers)
    print(f"页面同时跑 {workers} 个，开跑前 1 分钟负载 {load:.1f}", flush=True)
    quiet = not (RECORD_FIRST_RUN or again or "ALEX_UX_RECORD" in os.environ)
    return [f"--workers={workers}", *["--fully-parallel"] * WITHIN_A_FILE], {"ALEX_UX_RECORD": "0"} if quiet else {}


def browser(specs, out, binary, expected, required_ids, exact, timed, how, later=()):
    # Leaving the pool waits for the other platforms, before their sources are removed.
    with tempfile.TemporaryDirectory(prefix="alex-quick-") as temp, ThreadPoolExecutor(max_workers=1) as aside:
        root = Path(temp)
        if not binary:
            # A kept program can go live as it is, so it is built as for a release. Only the other platforms come later.
            if run(["bash", HERE / "build.sh", root, "--quick-web"], out / "build.log", ALEX_KEEP_TEST_BUILD="0",
                   ALEX_SQUEEZE_WEB=os.environ.get("ALEX_KEEP_TEST_BUILD", "0")):
                return 1
            binary = root / "bin/alex"
            if os.environ.get("ALEX_KEEP_TEST_BUILD") == "1" and out.parent == ROOT / ".alex-test":
                shutil.copyfile(binary, out / "alex")
                (out / "alex").chmod(0o700)
                aside.submit(timed, "platforms", platforms, root, out)
        ux = root / "ux"
        copy_browser_sources(ux)
        pw = "./node_modules/.bin/playwright"
        log = out / "browser.log"
        if run(["npm", "ci", "--prefer-offline", "--no-audit", "--no-fund"], log, ux):
            return 1
        deps = ["--with-deps"] if os.environ.get("GITHUB_ACTIONS") == "true" else []
        if run([pw, "install", *deps, "--only-shell", "chromium"], log, ux, PLAYWRIGHT_SKIP_BROWSER_GC="1"):
            return 1
        match = "/(" + "|".join(re.escape(name) for name in specs) + ")$"
        if later:  # put off, not unknown: a file that lost cases is found now
            print(f"推迟的 {len(later)} 个页面文件先核对条数", flush=True)
            if run([pw, "test", "--list", "--reporter=./listed.js", "/(" + "|".join(map(re.escape, later)) + ")$"], log, ux,
                   ALEX_UX_STRICT="selected", ALEX_UX_FILES=" ".join(later), UX_RESULTS=str(out / "selected")) or (out / "selected/flows.json").exists():
                return 1
        options, env = how
        args = [pw, "test", *options, "--shuffle=alex-v1", match]
        if exact:
            # Playwright rewrites its last-run file. Never point at the source
            # receipt. The reporter and the parent independently check the IDs.
            ids = sorted(required_ids)
            last = root / "retry.json"
            last.write_text(json.dumps({"status": "failed", "failedTests": ids}))
            args.extend(["--last-failed", "--last-failed-file", str(last)])
            env["ALEX_UX_RETRY_IDS"] = json.dumps(ids)
        status = run(args, log, ux, ALEX_UX_STRICT="selected", ALEX_UX_FILES=" ".join(specs),
                     UX_BIN=str(binary), UX_RESULTS=str(out / "selected"), **env)
        report = out / "selected/flows.json"
        if not report.is_file():
            print("UX_MISSING selected/flows.json")
            return 1
        try:
            flow = json.loads(report.read_text())
            if flow.get("not_started"):
                return 1  # the reporter has said which file is short
            rows = flow["tests"]
            seen = {row["id"]: row["file"] for row in rows}
            lost = set(required_ids) - seen.keys()
            if lost or len(seen) != len(rows) or not all(isinstance(i, str) and i.strip() for i in seen):
                print("UX_MISSING 用例 ID 缺失或重复", report, sorted(lost))
                return 1
            if (exact and seen != required_ids) or (
                    isinstance(required_ids, dict) and any(seen[key] != name for key, name in required_ids.items())):
                print("UX_MISSING 用例 ID、文件或入口与复验计划不符", report)
                return 1
            missing = (set(expected) if exact else set(specs) | set(expected)) - set(seen.values())
            if missing or flow["missing"] or flow["scope"] != "selected":
                print("UX_MISSING 复验清单不完整", report, sorted(missing))
                return 1
            print(f"页面选中 {len(rows)} 个用例，一次通过的 {sum(row['attempts'] == ['passed'] for row in rows)} 个", flush=True)
            if flow["failed"] or any(row["attempts"] != ["passed"] for row in rows):
                print("UX_FAILED 并非全部一次通过", report)
                return 1
            return int(bool(status))
        except (OSError, ValueError, TypeError, KeyError) as err:
            print("UX_MISSING 浏览器回执无效", report, err)
            return 1


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--watch", action="store_true", help=argparse.SUPPRESS)
    mode.add_argument("--failed-from", type=Path, metavar="DIR", help="本机定向复验上一轮未通过的页面用例和 Go 顶层测试")
    mode.add_argument("--ci-binary", type=Path, help="run the mandatory CI browser set on this candidate")
    parser.add_argument("--ci-batch", type=int, help="run a sealed browser batch from this workflow")
    parser.add_argument("--ci-base", help="compare CI changes to this commit, retaining every critical browser check")
    parser.add_argument("--retry-files", action="store_true", help="按完整文件复验失败的页面场景")
    parser.add_argument("--reuse-from", type=Path, help="先核验本工作树上次保留的相同提交构建，不匹配时自动重建")
    parser.add_argument("--since", metavar="COMMIT", help="按这个提交以来的全部改动选用例，快速上线时填正式站现在的提交")
    parser.add_argument("--pages-later", action="store_true", help="只随 --since：页面只跑核心的几组，其余写进 plan.json 的 pages_later。什么时候能用见 docs/release.md")
    parser.add_argument("--out", type=Path)
    args = parser.parse_args()
    for key in (HERE / "offline-vars.txt").read_text().split():
        os.environ.pop(key, None)
    load = os.getloadavg()[0]
    if os.environ.get("GITHUB_ACTIONS") != "true":
        os.nice(10)  # his own Hub and the tasks on it run on this computer too
    source = args.failed_from.resolve() if args.failed_from else None
    check_ci = False
    whole = set()
    pending = None
    expected, required_ids, exact = set(), {}, False
    if args.reuse_from and args.ci_binary:
        parser.error("GitHub 浏览器检查必须使用本轮指定程序")
    if args.pages_later and (not args.since or source or args.ci_binary or args.watch or os.environ.get("UX_SPECS")):
        parser.error("--pages-later 只能和 --since 一起用，也不能另外用 UX_SPECS 指定页面")
    batch, later = None, []
    if args.ci_batch is not None and (not args.ci_binary or args.ci_base is not None):
        parser.error("--ci-batch requires --ci-binary and a sealed plan, without --ci-base")
    if args.ci_base is not None and not args.ci_binary:
        parser.error("--ci-base requires --ci-binary")
    if args.retry_files and not source:
        parser.error("--retry-files 仅用于 --failed-from")
    if source:
        try:
            files, packages, expected, required_ids, exact, check_ci, pending = failed_from(source)
            exact = exact and not args.retry_files
        except (OSError, ValueError, TypeError, KeyError, AttributeError, subprocess.CalledProcessError) as err:
            parser.error(f"无法安全复验 {source}: {err}")
    elif args.ci_batch is not None:
        from browser_batches import checked_batch
        try:
            batch = checked_batch(args.ci_binary, args.ci_batch, os.environ["BROWSER_SEAL"])
        except (OSError, ValueError, KeyError, TypeError, subprocess.SubprocessError) as err:
            parser.error(f"UX_MISSING 浏览器批次无法核对：{err}")
        files, packages = {name.removesuffix(".spec.js") for name in batch["specs"]}, {}
        required_ids = batch["id_files"]
    elif args.ci_binary:
        files, packages = ci_specs(args.ci_base), {}
    elif not args.watch and (explicit := os.environ.get("UX_SPECS")):
        files, packages = set(f.removesuffix(".spec.js") for f in explicit.split()), {}
    else:
        try:
            paths = watched(json.load(sys.stdin)) if args.watch else changed(args.since)
        except ValueError as error:
            parser.error(str(error))
        check_ci = any(map(check_script, paths))
        also = os.environ.pop("ALEX_CHECK_ALSO", "") if args.since else ""  # the checks we start do not read it again
        if check_ci and all(map(check_script, paths)) and not also.strip():
            print("仅 CI 编排变化，运行 make ci-check", flush=True)
            return subprocess.call(["make", "ci-check"], cwd=ROOT)
        files, packages = plan(paths)
        named = set()
        whole = check_also(also, named, packages)
        if args.pages_later and files - CI - named:
            later = sorted(f + ".spec.js" for f in files - CI - named)
            files = set(CI)
            print(f"页面只跑核心的几组和点名加查的，推迟 {len(later)} 个文件", flush=True)
        files |= named
        if check_ci:
            packages.pop("./tests/checks", None)  # ci-check includes the same race suite
    specs = sorted(f + ".spec.js" for f in files)
    if pending and not (specs or packages or check_ci):
        print("本机没有待复验用例，Linux 仍待复验（退出码 3）")
        return 3
    if not specs and not (source and (packages or check_ci)):
        parser.error("没有选中页面文件")
    if not all(re.fullmatch(r"[a-zA-Z0-9_-]+\.spec\.js", f) and (HERE / f).is_file()
               and not (HERE / f).is_symlink() for f in [*specs, *later]):
        raise SystemExit("找不到指定的页面用例 " + str(specs))
    destination = args.out or ROOT / ".alex-test"
    if source and destination.resolve().is_relative_to(source):
        parser.error("复验输出不能写入原回归目录")
    destination.mkdir(exist_ok=True, parents=True)
    out = Path(tempfile.mkdtemp(prefix="fast-", dir=destination)).resolve()
    if not args.out:
        keep = [p.resolve() for p in (source, args.reuse_from) if p]
        subprocess.run([sys.executable, HERE / "evidence.py", out, *keep], check=True)
    print("定向检查，不作发布证据", out, flush=True)
    selection = {"specs": specs, "go": {p: sorted(t) for p, t in packages.items()}}
    if later:
        selection["pages_later"] = later
    if check_ci:
        selection["ci_check"] = True
    if batch is not None:
        selection.update(batch, scope="selected")
    binary = args.ci_binary.resolve() if args.ci_binary else None
    if source:
        print("仅在本机复验失败的浏览器与 Go 测试，不替代双机、Linux、lint 和 eval", flush=True)
        selection.update(scope="selected", failed_from=str(source), required_files=sorted(expected), required_ids=sorted(required_ids))
        if pending:
            selection.update(retry_platform=sys.platform, linux_pending=pending)
        if specs:
            selection["browser_scope"] = "ids" if exact else "files"
            selection["id_files"] = required_ids
            if exact:
                print(f"精确复验 {len(required_ids)} 个页面用例，保留原项目入口", flush=True)
            else:
                print(f"按完整文件复验 {len(specs)} 个页面文件", flush=True)
    reuse = args.reuse_from.resolve() if args.reuse_from else source
    if reuse and specs:
        binary = saved_candidate(reuse, out)
        selection["binary"] = "retained" if binary else "rebuild"
        if not binary:
            print("不满足原构建复用条件，将从当前工作树重新构建", flush=True)
        else:
            # A subsequent retry can verify this receipt without traversing
            # arbitrary paths in earlier plans.
            (out / "build.log").write_text((reuse / "build.log").read_text())
    (out / "plan.json").write_text(json.dumps(selection, indent=2))
    # Independent logs and outcomes. Always finish both checks, including
    # when the first one fails. Never use a failed Go check to skip the UI.
    timings, package_exits = {}, {}

    def timed(name, check, *args):
        start = time.monotonic()
        timings[name] = {"seconds": 0, "exit": 1}  # what breaks off has not passed
        result = check(*args)
        timings[name] = {"seconds": round(time.monotonic() - start, 3), "exit": result}
        return result

    start = time.monotonic()
    with ThreadPoolExecutor(max_workers=4) as pool:
        checks = []
        if check_ci:
            checks.append(pool.submit(timed, "ci_check", run, ["make", "ci-check"], out / "ci-check.log"))
        if packages and not source and (ROOT / ".golangci.yml").exists() and shutil.which("golangci-lint"):
            # GitHub asks for this before main may follow, and there it costs a whole round.
            checks.append(pool.submit(timed, "lint", run, ["golangci-lint", "run", "--allow-parallel-runners", "./..."], out / "lint.log"))
        if packages:
            checks.append(pool.submit(timed, "go", check_go, packages, out, source, package_exits, whole))
        if specs:
            checks.append(pool.submit(timed, "browser", browser, specs, out, binary, expected, required_ids, exact, timed, page_run(load, bool(source)), later))
        for check in checks:
            check.result()
    outcomes = [timing["exit"] for timing in timings.values()]
    if package_exits:
        timings["go"]["packages"] = package_exits
    timings["seconds"] = round(time.monotonic() - start, 3)
    status = 1 if any(outcomes) else 3 if pending else 0
    if pending:
        timings["linux"] = {"status": "pending"}
        local = "失败" if status == 1 else "通过"
        print(f"本机定向复验{local}，Linux 仍待复验（退出码 {status}）")
    timings["exit"] = status
    (out / "timings.json").write_text(json.dumps(timings, indent=2))
    print("定向检查结果", out)
    return status


HUB = "./internal/hub"
HUB_UNPAIRED = {"TestEveryStartOfATurnHasARow", "TestEveryAddressThatBeginsTurnsIsTried"}
HUB_PROCESSES = 4  # its tests wait more than they compute


def check_hub(tests, log, workers, *vet):
    """As the full run does it: one program, its tests dealt out over a few processes. What
    they set for a whole process, like the language, rules out running them side by side in one."""
    names = runpy.run_path(str(HERE / "go-names.py"))
    with tempfile.TemporaryDirectory(prefix="alex-hub-") as temp:
        work = Path(temp)
        if code := run(["go", "test", "-race", "-c", *vet, "-o", work / "hub.test", HUB], log):
            return code
        # Small ones: a process starts in a tenth of a second, and the last of them is what everyone waits for.
        # What is tried again stays in one, so that tests which fail together do not pass for being apart.
        batches = names["balance"](tests, min(len(tests), 10 * workers) if workers > 1 else 1, names["weights"]())
        (work / "groups").write_text("\n".join(map("|".join, batches)) + "\n")
        print(f"hub 的 {len(tests)} 个用例分成 {len(batches)} 份，同时跑 {workers} 份", flush=True)
        code = names["run_batches"](work, MODULE + HUB[1:], workers, ROOT / HUB)
        with log.open("ab") as output:
            for part in sorted(work.glob("out.hub.*")):
                output.write(part.read_bytes())
        return code


def check_go(packages, out, source, package_exits, whole=()):
    def check_one(package):
        tests = packages[package]
        # Only top-level names enter -run. Subtest names stay literal.
        roots = sorted({name.partition("/")[0] for name in tests})
        if package == HUB and roots:
            # What failed runs again one at a time. For an otherwise unpaired file, preserve the full vet.
            unpaired = not source and (tests == HUB_UNPAIRED or HUB in whole)
            return check_hub(roots, out / "go.log", 1 if source else HUB_PROCESSES, *["-vet=all"] * unpaired)
        # If there is no paired test file, vet the complete package instead of
        # claiming that an empty test selection passed.
        if tests or package == "./tests/checks":
            match = ["-json", "-run", "^(" + "|".join(roots) + ")$"] if tests else []
            return run(["go", "test", "-count=1", "-race", "-timeout=30m", *["-vet=all"] * (package in whole), *match, package], out / "go.log")
        return run(["go", "vet", package], out / "go.log")

    # The other packages together take less time than internal/hub.
    with ThreadPoolExecutor(max_workers=1) as aside:
        others = {package: aside.submit(check_one, package) for package in packages if package != HUB}
        if HUB in packages:
            package_exits[HUB] = check_one(HUB)
        package_exits.update({package: other.result() for package, other in others.items()})
    status = int(any(package_exits.values()))
    if any(packages.values()):
        # A deleted or renamed test makes go test -run exit successfully
        # without doing any work. A passing parent doesn't prove a failed
        # descendant still exists or actually ran.
        pending, skipped, again = go_names(packages), set(), {}
        with (out / "go.log").open() as log, (out / "go-events.jsonl").open("w") as events:
            for line in log:
                try:
                    row = json.loads(line)
                except ValueError:
                    continue
                if isinstance(row, dict) and row.get("Action") in ("pass", "skip", "fail"):
                    event = {k: row[k] for k in ("Action", "Package", "Test") if k in row}
                    print(json.dumps(event, ensure_ascii=False, separators=(",", ":")), file=events)
                    if row["Action"] == "fail":
                        status = 1
                        if "Test" in row:
                            again.setdefault(row["Package"], set()).add(row["Test"].partition("/")[0])
                    key = row.get("Package"), row.get("Test")
                    if row["Action"] == "skip":
                        skipped.add(key)
                    else:
                        pending.discard(key)
            if not source:
                pending -= allowed_skips(out / "go.log", pending & skipped)
            for pkg, name in sorted(pending):
                # Keep a missing name in the next retry's input too.
                print(json.dumps({"Action": "fail", "Package": pkg, "Test": name, "Reason": "not run"}, ensure_ascii=False), file=events)
        for pkg, names in sorted(again.items()):
            print(f"单独重跑：go test -race -count=1 -run '^({'|'.join(sorted(names))})$' .{pkg.removeprefix(MODULE)}", flush=True)
        chosen = len(go_names(packages))
        print(f"Go 选中 {chosen} 个用例，有结果的 {chosen - len(pending)} 个", flush=True)
        if pending:
            print("Go 未通过或没有运行", sorted(pending))
            status = 1
    return status


if __name__ == "__main__":
    raise SystemExit(main())
