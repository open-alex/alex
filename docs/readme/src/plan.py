"""Channels bring sentences in, the Hub decides, Nodes do. What plugs in sits on a rail below."""

from kit import HOLD, LIN, OUT, PHONE, SOFT, Scene, Wire

BEAT = 2.8  # a sentence every so often, each to another device
TO = (0, 1, 2, 0)
NAMES = {"claude": "Claude Code", "codex": "Codex", "antigravity": "Antigravity"}


def script(S: Scene) -> tuple[list, list, list, list]:
    say = S.say
    doors = [("web", say("网页", "Web"), ""), ("phone", say("手机", "Phone"), ""), ("terminal", say("命令行", "Terminal"), ""), ("chat", "IM", say("已接飞书", "Feishu / Lark"))]
    does = [("pointer", say("分流", "Routing"), say("这句话归哪条对话", "which chat it is for")), ("server", say("调度", "Scheduling"), say("标签、忙闲、执行器", "labels, load, executors")),
            ("shield", say("交付", "Delivery"), say("检查、提交、交付回执", "checks, commits, receipts")), ("lock", say("把关", "Permission"), say("审批、密钥、权限", "approvals, secrets, limits")),
            ("data", say("记录", "Record"), say("对话、进度、知识库", "chats, progress, knowledge"))]
    nodes = [("monitor", "mac-studio", "display=yes", ["claude", "codex", "antigravity"]), ("server", "linux-dev", "net=corp", ["codex", "claude"]), ("chip", "gpu-box", "gpu=a100", ["claude"])]
    plugs = [("note", "Skills", say("做事的方法", "know-how")), ("bolt", "MCP", say("外部工具", "outside tools")), ("plus", "Plugins", say("前两样打包装", "both in one package")), ("quote", "Hooks", say("关口上的规则", "rules at the gate"))]
    return doors, does, nodes, plugs


