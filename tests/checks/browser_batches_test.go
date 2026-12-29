package checks

import (
	"path/filepath"
	"testing"
)

// Use the real selector, Git checkout, executable identity probe and on-disk
// artifact layout. Only the initial Playwright case list is supplied here.
func TestBrowserBatches(t *testing.T) {
	t.Parallel()
	repo, proofs := t.TempDir(), t.TempDir()
	for _, name := range []string{"browser_batches.py", "fast.py", "offline-vars.txt"} {
		write(t, filepath.Join(repo, "tests/ux", name), read(t, "../ux", name))
	}
	head := commitAll(t, repo)
	program := func(name, stamp string) {
		write(t, filepath.Join(proofs, "candidate", name), `#!/bin/sh
set -eu
[ "$#" = 2 ] && [ "$1" = version ] && [ "$2" = --json ] || exit 21
[ "$HOME" = "$ALEX_HOME" ] && [ -d "$HOME" ] || exit 22
echo ran >> "$(dirname "$0")/executions"
printf '%s\n' '{"commit":"`+stamp+`"}'
`)
	}
	program("alex", head)
	program("wrong", head+"-dirty")
	check := func(t *testing.T, exercise string) {
		t.Helper()
		out, code := bash(t, repo, "python3 -B - <<'PY'\n"+browserBatchFixture+exercise+"\nPY",
			"GITHUB_SHA="+head, "ARTIFACTS="+proofs, "PYTHONOPTIMIZE=")
		if code != 0 {
			t.Fatalf("browser batch gate: %d\n%s", code, out)
		}
	}
	t.Run("plan", func(t *testing.T) {
		check(t, `
assert gate.batches(["a", "b"], {}) == [["a", "b"]]
costs = {"a": 170, "b": 160, "c": 20, "d": 10}
assert gate.batches(["d","c","b","a"], costs) == [["a","d"],["b","c"]]
assert gate.batches(["a","b","c","d"], costs) == [["a","d"],["b","c"]]
assert len(gate.batches(names, dict.fromkeys(names, 500))) == 5
invalid("empty suite", lambda: gate.batches([], {}))
for bad in [0, -1, True, 0.5, "5"]:
    invalid("invalid weight", lambda: gate.batches(["a"], {"a":bad}))
assert sorted(s for part in parts for s in part) == names and len(parts) > 1
gate.validate(data)
for index, group in enumerate(parts):
    assert gate.subplan(data, index) == expected(index)
for index in [True, -1, len(parts), "0"]:
    invalid("bad batch index", lambda: gate.subplan(data, index))
for bad in [[], [[]], [names, [names[0]]], [[s] for s in names], [["../bad.spec.js"]]]:
    invalid("bad partition", lambda: gate.validate(dict(data, batches=bad)))
for field, value in [("scope","selected"), ("commit",other), ("sha256","0"*63), ("sha256","x"*64)]:
    invalid(field, lambda: gate.validate({**data, field:value}))
missing = next(s for s in names if s!="chat.spec.js")
invalid("missing mandatory flow", lambda: gate.validate(dict(data, batches=[[s for s in names if s!=missing]],
    ids={k:v for k,v in ids.items() if v != missing})))
invalid("missing file", lambda: gate.validate(dict(data, ids={k:v for k,v in ids.items() if v!=missing})))
invalid("missing default project", lambda: gate.validate(dict(data, ids={k:v for k,v in ids.items() if v!="chat.spec.js"})))
for value in ["extra.spec.js", "wrong chat.spec.js", "本机 chat.spec.js", "域名  chat.spec.js"]:
    invalid("foreign project", lambda: gate.validate(dict(data, ids={**ids, new_id:value})))
`)
	})
	t.Run("identity", func(t *testing.T) {
		check(t, `
marker = binary.parent / "executions"
binary.chmod(0o600)
os.environ["GITHUB_SHA"] = other
invalid("wrong checkout", lambda: gate.checked_batch(binary, 0, seal))
os.environ["GITHUB_SHA"] = head
invalid("wrong seal", lambda: gate.checked_batch(binary, 0, "0"*64))
save(manifest, dict(data, ids={**ids, new_id:names[0]}))
invalid("tampered plan", lambda: gate.checked_batch(binary, 0, seal))
save(manifest, data)
invalid("batch out of range", lambda: gate.checked_batch(binary, len(parts), seal))
wrong = binary.with_name("wrong")
invalid("wrong program", lambda: gate.checked_batch(wrong, 0, seal))
alias = binary.with_name("alias")
alias.symlink_to(binary)
invalid("symlink program", lambda: gate.checked_batch(alias, 0, seal))
linked = manifest.with_name("alias.json")
linked.symlink_to(manifest)
invalid("symlink manifest", lambda: gate.manifest(linked, seal))
assert not marker.exists() and binary.stat().st_mode & 0o777 == 0o600
save(manifest, dict(data, sha256=digest(wrong)))
invalid("valid digest but wrong embedded commit", lambda: gate.checked_batch(wrong, 0, digest(manifest)))
save(manifest, data)
assert marker.read_text().splitlines() == ["ran"]
assert gate.checked_batch(binary, 0, seal) == expected(0)
assert marker.read_text().splitlines() == ["ran","ran"]
assert binary.stat().st_mode & 0o777 == 0o700
`)
	})
	t.Run("receipts", func(t *testing.T) {
		check(t, `
folder = artifacts / "jobs"
def job(i):
    return folder / f"browser-proof-{i}" / "fast-xyz"
for i in range(len(parts)):
    plan = expected(i)
    save(job(i) / "plan.json", plan)
    save(job(i) / "timings.json", {"exit":0, "browser":{"exit":0, "seconds":2.5}})
    rows = [{"id":k, "file":v, "attempts":["passed"], "known":[]} for k,v in reversed(list(plan["id_files"].items()))]
    save(job(i) / "selected/flows.json", {"scope":"selected","tests":rows,"known":[],"failed":[],"missing":[]})
def merge():
    gate.merge(gate.manifest(manifest, seal), folder)
merge()
def corrupt(path, reason, edit):
    raw = path.read_bytes()
    changed = json.loads(raw)
    edit(changed)
    save(path, changed)
    invalid(reason, merge)
    path.write_bytes(raw)
chat = next(i for i, group in enumerate(parts) if "chat.spec.js" in group)
source, sibling = job(chat), job((chat + 1) % len(parts))
plan = source / "plan.json"
for key, value in [("batch", -1), ("commit",other), ("sha256","0"*64), ("id_files",{}), ("specs",[])]:
    corrupt(plan, "wrong "+key, lambda p: p.update({key:value}))
corrupt(job(0)/"plan.json", "boolean batch", lambda p:p.update(batch=False))
times = source / "timings.json"
for code in [1, False, 0.0]:
    corrupt(times, "job exit", lambda t:t.update(exit=code))
    corrupt(times, "browser exit", lambda t:t["browser"].update(exit=code))
for seconds in [-1, float("inf"), float("nan"), "0", False]:
    corrupt(times, "invalid elapsed time", lambda t:t["browser"].update(seconds=seconds))
flow = source / "selected/flows.json"
def domain(f):
    return next(r for r in f["tests"] if r["file"]=="域名 chat.spec.js")
foreign = json.loads((sibling / "selected/flows.json").read_text())["tests"][0]
for wrong in ["chat.spec.js", "有量 chat.spec.js"]:
    corrupt(flow, "swapped project", lambda f:domain(f).update(file=wrong))
corrupt(flow, "wrong job", lambda f:f["tests"].__setitem__(0, foreign))
corrupt(flow, "extra ID", lambda f:f["tests"].append(dict(domain(f), id=new_id)))
corrupt(flow, "duplicate ID", lambda f:f["tests"].append(domain(f)))
corrupt(flow, "lost ID", lambda f:f["tests"].remove(domain(f)))
corrupt(flow, "known child", lambda f:domain(f).update(known=["open"]))
for attempts in [[], ["failed"], ["skipped"], ["failed","passed"], ["passed","passed"]]:
    corrupt(flow, "not a single pass", lambda f:domain(f).update(attempts=attempts))
for key in ["failed","missing","known"]:
    corrupt(flow, "reporter error", lambda f:f.update({key:["bad"]}))
corrupt(flow, "wrong scope", lambda f:f.update(scope="full"))
def swap():
    staging = artifacts / "swap"
    source.rename(staging)
    sibling.rename(source)
    staging.rename(sibling)
swap()
invalid("complete jobs exchanged", merge)
swap()
raw = times.read_bytes()
times.write_bytes(b"")
assert invalid("empty timings", merge) == f"missing browser proofs for {head}: browser-proof-{chat}"
times.write_bytes(raw)
for item in [plan, times, flow, source, source.parent]:
    held = artifacts / "held"
    item.rename(held)
    message = invalid("missing "+item.name, merge)
    assert message == f"missing browser proofs for {head}: browser-proof-{chat}", message
    held.rename(item)
held = artifacts / "empty"
folder.rename(held)
message = invalid("no jobs downloaded", merge)
assert message == "missing browser proofs for "+head+": "+",".join(f"browser-proof-{i}" for i in range(len(parts)))
held.rename(folder)
for extra in [folder / "browser-proof-99", folder / "browser-retry-previous", source.parent / "fast-previous"]:
    shutil.copytree(source, extra)
    assert "missing browser proofs" not in invalid("unrelated proof", merge)
    shutil.rmtree(extra)
merge()
`)
	})
}

