"""One job from the sentence to the receipt: it rolls, somebody pushes it, a gate sends it back once, and it sleeps while CI runs."""

from kit import HOLD, IN, IO, LIN, OUT, PHONE, POP, SOFT, Scene
from world import BAD, DIM, INK, PAPER, SKY, ball

END, R = 16.0, 30
RED, GREEN = "#d23b35", "#1c8f50"


def way(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "动画：一件活交给 Mac mini。Codex 做完第五步额度用完，Claude Code 从第六步接着做。第一次检查没过，退回去改，第二次通过，提交，不花 token 地等 CI，最后给出照记录写的回执。",
        "en": "Animation: a job goes to the Mac mini. Codex runs out of quota after step five and Claude Code goes on from step six. The first check fails and sends the job back. The second one passes, the job is committed, waits for CI without tokens and ends with a receipt written from the record.",
    }[lang]
    S = Scene(PHONE, 396, END, SKY, lang, 6.4, says) if phone else Scene(960, 400, END, SKY, lang, 6.4, says)
    c, say, w, h = S.c, S.say, S.w, S.h
    floor = 262
    stops = [(140, say("挑机器", "Pick")), (330, say("干活", "Work")), (560, say("检查", "Check")), (716, say("提交", "Commit")), (856, say("等 CI", "Wait for CI"))]
    y = floor - R
    # where the job is, and who pushes it
    x = [(0, -40, LIN), (0.9, 140, OUT), (2.0, 140, LIN), (4.4, 330, IO), (5.7, 330, LIN), (7.3, 518, IO), (7.4, 518, LIN), (8.2, 440, OUT), (9.0, 440, LIN), (9.7, 518, IO), (10.1, 518, LIN), (10.9, 716, IO), (11.6, 716, LIN), (12.3, 856, IO), (END - 0.3, 856, LIN), (END, -40, HOLD)]
    out = (END - 0.6, END - 0.3)
    S.add(f'<g {S.clip("frame", 0, 0, w, h, 16)}>', S.rect(0, 0, w, h, 0, c["page"]), S.rect(0, floor, w, h - floor, 0, INK))
    wide = 960
    world = ""

    # a sign with the machine
    sign = S.rect(-3, 0, 6, floor - 128, 0, INK) + S.rect(-62, -48, 124, 58, 10, INK) + S.text(0, -23, "Mac mini", 17, 700, "#ffffff", "middle") + S.text(0, -4, say("合适的里它最闲", "most room"), 12.5, 500, DIM, "middle")
    world += S.g(f'<g transform="translate(140 128)">{sign}</g>', move=None)

    # the gate: red on the first try, open on the second
    gate = S.rect(-6, 0, 12, 132, 0, INK) + S.disc(0, -12, 17, INK)
    lamps = S.g(S.disc(0, -12, 10, "#ff6c60"), opacity=S.seen(7.35, 9.5, 0.05, 0.2)) + S.g(S.disc(0, -12, 10, "#4fd58a"), opacity=S.seen(9.75, out[0], 0.05, 0.3))
    world += S.g(f'<g transform="translate(560 {floor - 132})">{gate}{lamps}</g>', move=[(0, (0, 0), LIN), (9.85, (0, 0), LIN), (10.2, (0, -84), OUT), (11.1, (0, -84), LIN), (11.6, (0, 0), IO)])
    world += S.enter(S.text(0, 0, say("1 个用例没过", "1 test failed"), 15, 700, RED, "middle"), 7.4, 9.5, 560, floor - 176, by=(0, 6)) + S.enter(S.text(0, 0, say("全部通过", "all pass"), 15, 700, GREEN, "middle"), 11.5, out[0], 560, floor - 176, by=(0, 6))

    # the flag of the commit
    flag = S.rect(-2.5, 0, 5, 120, 0, INK) + f'<path d="M2 2h92l-13 16 13 16H2z" fill="{INK}"/>' + S.text(11, 24, "3f9c1e2", 15, 500, "#ffffff", mono=True)
    world += S.g(f'<g transform="translate(716 {floor - 120})">{flag}</g>', move=[(0, (0, 130), LIN), (10.85, (0, 130), LIN), (11.25, (0, 0), POP), (out[0], (0, 0), LIN), (out[1], (0, 130), IN), (END, (0, 130), LIN)])

    # those who push: a disc with the executor behind the job
    def pusher(name: str, a: float, b: float, back: float = 53) -> str:
        keys = [(0, (-95, -60), LIN)]
        for t, v, ease in x:
            if a <= t <= b:
                keys.append((t, (v - back, floor - 24), ease))
        return S.g(S.disc(0, 0, 24, "#ffffff", "#c3ccd6", 1.2), S.brand(name, 0, 0, 27), move=keys_in(keys, a, b), opacity=[(0, 0, LIN), (max(a - 0.45, 0.01), 0, LIN), (a - 0.3, 1, LIN), (b, 1, LIN), (b + 0.35, 0, SOFT)])

    def keys_in(keys, a, b):
        first, last = keys[1][1], keys[-1][1]
        return [(0, (first[0], -40), LIN), (a - 0.45, (first[0], -40), LIN), (a - 0.05, first, IN), *keys[2:], (b + 0.35, (last[0], last[1] + 60), IN), (END, (first[0], -40), HOLD)]

    world += pusher("codex", 2.0, 4.4) + pusher("claude", 5.7, 12.3)
    S.defs["over"] = f'<clipPath id="over"><rect x="-60" y="-60" width="{wide + 120}" height="{floor + 60}"/></clipPath>'

    # the job. The number is the step it is at
    turns = [(t, (v + 40) / R * 57.3, e) for t, v, e in x[:-1]] + [(END, 0, HOLD)]
    steps = [(1.9, "1"), (2.7, "2"), (3.1, "3"), (3.5, "4"), (4.0, "5"), (6.0, "6"), (6.5, "7"), (7.0, "8"), (8.4, "9")]
    job = S.g(ball(S, R), S.disc(0, -R * 0.62, 3.6, PAPER), turn=turns)
    for i, (t, text) in enumerate(steps):
        b = steps[i + 1][0] if i + 1 < len(steps) else 9.75
        job += S.g(S.text(0, 9, text, 25, 700, "#ffffff", "middle"), opacity=[(0, 0, LIN), (t, 1, HOLD), (b, 0, HOLD)])
    job += S.g(S.icon("check", 0, 0, 27, "#4fd58a", 2.6), opacity=[(0, 0, LIN), (9.75, 1, HOLD), (11.9, 1, LIN), (12.1, 0, LIN), (13.9, 0, LIN), (14.0, 1, LIN), (END, 0, HOLD)])
    job += S.g(S.icon("moon", 0, 0, 25, "#ffffff", 1.9), opacity=S.seen(12.2, 13.8, 0.2, 0.1))
    world += S.g(job, move=[(t, (v, y), e) for t, v, e in x])

    # the receipt
    rw = 232
    rx = 704
    lines = [say("登录白屏修好了", "Login page fixed"), say("检查和 CI 都过了", "Check and CI passed"), say("中途换过一次模型", "One change of model")]
    card = S.rect(0, 0, rw, 96, 12, "#ffffff", "#c3ccd6") + S.text(16, 29, lines[0], 17, 700)
    for i, line in enumerate(lines[1:]):
        card += S.icon("check", 23, 50 + i * 22, 13, GREEN, 2.4) + S.text(37, 55 + i * 22, line, 14, 500, c["ink2"])
    world += S.enter(card, 14.0, out[0], rx, 26, by=(0, 14))

    # the names of the stops, in the ground
    names = ""
    for i, (sx, name) in enumerate(stops):
        t = (1.2, 2.3, 7.3, 10.9, 12.2)[i]
        names += S.text(sx, floor + 31, name, 15, 600, "#8290a1", "middle") + S.g(S.text(sx, floor + 31, name, 15, 600, "#ffffff", "middle"), opacity=[(0, 0, LIN), (t, 0, LIN), (t + 0.2, 1, LIN), (out[0], 1, LIN), (out[1], 0, LIN)])
    names += S.rect(20, floor + 46, wide - 40, 1, 0, "#2b3644")
    world = f'<g clip-path="url(#over)">{world}</g>{names}'
    if phone:  # the camera goes along
        world = S.g(world, move=[(t, (max(-(wide - w), min(0, w / 2 - v - 12)), 0), e) for t, v, e in x])
    S.add(world)

    log = [
        (0.05, say("交给 Mac mini，合适的里面它最闲", "To the Mac mini:|it fits and has most room")), (2.1, say("Codex 动手，一步一步记着", "Codex starts.|Every step is on record")), (4.5, say("做到第 5 步，Codex 额度用完", "Step 5:|Codex is out of quota")),
        (5.5, say("Claude Code 接过去，从第 6 步做", "Claude Code takes over|at step 6")), (7.4, say("检查没过，带着输出回去改", "The check fails.|Back with the output")), (9.8, say("第二次检查，过了", "Second check: passed")),
        (10.9, say("提交，只含这件事改的文件", "Committed: only the files|of this job")), (12.1, say("等 CI，睡着，不花 token", "Asleep until CI is done.|No tokens spent")), (14.0, say("给你一份回执，照记录写的", "Your receipt,|written from the record")),
    ]
    for i, (t, text) in enumerate(log):
        b = log[i + 1][0] - 0.2 if i + 1 < len(log) else out[0]
        part = text.split("|") if phone else [text.replace("|", " ")]
        size = (20 if S.zh else 21) if phone else 29
        S.add(S.enter("".join(S.text(20 if phone else 40, floor + (86 if phone else 99) + k * 27, line, size, 700 if phone else 900, "#ffffff") for k, line in enumerate(part)), t, b, by=(0, 8), into=0.18, out=0.15))
    S.add("</g>")
    return S
