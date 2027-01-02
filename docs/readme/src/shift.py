"""The same work, twice: once the load only changes its shape and stays with you, once it leaves."""

from kit import HOLD, IN, LIN, OUT, PHONE, SOFT, Scene


def shift(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "两栏对比。认知转移：写代码交给了智能体，拆活、盯着、换人、核对、记事、重讲又落回你头上，越压越沉。认知卸载：同样六件事落到 Alex 那边，你手里只剩拿主意。",
        "en": "Two columns. Cognitive transfer: agents take the coding, but splitting, watching, quota limits, checking, tracking and explaining land back on you. Cognitive offloading: the same six land with Alex, and you keep one thing, deciding.",
    }[lang]
    S = Scene(PHONE, 840, 13, theme, lang, 9.5, says) if phone else Scene(960, 430, 13, theme, lang, 9.5, says)
    c, end, say = S.c, S.dur, S.say
    loads = [("list", say("拆活、挑谁来做", "Split the work")), ("eye", say("盯着卡没卡住", "Watch it")), ("bolt", say("额度用完去换人", "Mind the quota")),
             ("shield", say("核对真修好没有", "Check the fix")), ("note", say("记着还有什么没完", "Keep track")), ("chat", say("又从头讲一遍", "Explain again"))]
    pw = S.w if phone else 468
    for side, (px, py) in enumerate(((0, 0), (0, 426)) if phone else ((0, 0), (492, 0))):
        good = side == 1
        tone = c["green"] if good else c["amber"]
        ph = 414 if phone else 426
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
        # the decision was yours before and is yours after
        decide = S.g(block("pointer", say("拿主意", "Decide"), c["blue"], True), x=-wide / 2, y=-16)
        S.add(S.g(decide, x=left + bw / 2, y=spot(0) + 16, scale=[(0, 1), (7.3, 1, LIN), (7.5, 1.07, OUT), (7.9, 1, SOFT), (end, 1, LIN)] if good else None))
        # writing the code goes to the agents on both sides
        code, up = block("terminal", say("写代码", "Write the code"), c["blue"]), -each
        S.add(S.g(code, x=left + ix, y=spot(0), move=[(0, (0, up), LIN), (1.2, (0, up), LIN), (2.0, (right - left, 0), OUT), (home, (right - left, 0), LIN), (home + 0.05, (0, up), HOLD)],
                  opacity=[(0, 1, LIN), (home - 0.3, 1, LIN), (home, 0, LIN), (home + 0.3, 0, LIN), (end, 1, SOFT)]))
        for i, (icon, label) in enumerate(loads):
            a = 2.5 + i * 0.7
            to = right if good else left
            slot = i + 1  # below it is what each side keeps: the code there, the decision here
            drop = -(spot(slot) - top - 8)
            if good:  # it starts out above you, and is taken over
                path = [(0, (left - right, drop), LIN), (a, (left - right, drop), LIN), (a + 0.28, (left - right, drop * 0.72), SOFT), (a + 0.72, (0, drop * 0.5), SOFT), (a + 1.02, (0, 0), IN), (end, (left - right, drop), HOLD)]
            else:
                path = [(0, (0, drop), LIN), (a, (0, drop), LIN), (a + 0.5, (0, 0), IN), (a + 0.58, (0, -3), OUT), (a + 0.68, (0, 0), SOFT), (end, (0, drop), HOLD)]
            S.add(S.g(block(icon, label, c["teal"] if good else c["amber"]), x=to + ix, y=spot(slot), move=path, opacity=S.seen(a, home - 0.3, 0.2, 0.3)))
        if not good:  # the weight shows
            S.add(S.g(S.rect(left + 0.75, top + 0.75, bw - 1.5, bh - 1.5, 14, line=c["amber"], lw=1.5), opacity=[(0, 0, LIN), (3.0, 0, LIN), (6.4, 0.9, SOFT), (home - 0.3, 0.9, LIN), (home, 0, SOFT)]))
    return S
