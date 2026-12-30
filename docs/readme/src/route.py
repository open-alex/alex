"""Where a sentence goes: what you pointed at first, then what it means, then a question."""

from kit import HOLD, IO, LIN, OUT, PHONE, POP, SOFT, Scene, Wire

LONG = 14.4
GONE = 13.5


def script(S: Scene) -> list[dict]:
    """What is said, at which door, at which step it is settled, and where it goes."""
    say = S.say
    talk = [
        dict(at=0.4, door=2, step=0, lane=0, text=say("按钮再大一点", "Make that button bigger")),
        dict(at=2.0, door=0, step=1, lane=1, odds=(0.02, 0.97, 0.02, 0.01), text=say("账单导出好了吗？", "Is the invoice export done?")),
        dict(at=4.2, door=1, step=1, lane=2, odds=(0.03, 0.04, 0.94, 0.02), text=say("昨晚的备份为什么没跑？", "Why no backup last night?")),
        dict(at=6.4, door=2, step=1, lane=3, odds=(0.01, 0.01, 0.02, 0.98), text=say("你现在在忙什么？", "What are you working on?")),
        dict(at=8.6, door=0, step=2, lane=0, odds=(0.47, 0.42, 0.08, 0.03), text=say("那个再改改", "Change that one a bit more")),
    ]
    for one in talk:
        one["go"], one["in"], one["s1"] = one["at"] + 0.4, one["at"] + 0.9, one["at"] + 0.92
        t = one["s1"] + (0.32 if one["step"] == 0 else 0.22)
        if one["step"] >= 1:
            one["s2"] = t
            t += 0.66
        if one["step"] == 2:
            one["s3"] = t + 0.05
            t += 1.35
        one["out"], one["land"] = t, t + 0.52
        one["note"] = say("引用", "quoted") if one["step"] == 0 else say("你选的", "you chose") if one["step"] == 2 else f'{max(one["odds"]):.0%}'
    return talk


def doors(S: Scene) -> list[tuple[str, str]]:
    return [("web", S.say("网页", "Web")), ("phone", S.say("手机", "Phone")), ("feishu", S.say("飞书", "Feishu"))]


def lanes(S: Scene) -> list[tuple[str, str, str]]:
    say = S.say
    return [("chat", say("登录页改版", "Login page"), ""), ("chat", say("账单导出", "Invoice export"), ""), ("plus", say("新开一条", "Start a new one"), say("昨晚的备份", "Last night's backup")), ("list", say("全部进度", "Overall progress"), "")]


def door(S: Scene, which: tuple[str, str], x: float, y: float) -> str:
    icon, label = which
    return (S.brand("feishu", x + 28, y, 20) if icon == "feishu" else S.icon(icon, x + 28, y, 17)) + S.text(x + 46, y + 5, label, 14, 500, S.c["ink2"])


def sentence(S: Scene, one: dict, x: float, y: float, until: float) -> str:
    quoted = one["step"] == 0
    line = (S.icon("quote", x + 8, y - 5, 14, S.c["blue"], 1.8) if quoted else "") + S.text(x + (25 if quoted else 0), y, one["text"], 15.5, 500)
    return S.enter(line, one["at"], until, by=(0, 10), out=0.15)


