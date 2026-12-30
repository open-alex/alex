"""Hub decides, Nodes do. Devices dial out to the Hub, so none of them opens a port."""

from kit import LIN, PHONE, SOFT, Scene, Wire

BEAT = 2.8  # a sentence every so often, each to another device
TO = (0, 1, 2, 0)


def script(S: Scene) -> tuple[list, list, list]:
    say = S.say
    doors = [("web", say("网页", "Web")), ("phone", say("手机", "Phone")), ("feishu", say("飞书", "Feishu")), ("terminal", say("命令行", "Terminal"))]
    does = [("pointer", say("分流", "Routing"), say("这句话属于哪条对话", "which chat a sentence is for")), ("server", say("调度", "Scheduling"), say("标签、占用和执行器", "labels, load, executors")),
            ("shield", say("交付", "Delivery"), say("检查、提交和回执", "checks, commits, receipts")), ("lock", say("把关", "Permission"), say("审批、密钥和权限", "approvals, secrets, limits")),
            ("data", say("记录", "Record"), say("SQLite 和 Markdown", "SQLite and Markdown"))]
    nodes = [("monitor", "mac-studio", say("主动连出，不开端口", "dials out, opens no port"), ["claude", "codex", "antigravity"]),
             ("server", "linux-dev", say("代码和登录留在本机", "code and logins stay here"), ["codex", "claude"]),
             ("chip", "gpu-box", say("断网先记着，连上再补", "keeps notes while offline"), ["claude"])]
    return doors, does, nodes


