"""One sentence decides three things: which conversation, which device, which model."""

from kit import HOLD, IO, LIN, OUT, PHONE, POP, SOFT, Scene, Wire


def script(S: Scene, phone: bool) -> tuple[list[dict], list[dict], list[dict]]:
    say, c = S.say, S.c
    said = [
        dict(text=say("接着改登录页，用带屏幕的那台，让 Codex 做", "Fix login on the Mac with a screen, use Codex") if phone else say("接着改登录页，用带屏幕的那台跑，让 Codex 来做", "Fix the login page on the Mac with a screen, use Codex"),
             marks=say(["接着改登录页", "带屏幕的那台", "Codex"], ["login" if phone else "the login page", "the Mac with a screen", "Codex"]), pace=say(0.056, 0.027)),
        dict(text=say("昨晚的备份为什么没跑？", "Why did last night's backup not run?"), marks=[say("昨晚的备份为什么没跑", "Why did last night's backup not run")], pace=say(0.07, 0.026)),
    ]
    columns = [
        dict(head=say("哪条对话", "Chat"), short=say("对话", "Chat"), icon="chat", color=c["blue"], picks=(1, 2), why=(say("说的就是它", "the one you mean"), say("和现有的都无关", "none of the others")),
             rows=[("chat", say("账单导出", "Invoice export"), ""), ("chat", say("登录页改版", "Login page"), ""), ("plus", say("新开一条", "Start a new one"), "")]),
        dict(head=say("哪台设备", "Device"), short=say("设备", "Device"), icon="server", color=c["teal"], picks=(0, 1), why=(say("标签对得上", "its label fits"), say("现在最闲", "least busy")),
             rows=[("monitor", "mac-studio", "display=yes"), ("server", "linux-dev", "net=corp"), ("chip", "gpu-box", "gpu=a100")]),
        dict(head=say("哪个模型", "Model"), short=say("模型", "Model"), icon="spark", color=c["violet"], picks=(1, 0), why=(say("你点了名", "you named it"), say("日常主力", "everyday tier")),
             rows=[("claude", "Claude Code", ""), ("codex", "Codex", ""), ("antigravity", "Antigravity", "")]),
    ]
    runs = [
        dict(mark="codex", title=say("登录页改版", "Login page"), sub="Codex · mac-studio",
             steps=[(0.0, "wrench", say("在改代码", "Editing")), (0.9, "list", say("独立检查", "Checking")), (1.75, "check", say("检查通过，已提交", "Checked, committed"))]),
        dict(mark="claude", title=say("昨晚的备份", "Last night's backup"), sub="Claude Code · linux-dev",
             steps=[(0.0, "eye", say("在翻日志", "Reading logs")), (1.0, "list", say("核对时间线", "Checking times")), (1.95, "check", say("原因找到，附上证据", "Cause found" if phone else "Cause found, with proof"))]),
    ]
    return said, columns, runs


def name(S: Scene, mid: float, y: float, tile: float, size: float, tag_y: float, tag: float) -> None:
    wide = S.wide("Alex", size, 700, track=-0.035)
    left = mid - (tile * 1.31 + wide) / 2
    S.add(S.tile(left + tile / 2, y, tile), S.text(left + tile * 1.31, y + size * 0.355, "Alex", size, 700, track=-0.035))
    S.add(S.text(mid, tag_y, S.say("一句话交代，检查过再交付。", "One sentence in. Checked work out."), tag, 500, S.c["ink2"], "middle"))