def steps(S: Scene, talk: list[dict], x: float, w: float, ys: list[float], h: float, wide: bool) -> None:
    """Three steps in order. A light moves down until one of them settles it."""
    c, say, end = S.c, S.say, S.dur
    blue, sun, dark = c["blue"], c["sun"], c["name"] == "dark"
    slide, show, warm = [(0, (0, 0), LIN)], [(0, 0, LIN)], [(0, 0, LIN)]
    for one in talk:
        slide.append((one["s1"], (0, 0), HOLD))
        show += [(one["s1"] - 0.02, 0, LIN), (one["s1"] + 0.1, 1, SOFT)]
        if one["step"] >= 1:
            slide += [(one["s2"] - 0.06, (0, 0), LIN), (one["s2"] + 0.16, (0, ys[1] - ys[0]), IO)]
        if one["step"] == 2:
            slide += [(one["s3"] - 0.06, (0, ys[1] - ys[0]), LIN), (one["s3"] + 0.2, (0, ys[2] - ys[0]), IO)]
            show += [(one["s3"] - 0.06, 1, LIN), (one["s3"] + 0.2, 0, SOFT)]
            warm += [(one["s3"] - 0.06, 0, LIN), (one["s3"] + 0.2, 1, SOFT), (one["out"] + 0.3, 1, LIN), (one["out"] + 0.7, 0, SOFT)]
        else:
            show += [(one["out"] + 0.12, 1, LIN), (one["out"] + 0.42, 0, SOFT)]
    slide.append((end, (0, 0), HOLD))
    for color, seen in ((blue, show), (sun, warm)):
        S.add(S.g(S.rect(x + 8, ys[0], w - 16, h, 13, color, alpha=0.13 if dark else 0.075), S.rect(x + 8.5, ys[0] + 0.5, w - 17, h - 1, 13, line=color, alpha=0.8), move=slide, opacity=seen))

    ask = talk[-1]
    what = [
        ("pointer", say("指明了去处？", "Pointed at?"), [say("引用、编号、按钮，", "A quote, an id, a button"), say("或者正开着的对话", "or the chat you are in")], say("不用模型", "no model")),
        ("spark", say("听得懂意思？", "Meaning clear?"), [], say("约 1 秒", "~1 s")),
        ("ask", say("没听准", "Not sure"), [say("摆出选项问一句，", "It shows the options"), say("不自作主张", "and never guesses")], ""),
    ]
    for k, (icon, title, lines, note) in enumerate(what):
        y, mid = ys[k], ys[k] + (28 if wide else 31)
        S.add(S.icon(icon, x + 30, mid, 17, c["ink"], 1.8), S.text(x + 48, mid + 5.4, title, 15, 600))
        if lines:
            rows = [S.text(x + 22, y + 63 + j * 21, line, 13, 500, c["ink2"]) for j, line in enumerate(lines)] if wide else [S.text(x + 48, y + 57, " ".join(lines) if S.lang == "en" else "".join(lines), 13, 500, c["ink2"])]
            S.add(S.g(*rows, opacity=S.hidden(ask["s3"], GONE, 0.2) if k == 2 else None))
        if note:
            blank = [(0, 1, LIN)]
            for one in (o for o in talk if o["step"] == k):
                blank += [(one["out"] - 0.2, 1, LIN), (one["out"] - 0.1, 0, LIN), (one["land"] + 0.45, 0, LIN), (one["land"] + 0.7, 1, SOFT)]
            S.add(S.g(S.text(x + w - 20, mid + 4.8, note, 13, 500, c["ink3"], "end"), opacity=blank))
        for one in talk:
            if one["step"] == k and k < 2:
                S.add(S.tick(x + w - 28, mid, one["out"] - 0.16, one["land"] + 0.2, blue))
    # how likely each place is, in the order in which the places are listed
    bx, bw = (x + 22, w - 44) if wide else (x + 48, w - 70)
    for r in range(4):
        y = ys[1] + (54 + r * 12 if wide else 49 + r * 8)
        S.add(S.rect(bx, y, bw, 5 if wide else 4, 2.5, c["chip"]))
        for one in talk[1:]:
            a, v = one["s2"] + 0.1, one["odds"][r]
            color = (sun if v > 0.2 else c["ink3"]) if one["step"] == 2 else (blue if v == max(one["odds"]) else c["ink3"])
            S.add(f'<g transform="translate({bx:g} {y:g})">' + S.rect(0, 0, bw, 5 if wide else 4, 2.5, color, live=S.live(
                wide=[(a, 0.02), (a + 0.45 + r * 0.03, max(v, 0.03), OUT), (end, 0.02, HOLD)], opacity=S.seen(a - 0.05, one["land"], 0.05, 0.3))) + "</g>")
    # the question, and the tap that answers it
    t, tap = ask["s3"], ask["s3"] + 0.98
    left, by = (x + 22, ys[2] + 74) if wide else (x + 48, ys[2] + 63)
    for j, name in enumerate((say("登录页改版", "Login page"), say("账单导出", "Invoices"))):
        w0 = S.wide(name, 13, 600) + 22
        body = S.rect(-w0 / 2, -15, w0, 30, 9, c["raised"], c["line"]) + S.text(0, 4.7, name, 13, 600, c["ink"], "middle")
        if j == 0:
            body += S.g(S.rect(-w0 / 2, -15, w0, 30, 9, sun), S.text(0, 4.7, name, 13, 600, "#1a1204", "middle"), opacity=S.seen(tap, GONE, 0.08, 0.4))
            spot = (left + w0 / 2 + 8, by + 6)
        a = t + 0.12 + j * 0.07
        S.add(S.g(body, x=left + w0 / 2, y=by, scale=[(a, 0.8), (a + 0.38, 1, POP), (tap - 0.08, 1, LIN), (tap, 0.94 if j == 0 else 1, SOFT), (tap + 0.3, 1, POP), (end, 0.8, HOLD)], opacity=S.seen(a, GONE, 0.18, 0.3)))
        left += w0 + 9
    away = (spot[0] + 70, spot[1] + 48)
    S.add(S.g('<g transform="translate(-4 -4)">' + S.icon("pointer", 12, 12, 22, c["ink"], 1.6).replace('fill="none"', f'fill="{c["card"]}"') + "</g>",
              move=[(t + 0.4, away), (t + 0.92, spot, IO), (end, away, HOLD)], opacity=S.seen(t + 0.4, tap + 0.35, 0.15)))


