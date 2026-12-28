"""Focused offline checks. Results are deliberately separate from a release receipt."""
import argparse
import json
import os
from pathlib import Path
import re
import runpy
import shutil
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent
# These files run with the fake device and a real browser over the owner entry.
CI = {"owner-https", "task-sync", "task-pane", "queue-status", "mission-review", "table-reader", "availability", "feishu-day"}
# These are first checks for changed paths, not a substitute for the full run.
AREAS = {
    r"mission|reached|queue.status|ownerlist|task-?pane|taskoutcome": {"mission-review", "task-pane", "queue-status"},
    r"task-?pane|/(?:hub|store)/topic[._]|/timeline\.go|/overviewpage\.tsx": {"topic-tasks"},
    r"topic[-_]?notes|topicmenu": {"topic-notes", "daily"},
    r"daily|telemetrypage": {"daily"},
    r"knowledge|archive_(?:reply|results)|sag2/(?:store|governance)": {"archive-results", "knowledge"},
    r"/split[._]|routequestion|styles/look/ours\.css": {"split", "split-routes"},
    r"styles/look/ours\.css": {"choices", "handover", "task-pane", "wait-origin"},
    r"waitcontext|wait_origin|progress_waits|owner_request|/(?:wake|delivery)\.go": {"wait-origin"},
    r"quota_relay|limit_wait|/(?:takeover|handoff|turn_end|mission_run)\.go": {"limits"},
    r"project_delivery|uncommitted|check_wakeup|commit_word": {"uncommitted"},
    r"chat|timeline|useevents|thread|followup": {"task-sync", "chat-smooth"},
    r"useevents|/groups\.tsx|group_owner|group_run|feishu_access": {"feishu-access"},
    r"clipboard|markdown|table|home/reading\.css": {"table-reader", "markdown"},
    # Images that cannot be rendered use the same file control as Markdown links.
    r"devicefile|file-reference|filetypeicon|markdownmessage": {"pictures", "executors", "markdown"},
    r"/(?:use)?composer\.|styles/look/ours\.css": {"composer", "mobile-composer"},
    r"chat/(?:answer|matter|tablereader)\.|home/reading\.css": {"reading"},
    r"home/reading\.css": {"conversation", "chat-smooth"},
    r"/(?:skin|appearance)": {"skin"},
    r"telemetry|execsheet|modelspage": {"usage-work"},
    r"usageheatmap": {"workspace"},
    r"assistant[_-]?identity|managed_instructions": {"assistant-identity"},
    r"settings|personal|profile": {"settings"},
    r"approval|permission": {"permission"},
    r"availability|/tiers[.]go|modelspage|useRunner|runtime_config|/node_hub[.]go": {"availability"},
    r"permission|availability|runtime_config|/adapter/(?:codex|claude)[.]go": {"feishu-day"},
    r"permission|followup|/lib/composer\.": {"followup"},
    r"worktree|copy|copies": {"copy"},
    r"shell/|palette|menu": {"palette", "menu"},
    r"trigger|schedule|automation": {"automations"},
    r"project": {"projects"},
    r"access|login|auth": {"owner-https"},
}


def changed():
    def paths(*args):
        return set(filter(None, subprocess.check_output(["git", *args], cwd=ROOT).decode().split("\0")))

    dirty = paths("diff", "--name-only", "-z", "HEAD", "--") | paths("ls-files", "-z", "--others", "--exclude-standard")
    return dirty or paths("diff-tree", "--root", "-r", "-m", "--no-commit-id", "--name-only", "-z", "HEAD")


def plan(paths):
    files, packages = set(), {}
    names = runpy.run_path(str(HERE / "go-names.py"))
    for path in sorted(paths):
        source = ROOT / path
        if path.endswith(".spec.js"):
            if source.is_file():
                files.add(source.name.removesuffix(".spec.js"))
            continue
        if path == "tests/ux/route-width.js":
            files.update({"split", "split-routes"})
        if path == "tests/ux/card-width.js":
            files.update({"choices", "handover", "task-pane", "wait-origin"})
        if path == "tests/ux/topic-device.js":
            files.update({"topic-tasks", "topic-notes", "topic-advice"})
        if path == "tests/ux/demo-device.js":
            files.update({"conversation", "continue-trial", "skin"})
        if path == "tests/ux/git-tool.js":
            files.add("copy")
        if path == "tests/ux/go-seed.js":
            files.update({"hosted", "uncommitted"})
        if path.endswith(".go"):
            pkg = "./" + str(source.parent.relative_to(ROOT))
            tests = source if path.endswith("_test.go") else source.with_name(source.stem + "_test.go")
            focus = packages.setdefault(pkg, set())
            # The source audit covers entry points across files, including
            # a new helper without its own test or a removed call site.
            if pkg == "./internal/hub" and not path.endswith("_test.go"):
                focus.add("TestEveryStartOfATurnHasARow")
            if tests.is_file():
                body = names["ASIDE"].sub(" ", tests.read_text())
                focus.update(t for t in names["TEST"].findall(body) if t != "TestMain")
        if path.startswith(("tests/checks/", ".github/workflows/")) or path.endswith((".py", ".sh", "required.js", "Makefile")):
            packages["./tests/checks"] = set()
        if path.startswith(("web/", "internal/")):
            for pattern, specs in AREAS.items():
                if re.search(pattern, path, re.I):
                    files.update(specs)
    return files or CI, packages