def plan(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "架构：网页、手机、命令行和 IM 都是渠道，IM 目前接了飞书。话进到 Hub，由它分流、调度、把关、核对和记录。每台设备上的 Node 主动连到 Hub，在本机跑 Claude Code、Codex 和 Antigravity。Skills、MCP、Plugins 和 Hooks 从下方接入。",
        "en": "Architecture. Web, phone, terminal and IM are channels, and Feishu / Lark is the IM connected today. The Hub routes, schedules, guards, checks and records. The Node on each device dials out to the Hub and runs Claude Code, Codex and Antigravity locally. Skills, MCP, plugins and hooks plug in below.",
    }[lang]
    S = Scene(PHONE, 788, 12, theme, lang, 6.0, says) if phone else Scene(960, 560, 12, theme, lang, 6.0, says)
    doors, does, nodes, plugs = script(S)
    c, blue, teal, green, violet, end, say = S.c, S.c["blue"], S.c["teal"], S.c["green"], S.c["violet"], S.dur, S.say
    top = 30
    if phone:
        dw, dh, hx, hy, hw, hh, nw, nh = 86, 84, 0, 160, S.w, 250, 118, 118
        door = [(i * 98, top) for i in range(4)]
        node = [(i * 131, 482) for i in range(3)]
        into, out = (S.w / 2, hy), (S.w / 2, hy + hh)
        inward = [Wire.down(x + dw / 2, y + dh, *into) for x, y in door]
        outward = [Wire.down(*out, x + nw / 2, y) for x, y in node]
        ends = [(x + nw / 2, y) for x, y in node]
        S.add(S.glow("mid", S.w / 2, 285, 220, 230, blue, c["glow"] * 0.9))
        heads = [(0, 16, say("渠道", "Channels"), "start"), (0, 470, "Node", "start")]
    else:
        dw, dh, hx, hy, hw, hh, nw, nh = 196, 84, 300, top, 300, 400, 256, 120
        door = [(0, top + i * 105.33) for i in range(4)]
        node = [(704, top + i * 140) for i in range(3)]
        into, out = (hx, hy + hh / 2), (hx + hw, hy + hh / 2)
        inward = [Wire.across(x + dw, y + dh / 2, *into) for x, y in door]
        outward = [Wire.across(*out, x, y + nh / 2) for x, y in node]
        ends = [(x, y + nh / 2) for x, y in node]
        S.add(S.dots(12, 10, 948, 450, 24, reach=(500, 250)), S.glow("mid", 450, 230, 300, 215, blue, c["glow"] * 0.9))
        heads = [(dw / 2, 16, say("渠道：话从哪来", "Channels: where you speak"), "middle"), (hx + hw / 2, 16, say("Hub：怎么办", "Hub: what to do"), "middle"), (704 + nw / 2, 16, say("Node：在哪台设备上做", "Node: one on each device"), "middle")]
    for x, y, head, anchor in heads:
        S.add(S.text(x, y, head, 13, 600, c["ink3"], anchor))
    back = [Wire(*reversed(wire.points)) for wire in outward]

    for i, wire in enumerate(inward):
        S.add(S.path(wire.d, c["wire"], 1.5), S.comet(wire, 0.3 + i * BEAT, 1.0 + i * BEAT, blue, 60, stay=(1.3 + i * BEAT, 1.9 + i * BEAT), rest=0.6))
    for wire in back:  # dots run from the device to the Hub: it is the device that calls
        S.add(S.path(wire.d, c["wire"], 1.5), f'<g opacity=".6">{S.path(wire.d, teal, 1.6, cap="round", dash="1.5 7.5", live=S.live(dash=[(0, 0), (end, -216, LIN)]))}</g>')
    for k, to in enumerate(TO):
        a = 1.35 + k * BEAT
        S.add(S.comet(outward[to], a, a + 0.7, teal, 60), S.comet(back[to], a + 1.35, min(a + 2.0, end - 0.5), green, 60))

    for i, ((icon, name, sub), (x, y)) in enumerate(zip(doors, door)):
        S.add(S.card(x, y, dw, dh, 16), S.lit(x, y, dw, dh, 16, blue, max(0.02, 0.1 + i * BEAT), 0.7 + i * BEAT))
        if phone:
            S.add(S.icon(icon, x + dw / 2, y + 26, 21, c["ink"], 1.6), S.text(x + dw / 2, y + 56, name, 14, 600, anchor="middle"))
            if sub:
                S.add(S.text(x + dw / 2, y + 73, say("飞书", "Feishu"), 12, 500, c["ink2"], "middle"))
        else:
            S.add(S.icon(icon, x + 36, y + dh / 2, 21, c["ink"], 1.6), S.text(x + 64, y + dh / 2 + (-2.5 if sub else 5.4), name, 15.5, 600))
            if sub:
                S.add(S.text(x + 64, y + dh / 2 + 17, sub, 13, 500, c["ink2"]))

    S.add(S.card(hx, hy, hw, hh, 22, c["raised"]))
    for i in range(4):
        a = 1.0 + i * BEAT
        S.add(S.g(S.rect(hx + 0.75, hy + 0.75, hw - 1.5, hh - 1.5, 22, line=blue, lw=1.5), opacity=[(a - 0.03, 0, LIN), (a + 0.1, 0.9, SOFT), (a + 0.9, 0, SOFT)]), S.ring(*into, a, blue, 15))
    S.add(S.tile(hx + 46, hy + 48, 40), S.text(hx + 78, hy + 44, "Alex Hub", 19, 700, track=-0.01), S.text(hx + 78, hy + 64, say("只管判断和记录，不跑智能体", "Decides and records only"), 13, 500, c["ink2"]))
    for i, (icon, name, sub) in enumerate(does):
        if phone:  # two columns, the last one runs across
            x, y, w, h = hx + 14 + (i % 2) * 180, hy + 86 + (i // 2) * 51, 172 if i < 4 else 352, 44
        else:
            x, y, w, h = hx + 16, hy + 105 + i * 57, hw - 32, 49
        S.add(S.rect(x, y, w, h, 11, c["chip"], alpha=0.6), S.icon(icon, x + 24, y + h / 2, 18, c["ink2"], 1.7))
        S.add(S.text(x + 46, y + h / 2 + 5, name, 14.5, 600) if phone else S.text(x + 46, y + 20.5, name, 14.5, 600) + S.text(x + 46, y + 39, sub, 13, 500, c["ink2"]))
        if phone and i == 4:
            S.add(S.text(x + w - 18, y + h / 2 + 4.6, sub, 13, 500, c["ink2"], "end"))

    for i, ((icon, name, label, runs), (x, y)) in enumerate(zip(nodes, node)):
        S.add(S.card(x, y, nw, nh, 16))
        for k, to in enumerate(TO):
            if to == i:
                a = 2.05 + k * BEAT
                S.add(S.lit(x, y, nw, nh, 16, teal, a, min(a + 0.7, end - 0.5)), S.ring(*ends[i], a, teal, 15))
        if phone:
            S.add(S.icon(icon, x + nw / 2, y + 27, 21, c["ink"], 1.6), S.text(x + nw / 2, y + 58, name, 14, 600, anchor="middle"))
            left, size = x + nw / 2 - (len(runs) * 34 - 6) / 2, 28
        else:
            S.add(S.icon(icon, x + 32, y + 36, 21, c["ink"], 1.6), S.text(x + 56, y + 41.5, name, 16, 600))
            chip, wide = S.chip(0, 0, label, 11.5, pad=6.5, h=21)
            S.add(f'<g transform="translate({x + nw - 14 - wide:g} {y + 36:g})">{chip}</g>')
            # each executor with its name, as many to a line as fit
            rx, ry = x + 22, y + 74
            for run in runs:
                wide = 23 + S.wide(NAMES[run], 13)
                if rx + wide > x + nw - 12:
                    rx, ry = x + 22, ry + 25
                S.add(S.brand(run, rx + 8, ry, 16), S.text(rx + 23, ry + 4.7, NAMES[run], 13, 500, c["ink2"]))
                rx += wide + 16
            continue
        for q, run in enumerate(runs):
            rx, ry = left + q * (size + 6), y + 74
            S.add(S.rect(rx, ry, size, size, 9, c["chip"]), S.brand(run, rx + size / 2, ry + size / 2, 18))
    if phone:  # no room for the names in the cards
        rx = (S.w - sum(23 + S.wide(name, 13) for name in NAMES.values()) - 32) / 2
        for run, name in NAMES.items():
            S.add(S.brand(run, rx + 8, 624, 16), S.text(rx + 23, 628.7, name, 13, 500, c["ink2"]))
            rx += 39 + S.wide(name, 13)

    # the rail with what plugs in
    ry = 674 if phone else 462
    cols, rw, rh, gap = (2, 184, 46, 12) if phone else (4, 228, 72, 16)
    if phone:
        S.add(S.text(0, 662, say("能力：能装什么", "What plugs in"), 13, 600, c["ink3"]))
    else:
        S.add(S.path(f"M{hx + hw / 2:g} {hy + hh:g}V{ry:g}", c["wire"], 1.5, dash="3 5"))
    for i, (icon, name, sub) in enumerate(plugs):
        x, y, a = (i % cols) * (rw + gap), ry + (i // cols) * (rh + 10) + (0 if phone else 0), 0.6 + i * BEAT
        S.add(S.card(x, y, rw, rh, 14), S.lit(x, y, rw, rh, 14, violet, a, a + 1.6))
        if not phone:
            S.add(S.rect(x + rw / 2 - 15, y - 3, 30, 6, 3, c["page"]), S.rect(x + rw / 2 - 12, y - 2, 24, 4, 2, violet, alpha=0.8))
        S.add(S.icon(icon, x + 30, y + rh / 2, 19, violet, 1.8), S.text(x + 54, y + (rh / 2 + 5 if phone else 32), name, 15, 600))
        if not phone:
            S.add(S.text(x + 54, y + 52, sub, 13, 500, c["ink2"]))
    if not phone:
        S.add(S.path(f"M{rw / 2:g} {ry - 14:g}H{960 - rw / 2:g}", c["wire"], 1.5), *(S.path(f"M{i * (rw + gap) + rw / 2:g} {ry - 14:g}v12", c["wire"], 1.5) for i in range(4)))
    return S
