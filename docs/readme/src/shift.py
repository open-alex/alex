"""The same work, twice: once the load only changes its shape and stays with you, once it leaves."""

from kit import HOLD, IN, LIN, OUT, PHONE, POP, SOFT, Scene


def shift(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "两栏对比。认知转移：写代码交给了智能体，拆活、盯进度、催、核对、记事又落回你头上，越压越沉。认知卸载：同样几件事落到 Alex 那边，你手里只剩拿主意。",
        "en": "Two columns. Cognitive transfer: agents take the coding, but splitting, watching, nudging, checking and remembering land back on you. Cognitive offloading: the same five land with Alex, and you keep one thing, deciding.",
    }[lang]
    S = Scene(PHONE, 812, 13, theme, lang, 9.5, says) if phone else Scene(960, 430, 13, theme, lang, 9.5, says)
    c, end, say = S.c, S.dur, S.say
    loads = [("list", say("拆活派活", "Split it up")), ("eye", say("盯着进度", "Watch it")), ("bolt", say("卡了去催", "Nudge it")), ("shield", say("核对结果", "Check it")), ("note", say("记着没完的", "Remember it"))]
    pw = S.w if phone else 468
    for side, (px, py) in enumerate(((0, 0), (0, 412)) if phone else ((0, 0), (492, 0))):
        good = side == 1
        tone = c["green"] if good else c["amber"]
        ph = 396 if phone else 426
        S.add(S.card(px, py, pw, ph, 20))
        S.add(S.text(px + 24, py + 37, say("认知卸载", "Cognitive offloading") if good else say("认知转移", "Cognitive transfer"), 19, 700, tone))
        S.add(S.text(px + 24, py + 61, say("担子离开你，只有决定留下", "The load leaves you. The decision stays.") if good else say("活换了个样子，还是压在你身上", "The load changes shape and stays with you."), 14, 500, c["ink2"]))
        gap = 14
        bw = (pw - 48 - gap) / 2
        left, right, top, bh = px + 24, px + 24 + bw + gap, py + 84, ph - 84 - 24
        for x, who, icon in ((left, say("你", "You"), None), (right, "Alex" if good else say("智能体", "Agents"), "alex" if good else "spark")):
            S.add(S.rect(x + 0.5, top + 0.5, bw - 1, bh - 1, 14, c["chip"], alpha=0.45), S.rect(x + 0.5, top + 0.5, bw - 1, bh - 1, 14, line=c["line"]))
            S.add(S.text(x + bw / 2, top + bh - 13, who, 14.5, 600, c["ink2"], "middle"))
        floor, each = top + bh - 42, 37
        wide, ix = bw - 20, 10

        def block(icon: str, label: str, color: str, strong: bool = False) -> str:
            return (S.rect(0, 0, wide, 32, 9, color if strong else c["raised"]) + (S.rect(0.5, 0.5, wide - 1, 31, 9, line=color, alpha=0.55) if not strong else "")
                    + S.icon(icon, 20, 16, 15.5, "#ffffff" if strong else color, 2) + S.text(37, 21, label, 13.5, 600 if strong else 500, "#ffffff" if strong else c["ink"]))

        def spot(slot: int) -> float:
            return floor - 32 - slot * each

        home = end - 0.9
        # writing the code goes to the agents on both sides
        code = block("terminal", say("写代码", "Write the code"), c["blue"])
        if good:
            S.add(S.g(code, x=left + ix, y=spot(0), move=[(0, (0, 0), LIN), (1.2, (0, 0), LIN), (2.0, (right - left, 0), OUT), (home, (right - left, 0), LIN), (home + 0.05, (0, 0), HOLD)],
                      opacity=[(0, 1, LIN), (home - 0.3, 1, LIN), (home, 0, LIN), (home + 0.3, 0, LIN), (end, 1, SOFT)]))
        else:
            S.add(S.g(code, x=left + ix, y=spot(0), move=[(0, (0, 0), LIN), (1.2, (0, 0), LIN), (2.0, (right - left, 0), OUT), (home, (right - left, 0), LIN), (home + 0.05, (0, 0), HOLD)],
                      opacity=[(0, 1, LIN), (home - 0.3, 1, LIN), (home, 0, LIN), (home + 0.3, 0, LIN), (end, 1, SOFT)]))
        for i, (icon, label) in enumerate(loads):
            a = 2.5 + i * 0.75
            to = right if good else left
            slot = i + 1 if good else i
            drop = -(spot(slot) - top - 8)
            if good:  # it starts out above you, and is taken over
                path = [(0, (left - right, drop), LIN), (a, (left - right, drop), LIN), (a + 0.28, (left - right, drop * 0.72), SOFT), (a + 0.72, (0, drop * 0.5), SOFT), (a + 1.02, (0, 0), IN), (end, (left - right, drop), HOLD)]
            else:
                path = [(0, (0, drop), LIN), (a, (0, drop), LIN), (a + 0.5, (0, 0), IN), (a + 0.58, (0, -3), OUT), (a + 0.68, (0, 0), SOFT), (end, (0, drop), HOLD)]
            S.add(S.g(block(icon, label, c["teal"] if good else c["amber"]), x=to + ix, y=spot(slot), move=path, opacity=S.seen(a, home - 0.3, 0.2, 0.3)))
        if good:
            a = 7.4
            S.add(S.g(S.g(block("pointer", say("拿主意", "Decide"), c["blue"], True), x=-wide / 2, y=-16), x=left + bw / 2, y=spot(0) + 16,
                      scale=[(a, 0.7), (a + 0.45, 1, POP), (end, 0.7, HOLD)], opacity=S.seen(a, home - 0.3, 0.15, 0.3)))
        else:  # the weight shows
            S.add(S.g(S.rect(left + 0.75, top + 0.75, bw - 1.5, bh - 1.5, 14, line=c["amber"], lw=1.5), opacity=[(0, 0, LIN), (3.0, 0, LIN), (6.4, 0.9, SOFT), (home - 0.3, 0.9, LIN), (home, 0, SOFT)]))
    return S
