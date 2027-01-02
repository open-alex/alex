"""Work falls on the mark and rolls into the machine that fits and has most room. What is yours to decide becomes the point of the mark."""

from kit import HOLD, LIN, PHONE, SOFT, Scene
from world import DIM, DOT, GOOD, INK, SEAT, SKY, Fall, ball, ground, machines, merge, stand

END = 13.0
# when it falls, what it is, what it needs, how long it takes and what comes of it
WORK = [
    (0.0, ("修白屏", "Login"), "", 2.9, ("已提交", "fixed")), (0.25, ("改公司站", "Work app"), "corp", 3.4, ("已提交", "done")), (0.55, ("跑备份", "Backup"), "always", 2.4, ("跑完了", "ran")),
    (2.5, ("截个图", "Shot"), "display", 2.0, ("截好了", "taken")), (3.1, ("升依赖", "Upgrade"), "", 3.1, ("已提交", "done")), (3.8, ("跑测试", "Tests"), "", 2.3, ("全过", "pass")),
    (4.6, ("看日志", "Logs"), "", 2.2, ("没报错", "clean")), (5.4, ("补用例", "Cases"), "corp", 2.2, ("已提交", "done")), (6.3, ("续证书", "Cert"), "always", 1.9, ("续好了", "renewed")),
    (7.1, ("改文案", "Docs"), "", 2.0, ("改好了", "done")), (8.0, ("复核", "Review"), "", 1.7, ("没问题", "fine")),
]


