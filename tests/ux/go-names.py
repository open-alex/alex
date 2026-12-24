"""Which Go tests there are, and whether each of them came to an end.

  go-names.py list                          names them, one event each
  go-names.py missing LISTED PART HUB [NAMES]
                                            reads the events of a run and adds a
                                            failure for each one without a result,
                                            of those in NAMES if only they were to run
"""
import json
import re
import subprocess
import sys

# Strings and comments. Some of them hold Go tests that are not ours to run.
ASIDE = re.compile(r"""`[^`]*`|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])+'|//[^\n]*|/\*.*?\*/""", re.S)
TEST = re.compile(r"^func ((?:Test|Fuzz)(?:[^a-z(\s][^(]*)?)\(", re.M)
FILES = '{{$p := .}}{{range .TestGoFiles}}{{$p.ImportPath}} {{$p.Dir}}/{{.}}{{"\\n"}}{{end}}{{range .XTestGoFiles}}{{$p.ImportPath}} {{$p.Dir}}/{{.}}{{"\\n"}}{{end}}'


def listed():
    """Read from the source, because a test program that does not build names none."""
    found = subprocess.run(["go", "list", "-race", "-f", FILES, "./..."], check=True, stdout=subprocess.PIPE, text=True).stdout
    for line in filter(None, found.split("\n")):
        package, path = line.split(" ", 1)
        with open(path, encoding="utf-8") as source:
            for name in TEST.findall(ASIDE.sub(" ", source.read())):
                if name != "TestMain":
                    print(json.dumps({"Action": "listed", "Package": package, "Test": name}))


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
    sys.exit(listed() if sys.argv[1] == "list" else missing(*sys.argv[2:]))
