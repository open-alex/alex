"""Which device does the work: every condition drops some, the least busy of the rest gets it."""

from kit import HOLD, IO, LIN, OUT, PHONE, POP, SOFT, Scene, Wire

GONE = 13.6


def script(S: Scene) -> tuple[list[dict], list[dict]]:
    say = S.say
    rows = [
        dict(icon="monitor", name="mac-studio", tags=["os=darwin", "display=yes"], runs=["codex", "claude"], cap=6, busy=4),
        dict(icon="server", name="linux-dev", tags=["os=linux", "net=corp"], runs=["codex", "claude"], cap=8, busy=2),
        dict(icon="chip", name="gpu-box", tags=["os=linux", "gpu=a100"], runs=["claude"], cap=12, busy=4),
        dict(icon="laptop", name="macbook", tags=["os=darwin", "display=yes"], runs=["codex", "claude"], cap=5, busy=0),
    ]
    # out: at which condition a device drops out, and what it lacks. The macbook is away all the time.
    jobs = [
        dict(at=0.3, title=say("跑登录页的界面测试", "UI tests for the login page"), tags=["display=yes"], run="codex", to=0, out={1: (1, "display"), 2: (1, "display"), 3: (0, "")}),
        dict(at=4.7, title=say("训练一版小模型", "Train a small model"), tags=["gpu=a100"], run="claude", to=2, out={0: (1, "gpu"), 1: (1, "gpu"), 3: (0, "")}),
        dict(at=9.1, title=say("整理依赖升级清单", "List outdated packages"), tags=[], run="codex", to=1, out={2: (2, "Codex"), 3: (0, "")}),
    ]
    for job in jobs:
        job["steps"] = [job["at"] + 0.55 + i * 0.42 for i in range(4)]
        job["go"] = job["steps"][3] + 0.5
        job["land"] = job["go"] + 0.55
        job["over"] = job["land"] + 1.35
    return rows, jobs


def wants(S: Scene, jobs: list[dict], y: float, w: float, h: float) -> None:
    """The job, and what it needs."""
    c, teal = S.c, S.c["teal"]
    S.add(S.card(0, y, w, h, 16), S.text(20, y + h * 0.25, S.say("一件活和它的条件", "A job and what it needs"), 13, 500, c["ink3"]))
    for job, until in zip(jobs, [j["at"] - 0.1 for j in jobs[1:]] + [GONE]):
        x, mid, row = 20, y + h * 0.76, ""
        for tag in job["tags"]:
            part, wide = S.chip(x, mid, tag, 12.5, teal, h=26)
            row, x = row + part, x + wide + 8
        name = {"codex": "Codex", "claude": "Claude Code"}[job["run"]]
        row += S.rect(x, mid - 13, S.wide(name, 12.5) + 38, 26, 8.3, c["chip"]) + S.brand(job["run"], x + 16, mid, 15) + S.text(x + 28, mid + 4.5, name, 12.5, 500, c["ink2"])
        S.add(S.enter(S.text(20, y + h * 0.485, job["title"], 16, 600) + row, job["at"], until, by=(0, 12), out=0.18))
        S.add(S.g(S.rect(0.5, y + 0.5, w - 1, h - 1, 16, line=teal, lw=1.25), opacity=S.seen(job["at"], job["land"], 0.2, 0.5, 0.9)))


def look(S: Scene, jobs: list[dict], step: tuple[float, float], light: str) -> None:
    """The light that goes through the conditions. Step is the way from one to the next."""
    slide, show = [(0, (0, 0), LIN)], [(0, 0, LIN)]
    at = lambda i: (step[0] * i, step[1] * i)
    for job in jobs:
        slide.append((job["steps"][0], (0, 0), HOLD))
        for i in (1, 2, 3):
            slide += [(job["steps"][i] - 0.12, at(i - 1), LIN), (job["steps"][i] + 0.12, at(i), IO)]
        show += [(job["steps"][0] - 0.02, 0, LIN), (job["steps"][0] + 0.1, 1, SOFT), (job["land"], 1, LIN), (job["land"] + 0.4, 0, SOFT)]
    S.add(S.g(light, move=[*slide, (S.dur, (0, 0), HOLD)], opacity=show))