const browserBatchFixture = `
import hashlib, json, os, shutil, sys
from pathlib import Path
sys.path.insert(0, "tests/ux")
import browser_batches as gate
from fast import CI

def invalid(reason, action):
    try:
        action()
    except (ValueError, FileNotFoundError) as err:
        return str(err)
    raise AssertionError("accepted " + reason)
def save(path, value):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(value, ensure_ascii=False))
def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()
artifacts = Path(os.environ["ARTIFACTS"])
binary = artifacts / "candidate" / "alex"
head = os.environ["GITHUB_SHA"]
other = ("1" if head[0]=="0" else "0") + head[1:]
names = sorted({k + ".spec.js" for k in CI} | {"chat.spec.js"})
parts = gate.batches(names, dict.fromkeys(names, 50))
cases = {}
for n, name in enumerate(names):
    projects = ["", "域名 ", "有量 ", ""] if name == "chat.spec.js" else [""]
    cases[name] = {f"{n:020x}-{index:020x}": project + name for index, project in enumerate(projects)}
ids = {k:v for group in cases.values() for k,v in group.items()}
new_id = "a"*20 + "-" + "b"*20
data = {"scope":"ci-browser", "commit":head, "sha256":digest(binary), "batches":parts, "ids":ids}
def expected(index):
    return {"batch":index, "commit":head, "sha256":digest(binary), "specs":parts[index],
            "id_files": {k:v for name in parts[index] for k,v in cases[name].items()}}
manifest = binary.parent / "manifest.json"
save(manifest, data)
seal = digest(manifest)
`