def hero(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "Alex：事情交给它，主意留给你。动画：修白屏、跑备份、升依赖这些活落到 Alex 的标志上，沿左腿滚进公司 MacBook、Mac mini、迷你主机、旧笔记本和云主机里合适又最闲的那台。账单导出用哪种格式要你定，它沿右腿滚下来，成为标志上的蓝点。五台机器合起来是你的个人智云。",
        "en": "Alex. Hand it over. You decide. Animation: work such as a login fix, a backup and an upgrade falls on the mark of Alex and rolls down its left leg, each into the machine that fits and has most room: a work Mac, a Mac mini, a mini PC, an old laptop or a cloud machine. Which format the export should use is yours to decide. It rolls down the right leg and becomes the blue point of the mark. Together the five machines are your personal cloud.",
    }[lang]
    S = Scene(PHONE, 640, END, SKY, lang, 6.4, says) if phone else Scene(960, 512, END, SKY, lang, 6.4, says)
    c, say, w, h = S.c, S.say, S.w, S.h
    fleet = machines(S)
    if phone:
        floor, k, foot, top, r = 486, 4.15, 104, 196, (17, 20)
        cols = [40 + i * 75 for i in range(5)]
        doors = [(44, 24)] * 5
    else:
        floor, k, foot, top, r = 378, 6.85, 478, 0, (22, 25)
        cols = [84 + i * 86 for i in range(5)]
        doors = [(x, 29) for x in cols]
    fall = Fall(foot, floor, k, doors, top, 5 if phone else 11, 1050 if phone else 1400)
    S.add(f'<g {S.clip("frame", 0, 0, w, h, 16)}>', S.rect(0, 0, w, h, 0, c["page"]))

    # the rule of Alex: what does not fit is out, then the one that is used least
    due, busy, pending, small = [0] * 5, [[] for _ in range(5)], list(WORK), [0.1 + i * 0.31 for i in range(31)]
    state = {"blue": None, "go": False}

    def each(t: float) -> None:
        for b in fall.balls:
            if b["gone"] is not None and b.get("work") and "until" not in b:
                lag = 0.45 + abs(cols[b["door"]] - 44) / 420 if phone else 0.1
                b["in"], b["until"] = b["gone"] + lag, min(b["gone"] + lag + b["work"][3], END - 0.9)
                due[b["door"]] -= 1
                taken = {s for a, z, s in busy[b["door"]] if z > b["in"] - 0.15}
                b["seat"] = next((s for s in range(fleet[b["door"]][2]) if s not in taken), 0)
                busy[b["door"]].append((b["in"], b["until"], b["seat"]))
        while pending and pending[0][0] <= t:
            job = pending.pop(0)
            fit = [i for i, m in enumerate(fleet) if not job[2] or job[2] in m[3]]
            used = lambda i: (sum(z > t for _, z, _ in busy[i]) + due[i]) / fleet[i][2]
            to = min(fit, key=lambda i: (used(i), -fleet[i][2]))
            due[to] += 1
            fall.drop(fall.rnd.uniform(*r), to, label=say(*job[1]), work=job, look=len(pending) % 3)
        while small and small[0] <= t:
            small.pop(0)
            fall.drop(fall.rnd.uniform(3.5, 7) if phone else fall.rnd.uniform(5, 10), fall.rnd.randrange(5), label="", look=fall.rnd.choice([0, 1, 1]))
        if t >= 1.15 and not state["blue"]:
            state["blue"] = fall.drop(DOT[2] * k, 0, blue=True)
        if t >= 9.75 and not state["go"]:
            state["go"] = True
            state["blue"].update(mode="go", vx=40, vy=-250)

    fall.run(END - 0.4, each)
    blue = state["blue"]
    S.add(stand(S, foot, floor, k))

    # what falls. It goes under the ground, and on a phone it comes out from below the words
    S.defs["sky"] = f'<clipPath id="sky"><rect x="0" y="{top}" width="{w}" height="{floor - top + 11}"/></clipPath>'
    opened: list[list] = [[] for _ in doors]
    body = ""
    for b in fall.balls:
        if b["blue"]:
            continue
        body += fall.draw(S, b, ball(S, b["r"], b["label"], b["look"]), END)
        if b["gone"] is not None:
            opened[0 if phone else b["door"]].append((b["gone"] - 0.32, b["gone"] + 0.05))
    opened = [merge(o, end=END) for o in opened]
    S.add(ground(S, floor, doors, opened), f'<g clip-path="url(#sky)">{body}', fall.draw(S, blue, ball(S, blue["r"], look=3), END), "</g>")

    # the machines, each with its slots
    size, gap = (8.5, 3) if phone else (10, 3.4)
    for i, ((name, spec, seats, _), x) in enumerate(zip(fleet, cols)):
        y = floor + (46 if phone else 30)
        if phone and " " in name and lang == "zh":
            a, b = name.split(" ")
            S.add(S.text(x, y - 7, a, 12, 700, "#ffffff", "middle"), S.text(x, y + 8, b, 12, 700, "#ffffff", "middle"))
        else:
            S.add(S.text(x, y, name, 12 if phone else 13.5, 700, "#ffffff", "middle"))
        if not phone:
            S.add(S.text(x, y + 17, spec, 11.5, 500, DIM, "middle"))
        sy = y + (18 if phone else 27)
        for s in range(seats):
            row, col = divmod(s, 3)
            across = min(3, seats - row * 3)
            sx = x + (col - (across - 1) / 2) * (size + gap)
            S.add(S.rect(sx - size / 2, sy + row * (size + gap), size, size, 3, SEAT))
            keys = []
            for a, z, _ in sorted(q for q in busy[i] if q[2] == s):
                if keys and a < keys[-1][0]:
                    continue
                keys += [(a, 0, LIN), (a + 0.12, 1, SOFT), (z, 1, LIN), (z + 0.2, 0, SOFT)]
            if keys:
                S.add(S.g(S.rect(sx - size / 2, sy + row * (size + gap), size, size, 3, c["blue"]), opacity=keys))
        if phone:
            continue
        ends = sorted(((b["until"], n, b) for n, b in enumerate(fall.balls) if b.get("work") and b["door"] == i and "until" in b), key=lambda q: q[:2])
        for n, (t, _, b) in enumerate(ends):
            z = min(ends[n + 1][0] - 0.2 if n + 1 < len(ends) else END - 0.3, t + 3.4)
            if z - t < 0.5:
                continue
            what, wide, low = say(*b["work"][4]), S.wide(say(*b["work"][4]), 12.5, 600) + 15, sy + 2 * (size + gap)
            S.add(S.enter(S.text(0, 0, b["label"], 12, 500, DIM, "middle") + S.icon("check", 5 - wide / 2, 13, 11, GOOD, 2.2) + S.text(15 - wide / 2, 17.5, what, 12.5, 600, "#ffffff"), t, z, x, low + 15, by=(0, 5)))
    for b in fall.balls:  # on a phone they run along below the ground to their machine
        if phone and b.get("work") and "in" in b:
            S.add(S.g(S.disc(0, 0, 3.2, "#ffffff"), move=[(0, (44, floor + 17), LIN), (b["gone"], (44, floor + 17), LIN), (b["in"], (cols[b["door"]], floor + 17), LIN), (END, (44, floor + 17), HOLD)], opacity=[(0, 0, LIN), (b["gone"], 1, HOLD), (b["in"], 0, HOLD)]))

    # words
    head = say("事情交给它，|主意留给你。", "Hand it over.|You decide.").split("|")
    if phone:
        tx, ty, big, step, small_size, line = 22, 66, 44 if lang == "zh" else 46, 51, 14.5, 22
        sub = say("Alex 把你所有的电脑，连成一朵个人智云。|说一句话，它挑机器，带着智能体做完。", "Alex turns all your computers into|one personal cloud.").split("|")
    else:
        tx, ty, big, step, small_size, line = 40, 96, 62 if lang == "zh" else 60, 70 if lang == "zh" else 62, 15.5, 25
        sub = say("Alex 把你所有的电脑，连成一朵个人智云。|说一句话，它自己挑合适又最闲的那台，|带着 Claude Code 和 Codex 做完。", "Alex turns all your computers into one personal cloud.|Say one sentence. It picks the machine and gets it|done with Claude Code and Codex.").split("|")
    for i, text in enumerate(head):
        S.add(S.text(tx, ty + i * step, text, big, 900, INK, track=0 if lang == "zh" else -0.035))
    for i, text in enumerate(sub):
        S.add(S.text(tx, ty + step + (38 if phone else 44) + i * line, text, small_size, *((700, INK) if not i or phone and not S.zh else (500, c["ink2"]))))
    if phone:
        S.add(S.text(22, h - 22, say("你的个人智云", "Your personal cloud"), 21, 900, "#ffffff"), S.text(w - 20, h - 23, say("5 台机器，15 个位置", "5 machines, 15 slots"), 12.5, 500, DIM, "end"))
    else:
        S.add(S.text(w - 40, floor + 58, say("你的个人智云", "Your personal cloud"), 38, 900, "#ffffff", "end", track=0 if lang == "zh" else -0.03), S.text(w - 40, floor + 84, say("5 台机器，15 个位置，一个入口", "5 machines, 15 slots"), 14.5, 500, DIM, "end"))

    # the question that came with the blue one
    rest = blue["rested"]
    ax, ay = (208, 214) if phone else (fall.at(50.9, 0)[0] + 14, 84)
    ask = [say("账单用哪种格式？", "Export format?")] if phone else say("账单导出|用哪种格式？", "Which format|for the export?").split("|")
    body = "" if phone else S.text(0, 0, "billing-api", 12.5, 500, c["ink3"])
    for i, text in enumerate(ask):
        body += S.text(0, 21 + i * 21, text, 16 if phone else 16.5, 700)
    y = 21 + len(ask) * 21 - 2 * phone
    if not phone:
        body += S.text(0, y - 2, say("推荐 CSV，财务在用", "CSV: finance uses it"), 12.5, 500, c["ink2"])
        y += 10
    body += S.rect(0, y - 6, 54, 32, 8, c["blue"]) + S.text(27, y + 15, "CSV", 14, 600, "#07182b", "middle") + S.rect(61, y - 6, 62, 32, 8, "#dbe1e8") + S.text(92, y + 15, "Excel", 14, 600, INK, "middle")
    body += S.g(S.rect(-2, y - 8, 58, 36, 10, line=INK, lw=2), opacity=[(0, 0, LIN), (9.25, 0, LIN), (9.35, 1, LIN), (9.75, 1, LIN), (9.95, 0, LIN)])
    S.add(S.enter(body, rest + 0.1, 9.75, ax, ay, by=(0, 8)), "</g>")
    return S
