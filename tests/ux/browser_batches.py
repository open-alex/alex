"""Plan one exact browser inventory, split at file boundaries and audit all runners."""
import argparse
import hashlib
import json
import math
import os
from pathlib import Path
import re
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent


def require(ok, message):
    if not ok:
        raise ValueError(message)


def batches(specs, weights):
    # One unit is about five seconds of browser work in the reference run.
    # Small diffs keep a single job. Heavy files occupy different runners.
    costs = {name: weights.get(name, 5) for name in specs}
    require(costs and all(type(n) is int and n > 0 for n in costs.values()), "invalid browser costs")
    count = min(5, len(costs), math.ceil(sum(costs.values()) / 180))
    loads = [0] * count
    parts = [[] for _ in loads]
    for name in sorted(costs, key=lambda s: (-costs[s], s)):
        index = min(range(count), key=lambda i: (loads[i], i))
        loads[index] += costs[name]
        parts[index].append(name)
    return [sorted(group) for group in parts]


def inventory(specs):
    from fast import copy_browser_sources
    with tempfile.TemporaryDirectory(prefix="alex-inventory-") as scratch:
        folder = Path(scratch) / "ux"
        copy_browser_sources(folder)
        subprocess.run(["npm", "ci", "--prefer-offline", "--no-audit", "--no-fund"], cwd=folder, check=True)
        match = "/(" + "|".join(re.escape(f) for f in specs) + ")$"
        receipt = folder.parent / "cases.json"
        subprocess.run(["./node_modules/.bin/playwright", "test", "--list", "--forbid-only",
                        "--reporter=./browser-inventory.js", match], cwd=folder, check=True,
                       env={**os.environ, "ALEX_CASE_MANIFEST": str(receipt),
                            "UX_RESULTS": str(folder.parent / "inventory")})
        rows = json.loads(receipt.read_text())
        ids = dict(rows)
        require(len(ids) == len(rows), "duplicate browser case ID")
        return ids