def device(S: Scene, i: int, r: dict, jobs: list[dict], x: float, y: float, w: float, h: float, phone: bool) -> None:
    c, say, teal, dark = S.c, S.say, S.c["teal"], S.c["name"] == "dark"
    away = r["busy"] == 0
    if away:
        S.add(S.path(f"M{x + 16} {y + .5}h{w - 32}a15.5 15.5 0 0 1 15.5 15.5v{h - 32}a15.5 15.5 0 0 1 -15.5 15.5h{32 - w}a15.5 15.5 0 0 1 -15.5 -15.5v{32 - h}a15.5 15.5 0 0 1 15.5 -15.5z", c["line"], 1, dash="4 5"))
    else:
        S.add(S.card(x, y, w, h, 16))
    mine = [job for job in jobs if job["to"] == i]
    for job in mine:
        S.add(S.lit(x, y, w, h, 16, teal, job["land"] - 0.04, job["over"], 0.5), S.ring(x, y + h / 2, job["land"] - 0.03, teal, 15))
    # what it is and what it has
    nx, up, low, right = (x + 47, y + 31, y + 56, x + w - 14) if phone else (x + 64, y + 37, y + 61, x + w - 22)
    body = S.icon(r["icon"], x + (26 if phone else 34), y + h / 2, 21 if phone else 22, c["ink"], 1.6) + S.text(nx, up, r["name"], 15.5 if phone else 16, 600)
    tx = nx
    for tag in r["tags"]:
        size = 12.5 if phone else 13
        chip, tw = S.chip(tx, low, tag, size, pad=5.5 if phone else 8)
        body += chip
        for job in jobs:
            if tag in job["tags"] and not away:
                body += S.g(S.rect(tx, low - 11, tw, 22, 7, teal, alpha=0.24 if dark else 0.16), S.text(tx + (5.5 if phone else 8), low + size * 0.355, tag, size, 500, teal, mono=True), opacity=S.seen(job["steps"][1] + 0.1, job["over"], 0.15, 0.3))
        tx += tw + (5 if phone else 7)
    for k, run in enumerate(r["runs"]):
        ex, ey = (x + 260 + k * 24, up - 5) if phone else (x + 330 + k * 30, y + h / 2)
        body += S.brand(run, ex, ey, 17 if phone else 20)
        for job in jobs:
            if job["run"] == run and (i not in job["out"] or job["out"][i][0] > 2):
                body += S.g(S.disc(ex, ey, 12 if phone else 15, line=teal, lw=1.5), opacity=S.seen(job["steps"][2] + 0.1, job["land"], 0.15, 0.3))
    # how much of it is in use
    sw, sg, sh = (7, 3, 16) if phone else (11, 4, 20)
    x0, sy = right - r["cap"] * (sw + sg) + sg, low - sh / 2 - (0 if phone else 4)
    for q in range(r["cap"]):
        body += S.rect(x0 + q * (sw + sg), sy, sw, sh, 3 if phone else 3.5, c["ink3"] if q < r["busy"] else c["chip"], alpha=0.75 if q < r["busy"] else 1)
    if away:
        S.add(S.g(body, dim=0.38), S.text(right, up - (0 if phone else 4), say("离线", "offline"), 13, 500, c["ink3"], "end"))
        return
    a, b, cap = mine[0]["land"], r["busy"], r["cap"]
    for used, keys in ((b, S.hidden(a, GONE + 0.1, 0.12, 0.3)), (b + 1, S.seen(a + 0.05, GONE, 0.15, 0.2))):
        body += S.g(S.text(right, up - (0 if phone else 4), f"{used / cap:.0%}", 13, 500, c["ink"], "end", mono=True), "" if phone else S.text(right - 40, up - 4, f"{used}/{cap}", 13, 500, c["ink3"], "end", mono=True), opacity=keys)
    body += S.g(S.rect(-sw / 2, -sh / 2, sw, sh, 3 if phone else 3.5, teal), x=x0 + b * (sw + sg) + sw / 2, y=sy + sh / 2,
                scale=[(a, 0.1), (a + 0.5, 1, POP), (GONE, 1, LIN), (GONE + 0.35, 0.1, SOFT)], opacity=S.seen(a, GONE, 0.06, 0.35))
    fade = [(0, 1, LIN)]
    for job in jobs:
        if i in job["out"]:
            t = job["steps"][job["out"][i][0]] + 0.12
            fade += [(t, 1, LIN), (t + 0.3, 0.34, SOFT), (job["over"], 0.34, LIN), (job["over"] + 0.35, 1, SOFT)]
            what = job["out"][i][1]
            S.add(S.enter(S.text(0, 0, say(f"没有 {what}", f"no {what}"), 13, 500, c["amber"]), t + 0.02, job["over"], nx + S.wide(r["name"], 15.5 if phone else 16, 600) + (9 if phone else 12), up, by=(-8, 0), into=0.2))
    S.add(S.g(body, opacity=fade))


