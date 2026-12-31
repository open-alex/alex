"""Expire bulky files in this checkout's generated test runs after 48 hours."""
import os
from pathlib import Path
import re
import stat
import sys
import time

RUN = re.compile(r"regression-[0-9]{8}-[0-9]{6}\.[A-Za-z0-9]{6}|(?:fast-(?:(?:mbp|linux)-)?|webkit-)[a-z0-9_]{8}")
BINARY = re.compile(r"alex(?:-(?:darwin|linux)-(?:arm64|amd64))?")
MEDIA = {".png", ".jpg", ".jpeg", ".gif", ".webp", ".webm", ".mp4", ".mov", ".zip"}
SNAPSHOTS = {"working", "snapshot", "snapshots", "gocache", "node_modules", "report"}


def bulky(path):
    if path.suffix.lower() in {".log", ".json", ".jsonl", ".ndjson"}:
        return False
    return (path.suffix.lower() in MEDIA or BINARY.fullmatch(path.name)
            or not SNAPSHOTS.isdisjoint(path.parts[:-1]))


def active(run):
    marker = run / ".runner"
    try:
        info = marker.lstat()
        if not stat.S_ISREG(info.st_mode) or info.st_size > 16:
            return True
        pid = int(marker.read_text())
        if pid <= 0:
            return True
        os.kill(pid, 0)
    except (FileNotFoundError, ProcessLookupError):
        return False
    except (ValueError, OverflowError, PermissionError):
        pass
    return True


def expired_files(run, cutoff):
    # A legacy run may still be writing inside an old directory.
    files = []
    for root, dirs, names in os.walk(run, followlinks=False):
        for name in dirs + names:
            path = Path(root, name)
            info = path.lstat()
            if info.st_mtime >= cutoff:
                return []
            if stat.S_ISREG(info.st_mode) and bulky(path.relative_to(run)):
                files.append(path)
    return files


def expire(base, keep=()):
    if base.is_symlink() or not base.is_dir():
        return
    cutoff = time.time() - 48 * 3600
    for run in base.iterdir():
        if not RUN.fullmatch(run.name) or run in keep:
            continue
        try:
            info = run.lstat()
            if not stat.S_ISDIR(info.st_mode) or info.st_mtime >= cutoff or active(run):
                continue
            for path in expired_files(run, cutoff):
                path.unlink(missing_ok=True)
        except OSError as error:
            print(f"Could not trim {run.name}: {error.strerror}", file=sys.stderr)


if __name__ == "__main__":
    out = Path(sys.argv[1])
    base = Path(__file__).resolve().parents[2] / ".alex-test"
    if out.parent == base and not base.is_symlink() and not out.is_symlink() and RUN.fullmatch(out.name):
        with (out / ".runner").open("x") as marker:
            marker.write(str(os.getppid()))
        expire(base, {out, *(Path(arg) for arg in sys.argv[2:])})