def checksum(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def revision():
    head = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    require(re.fullmatch("[a-f0-9]{40}", head) and head == os.environ["GITHUB_SHA"], "wrong checkout")
    return head


def identity(binary, commit):
    # The caller verifies the digest before making a downloaded file executable.
    with tempfile.TemporaryDirectory(prefix="alex-version-") as scratch:
        env = {"HOME": scratch, "ALEX_HOME": scratch, "ALEX_HUB": "http://127.0.0.1:1", "PATH": os.environ["PATH"]}
        result = subprocess.check_output([binary.resolve(), "version", "--json"], env=env, text=True, timeout=12)
    require(json.loads(result)["commit"] == commit, "candidate version differs from the tested commit")


def validate(data):
    from fast import CI
    require(data["scope"] == "ci-browser" and data["commit"] == revision(), "wrong browser plan or checkout")
    require(isinstance(data["sha256"], str) and re.fullmatch("[a-f0-9]{64}", data["sha256"]), "bad candidate digest")
    parts = data["batches"]
    require(type(parts) is list and 1 <= len(parts) <= 5 and all(type(g) is list and g for g in parts),
            "invalid browser batch count")
    names = [name for part in parts for name in part]
    require(all(re.fullmatch(r"[a-zA-Z0-9_-]+[.]spec[.]js", name) for name in names) and
            len(names) == len(set(names)), "missing or overlapping files in browser batches")
    require({k + ".spec.js" for k in CI} <= set(names), "critical flow missing")
    ids = data["ids"]
    require(isinstance(ids, dict) and ids and all(isinstance(k, str) and k and isinstance(v, str)
            for k, v in ids.items()), "invalid case inventory")
    require(all(re.fullmatch(r"(?:(?:域名|有量) )?[a-zA-Z0-9_-]+[.]spec[.]js", file)
                for file in ids.values()), "unknown entry or file in test inventory")
    require({v.split(" ")[-1] for v in ids.values()} == set(names), "missing or unexpected browser file")
    require(set(names) <= set(ids.values()), "missing default project")


def seal(binary, base):
    from fast import ci_specs
    commit = revision()
    identity(binary, commit)
    specs = sorted(name + ".spec.js" for name in ci_specs(base))
    require(all(re.fullmatch(r"[a-zA-Z0-9_-]+[.]spec[.]js", name) and (HERE / name).is_file()
                and not (HERE / name).is_symlink() for name in specs), "missing or unsafe browser file")
    weights = json.loads((HERE / "browser-costs.json").read_text())
    data = {"scope": "ci-browser", "commit": commit, "sha256": checksum(binary),
            "batches": batches(specs, weights), "ids": inventory(specs)}
    validate(data)
    out = binary.parent / "manifest.json"
    out.write_text(json.dumps(data, ensure_ascii=False, separators=(",", ":")))
    with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as stream:
        print("seal=" + checksum(out), file=stream)
        print("matrix=" + json.dumps({"batch": list(range(len(data["batches"])))}), file=stream)
    print(f"Browser inventory: {len(specs)} files, {len(data['ids'])} IDs, {len(data['batches'])} jobs")


def manifest(path, seal):
    require(path.is_file() and not path.is_symlink() and checksum(path) == seal, "invalid browser manifest digest")
    data = json.loads(path.read_text())
    validate(data)
    return data


def subplan(data, index):
    require(type(index) is int and 0 <= index < len(data["batches"]), "unknown browser batch")
    specs = data["batches"][index]
    return {"batch": index, "commit": data["commit"], "sha256": data["sha256"], "specs": specs,
            "id_files": {k: v for k, v in data["ids"].items() if v.split(" ")[-1] in specs}}


def checked_batch(binary, index, seal):
    data = manifest(binary.parent / "manifest.json", seal)
    require(binary.is_file() and not binary.is_symlink() and checksum(binary) == data["sha256"],
            "wrong browser program")
    batch = subplan(data, index)
    binary.chmod(0o700)
    identity(binary, data["commit"])
    return batch


def merge(data, folder):
    expected = {f"browser-proof-{i}" for i in range(len(data["batches"]))}
    present = {f.name for f in folder.iterdir()} if folder.is_dir() else set()
    roots = {}
    for proof in sorted(expected & present):
        jobs = list((folder / proof).glob("fast-*"))
        require(len(jobs) <= 1, f"duplicate browser runs in {proof}")
        if jobs:
            files = [jobs[0] / name for name in ("plan.json", "timings.json", "selected/flows.json")]
            if all(p.is_file() and p.stat().st_size for p in files):
                roots[proof] = jobs[0]
    # ci-result only recommends rebuilding a successful producer for a
    # specific missing receipt from this commit. Extra archives are separate.
    missing = sorted(expected - roots.keys())
    require(not missing, f"missing browser proofs for {data['commit']}: {','.join(missing)}")
    require(not present - expected, "unexpected browser job")
    seen = {}
    for index in range(len(expected)):
        root = roots[f"browser-proof-{index}"]
        plan = json.loads((root / "plan.json").read_text())
        times = json.loads((root / "timings.json").read_text())
        flow = json.loads((root / "selected/flows.json").read_text())
        batch = subplan(data, index)
        require(type(plan["batch"]) is int and all(plan.get(k) == v for k, v in batch.items()),
                "wrong batch assignment or program")
        require(all(type(code) is int and code == 0 for code in [times["exit"], times["browser"]["exit"]]),
                "browser job failed")
        seconds = times["browser"]["seconds"]
        require(type(seconds) in (int, float) and math.isfinite(seconds) and seconds >= 0, "bad browser timing")
        require(flow["scope"] == "selected" and flow["missing"] == flow["failed"] == flow["known"] == [],
                "missing, failing or unresolved browser cases")
        rows = flow["tests"]
        observed = {row["id"]: row["file"] for row in rows}
        require(len(observed) == len(rows) and observed == batch["id_files"] and not seen.keys() & observed.keys(),
                "missing, duplicate, misplaced or unexpected browser ID")
        require(all(row["attempts"] == ["passed"] and row["known"] == [] for row in rows),
                "browser case retried, skipped or unresolved")
        seen.update(observed)
        print(f"browser {index}: {len(rows)} tests in {times['browser']['seconds']}s")
    require(seen == data["ids"], "browser inventory differs from initial plan")
    print(f"All {len(seen)} planned browser tests passed exactly once")


if __name__ == "__main__":
    for key in (HERE / "offline-vars.txt").read_text().split():
        os.environ.pop(key, None)
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="action", required=True)
    plan = commands.add_parser("plan")
    plan.add_argument("binary", type=Path)
    plan.add_argument("--ci-base", required=True)
    audit = commands.add_parser("merge")
    audit.add_argument("path", type=Path)
    audit.add_argument("receipts", type=Path)
    args = parser.parse_args()
    try:
        if args.action == "plan":
            seal(args.binary, args.ci_base)
        else:
            merge(manifest(args.path, os.environ["BROWSER_SEAL"]), args.receipts)
    except (KeyError, ValueError, OSError, TypeError, AttributeError, subprocess.SubprocessError) as err:
        raise SystemExit(f"UX_MISSING browser inventory: {err}")