def run(command, log, cwd=ROOT, **env):
    print("+", " ".join(map(str, command)), flush=True)
    with log.open("a") as output, subprocess.Popen(command, cwd=cwd, env={**os.environ, **env},
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, errors="replace") as job:
        for line in job.stdout:
            output.write(line)
            print(line, end="", flush=True)
        return job.wait()


def browser(specs, out, binary):
    with tempfile.TemporaryDirectory(prefix="alex-quick-") as temp:
        root = Path(temp)
        if not binary:
            if run(["bash", HERE / "build.sh", root], out / "build.log"):
                return 1
            binary = root / "bin/alex"
        ux = root / "ux"
        ux.mkdir()
        for source in [*HERE.glob("*.js"), *HERE.glob("package*.json"), ROOT / "docs/design/prototypes/managed.html",
                       ROOT / "internal/decide/cases.json"]:
            shutil.copyfile(source, ux / source.name)
        pw = "./node_modules/.bin/playwright"
        log = out / "browser.log"
        if run(["npm", "ci", "--prefer-offline", "--no-audit", "--no-fund"], log, ux):
            return 1
        deps = ["--with-deps"] if os.environ.get("GITHUB_ACTIONS") == "true" else []
        if run([pw, "install", *deps, "--only-shell", "chromium"], log, ux, PLAYWRIGHT_SKIP_BROWSER_GC="1"):
            return 1
        match = "/(" + "|".join(re.escape(name) for name in specs) + ")$"
        status = run([pw, "test", "--workers=2", "--shuffle=alex-v1", match], log, ux,
                     ALEX_UX_STRICT="selected", ALEX_UX_FILES=" ".join(specs), UX_BIN=str(binary),
                     UX_RESULTS=str(out / "selected"))
        report = out / "selected/flows.json"
        if not report.is_file():
            print("UX_MISSING selected/flows.json")
            return 1
        flow = json.loads(report.read_text())
        return int(bool(status or flow["scope"] != "selected" or flow["failed"] or flow["missing"]))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--ci-binary", type=Path, help="run the mandatory CI browser set on this candidate")
    parser.add_argument("--out", type=Path)
    args = parser.parse_args()
    for key in (HERE / "offline-vars.txt").read_text().split():
        os.environ.pop(key, None)
    if args.ci_binary:
        files, packages = CI, {}
    elif explicit := os.environ.get("UX_SPECS"):
        files, packages = set(f.removesuffix(".spec.js") for f in explicit.split()), {}
    else:
        files, packages = plan(changed())
    specs = sorted(f + ".spec.js" for f in files)
    if not files or not all(re.fullmatch(r"[a-zA-Z0-9_-]+\.spec\.js", f) and (HERE / f).is_file() for f in specs):
        raise SystemExit("找不到指定的页面用例 " + str(specs))
    destination = args.out or ROOT / ".alex-test"
    destination.mkdir(exist_ok=True, parents=True)
    out = Path(tempfile.mkdtemp(prefix="fast-", dir=destination)).resolve()
    print("定向检查，不作发布证据", out, flush=True)
    (out / "plan.json").write_text(json.dumps({"specs": specs, "go": {p: sorted(t) for p, t in packages.items()}}, indent=2))
    status = 0
    for package, tests in packages.items():
        # If there is no paired test file, vet the complete package instead of
        # claiming that an empty test selection passed.
        if package == "./tests/checks" or tests:
            match = ["-run", "^(" + "|".join(sorted(tests)) + ")$"] if tests and package != "./tests/checks" else []
            if package == "./internal/hub" and tests == {"TestEveryStartOfATurnHasARow"}:
                # Preserve the full package vet for an otherwise unpaired file.
                match.insert(0, "-vet=all")
            cmd = ["go", "test", "-count=1", "-race", "-timeout=30m", *match, package]
        else:
            cmd = ["go", "vet", package]
        if run(cmd, out / "go.log"):
            status = 1
    if browser(specs, out, args.ci_binary.resolve() if args.ci_binary else None):
        status = 1
    print("定向检查结果", out)
    return status


if __name__ == "__main__":
    raise SystemExit(main())