def route(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "分流：网页、手机和飞书说的话先看有没有指明去处，再按意思在现有对话里选，没听准就用按钮问一句，然后送进对应的对话。",
        "en": "Routing. What you say on the web, the phone or in Feishu goes to the chat you pointed at, or else to the one it means. When Alex is not sure it asks with buttons.",
    }[lang]
    S = Scene(PHONE, 654, LONG, theme, lang, 11.6, says) if phone else Scene(960, 430, LONG, theme, lang, 11.1, says)
    return (tall if phone else broad)(S, script(S))


def broad(S: Scene, talk: list[dict]) -> Scene:
    c, blue = S.c, S.c["blue"]
    S.add(S.dots(12, 10, 948, 430, 24, reach=(500, 250)), S.glow("mid", 492, 214, 260, 215, blue, c["glow"] * 0.8))
    top = 14  # the three columns share one top and one bottom edge
    dw, dh, dy = 270, 112, [top, top + 144, top + 288]
    px, pw, ph, sy, sh = 380, 224, 400, [top + 8, top + 139, top + 270], 122
    lx, lw, lh, ly = 716, 244, 85, [top + i * 105 for i in range(4)]
    port = (px, top + 200)
    for i, y in enumerate(dy):
        wire = Wire.across(dw, y + dh / 2, *port)
        S.add(S.path(wire.d, c["wire"], 1.5), *[S.comet(wire, o["go"], o["in"], blue, 64, stay=(o["out"], o["out"] + 0.5), rest=0.6) for o in talk if o["door"] == i])
    seen = set()
    for one in talk:
        wire = Wire.across(px + pw, sy[one["step"]] + sh / 2, lx, ly[one["lane"]] + lh / 2)
        if (one["step"], one["lane"]) not in seen:
            seen.add((one["step"], one["lane"]))
            S.add(S.path(wire.d, c["wire"], 1.5))
        S.add(S.comet(wire, one["out"], one["land"], blue, 64, stay=(one["land"] + 1.0, one["land"] + 1.6), rest=0.6))

    for i, which in enumerate(doors(S)):
        y, mine = dy[i], [o for o in talk if o["door"] == i]
        S.add(S.card(0, y, dw, dh, 16), door(S, which, 0, y + 32), S.g(S.rect(20, y + 69, 128, 7, 3.5, c["chip"]), opacity=S.hidden(mine[0]["at"] - 0.1, GONE + 0.1, 0.1, full=0.9)))
        for one, later in zip(mine, [o["at"] - 0.12 for o in mine[1:]] + [GONE]):
            S.add(sentence(S, one, 20, y + 79, later), S.g(S.rect(0.5, y + 0.5, dw - 1, dh - 1, 16, line=blue, lw=1.25), opacity=S.seen(one["at"], one["in"], 0.2, 0.5, 0.9)))

    S.add(S.card(px, top, pw, ph, 20), *[S.ring(*port, one["in"] - 0.03, blue, 15) for one in talk])
    steps(S, talk, px, pw, sy, sh, wide=True)

    for i, (icon, title, later) in enumerate(lanes(S)):
        y, mine = ly[i], [o for o in talk if o["lane"] == i]
        first = mine[0]["land"]
        old, new = S.hidden(first, GONE, 0.2), S.seen(first + 0.05, GONE, 0.3, 0.3)
        S.add(S.card(lx, y, lw, lh, 16), S.g(S.icon(icon, lx + 28, y + 30, 17), S.text(lx + 47, y + 35.2, title, 15, 600), opacity=old if later else None))
        if later:
            S.add(S.g(S.icon("chat", lx + 28, y + 30, 17), S.text(lx + 47, y + 35.2, later, 15, 600), opacity=new))
        S.add(S.g(S.rect(lx + 20, y + 57, 118, 7, 3.5, c["chip"]), opacity=old))
        for one, until in zip(mine, [o["land"] - 0.02 for o in mine[1:]] + [GONE]):
            a = one["land"]
            S.add(S.lit(lx, y, lw, lh, 16, blue, a - 0.04, a + 1.0, 0.7), S.ring(lx, y + lh / 2, a - 0.03, blue, 14))
            S.add(S.enter(S.text(lx + 20, y + 64.5, news(S, one), 13, 500, c["ink2"]), a, until, by=(-12, 0), out=0.15))
            S.add(S.g(S.text(lx + lw - 18, y + 35, one["note"], 13, 500, blue, "end", mono=one["step"] == 1), opacity=S.seen(a, min(until, a + 2.6))))
    return S


