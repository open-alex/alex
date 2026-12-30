"""One way of choosing: code strikes out, a small model picks, the stakes set the bar."""

from kit import HOLD, IO, LIN, OUT, PHONE, POP, SOFT, Scene

LONG = 13.8
EACH = 4.3


def rounds(S: Scene) -> list[dict]:
    """A sentence, what could be meant, what code strikes out, the odds and the bar."""
    say = S.say
    out = [
        dict(text=say("账单导出好了吗？", "Is the invoice export done?"), ask=say("接哪条对话", "Which chat"), need=0.50, sure=0.97,
             rows=[(say("登录页改版", "Login page"), 0.02, ""), (say("账单导出", "Invoice export"), 0.97, ""), (say("昨晚的备份", "Last night's backup"), 0.01, ""), (say("上月的报表", "Last month's report"), 0, say("已归档", "archived"))],
             then=say("直接送到「账单导出」", "Goes to the invoice chat")),
        dict(text=say("用带屏幕的那台跑", "Run it on the one with a screen"), ask=say("派到哪台设备", "Which device"), need=0.85, sure=0.93,
             rows=[("mac-studio", 0.93, ""), ("linux-dev", 0.03, ""), ("gpu-box", 0, say("离线", "offline")), ("old-laptop", 0, say("没装执行器", "no executor"))],
             then=say("派给 mac-studio", "mac-studio takes it")),
        dict(text=say("那个别弄了", "Drop that one"), ask=say("停掉哪件", "What to stop"), need=0.95, sure=0.58,
             rows=[(say("账单导出", "Invoice export"), 0.58, ""), (say("依赖升级清单", "Outdated packages"), 0.40, ""), (say("登录页改版", "Login page"), 0, say("已做完", "done")), (say("昨晚的备份", "Last night's backup"), 0, say("已做完", "done"))],
             then=say("不停，摆按钮问你", "Stops nothing, asks you")),
    ]
    for k, one in enumerate(out):
        a = 0.3 + k * EACH
        one.update(a=a, strike=a + 0.75, odds=a + 1.5, weigh=a + 2.3, done=a + 2.95, gone=a + 3.95)
    return out


def parts(S: Scene, talk: list[dict], lx: float, ly: float, lw: float, row: float, gx: float, gy: float, gw: float, phone: bool) -> None:
    c, say, end = S.c, S.say, S.dur
    blue, green, sun = c["blue"], c["green"], c["sun"]
    name_w = 150 if phone else 210
    bar_x, bar_w = lx + name_w + 12, lw - name_w - 12 - 62
    for one in talk:
        a, gone = one["a"], one["gone"]
        for i, (name, odds, why) in enumerate(one["rows"]):
            y = ly + i * row
            mid = y + row / 2 - 3
            body = S.rect(lx + 0.5, y + 0.5, lw - 1, row - 7, 11, line=c["hair"]) + S.text(lx + 16, mid + 5, name, 14.5, 500)
            struck = ""
            if why:
                wide = S.wide(name, 14.5, 500)
                struck = (S.g(S.rect(0, 0, wide + 8, 1.5, 0.75, c["ink3"], live=S.live(wide=[(one["strike"] + i * 0.05, 0.02), (one["strike"] + 0.35 + i * 0.05, 1, OUT), (end, 0.02, HOLD)])), x=lx + 12, y=mid + 0.5,
                              opacity=S.seen(one["strike"] + i * 0.05, gone, 0.05, 0.3))
                          + S.g(S.text(lx + lw - 16, mid + 4.6, why, 12.5, 500, c["ink3"], "end"), opacity=S.seen(one["strike"] + 0.2, gone, 0.25, 0.3)))
                body = S.g(body, opacity=[(a, 1, LIN), (one["strike"] + 0.15, 1, LIN), (one["strike"] + 0.5, 0.42, SOFT), (gone, 0.42, LIN), (gone + 0.2, 1, SOFT)])
            S.add(S.g(body + struck, opacity=S.seen(a + 0.12 + i * 0.06, gone, 0.25, 0.3)))
            if not why:
                top = odds == one["sure"]
                color = (green if one["sure"] >= one["need"] else sun) if top else c["ink3"]
                S.add(S.g(S.rect(0, 0, bar_w, 6, 3, c["chip"]), x=bar_x, y=mid - 3, opacity=S.seen(one["odds"] - 0.15, gone, 0.2, 0.3)))
                S.add(f'<g transform="translate({bar_x:g} {mid - 3:g})">' + S.rect(0, 0, bar_w, 6, 3, color, live=S.live(
                    wide=[(one["odds"] + i * 0.05, 0.02), (one["odds"] + 0.6 + i * 0.05, max(odds, 0.02), OUT), (end, 0.02, HOLD)],
                    opacity=S.seen(one["odds"], gone, 0.05, 0.3))) + "</g>")
                S.add(S.g(S.text(lx + lw - 16, mid + 4.6, f"{odds:.0%}", 12.5, 500, color if top else c["ink3"], "end", mono=True), opacity=S.seen(one["odds"] + 0.3, gone, 0.3, 0.3)))

    # the bar: how sure it has to be here, and how sure it is
    tw = gw - 40
    tx, ty = gx + 20, gy + 108
    need = [(0, (tw * talk[0]["need"], 0), LIN)]
    for before, one in zip([talk[0]] + talk, talk):
        need += [(one["a"], (tw * before["need"], 0), LIN), (one["a"] + 0.55, (tw * one["need"], 0), IO)]
    need += [(end - 0.6, (tw * talk[-1]["need"], 0), LIN), (end, (tw * talk[0]["need"], 0), IO)]
    S.add(S.rect(tx, ty, tw, 12, 6, c["chip"]))
    for one in talk:
        ok = one["sure"] >= one["need"]
        color = green if ok else sun
        a, gone = one["a"], one["gone"]
        S.add(f'<g transform="translate({tx:g} {ty:g})">' + S.rect(0, 0, tw, 12, 6, color, live=S.live(
            wide=[(one["weigh"], 0.02), (one["weigh"] + 0.65, one["sure"], OUT), (end, 0.02, HOLD)], opacity=S.seen(one["weigh"], gone, 0.05, 0.3))) + "</g>")
        S.add(S.g(S.text(gx + 20, gy + 62, one["ask"], 19, 600), opacity=S.seen(a + 0.15, gone, 0.3, 0.25)))
        S.add(S.g(S.text(gx + gw - 20, gy + 62, say(f"要 {one['need']:.0%}", f"needs {one['need']:.0%}"), 13.5, 600, c["ink2"], "end"), opacity=S.seen(a + 0.3, gone, 0.3, 0.25)))
        S.add(S.g(S.text(tx, ty + 46, say(f"把握 {one['sure']:.0%}", f"{one['sure']:.0%} sure"), 15, 600, color), opacity=S.seen(one["weigh"] + 0.4, gone, 0.25, 0.3)))
        S.add(S.tick(gx + 30, gy + 190, one["done"], gone, color, 11, "check" if ok else "ask"))
        S.add(S.enter(S.text(gx + 50, gy + 195, one["then"], 15, 600), one["done"] + 0.05, gone, by=(-10, 0)))
    S.add(S.g(S.rect(-1.25, -9, 2.5, 30, 1.25, c["ink"]), x=tx, y=ty, move=need))


