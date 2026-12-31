"""Inventory, partition and audit the Go tests, including tests in broken packages."""
import datetime
import hashlib
import json
import re
import shutil
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

# Strings and comments. Some of them hold Go tests that are not ours to run.
ASIDE = re.compile(r"""`[^`]*`|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])+'|//[^\n]*|/\*.*?\*/""", re.S)
TEST = re.compile(r"^func ((?:Test|Fuzz)(?:[^a-z(\s][^(]*)?)\(", re.M)
FILES = '{{$p := .}}{{$p.ImportPath}}{{"\\n"}}{{range .TestGoFiles}}{{$p.ImportPath}} {{$p.Dir}}/{{.}}{{"\\n"}}{{end}}{{range .XTestGoFiles}}{{$p.ImportPath}} {{$p.Dir}}/{{.}}{{"\\n"}}{{end}}'


def listed(dest=None):
    """One go list for packages and source names. A broken test binary lists nothing."""
    found = subprocess.run(["go", "list", "-race", "-f", FILES, "./..."], check=True, stdout=subprocess.PIPE, text=True).stdout
    packages = []
    for line in filter(None, found.splitlines()):
        package, _, path = line.partition(" ")
        if not path:
            packages.append(package)
            continue
        with open(path, encoding="utf-8") as source:
            for name in TEST.findall(ASIDE.sub(" ", source.read())):
                if name != "TestMain":
                    print(json.dumps({"Action": "listed", "Package": package, "Test": name}))
    if dest:
        Path(dest).write_text("\n".join(packages) + "\n")


def costs(*events):
    """Refresh relative cost hints from independent full runs, without storing logs.

    Hub events are concatenated per process. The elapsed field on a parent
    omits its parallel subtests. Use gaps between top-level completions instead.
    """
    samples = {}
    for path in events:
        batch = []
        saw_hub = False
        with open(path) as records:
            for line in records:
                row = json.loads(line)
                if not row["Package"].endswith("/internal/hub"):
                    continue
                at = datetime.datetime.fromisoformat(row["Time"]).timestamp()
                if "Test" in row:
                    if "/" not in row["Test"]:
                        batch.append((row["Test"], at))
                    continue
                if row["Action"] != "pass":
                    raise ValueError("use a completed, passing Hub run")
                saw_hub = True
                previous = at - row["Elapsed"]
                for name, stop in batch:
                    samples.setdefault(name, []).append(max(0, stop - previous))
                    previous = stop
                batch.clear()
        if batch or not saw_hub or not samples:
            raise ValueError("incomplete Hub events")
    # One unit for a typical short test. Keep only the expensive outliers.
    groups = {}
    for name, values in samples.items():
        mean = sum(values) / len(values)
        if mean >= 12:
            groups.setdefault(round(mean / 2), []).append(name)
    print(json.dumps({n: sorted(groups[n]) for n in sorted(groups, reverse=True)}, indent=2))


def balance(names, count, weights):
    """Greedy longest-first packing. Never filter by history."""
    loads, buckets = [0] * count, [[] for _ in range(count)]
    for name in sorted(names, key=lambda k: (-weights.get(k, 1), k)):
        index = min(range(count), key=lambda i: (loads[i], i))
        loads[index] += weights.get(name, 1)
        buckets[index].append(name)
    return buckets


def weights():
    groups = json.loads(Path(__file__).with_name("hub-costs.json").read_text())
    return {name: int(n) for n, group in groups.items() for name in group}


def split(out, share, workers):
    index, total = map(int, share.split("/"))
    names = [line.strip() for line in sys.stdin if re.match(r"^(Test|Example|Fuzz)", line)]
    if not 1 <= index <= total <= len(names) or len(names) != len(set(names)):
        raise ValueError("invalid Hub share or test inventory")
    # The outer split cannot depend on how many cores each runner has.
    mine = balance(names, total, weights())[index - 1]
    (Path(out) / "names").write_text("\n".join(mine) + "\n")
    # A single workstation takes all four Hub shares. Let the next free
    # worker take a fresh batch without changing the cap on active workers.
    # CI also needs more than one batch per worker. A slow test must not
    # leave other workers idle for the rest of their share.
    batches = int(workers) * (4 if total == 1 else 5)
    for group in balance(mine, min(len(mine), batches), weights()):
        print("|".join(group))


def identity(path):
    digest = hashlib.sha256()
    with path.open("rb") as binary:
        for chunk in iter(lambda: binary.read(1024 * 1024), b""):
            digest.update(chunk)
    return {"commit": subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip(),
            "toolchain": subprocess.check_output(["go", "version"], text=True).strip(),
            "sha256": digest.hexdigest()}


def seal(folder):
    root = Path(folder)
    (root / "build.json").write_text(json.dumps(identity(root / "hub.test")) + "\n")