def bar(S: Scene, said: list[dict], colors: list[str], x: float, y: float, w: float, h: float, size: float, pad: float) -> None:
    """The sentence bar: typed, sent, and the words that decide something light up."""
    c, dark = S.c, S.c["name"] == "dark"
    S.add(S.card(x, y, w, h, h / 2, c["raised"]))
    tx, base, send = x + pad, y + h / 2 + size * 0.358, (x + w - h / 2 - 1, y + h / 2)
    carets, press, under, letters = [(0, (tx, 0), LIN)], [(0, 1, LIN)], "", ""
    for one in said:
        part, last, moves = S.typed(tx, base, one["text"], size, 500, one["at"], one["pace"], one["gone"])
        letters += part
        carets += [m for m in moves if m[0] > 0]
        one["ports"] = []
        for i, mark in enumerate(one["marks"]):
            x0, mw, t = tx + S.wide(one["text"][:one["text"].index(mark)], size), S.wide(mark, size), one["mark"][i]
            under += S.g(S.rect(-mw / 2 - 4, -size * 0.79, mw + 8, size * 1.58, size * 0.37, colors[i], alpha=0.2 if dark else 0.13), S.rect(-mw / 2, size * 0.87, mw, 2, 1, colors[i]),
                         x=x0 + mw / 2, y=base - size * 0.342, opacity=S.seen(t, one["gone"], 0.3), scale=[(t, 0.94), (t + 0.45, 1, OUT), (S.dur, 0.94, HOLD)])
            one["ports"].append(x0 + mw / 2)
        press += [(one["sent"] - 0.09, 1, LIN), (one["sent"], 0.86, SOFT), (one["sent"] + 0.4, 1, POP)]
    S.add(under, letters)
    blink, t = [(0, 1, LIN)], 0.53
    while t < S.dur - 0.05:
        blink.append((t, 1 if any(o["at"] - 0.1 < t < o["sent"] for o in said) else 1 - blink[-1][1], HOLD))
        t += 0.53
    S.add(S.g(S.rect(2, base - size * 0.84, 2, size * 1.1, 1, c["blue"], live=S.live(opacity=[*blink, (S.dur, 1, HOLD)])), move=carets))
    S.add(S.g(S.disc(0, 0, h * 0.306, c["blue"]), S.icon("up", 0, 0, h * 0.306, c["on"], 2.1), x=send[0], y=send[1], scale=[*press, (S.dur, 1, LIN)]))
    for one in said:
        S.add(S.ring(*send, one["sent"], c["blue"], h * 0.39))


def run_bar(S: Scene, said: list[dict], runs: list[dict], begins: list[float], colors: list[str], x: float, y: float, w: float, h: float) -> None:
    """Where the three choices meet: one run, checked before it counts as done."""
    c, dark, mid, my = S.c, S.c["name"] == "dark", x + w / 2, y + h / 2
    S.defs["run"] = f'<linearGradient id="run"><stop stop-color="{colors[0]}"/><stop offset=".5" stop-color="{colors[1]}"/><stop offset="1" stop-color="{colors[2]}"/></linearGradient>'
    inside = S.clip("bar", x + 1, y + 1, w - 2, h - 2, h / 2 - 1)
    S.add(S.card(x, y, w, h, h / 2, c["raised"]))
    idle = [(0, 0.8, LIN)]
    for one, b in zip(said, begins):
        idle += [(b - 0.1, 0.8, LIN), (b + 0.15, 0, SOFT), (one["gone"] + 0.2, 0, LIN), (one["gone"] + 0.5, 0.8, SOFT)]
    S.add(S.g(S.text(mid, my + 5, S.say("等下一句", "Ready for the next one"), 15, 500, c["ink3"], "middle"), opacity=idle))
    for one, run, b in zip(said, runs, begins):
        gone, steps = one["gone"], run["steps"]
        on = S.seen(b - 0.05, gone, 0.35, 0.3)
        S.add(S.ring(mid, y, b, c["blue"], 18), S.g(S.rect(x + 1, y + 1, w - 2, h - 2, h / 2 - 1, "url(#run)", alpha=0.10 if dark else 0.07), opacity=on))
        S.add(f"<g {inside}>" + S.g(S.rect(0, 0, w, 3, 0, "url(#run)", live=S.live(wide=[(b, 0.0), (b + steps[1][0], 0.5, SOFT), (b + steps[2][0], 1, SOFT), (S.dur, 0.0, HOLD)])), x=x, y=y + h - 4, opacity=on) + "</g>")
        S.add(S.enter(S.brand(run["mark"], x + 37, my, 26) + S.text(x + 62, my - 3.2, run["title"], 15.5, 600) + S.text(x + 62, my + 15.5, run["sub"], 13, 500, c["ink3"]), b - 0.05, gone, by=(0, 7), into=0.35, out=0.3))
        for j, (dt, icon, label) in enumerate(steps):
            last = j == len(steps) - 1
            a, z, color, weight = b + dt + 0.1, gone if last else b + steps[j + 1][0] + 0.05, c["green"] if last else c["ink2"], 600 if last else 500
            S.add(S.g(S.icon(icon, -S.wide(label, 15, weight) - 17, -0.5, 17, color, 2.2 if last else 1.8), S.text(0, 5.3, label, 15, weight, color, "end"), x=x + w - 30, y=my,
                      move=[(a, (0, 9)), (a + 0.4, (0, 0), OUT), (z, (0, 0), LIN), (z + 0.25, (0, 0 if last else -9), SOFT), (S.dur, (0, 9), HOLD)], opacity=S.seen(a, z, 0.3, 0.22)))