def select(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "智能筛选：代码先按事实划掉不可能的选项，小模型只在剩下的里面选，并按做错的代价要求不同的把握。接对话要过半，派设备要八成五，停任务要九成五，不够就问。",
        "en": "Choosing. Code first strikes out what cannot be, a small model picks among the rest, and the cost of a mistake sets how sure it has to be. Not sure enough, and Alex asks.",
    }[lang]
    S = Scene(PHONE, 640, LONG, theme, lang, 12.4, says) if phone else Scene(960, 372, LONG, theme, lang, 12.4, says)
    c, say, talk = S.c, S.say, rounds(S)
    heads = (say("① 代码按事实划掉", "① Code strikes out"), say("② 小模型从剩下的里选", "② A small model picks"), say("③ 按后果定门槛", "③ The stakes set the bar"))
    S.add(S.glow("mid", S.w / 2, S.h / 2, S.w * 0.32, S.h * 0.5, c["blue"], c["glow"] * 0.7))
    if phone:
        S.add(S.card(0, 6, S.w, 76, 16), S.card(0, 98, S.w, 296, 18), S.card(0, 410, S.w, 224, 18))
        S.add(S.icon("chat", 30, 44, 17))
        for one in talk:
            S.add(S.enter(S.text(50, 49.5, one["text"], 15.5, 500), one["a"], one["gone"], by=(0, 10)))
        S.add(S.text(20, 130, heads[0], 13, 600, c["ink2"]), S.text(20, 150, heads[1], 13, 600, c["ink2"]))
        parts(S, talk, 14, 164, S.w - 28, 55, 0, 410, S.w, True)
        S.add(S.text(20, 438, heads[2], 13, 600, c["ink2"]))
    else:
        S.add(S.card(0, 14, 600, 344, 20), S.card(624, 14, 336, 344, 20))
        S.add(S.text(22, 46, heads[0], 13, 600, c["ink2"]), S.text(578, 46, heads[1], 13, 600, c["ink2"], "end"))
        S.add(S.icon("chat", 32, 83, 17))
        for one in talk:
            S.add(S.enter(S.text(52, 88.5, one["text"], 16, 600), one["a"], one["gone"], by=(0, 10)))
        parts(S, talk, 16, 112, 568, 60, 624, 70, 336, False)
        S.add(S.text(644, 46, heads[2], 13, 600, c["ink2"]))
        S.add(S.text(644, 318, say("接话过半，派设备 85%，停任务 95%", "Reply 50%, device 85%, stop 95%"), 12.5, 500, c["ink3"]))
        S.add(S.text(644, 340, say("代码里没有关键词表", "No keyword lists in the code"), 12.5, 500, c["ink3"]))
    return S