def unseal(folder, dest):
    # Artifacts are scoped to this run. Never silently recompile a missing
    # or different program, and check the private copy before making it executable.
    root = Path(folder)
    shutil.copyfile(root / "hub.test", dest)
    if identity(Path(dest)) != json.loads((root / "build.json").read_text()):
        raise ValueError("Hub test binary, revision or Go toolchain mismatch")
    Path(dest).chmod(0o700)


def merge(folder, count):
    # Only canonical streams from this workflow run are admissible. Never
    # fall back to a historical attempt if a rerun lost its stream.
    expected = {"events-rest", *(f"events-{i}" for i in range(int(count)))}
    present = {p.name for p in Path(folder).iterdir()}
    if present != expected:
        missing = sorted(p.removeprefix("events-") for p in expected - present)
        raise ValueError(f"missing test lanes: {missing}, unexpected: {sorted(present - expected)}")
    for lane in sorted(expected):
        path = Path(folder) / lane / "events.jsonl"
        if not path.stat().st_size:
            raise ValueError("empty test artifact " + str(path))
        with path.open("rb") as source:
            shutil.copyfileobj(source, sys.stdout.buffer)


def watch(path, source=None):
    # Show a failure as it happens. The unmodified stream, including every
    # subsequent batch, is still required by missing(), gates.py and costs().
    locations = {}
    with open(path, "wb") as events:
        for line in source if source is not None else sys.stdin.buffer:
            events.write(line)
            if b'"fail"' not in line and b"_test.go:" not in line:
                continue
            try:
                event = json.loads(line)
            except ValueError:
                continue
            if not isinstance(event, dict):
                continue
            key = str(event.get("Package", "")), str(event.get("Test", ""))
            if event.get("Action") == "output":
                # Do not duplicate raw payloads or multi-line failure messages.
                match = re.search(r"([a-zA-Z0-9_]+_test[.]go:[0-9]+):", str(event.get("Output", "")))
                if match:
                    # A deferred diagnostic often follows the actual assertion.
                    first = locations.get(key, (match[1],))[0]
                    locations[key] = (first,) if first == match[1] else (first, match[1])
            if event.get("Action") == "fail":
                # On some filesystems the default buffer is 128 KiB. Let the
                # failing assertion be read immediately, even in a long batch.
                events.flush()
                print("GO_FAILED", *key, *locations.pop(key, ()), file=sys.stderr, flush=True)


def run_batches(out, package, workers, cwd=None):
    root = Path(out)
    groups = (root / "groups").read_text().splitlines()
    if not groups or not all(groups):
        raise ValueError("empty Hub batch")

    def run_one(batch):
        index, names = batch
        args = ["go", "tool", "test2json", "-t", "-p", package, str(root / "hub.test"),
                "-test.count=1", "-test.timeout=30m", "-test.paniconexit0", "-test.v=test2json",
                "-test.run", "^(" + names + ")$"]
        with subprocess.Popen(args, stdout=subprocess.PIPE, cwd=cwd) as process:
            watch(root / f"out.hub.{index}", process.stdout)
            code = process.wait()
        if code:
            # They share a process. Name them all, in case one fails only after another.
            print(f"GO_BATCH_FAILED {index + 1}/{len(groups)} -run '^({names})$'", file=sys.stderr, flush=True)
        return code

    # Collect every result, even after an early failure. Keeping each stream
    # intact also lets the cost estimator use the correct batch start time.
    with ThreadPoolExecutor(max_workers=int(workers)) as pool:
        codes = list(pool.map(run_one, enumerate(groups)))
    return int(any(codes))


def missing(names, part, hub, share=None):
    with open(names) as source:
        mine = {(one["Package"], one["Test"]) for one in map(json.loads, source) if part == "all" or (one["Package"] == hub) == (part == "hub")}
    if share:
        with open(share) as source:
            dealt = set(source.read().split())
        mine = {one for one in mine if one[1] in dealt}
    ended, unread = set(), 0
    sys.stdin.reconfigure(errors="replace")
    for line in sys.stdin:
        sys.stdout.write(line)
        try:
            one = json.loads(line)
            if one["Action"] in ("pass", "fail", "skip"):
                ended.add((one["Package"], one.get("Test")))
        except (ValueError, TypeError, KeyError):  # gates.py says which
            unread += 1
    for package, name in sorted(mine - ended):
        print(json.dumps({"Action": "fail", "Package": package, "Test": name}))
    print(f"{len(mine & ended)} of {len(mine)} Go tests came to an end", file=sys.stderr)
    return int(not mine or bool(mine - ended) or unread > 0)


if __name__ == "__main__":
    actions = {"list": listed, "split": split, "run": run_batches, "costs": costs, "missing": missing,
               "seal": seal, "unseal": unseal, "watch": watch, "merge": merge}
    sys.exit(actions[sys.argv[1]](*sys.argv[2:]))