def hero(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "Alex：一句话交代，检查过再交付。一句话点亮三处选择，对话、设备和模型，三条线汇到同一次执行，检查通过后提交。",
        "en": "Alex. One sentence in, checked work out. One sentence lights up three choices, the chat, the device and the model. They meet in one run, which is checked and then committed.",
    }[lang]
    S = Scene(PHONE, 566, 18.4, theme, lang, 7.9, says) if phone else Scene(960, 642, 16, theme, lang, 7.3, says)
    said, columns, runs = script(S, phone)
    colors = [col["color"] for col in columns]
    return (tall if phone else broad)(S, said, columns, runs, colors)


def broad(S: Scene, said: list[dict], columns: list[dict], runs: list[dict], colors: list[str]) -> Scene:
    c, dark = S.c, S.c["name"] == "dark"
    mid, end = 480, S.dur
    for one, at, gone in zip(said, (0.35, 8.55), (8.0, 15.4)):
        sent = at + one["pace"] * (len(one["text"]) - 1) + 0.32
        one.update(at=at, gone=gone, sent=sent, mark=[sent + 0.16 + i * 0.1 for i in range(3)])
    S.add(S.dots(24, 140, 936, 620, 24, cx=mid, cy=390, reach=(500, 300)))
    S.add(S.glow("top", mid, 218, 430, 150, c["blue"], c["glow"], S.live(opacity=[(0, 0.75), (8, 1, IO), (16, 0.75, IO)])))
    name(S, mid, 46, 58, 62, 124, 21)
    bx, by, bw, bh = 170, 166, 620, 62
    bar(S, said, colors, bx, by, bw, bh, 19, 30)

    cy, ch, cw, gap = 306, 194, 304, 24
    row0, rh, ry = cy + 71, 41, 568
    settle = []
    for i, col in enumerate(columns):
        x, color = i * (cw + gap), colors[i]
        landings = []
        for one in said:
            port = one["ports"][i] if len(one["ports"]) == 3 else one["ports"][0] + (i - 1) * 26
            wire, start = Wire.down(port, by + bh, x + cw / 2, cy), one["sent"] + 0.34 + i * 0.1
            S.add(S.path(wire.d, c["wire"], 1.5, live=S.live(opacity=S.seen(start - 0.3, one["gone"], 0.3, 0.4))))
            S.add(S.comet(wire, start, start + 0.62, color, 60, stay=(one["gone"], one["gone"] + 0.4), rest=0.7))
            landings.append(start + 0.62)
        S.add(S.card(x, cy, cw, ch, 16), S.icon(col["icon"], x + 27, cy + 29, 17, color), S.text(x + 44, cy + 34.4, col["head"], 15, 600))
        # a light looks through the rows and stays on one
        slide, show, done = [(0, (0, 0), LIN)], [(0, 0, LIN)], []
        for a, one, pick in zip(landings, said, col["picks"]):
            order = [r for r in (0, 1, 2) if r != pick] + [pick]
            slide.append((a, (0, order[0] * rh), HOLD))
            show += [(a, 0, LIN), (a + 0.12, 0.55, LIN)]
            t = a
            for r in order[1:]:
                slide += [(t + 0.13, slide[-1][1], LIN), (t + 0.31, (0, r * rh), IO)]
                t += 0.31
            show += [(t, 0.55, LIN), (t + 0.16, 1, SOFT), (one["gone"], 1, LIN), (one["gone"] + 0.3, 0, SOFT)]
            done.append(t + 0.02)
        slide.append((end, (0, 0), HOLD))
        S.add(S.g(S.rect(x + 9, row0 - 18, cw - 18, 36, 10, color, alpha=0.16 if dark else 0.09), S.rect(x + 9.5, row0 - 17.5, cw - 19, 35, 10, line=color, alpha=0.75), move=slide, opacity=show))
        settle.append(done)
        for r, row in enumerate(col["rows"]):
            pale = [(0, 0.86, LIN)]
            for t, one, pick in zip(done, said, col["picks"]):
                to = 1 if r == pick else 0.36
                pale += [(t, 0.86, LIN), (t + 0.3, to, SOFT), (one["gone"], to, LIN), (one["gone"] + 0.4, 0.86, SOFT)]
            S.add(S.g(choice(S, row, x, row0 + r * rh, x + cw - 48), opacity=pale))
        for t, one, pick, why in zip(done, said, col["picks"], col["why"]):
            S.add(S.tick(x + cw - 29, row0 + pick * rh, t, one["gone"], color))
            S.add(S.enter(S.text(0, 0, why, 13, 500, c["ink3"], "end"), t, one["gone"], x + cw - 20, cy + 34, by=(0, 5)))
    begins = []
    for k, one in enumerate(said):
        go = max(done[k] for done in settle) + 0.2
        for i in range(3):
            wire = Wire.down(i * (cw + gap) + cw / 2, cy + ch, mid + (i - 1) * 150, ry)
            S.add(S.path(wire.d, c["wire"], 1.5, live=S.live(opacity=S.seen(go - 0.3, one["gone"], 0.3, 0.4))))
            S.add(S.comet(wire, go + i * 0.05, go + 0.6 + i * 0.05, colors[i], 60, stay=(one["gone"], one["gone"] + 0.4), rest=0.7))
        begins.append(go + 0.62)
    run_bar(S, said, runs, begins, colors, bx, ry, bw, bh)
    return S


