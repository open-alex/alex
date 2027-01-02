"""The four parts in one world: channels throw sentences at the Hub, which is the mark. Under the ground a Node on each machine calls the Hub and runs the executors."""

from kit import HOLD, LIN, PHONE, Scene, Wire
from world import BLUE, DIM, INK, PAPER, SKY, machines, stand

END = 12.0
BEAT = 3.0
SENDS = ((0, 1), (1, 0), (2, 3), (3, 2))  # which channel speaks, and which machine works
NAMES = {"claude": "Claude Code", "codex": "Codex", "antigravity": "Antigravity"}
RUNS = (("claude", "codex", "antigravity"), ("claude", "codex"), ("codex",), ("claude",), ("claude", "codex"))
CARD, LIT, TEAL, VIOLET = "#1a2331", "#16324f", "#2ed3b7", "#6f55f2"


def plan(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "架构。地面以上，网页、手机、命令行和 IM 是渠道，把话送进 Hub，也就是 Alex 的标志。IM 目前接了飞书。Hub 管分流、调度、交付、把关和记录，Skills、MCP、Plugins 和 Hooks 插在它上面。地面以下，每台机器上有一个 Node，主动连到 Hub，运行 Claude Code、Codex 或 Antigravity。",
        "en": "Architecture. Above the ground, web, phone, terminal and IM are channels that bring sentences to the Hub, drawn as the mark of Alex. Feishu / Lark is the IM connected today. The Hub routes, schedules, delivers, guards and records, and skills, MCP, plugins and hooks plug into it. Below the ground, a Node on each machine dials out to the Hub and runs Claude Code, Codex or Antigravity.",
    }[lang]
    S = Scene(PHONE, 744, END, SKY, lang, 1.25, says) if phone else Scene(960, 560, END, SKY, lang, 1.25, says)
    c, say, w, h = S.c, S.say, S.w, S.h
    fleet = machines(S)
    chans = [("web", say("网页", "Web")), ("phone", say("手机", "Phone")), ("terminal", say("命令行", "Terminal")), ("chat", "IM")]
    duties = [("pointer", say("分流", "Routing"), say("这句话归哪条对话", "which chat it is for")), ("server", say("调度", "Scheduling"), say("哪台机器，哪个模型", "machine and model")), ("shield", say("交付", "Delivery"), say("检查、提交、回执", "check, commit, receipt")),
              ("lock", say("把关", "Permission"), say("审批、密钥、权限", "approvals, secrets")), ("data", say("记录", "Record"), say("对话、进度、知识库", "chats, knowledge"))]
    plugs = ["Skills", "MCP", "Plugins", "Hooks"]
    S.add(f'<g {S.clip("frame", 0, 0, w, h, 16)}>', S.rect(0, 0, w, h, 0, c["page"]))

    if phone:
        floor, k, foot = 330, 4.0, 36
        chan = [(16 + i * 89, 38, 81, 50) for i in range(4)]
        plug = [(268, 124 + i * 37, 96, 29) for i in range(4)]
        node = [(66, floor + 50 + i * 65, 298, 57) for i in range(5)]
    else:
        floor, k, foot = 330, 5.1, 318
        chan = [(40, 62 + i * 58, 172, 46) for i in range(4)]
        plug = [(640 + i * 72, 58, 64, 32) for i in range(4)]
        node = [(40 + i * 178.4, floor + 74, 166.4, 92) for i in range(5)]
    X, Y = foot - 5.2 * k, floor - 56.3 * k
    at = lambda x, y: (X + x * k, Y + y * k)
    slope = lambda y: X + (37.3 + ((y - Y) / k - 9) * 11.8 / 26.2) * k  # the right edge of the mark at a height
    S.add(S.rect(0, floor, w, h - floor, 0, INK))

    # channels, and the sentences they send
    S.add(S.text(chan[0][0], chan[0][1] - 14, say("渠道：话从哪来", "Channels: where you speak"), 14, 700, c["ink2"]))
    sent = []
    for i, ((icon, name), (x, y, cw, ch)) in enumerate(zip(chans, chan)):
        t0 = next((n for n, (q, _) in enumerate(SENDS) if q == i)) * BEAT + 0.3
        S.add(S.rect(x + 0.5, y + 0.5, cw - 1, ch - 1, 12, "#ffffff", "#ccd4dd"), S.g(S.rect(x + 1, y + 1, cw - 2, ch - 2, 11, line=BLUE, lw=2), opacity=S.seen(t0 - 0.2, t0 + 0.5, 0.1, 0.3)))
        if phone:
            S.add(S.icon(icon, x + cw / 2, y + 17, 17, INK, 1.8), S.text(x + cw / 2, y + 40, name, 13, 600, anchor="middle"))
            a, b = (x + cw / 2, y + ch), at(31.6, 11)
            wire = Wire.down(*a, *b)
        else:
            S.add(S.icon(icon, x + 26, y + ch / 2, 19, INK, 1.8), S.text(x + 48, y + ch / 2 + 5.5, name, 16, 600))
            if name == "IM":
                S.add(S.text(x + cw - 16, y + ch / 2 + 5, say("已接飞书", "Feishu / Lark"), 13, 500, c["ink2"], "end"))
            a = (x + cw, y + ch / 2)
            b = at(25.9 - (a[1] - Y - 9 * k) / k * 20.7 / 46.5 + 3, (a[1] - Y) / k) if a[1] > Y + 9 * k else at(29, 12)
            wire = Wire.across(*a, *b)
        S.add(S.path(wire.d, "#c3ccd6", 1.5))
        sent.append((wire, t0))

    # what plugs in
    if phone:
        for x, y, pw, ph in plug:
            m = y + ph / 2
            S.add(S.path(f"M{slope(m) - 3:.1f} {m}H{x}", VIOLET, 2.5))
    else:
        m = plug[0][1] + 16
        S.add(S.path(f"M{max(slope(m), at(37, 0)[0]) - 3:.1f} {m + 24}H606a8 8 0 0 0 8 -8V{m + 8}a8 8 0 0 1 8 -8H{plug[-1][0] + 20}", VIOLET, 2.5))
        S.add(S.text(plug[0][0], plug[0][1] - 10, say("插在 Hub 上，装上时都关着", "Plugs into the Hub, switched off at first"), 14, 700, c["ink2"]))
    for name, (x, y, pw, ph) in zip(plugs, plug):
        S.add(S.rect(x, y, pw, ph, 9, "#ece8ff", VIOLET, 1.5), S.text(x + pw / 2, y + ph / 2 + 5, name, 13.5 if not phone else 14, 600, "#3d2ba8", "middle"))

    # every Node calls the Hub, so the dots on its wire run up
    trunk = (at(11, 0)[0], floor)
    calls = []
    for i, (x, y, nw, nh) in enumerate(node):
        if phone:
            wire = Wire.bend((x, y + nh / 2), (33, y + nh / 2), (33, floor + 20), (trunk[0], floor + 20), trunk, r=8)
        else:
            wire = Wire.bend((x + nw / 2, y), (x + nw / 2, floor + 44), (trunk[0], floor + 44), trunk, r=9) if abs(x + nw / 2 - trunk[0]) > 20 else Wire((x + nw / 2, y), (x + nw / 2, y - 20), (trunk[0], floor + 30), trunk)
        calls.append(wire)
        S.add(S.path(wire.d, "#2c3a4b", 2))
    for wire in calls:
        S.add(S.path(wire.d, TEAL, 2.4, cap="round", dash="0.1 11.9", live=S.live(dash=[(0, 0), (END, -240, LIN)])))

    for i, ((name, _, _, _), (x, y, nw, nh), runs) in enumerate(zip(fleet, node, RUNS)):
        S.add(S.rect(x, y, nw, nh, 13, CARD))
        for n, (_, to) in enumerate(SENDS):
            if to == i:
                t = n * BEAT + 1.75
                S.add(S.g(S.rect(x + 1, y + 1, nw - 2, nh - 2, 12, LIT, BLUE, 2), opacity=S.seen(t, min(t + 2.0, END - 0.4), 0.12, 0.3)))
        S.add(S.text(x + 14, y + (34 if phone else 30), name, 16, 700, "#ffffff"))
        if phone:
            for q, run in enumerate(runs):
                px = x + nw - 12 - (len(runs) - q) * 36
                S.add(S.rect(px, y + 13, 31, 31, 9, PAPER), S.brand(run, px + 15.5, y + 28.5, 20))
        else:
            S.add(S.text(x + nw - 14, y + 29.5, "Node", 12.5, 500, DIM, "end") if S.wide(name, 16, 700) < 100 else "")
            for q, run in enumerate(runs):
                S.add(S.rect(x + 14 + q * 38, y + 46, 32, 32, 9, PAPER), S.brand(run, x + 30 + q * 38, y + 62, 21))

    # the sentence flies in, and comes out below as a job
    for n, (q, to) in enumerate(SENDS):
        wire, t0 = sent[q]
        S.add(along(S, wire, t0, t0 + 0.75, 8 if phone else 9, BLUE))
        S.add(along(S, Wire(*reversed(calls[to].points)), t0 + 0.95, t0 + 1.55, 6, "#ffffff"))
        S.add(S.g(S.path(calls[to].d, BLUE, 2.5), opacity=S.seen(t0 + 1.5, min(t0 + 3.2, END - 0.4), 0.15, 0.3)))
    S.add(stand(S, foot, floor, k), S.disc(*at(52, 48.7), 7.6 * k, BLUE), S.text(at(52, 0)[0], at(0, 48.7)[1] + 7, say("你", "You"), 21 if S.zh else 19, 700, "#07182b", "middle"))
    S.add(S.g(f'<g transform="translate({trunk[0]:.1f} {floor - 20})">{S.text(0, 0, "Hub", 15 if phone else 17, 700, "#ffffff", "middle")}</g>'))

    if phone:
        S.add(S.text(w - 16, floor + 27, say("每台一个 Node，自己连出来", "A Node on each dials out"), 13.5, 600, "#ffffff", "end"))
        gap = (w - 32 - sum(21 + S.wide(text, 13) for text in NAMES.values())) / 2
        x = 16
        for name, text in NAMES.items():
            S.add(S.rect(x, h - 33, 18, 18, 5, PAPER), S.brand(name, x + 9, h - 24, 12), S.text(x + 23, h - 19.5, text, 13, 500, DIM))
            x += 21 + S.wide(text, 13) + gap
        S.add("</g>")
        return S
    S.add(S.text(640, 132, say("Hub 只管判断和记录", "The Hub decides and records"), 19, 900, track=0 if S.zh else -0.01))
    for i, (icon, name, sub) in enumerate(duties):
        y = 160 + i * 31
        S.add(S.icon(icon, 650, y, 17, c["ink2"], 1.8), S.text(668, y + 5.5, name, 15.5, 700), S.text(668 + (44 if S.zh else 92), y + 5.2, sub, 14, 500, c["ink2"]))
    S.add(S.text(40, h - 26, say("每台机器一个 Node，自己连到 Hub，从不开端口", "One Node per machine. It dials out, never opens a port"), 14.5, 600, "#ffffff"))
    x = w - 40
    for name, text in reversed(NAMES.items()):
        x -= S.wide(text, 13.5)
        S.add(S.text(x, h - 26, text, 13.5, 500, DIM), S.rect(x - 27, h - 42, 21, 21, 6, PAPER), S.brand(name, x - 16.5, h - 31.5, 14))
        x -= 44
    S.add("</g>")
    return S


def along(S: Scene, wire: Wire, a: float, b: float, r: float, fill: str) -> str:
    """A ball along a wire."""
    p, line = wire.points, []
    for i in range(1, len(p), 3):
        p0, p1, p2, p3 = p[i - 1], p[i], p[i + 1], p[i + 2]
        for q in range(0 if i == 1 else 1, 7):
            t = q / 6
            line.append(tuple((1 - t) ** 3 * u + 3 * (1 - t) ** 2 * t * v + 3 * (1 - t) * t * t * m + t**3 * n for u, v, m, n in zip(p0, p1, p2, p3)))
    far = [0.0]
    for u, v in zip(line, line[1:]):
        far.append(far[-1] + ((u[0] - v[0]) ** 2 + (u[1] - v[1]) ** 2) ** 0.5)
    keys = [(0, line[0], LIN), *[(a + (b - a) * f / far[-1], v, LIN) for f, v in zip(far, line)], (END, line[0], HOLD)]
    return S.g(S.disc(0, 0, r, fill), move=keys, opacity=[(0, 0, LIN), (a, 1, HOLD), (b, 0, HOLD)])
