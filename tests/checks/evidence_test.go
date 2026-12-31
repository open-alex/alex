package checks

import (
	"path/filepath"
	"testing"
)

func TestEvidenceRetention(t *testing.T) {
	repo := t.TempDir()
	write(t, filepath.Join(repo, "tests/ux/evidence.py"), read(t, "../ux/evidence.py"))
	const probe = `import os, subprocess, sys, time
from pathlib import Path
root = Path(".alex-test")
old = time.time()-49*3600
def put(path, text=""):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text)
    return path
gone, saved = [], []
for name in ("regression-20261229-123456.a1B2c3", "fast-abcdefgh", "fast-mbp-12345678"):
    run = root/name
    for f in ("alex", "releases/alex-linux-amd64", "local/artifacts/p.png", "mbp/report/movie.webm", "selected/artifacts/trace.zip", "feishu/a.gif", "linux/working/src/main.go", "snapshot/node_modules/a.js"):
        gone.append(put(run/f))
    for f in ("build.log", "go-events.jsonl", "candidate.json", "linux/result.json", "local/artifacts/a/frames.json", "mbp/report/data/debug.log", "notes.txt"):
        saved.append(put(run/f))
outside = put(Path("outside/test.png"))
saved.append(outside)
(root/"fast-abcdefgh"/"escape").symlink_to(outside.parent.resolve())
(root/"fast-87654321").symlink_to(outside.parent.resolve())
for name in ("fast-12345678", "fast-abcdefgh-more", "manual", "fast-aaaaaaaa", "fast-bbbbbbbb", "fast-cccccccc"):
    saved.append(put(root/name/"alex"))
put(root/"fast-aaaaaaaa/.runner", str(os.getpid()))
for p in root.rglob("*"):
    os.utime(p, (old,old), follow_symlinks=False)
put(root/"fast-bbbbbbbb/selected/new.log")
current = root/"fast-00000000"
saved.append(put(current/"alex"))
for i in range(2):
    current = root/("fast-%08d" % i)
    current.mkdir(exist_ok=True)
    subprocess.run([sys.executable, "tests/ux/evidence.py", current.resolve(), (root/"fast-12345678").resolve(), (root/"fast-cccccccc").resolve()], check=True)
    assert not [p for p in gone if p.exists()], [p for p in gone if p.exists()]
    assert not [p for p in saved if not p.exists()], [p for p in saved if not p.exists()]
assert (current/".runner").read_text() == str(os.getpid())
`
	write(t, filepath.Join(repo, "probe.py"), probe)
	if out, code := bash(t, repo, "python3 probe.py"); code != 0 {
		t.Fatal(out)
	}
}