def choice(S: Scene, row: tuple, x: float, y: float, right: float) -> str:
    """One thing to choose, with its label at the right."""
    mark, label, tag = row
    out = S.brand(mark, x + 32, y, 21) if mark in ("claude", "codex", "antigravity") else S.icon(mark, x + 32, y, 18)
    out += S.text(x + 54, y + 5.3, label, 15, 500)
    if tag:
        chip, w = S.chip(0, 0, tag, 12.5 if S.w == PHONE else 13)
        out += f'<g transform="translate({right - w:g} {y:g})">{chip}</g>'
    return out


def tall(S: Scene, said: list[dict], columns: list[dict], runs: list[dict], colors: list[str]) -> Scene:
    c, end, w, mid = S.c, S.dur, S.w, S.w / 2
    for one, at, gone in zip(said, (0.35, 9.3), (8.8, 17.8)):
        sent = at + one["pace"] * (len(one["text"]) - 1) + 0.3
        one.update(at=at, gone=gone, sent=sent, mark=[sent + 0.14 + i * 1.12 for i in range(3)])
    S.add(S.glow("top", mid, 150, 216, 120, c["blue"], c["glow"], S.live(opacity=[(0, 0.75), (8, 1, IO), (end, 0.75, IO)])))
    name(S, mid, 34, 48, 52, 94, 17.5)
    by, bh, y0, ch, gap = 120, 56, 206, 64, 30
    bar(S, said, colors, 0, by, w, bh, 14.5, 18)
    # one choice after the other, like a reel that comes to rest
    tops = [by + bh] + [y0 + i * (ch + gap) + ch for i in range(3)]
    ry = y0 + 3 * (ch + gap)
    for i, col in enumerate(columns):
        y, color = y0 + i * (ch + gap), colors[i]
        wire = Wire.down(mid, tops[i], mid, y)
        S.add(S.path(wire.d, c["wire"], 1.5), S.card(0, y, w, ch, 16), S.icon(col["icon"], 26, y + ch / 2, 18, color), S.text(43, y + ch / 2 + 5.3, col["short"], 15, 600))
        window = S.clip(f"reel{i}", 98, y + 4, w - 102, ch - 8)
        reel, seen = [(0, (0, 0), LIN)], [(0, 1, LIN)]
        for one, pick in zip(said, col["picks"]):
            a = one["mark"][i] + 0.3
            t = a + 0.72
            S.add(S.comet(wire, a - 0.26, a, color, 22, stay=(one["gone"], one["gone"] + 0.4), rest=0.8))
            S.add(S.lit(0, y, w, ch, 16, color, a, one["gone"]), S.ring(mid, y, a - 0.02, color, 12))
            reel += [(a, (0, 0), LIN), (t, (0, -ch * (4 + pick)), OUT), (one["gone"] + 0.32, (0, 0), HOLD)]
            seen += [(one["gone"], 1, LIN), (one["gone"] + 0.28, 0, SOFT), (one["gone"] + 0.34, 0, LIN), (one["gone"] + 0.6, 1, SOFT)]
            S.add(S.tick(w - 25, y + ch / 2, t - 0.12, one["gone"], color))
        items = S.rect(114, y + ch / 2 - 3.5, 112, 7, 3.5, c["chip"]) + "".join(choice(S, row, 84, y + ch / 2 + ch * (k + 1), w - 42) for k, row in enumerate(col["rows"] * 2))
        S.add(f"<g {window}>" + S.g(items, move=[*reel, (end, (0, 0), LIN)], opacity=seen) + "</g>")
    begins, wire = [], Wire.down(mid, tops[3], mid, ry)
    S.add(S.path(wire.d, c["wire"], 1.5))
    for one in said:
        go = one["mark"][2] + 1.12
        S.add(S.comet(wire, go, go + 0.28, colors[2], 22, stay=(one["gone"], one["gone"] + 0.4), rest=0.8))
        begins.append(go + 0.3)
    run_bar(S, said, runs, begins, colors, 0, ry, w, 62)
    return S
