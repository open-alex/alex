"""One local, replaceable Web bundle for focused browser checks only."""
import hashlib
import json
import os
from pathlib import Path
import platform
import subprocess
import tempfile
from zipfile import BadZipFile, ZipFile

HERE = Path(__file__).resolve().parent
CACHE = HERE.parents[1] / ".alex-test" / "quick-web.zip"
MISS = (OSError, ValueError, KeyError, BadZipFile, EOFError, RuntimeError, subprocess.CalledProcessError)


def contents(folder):
    files = {}
    for f in sorted(folder.rglob("*")):
        if f.is_symlink() or not (f.is_file() or f.is_dir()):
            raise ValueError("not an ordinary build input")
        if f.is_file():
            files[f.relative_to(folder).as_posix()] = f.read_bytes()
    return files


def digest(files):
    entries = [(k, hashlib.sha256(v).hexdigest()) for k, v in sorted(files.items())]
    return hashlib.sha256(json.dumps(entries).encode()).hexdigest()


def fingerprint(web):
    # Hash the fresh snapshot before npm installs anything or Lingui updates
    # its catalogs. Do not depend on git, the branch name or file times.
    config = {k: v for k, v in os.environ.items() if k.upper().startswith(
        ("VITE_", "NODE_", "NPM_CONFIG_", "BROWSERSLIST", "BABEL_", "TAILWIND"))}
    versions = [subprocess.check_output([tool, "--version"], text=True).strip() for tool in ("node", "npm")]
    inputs = [platform.system(), platform.machine(), versions, config, digest(contents(web)),
              digest({f: (HERE / f).read_bytes() for f in ("build.sh", "web_cache.py")})]
    return hashlib.sha256(json.dumps(inputs, sort_keys=True).encode()).hexdigest()


def restore(cache, key, dist):
    if cache.is_symlink() or not cache.is_file():
        return False
    with ZipFile(cache) as bundle:
        if not bundle.comment.startswith(key.encode() + b":"):
            return False
        files = {}
        for entry in bundle.infolist():
            name = entry.filename
            if (entry.compress_type != 0 or entry.is_dir() or name in files or
                    "\\" in name or any(part in ("", ".", "..") for part in name.split("/"))):
                return False
            files[name] = bundle.read(entry)
        if not files.get("index.html") or bundle.comment != f"{key}:{digest(files)}".encode():
            return False
    # Replace the complete dist in this private snapshot. Never merge with
    # stale assets that may have been copied from the repository.
    with tempfile.TemporaryDirectory(dir=dist.parent) as scratch:
        root = Path(scratch)
        for name, body in files.items():
            target = root / "new" / name
            target.parent.mkdir(parents=True, exist_ok=True)
            with target.open("xb") as dest:
                dest.write(body)
        if dist.exists():
            dist.rename(root / "previous")
        (root / "new").rename(dist)
    return True


def save(cache, key, dist):
    files = contents(dist)
    if not files.get("index.html"):
        return
    with tempfile.TemporaryDirectory(dir=cache.parent) as scratch:
        path = Path(scratch) / "web.zip"
        with ZipFile(path, "x") as bundle:
            for name, body in files.items():
                bundle.writestr(name, body)
            bundle.comment = f"{key}:{digest(files)}".encode()
        path.chmod(0o600)
        path.replace(cache)


def main():
    if Path.cwd() == HERE.parents[1]:
        raise SystemExit("必须在独立构建目录运行")
    key = None
    dist = Path("internal/webui/dist")
    if not (CACHE.parent.is_symlink() or CACHE.is_symlink() or any(
            os.environ.get(k) for k in ("CI", "GITHUB_ACTIONS", "ALEX_REBUILD_WEB"))):
        try:
            key = fingerprint(Path("web"))
            if restore(CACHE, key, dist):
                print("本机前端复用已核验的静态文件", key, flush=True)
                return 0
        except MISS:
            print("本机前端缓存不可用，重新构建", flush=True)
    print("本机前端重新构建", flush=True)
    for args in (["ci", "--prefer-offline", "--no-fund", "--no-audit"], ["run", "build"]):
        code = subprocess.call(["npm", "--prefix", "web", *args])
        if code:
            return code
    if key:
        try:
            save(CACHE, key, dist)
        except MISS:
            print("本机前端构建成功，未保留缓存", flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
