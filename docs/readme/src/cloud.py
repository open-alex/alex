"""Three jobs, five machines: what each job needs, who fits, who has most room, and what happens when one is switched off."""

from kit import HOLD, IN, IO, LIN, OUT, PHONE, SOFT, Scene
from world import BAD, DIM, INK, PAPER, SEAT, SKY, ball, ground, machines

END, EACH = 15.0, 5.0
CARD, LIT = "#1a2331", "#16324f"


def cloud(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "五台机器，三件活。修登录白屏哪台都行，给了最闲的 Mac mini。改公司报表要公司网络，只有公司 MacBook 连得上，给它。Mac mini 关机以后，升级依赖自己去了空着的迷你主机。",
        "en": "Five machines, three jobs. The blank login page can go anywhere and goes to the Mac mini, which is used least. The company report needs the company network, which only the work Mac has. After the Mac mini is switched off, the upgrade goes to the mini PC, which is free.",
    }[lang]
    S = Scene(PHONE, 572, END, SKY, lang, 2.9, says) if phone else Scene(960, 400, END, SKY, lang, 2.9, says)
    c, say, w, h = S.c, S.say, S.w, S.h
    floor = 150 if phone else 168
    fleet = machines(S)
    jobs = [
        (say("登录页偶尔白屏，修一下", "Fix the blank login page"), say("哪台都行，去最闲的那台。", "Any machine will do. The one with most room gets it."), 1,
         [say("一半在用", "half in use"), say("最闲，给它", "most room"), say("一半在用", "half in use"), say("一半在用", "half in use"), say("满了", "full")], set()),
        (say("公司报表加一列毛利", "Add margin to the work report"), say("要公司网络，只去连得上的那台。", "It needs the company network. Only one machine has it."), 0,
         [say("连得上，给它", "has it"), *[say("连不上公司", "not connected")] * 4], {1, 2, 3, 4}),
        (say("把依赖升一下", "Upgrade the dependencies"), say("Mac mini 关机了，不用你改派。", "The Mac mini was switched off. You need not reassign."), 2,
         [say("大半在用", "mostly used"), say("关机了", "switched off"), say("空着，给它", "free"), say("一半在用", "half in use"), say("满了", "full")], {1}),
    ]
    # the slots that are taken: machine, slot, from, until. What holds at the end holds at the start
    taken = [(0, s, 0, END) for s in range(3)] + [(0, 3, EACH + 2.6, END - 0.4), (1, 0, 0, 8.6), (1, 0, END - 0.3, END), (1, 1, 2.6, 9.3), (2, 0, 0, 7.2), (2, 0, 2 * EACH + 2.6, END), (3, 0, 0, END), (4, 0, 0, END)]
    off = (9.9, END - 0.5)

    S.add(f'<g {S.clip("frame", 0, 0, w, h, 16)}>', S.rect(0, 0, w, h, 0, c["page"]))
    if phone:
        box = [(58, floor + 20 + i * 79, 306, 70) for i in range(5)]
        doors, r, home = [(34, 19)] * 5, 14, 34
        S.add(S.rect(0, floor, w, h - floor, 0, INK), S.path(f"M15 {floor - 1}V{h - 38}a19 19 0 0 0 38 0V{floor - 1}z", fill=PAPER))
    else:
        bw = (880 - 4 * 12) / 5
        box = [(40 + i * (bw + 12), floor + 34, bw, 164) for i in range(5)]
        doors, r, home = [(x + bw / 2, 32) for x, *_ in box], 22, 62
        S.add(S.text(w - 40, 58, say("先看条件，再挑最闲的", "Conditions first, then the most room"), 15, 600, c["ink2"], "end"))

    # the sentence, and the ball that is the job
    moving, opened = "", [[] for _ in doors]
    for j, (title, need, to, notes, _) in enumerate(jobs):
        t0 = j * EACH
        size = 26 if phone else 36
        while S.wide(title, size, 900) > w - (44 if phone else 400):
            size -= 1
        x0 = 22 if phone else 40
        words = S.text(x0, 50 if phone else 66, title, size, 900, track=0 if S.zh else -0.02)
        lines = [need]
        if phone and S.wide(need, 14.5) > w - 40:
            cut = need.index(". ") + 1
            lines = [need[:cut], need[cut + 1:]]
        for i, line in enumerate(lines):
            words += S.text(x0, (77 if phone else 97) + i * 19, line, 14.5 if phone else 16.5, 500, c["ink2"])
        S.add(S.enter(words, t0 + 0.1, t0 + EACH - 0.45, by=(0, 8)))
        x, y = doors[to][0], floor - r
        a, b = t0 + 1.9, t0 + 1.9 + (0.1 if phone else 0.35 + abs(x - home) / 620)
        if phone:
            bx, by, _, bh = box[to]
            mid = by + bh / 2
            way = [(0, (home, -20), LIN), (t0 + 0.3, (home, -20), LIN), (t0 + 0.75, (home, y), IN), (t0 + 0.9, (home, y - 9), OUT), (t0 + 1.05, (home, y), IN), (a, (home, y), LIN), (a + 0.25 + to * 0.07, (home, mid), IN), (a + 0.65 + to * 0.07, (bx + 30, mid), IO), (END, (home, -20), HOLD)]
            gone, turn = a + 0.6 + to * 0.07, 0
        else:
            way = [(0, (home, -30), LIN), (t0 + 0.3, (home, -30), LIN), (t0 + 0.75, (home, y), IN), (t0 + 0.92, (home, y - 14), OUT), (t0 + 1.09, (home, y), IN), (a, (home, y), LIN), (b, (x, y), IO), (b + 0.3, (x, floor + r + 8), IN), (END, (home, -30), HOLD)]
            gone, turn = b + 0.3, (x - home) / r * 57.3
            opened[to].append((b - 0.25, b + 0.25))
        part = ball(S, r, look=0) + S.disc(r * 0.42, -r * 0.42, r * 0.2, PAPER)
        moving += S.g(part, move=way, turn=None if phone else [(0, 0, LIN), (a, 0, LIN), (b, turn, IO), (END, 0, HOLD)], opacity=[(0, 0, LIN), (t0 + 0.3, 1, HOLD), (gone, 0, HOLD)])
    if not phone:
        S.add(ground(S, floor, doors, opened))
        S.defs["air"] = f'<clipPath id="air"><rect width="{w}" height="{floor + 11}"/></clipPath>'
        moving = f'<g clip-path="url(#air)">{moving}</g>'

    for i, ((name, spec, seats, _), (x, y, bw, bh)) in enumerate(zip(fleet, box)):
        S.add(S.rect(x, y, bw, bh, 14, CARD))
        for j, job in enumerate(jobs):
            if job[2] == i:
                S.add(S.g(S.rect(x + 1, y + 1, bw - 2, bh - 2, 13, LIT, c["blue"], 2), opacity=S.seen(j * EACH + 1.7, (j + 1) * EACH - 0.5, 0.15, 0.25)))
        size, gap = (13, 4.5) if phone else (16, 5)
        body = S.text(x + 16, y + (27 if phone else 31), name, 15.5 if phone else 17, 700, "#ffffff")
        if not phone:
            body += S.text(x + 16, y + 51, spec, 12.5, 500, DIM)
        sy = y + (42 if phone else 72)
        for s in range(seats):
            body += S.rect(x + 16 + s * (size + gap), sy, size, size, 4, SEAT)
        for m, s, a, b in taken:
            if m == i:
                keys = [(a, 0, LIN), (a + 0.15, 1, SOFT), (b - 0.01, 1, LIN), (min(b + 0.2, END), 0, SOFT)]
                keys = None if (a, b) == (0, END) else [(0, 1, LIN), *keys[2:], (END, 1, HOLD)] if a == 0 else [(0, 1, LIN), (0.01, 0, HOLD), *keys[:2], (END, 1, LIN)] if b == END else keys
                body += S.g(S.rect(x + 16 + s * (size + gap), sy, size, size, 4, c["blue"]), opacity=keys)
        # what does not fit steps back while the job looks for its place
        dark = [(j * EACH + 0.8 + i * 0.1, (j + 1) * EACH - 0.5) for j, job in enumerate(jobs) if i in job[4]]
        keys = [(0, 1, LIN)]
        for a, b in dark:
            if i == 1 and a > off[0]:
                a, b = off
            keys += [(a, 1, LIN), (a + 0.3, 0.38, SOFT), (b, 0.38, LIN), (b + 0.3, 1, SOFT)]
        S.add(S.g(body, opacity=keys) if dark else body)
        for j, job in enumerate(jobs):
            a, b, mine = j * EACH + 0.8 + i * 0.1, (j + 1) * EACH - 0.5, job[2] == i
            if i == 1 and j == 2:
                a = off[0]
            look = "#8ec8ff" if mine else BAD if i in job[4] else DIM
            note = S.text(x + bw - 16, y + bh / 2 + 5, job[3][i], 14.5, 700 if mine else 500, look, "end") if phone else S.text(x + 16, y + 141, job[3][i], 15.5, 700 if mine else 500, look)
            S.add(S.enter(note, a, b, by=(0, 5)))
    S.add(moving, "</g>")
    return S