def plan(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "结构：网页、手机、飞书和命令行连到 Hub。Hub 只管判断、调度和记录，不执行任何东西。每台设备上的 Node 主动连出到 Hub，在本机运行 Claude Code、Codex 和 Antigravity。",
        "en": "Structure. Web, phone, Feishu and the terminal talk to the Hub, which decides, schedules and records but runs nothing. The Node on each device dials out to the Hub and runs Claude Code, Codex and Antigravity locally.",
    }[lang]
    S = Scene(PHONE, 566, 12, theme, lang, 6.0, says) if phone else Scene(960, 430, 12, theme, lang, 6.0, says)
    doors, does, nodes = script(S)
    c, blue, teal, green, end = S.c, S.c["blue"], S.c["teal"], S.c["green"], S.dur
    if phone:
        dw, dh, hx, hy, hw, hh, nw, nh = 86, 78, 0, 128, S.w, 254, 118, 128
        door = [(i * 98, 6) for i in range(4)]
        node = [(i * 131, 426) for i in range(3)]
        into, out = (S.w / 2, hy), (S.w / 2, hy + hh)
        inward = [Wire.down(x + dw / 2, y + dh, *into) for x, y in door]
        outward = [Wire.down(*out, x + nw / 2, y) for x, y in node]
        ends = [(x + nw / 2, y) for x, y in node]
        S.add(S.glow("mid", S.w / 2, 250, 220, 230, blue, c["glow"] * 0.9))
    else:
        dw, dh, hx, hy, hw, hh, nw, nh = 196, 85, 300, 14, 288, 400, 268, 120
        door = [(0, 14 + i * 105) for i in range(4)]
        node = [(692, 14 + i * 140) for i in range(3)]
        into, out = (hx, hy + hh / 2), (hx + hw, hy + hh / 2)
        inward = [Wire.across(x + dw, y + dh / 2, *into) for x, y in door]
        outward = [Wire.across(*out, x, y + nh / 2) for x, y in node]
        ends = [(x, y + nh / 2) for x, y in node]
        S.add(S.dots(12, 10, 948, 430, 24, reach=(500, 250)), S.glow("mid", 444, 214, 300, 215, blue, c["glow"] * 0.9))
    back = [Wire(*reversed(wire.points)) for wire in outward]

    for i, wire in enumerate(inward):
        S.add(S.path(wire.d, c["wire"], 1.5), S.comet(wire, 0.3 + i * BEAT, 1.0 + i * BEAT, blue, 60, stay=(1.3 + i * BEAT, 1.9 + i * BEAT), rest=0.6))
    for wire in back:  # dots run from the device to the Hub: it is the device that calls
        S.add(S.path(wire.d, c["wire"], 1.5), f'<g opacity=".6">{S.path(wire.d, teal, 1.6, cap="round", dash="1.5 7.5", live=S.live(dash=[(0, 0), (end, -216, LIN)]))}</g>')
    for k, to in enumerate(TO):
        a = 1.35 + k * BEAT
        S.add(S.comet(outward[to], a, a + 0.7, teal, 60), S.comet(back[to], a + 1.35, min(a + 2.0, end - 0.5), green, 60))

    for i, ((icon, name), (x, y)) in enumerate(zip(doors, door)):
        S.add(S.card(x, y, dw, dh, 16), S.lit(x, y, dw, dh, 16, blue, max(0.02, 0.1 + i * BEAT), 0.7 + i * BEAT))
        ix, iy = (x + dw / 2, y + 29) if phone else (x + 36, y + dh / 2)
        S.add(S.brand("feishu", ix, iy, 24) if icon == "feishu" else S.icon(icon, ix, iy, 21, c["ink"], 1.6), S.text(x + dw / 2, y + 62, name, 14, 600, anchor="middle") if phone else S.text(x + 64, y + dh / 2 + 5.4, name, 15.5, 600))

    S.add(S.card(hx, hy, hw, hh, 22, c["raised"]))
    for i in range(4):
        a = 1.0 + i * BEAT
        S.add(S.g(S.rect(hx + 0.75, hy + 0.75, hw - 1.5, hh - 1.5, 22, line=blue, lw=1.5), opacity=[(a - 0.03, 0, LIN), (a + 0.1, 0.9, SOFT), (a + 0.9, 0, SOFT)]), S.ring(*into, a, blue, 15))
    S.add(S.tile(hx + 46, hy + 48, 40), S.text(hx + 78, hy + 44, "Alex Hub", 19, 700, track=-0.01), S.text(hx + 78, hy + 64, S.say("只管控制，自己不执行", "Decides, never executes"), 13, 500, c["ink2"]))
    for i, (icon, name, sub) in enumerate(does):
        if phone:  # two columns, the last one runs across
            x, y, w, h = hx + 14 + (i % 2) * 180, hy + 88 + (i // 2) * 52, 172 if i < 4 else 352, 44
        else:
            x, y, w, h = hx + 16, hy + 105 + i * 57, hw - 32, 49
        S.add(S.rect(x, y, w, h, 11, c["chip"], alpha=0.6), S.icon(icon, x + 24, y + h / 2, 18, c["ink2"], 1.7))
        S.add(S.text(x + 46, y + h / 2 + 5, name, 14.5, 600) if phone else S.text(x + 46, y + 20.5, name, 14.5, 600) + S.text(x + 46, y + 39, sub, 13, 500, c["ink2"]))
        if phone and i == 4:
            S.add(S.text(x + w - 18, y + h / 2 + 4.6, sub, 13, 500, c["ink2"], "end"))

    for i, ((icon, name, fact, runs), (x, y)) in enumerate(zip(nodes, node)):
        S.add(S.card(x, y, nw, nh, 16))
        for k, to in enumerate(TO):
            if to == i:
                a = 2.05 + k * BEAT
                S.add(S.lit(x, y, nw, nh, 16, teal, a, min(a + 0.7, end - 0.5)), S.ring(*ends[i], a, teal, 15))
        if phone:
            S.add(S.icon(icon, x + nw / 2, y + 30, 21, c["ink"], 1.6), S.text(x + nw / 2, y + 63, name, 14, 600, anchor="middle"))
            left, size = x + nw / 2 - (len(runs) * 34 - 6) / 2, 28
        else:
            S.add(S.icon(icon, x + 32, y + 34, 21, c["ink"], 1.6), S.text(x + 56, y + 32, name, 16, 600), S.text(x + 56, y + 52, fact, 13, 500, c["ink2"]))
            left, size = x + 56, 32
        for q, run in enumerate(runs):
            rx, ry = left + q * (size + 6), y + (80 if phone else 70)
            S.add(S.rect(rx, ry, size, size, 9, c["chip"]), S.brand(run, rx + size / 2, ry + size / 2, 18))
    return S