def news(S: Scene, one: dict) -> str:
    return S.say("在做 2 件，等你 1 件", "2 running, 1 waits for you") if one["lane"] == 3 else one["text"]


def tall(S: Scene, talk: list[dict]) -> Scene:
    c, blue, w, mid = S.c, S.c["blue"], S.w, S.w / 2
    S.add(S.glow("mid", mid, 280, 220, 260, blue, c["glow"] * 0.8))
    dy, dh, py, sh = 6, 92, 126, 88
    sy = [py + 8 + i * (sh + 6) for i in range(3)]
    ph = 3 * sh + 28
    ly, row = py + ph + 28, 46
    down, on = Wire.down(mid, dy + dh, mid, py), Wire.down(mid, py + ph, mid, ly)
    S.add(S.path(down.d, c["wire"], 1.5), S.path(on.d, c["wire"], 1.5), S.card(0, dy, w, dh, 16))
    for one, until in zip(talk, [o["at"] - 0.12 for o in talk[1:]] + [GONE]):
        S.add(S.g(door(S, doors(S)[one["door"]], 0, dy + 28), opacity=S.seen(one["at"], until, 0.2, 0.15)), sentence(S, one, 20, dy + 67, until))
        S.add(S.g(S.rect(0.5, dy + 0.5, w - 1, dh - 1, 16, line=blue, lw=1.25), opacity=S.seen(one["at"], one["in"], 0.2, 0.4, 0.9)))
        S.add(S.comet(down, one["in"] - 0.3, one["in"], blue, 22, stay=(one["out"], one["out"] + 0.4), rest=0.7), S.comet(on, one["land"] - 0.3, one["land"], blue, 22, stay=(one["land"] + 0.8, one["land"] + 1.2), rest=0.7))
    S.add(S.card(0, py, w, ph, 20), *[S.ring(mid, py, one["in"] - 0.03, blue, 12) for one in talk])
    steps(S, talk, 0, w, sy, sh, wide=False)
    S.add(S.card(0, ly, w, 4 * row + 16, 18), *[S.ring(mid, ly, one["land"] - 0.03, blue, 12) for one in talk])
    for i, (icon, title, later) in enumerate(lanes(S)):
        y, mine = ly + 8 + i * row, [o for o in talk if o["lane"] == i]
        first, at = mine[0]["land"], y + row / 2
        for one, until in zip(mine, [o["land"] - 0.02 for o in mine[1:]] + [GONE]):
            S.add(S.lit(8, y, w - 16, row, 11, blue, one["land"], one["land"] + 1.0, 0.7), S.enter(S.text(w - 24, at + 4.7, news(S, one) if i == 3 else one["note"], 13, 500, c["ink2"] if i == 3 else blue, "end"), one["land"] + 0.05, until, by=(-10, 0)))
        S.add(S.g(S.icon(icon, 30, at, 17), S.text(49, at + 5.3, title, 15, 500), opacity=S.hidden(first, GONE, 0.2) if later else None))
        if later:
            S.add(S.g(S.icon("chat", 30, at, 17), S.text(49, at + 5.3, later, 15, 500), opacity=S.seen(first + 0.05, GONE, 0.3, 0.3)))
    return S