def devices(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "设备调度：每件活带着条件来，依次看在线、标签、执行器和占用比例，不符合的设备变暗，剩下里占用比例最低的一台接活。",
        "en": "Scheduling. A job comes with conditions. Online, labels, executor and load are checked in turn, devices that do not fit fade, and the least busy of the rest takes the job.",
    }[lang]
    S = Scene(PHONE, 566, 14.4, theme, lang, 3.7, says) if phone else Scene(960, 430, 14.4, theme, lang, 3.7, says)
    return (tall if phone else broad)(S, *script(S))


def broad(S: Scene, rows: list[dict], jobs: list[dict]) -> Scene:
    c, teal, top = S.c, S.c["teal"], 14
    S.add(S.dots(12, 10, 948, 430, 24, reach=(500, 250)), S.glow("mid", 420, 214, 330, 215, teal, c["glow"] * 0.7))
    jw, jh, gy, gh, step = 270, 128, top + 148, 252, 59
    rx, rw, rh, ry = 352, 608, 88, [top + i * 104 for i in range(4)]
    for i, y in enumerate(ry):
        wire = Wire.across(jw, top + jh / 2, rx, y + rh / 2)
        S.add(S.path(wire.d, c["wire"], 1.5, dash=None if rows[i]["busy"] else "4 5"))
        S.add(*[S.comet(wire, job["go"], job["land"], teal, 64, stay=(job["over"] - 0.2, job["over"] + 0.3), rest=0.7) for job in jobs if job["to"] == i])
    wants(S, jobs, top, jw, jh)
    S.add(S.card(0, gy, jw, gh, 16))
    dark = c["name"] == "dark"
    look(S, jobs, (0, step), S.rect(8, gy + 8, jw - 16, step, 11, teal, alpha=0.13 if dark else 0.09) + S.rect(8.5, gy + 8.5, jw - 17, step - 1, 11, line=teal, alpha=0.8))
    for i, label in enumerate((S.say("在线", "Online"), S.say("标签和目录", "Labels, directory"), S.say("执行器能用", "Executor ready"), S.say("占用比例最低", "Smallest share in use"))):
        y = gy + 8 + i * step + step / 2
        S.add(S.text(24, y + 5, str(i + 1), 13, 500, c["ink3"], mono=True), S.text(46, y + 5.2, label, 15, 500))
        if i == 3:
            S.add(*[S.tick(jw - 30, y, job["steps"][3] + 0.2, job["over"], teal) for job in jobs])
            continue
        for d in range(4):  # one dot per device, lit while it is still in
            x = jw - 24 - (3 - d) * 13
            S.add(S.disc(x, y, 3.6, c["chip"] if dark else c["line"]))
            keys = [k for job in jobs if d not in job["out"] or job["out"][d][0] > i for k in S.seen(job["steps"][i] + 0.12, job["over"], 0.12)]
            if keys:
                S.add(S.disc(x, y, 3.6, teal, live=S.live(opacity=keys)))
    for i, r in enumerate(rows):
        device(S, i, r, jobs, rx, ry[i], rw, rh, phone=False)
    return S


def tall(S: Scene, rows: list[dict], jobs: list[dict]) -> Scene:
    c, teal, dark = S.c, S.c["teal"], S.c["name"] == "dark"
    S.add(S.glow("mid", S.w / 2, 260, 220, 240, teal, c["glow"] * 0.7))
    wants(S, jobs, 6, S.w, 112)
    gy, gh, cell = 134, 46, (S.w - 16) / 4
    ry, rh, rx = [204 + i * 90 for i in range(4)], 80, 22
    # the job goes down a rail at the left and turns off at the device that takes it
    for i, y in enumerate(ry):
        wire = Wire.bend((9, gy + gh), (9, y + rh / 2), (rx, y + rh / 2), r=10)
        S.add(S.path(wire.d, c["wire"], 1.5, dash=None if rows[i]["busy"] else "4 5"))
        S.add(*[S.comet(wire, job["go"], job["land"], teal, 46, stay=(job["over"] - 0.2, job["over"] + 0.3), rest=0.8) for job in jobs if job["to"] == i])
    S.add(S.card(0, gy, S.w, gh, 14))
    look(S, jobs, (cell, 0), S.rect(8, gy + 7, cell, gh - 14, 9, teal, alpha=0.16 if dark else 0.1) + S.rect(8.5, gy + 7.5, cell - 1, gh - 15, 9, line=teal, alpha=0.8))
    for i, label in enumerate((S.say("在线", "Online"), S.say("标签", "Labels"), S.say("执行器", "Executor"), S.say("占用最低", "Least busy"))):
        S.add(S.text(8 + cell * (i + 0.5), gy + gh / 2 + 5, label, 14, 500, None, "middle"))
    for i, r in enumerate(rows):
        device(S, i, r, jobs, rx, ry[i], S.w - rx, rh, phone=True)
    return S
