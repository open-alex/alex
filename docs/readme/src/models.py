"""Each kind of work has its tier. When one model runs out, the next goes on from there."""

import math

from kit import HOLD, IO, LIN, OUT, PHONE, POP, SOFT, Scene, Wire

GONE = 14.1
START, SECOND = 2.45, 7.75  # when each of the two begins
DONE = [START + 0.35 + i * 0.6 for i in range(5)] + [8.75 + i * 0.68 for i in range(3)]
SPENT = DONE[4] + 0.15
OPENED, SHUT = SPENT + 0.35, SECOND + 0.15


def script(S: Scene) -> list[dict]:
    say = S.say
    return [
        dict(icon="brain", work=say("拆分结算模块", "Split up billing"), name=say("最强推理", "Strongest"), use=say("架构设计、疑难排查", "design, hard bugs"), chain=[("codex", 3), ("claude", 4)]),
        dict(icon="chat", work=say("登录后偶尔白屏", "Blank login page"), name=say("日常主力", "Everyday"), use=say("写代码、改问题", "code, fixes, tests"), chain=[("codex", 2), ("claude", 2)]),
        dict(icon="eye", work=say("复核这次改动", "Review this change"), name=say("独立把关", "Second opinion"), use=say("换一家模型来看", "a different maker's eyes"), chain=[("claude", 3), ("codex", 3)]),
        dict(icon="clock", work=say("每晚巡检", "Nightly check-up"), name=say("便宜快速", "Quick and cheap"), use=say("定时任务、起标题", "schedules, titles"), chain=[("codex", 1), ("claude", 1)]),
    ]


def hues(S: Scene) -> tuple[str, str]:
    return ("#8fa2ff" if S.c["name"] == "dark" else "#5b6cf5"), S.c["claude"]


def tier(S: Scene, i: int, one: dict, x: float, y: float, w: float, h: float, lit: float) -> list[float]:
    """A tier with its models in order. Returns where the lines to the two models leave."""
    c, main, leave = S.c, i == 1, []
    S.add(S.card(x, y, w, h, 16), S.lit(x, y, w, h, 16, c["violet"], lit - 0.03, GONE if main else 3.4))
    body = S.text(x + 20, y + 32, one["name"], 15.5, 600) + S.text(x + 20, y + 54, one["use"], 13, 500, c["ink2"])
    cx, ly = x + 33, y + h - 35
    for k, (brand, effort) in enumerate(one["chain"]):
        if k:
            body += S.icon("right", cx - 4, ly, 14, c["ink3"], 1.8)
            cx += 29
        leave.append(cx + 14)
        if main:
            a, b = (lit + 0.1, 5.75) if k == 0 else (7.0, GONE)
            body += S.g(S.rect(cx - 17, ly - 17, 62, 34, 10, hues(S)[k], alpha=0.2 if c["name"] == "dark" else 0.13), opacity=S.seen(a, b, 0.2, 0.3))
        # how hard it thinks, as four bars
        part = S.brand(brand, cx, ly, 21) + "".join(S.rect(cx + 17 + q * 5.5, ly + 7 - (5 + q * 3), 3.5, 5 + q * 3, 1.2, c["ink2"] if q < effort else c["line"]) for q in range(4))
        body += S.g(part, opacity=S.hidden(5.8, GONE, low=0.35)) if main and k == 0 else part
        cx += 62
    S.add(body)
    return leave


def names(S: Scene) -> list[str]:
    return S.say(["读报错", "复现", "定位", "改代码", "补用例", "跑测试", "再修一处", "全部通过"], ["read logs", "reproduce", "locate", "patch", "add a test", "run tests", "fix one", "all pass"])


def runner(S: Scene, k: int, places: list[tuple[float, float]], times: list[float]) -> None:
    """Who runs, with what is left of the quota around it."""
    c, color, born = S.c, hues(S)[k], (START, SECOND)[k]
    moves = [(0, places[0], LIN)]
    for i in range(1, len(places)):
        moves += [(times[i] - 0.52, places[i - 1], LIN), (times[i] - 0.12, places[i], IO)]
    moves.append((S.dur, places[0], HOLD))
    around = 2 * math.pi * 29
    left = [(START + 0.2, 0), (SPENT, around - 0.5, LIN), (S.dur, 0, HOLD)] if k == 0 else [(0, 0), (S.dur, 0)]
    some = [(0, 1, LIN), (SPENT - 0.02, 1, LIN), (SPENT, 0, LIN), (S.dur, 1, HOLD)] if k == 0 else None
    ring = '<g transform="rotate(-90)">' + S.disc(0, 0, 29, line=c["chip"], lw=3) + S.path("M29 0A29 29 0 0 1 -29 0A29 29 0 0 1 29 0", color, 3, cap="round", dash=f"{around:.1f} {around:.1f}", live=S.live(dash=left, opacity=some)) + "</g>"
    body = ring + S.rect(-21, -21, 42, 42, 13, c["raised"], c["line"]) + S.brand(("codex", "claude")[k], 0, 0, 25)
    there = [(born, 0, LIN), (born + 0.08, 1, LIN), *([(SPENT + 0.1, 1, LIN), (SPENT + 0.5, 0.42, SOFT), (GONE, 0.42, LIN)] if k == 0 else [(GONE, 1, LIN)]), (GONE + 0.3, 0, SOFT)]
    S.add(S.ring(*places[0], born + 0.05, color, 30), S.g(S.g(body, scale=[(born, 0.4), (born + 0.45, 1, POP), (S.dur, 0.4, HOLD)], opacity=there), move=moves))


def spent(S: Scene, x: float, y: float) -> None:
    label = S.say("额度用完", "Out of quota")
    w = S.wide(label, 13, 600) + 34
    S.add(S.g(S.rect(-w / 2, -13, w, 26, 13, S.c["sun"]), S.text(0, 4.7, label, 13, 600, "#1a1204", "middle"), x=x, y=y, scale=[(SPENT, 0.5), (SPENT + 0.4, 1, POP), (S.dur, 0.5, HOLD)], opacity=S.seen(SPENT, GONE, 0.08, 0.3)))


def handover(S: Scene, w: float, h: float, columns: int, at: tuple[float, float], frm: tuple[float, float], to: tuple[float, float], hump: tuple[float, float]) -> None:
    """The note is written next to the first runner, folded, and carried to the second."""
    c, violet = S.c, S.c["violet"]
    sheet = S.card(-w / 2, -h / 2, w, h, 14, c["raised"], violet) + S.icon("note", -w / 2 + 24, -h / 2 + 25, 16, violet) + S.text(-w / 2 + 40, -h / 2 + 30, S.say("交接单", "Handover note"), 14, 600)
    for k, item in enumerate(S.say(["最初的要求", "改过的文件 2", "做过的步骤 5", "最近几轮对话"], ["your request", "2 changed files", "5 finished steps", "the last turns"])):
        sheet += S.enter(S.icon("check", 0, 0, 13, violet, 2.4) + S.text(14, 4.6, item, 13, 500, c["ink2"]), OPENED + 0.3 + k * 0.16, GONE, -w / 2 + 24 + (k % columns) * (w / 2 - 4), -h / 2 + 55 + (k // columns) * 25, by=(-6, 0), into=0.2)
    S.add(S.g(S.g(sheet, scale=[(OPENED, 0.2), (OPENED + 0.5, 1, OUT), (SHUT, 1, LIN), (SHUT + 0.3, 0.16, SOFT), (S.dur, 0.2, HOLD)], opacity=S.seen(OPENED, SHUT + 0.12, 0.12, 0.18)),
              move=[(OPENED, frm), (OPENED + 0.5, at, OUT), (SHUT, at, LIN), (SHUT + 0.3, frm, SOFT), (S.dur, frm, HOLD)]))
    hop = SHUT + 0.24
    way = [(hop + 0.05 + 0.4 * q / 8, tuple(a + (b - a) * q / 8 - d * (1 - (q / 4 - 1) ** 2) for a, b, d in zip(frm, to, hump)), LIN) for q in range(9)]
    S.add(S.g(S.rect(-13, -15, 26, 30, 7, c["raised"], violet, 1.4), S.icon("note", 0, 0, 15, violet), move=[(0, way[0][1], LIN), *way, (S.dur, way[0][1], HOLD)], opacity=S.seen(hop, hop + 0.44, 0.08, 0.12)))


def models(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "模型接力：每类活有自己的档位，档位里排好先后。Codex 做到第 5 步额度用完，交接单带着原话、改过的文件和做过的步骤交给 Claude Code，从第 6 步接着做完并通过检查。",
        "en": "Model relay. Each kind of work has a tier with models in order. Codex runs out of quota after step five. A handover note with the request, the changed files and the finished steps goes to Claude Code, which goes on from step six until the checks pass.",
    }[lang]
    S = Scene(PHONE, 688, 15, theme, lang, 7.05, says) if phone else Scene(960, 516, 15, theme, lang, 7.05, says)
    return (tall if phone else broad)(S, script(S))


def broad(S: Scene, tiers: list[dict]) -> Scene:
    c, violet, (first, second) = S.c, S.c["violet"], hues(S)
    S.add(S.dots(12, 10, 948, 512, 24, reach=(500, 290)), S.glow("mid", 400, 330, 420, 220, violet, c["glow"] * 0.75))
    cw, gap, wy, wh, ty, th, ry, rh = 222, 24, 10, 42, 96, 130, 280, 222
    S.add(S.card(0, ry, 960, rh, 20))
    leave = []
    for i, one in enumerate(tiers):
        x, a = i * (cw + gap), 0.25 + i * 0.12
        mid, lit, main = x + cw / 2, a + 1.0, i == 1
        wire = Wire.down(mid, wy + wh, mid, ty)
        S.add(S.path(wire.d, c["wire"], 1.5), S.comet(wire, a + 0.55, lit, violet, 34, stay=(GONE, GONE + 0.4) if main else (3.4, 4.0), rest=0.75))
        w = S.wide(one["work"], 14) + 58
        S.add(S.enter(S.rect(-w / 2, -wh / 2, w, wh, wh / 2, c["raised"], c["line"]) + S.icon(one["icon"], -w / 2 + 24, 0, 16, violet) + S.text(-w / 2 + 40, 5, one["work"], 14, 500), a, GONE, mid, wy + wh / 2, by=(0, -10), out=0.3))
        leave.append(tier(S, i, one, x, ty, cw, th, lit))

    x0, step, track = 66, 118.3, ry + 154
    at, ay = [x0 + i * step for i in range(8)], track - 58
    S.add(S.icon("chat", 30, ry + 33, 17), S.text(49, ry + 38.4, tiers[1]["work"], 15, 600), S.path(f"M{x0} {track}H{at[-1]}", c["chip"] if c["name"] == "dark" else c["hair"], 5, cap="round"))
    for i in range(1, 8):
        S.add(S.g(S.rect(0, -2.5, step, 5, 0, first if i < 5 else second, live=S.live(wide=[(DONE[i] - 0.52, 0.0), (DONE[i] - 0.12, 1, IO), (S.dur, 0.0, HOLD)], opacity=[(0, 1, LIN), (GONE, 1, LIN), (GONE + 0.35, 0, SOFT), (S.dur, 1, HOLD)])), x=at[i - 1], y=track))
    for i, label in enumerate(names(S)):
        S.add(S.disc(at[i], track, 10, c["card"], c["line"], 1.5), S.tick(at[i], track, DONE[i], GONE, first if i < 5 else second, 10.75))
        S.add(S.g(S.text(at[i], track + 36, label, 13, 500, None, "middle"), opacity=[(DONE[i] - 0.1, 0.42, LIN), (DONE[i] + 0.2, 1, SOFT), (GONE, 1, LIN), (GONE + 0.35, 0.42, SOFT)]))
    far = at[5] - step * 0.42
    runner(S, 0, [(x, ay) for x in at[:5]], DONE[:5])
    runner(S, 1, [(x, ay) for x in (far, *at[5:])], [0, *DONE[5:]])
    for fx, tx, a, b, color in ((leave[1][0], at[0], START - 0.55, START, first), (leave[1][1], far, SECOND - 0.6, SECOND, second)):
        S.add(S.comet(Wire.down(fx, ty + th, tx, ry, 0.6), a, b, color, 70, stay=(b + 0.35, b + 0.95), rest=0.8), S.ring(tx, ry, b - 0.03, color, 14))
    spent(S, at[4], ay - 48)
    w = S.say(268, 278)
    handover(S, w, 104, 2, (at[4] - 60 - w / 2, ay - 13), (at[4] - 6, ay - 5), (far - 6, ay - 5), (0, 7))
    t, label = DONE[7] + 0.15, S.say("检查通过，前 5 步没有重做", "Checked, and no step done twice")
    S.add(S.ring(at[7], track, DONE[7], c["green"], 22), S.enter(S.icon("check", -S.wide(label, 14.5, 600) - 16, -5, 17, c["green"], 2.4) + S.text(0, 0, label, 14.5, 600, c["green"], "end"), t, GONE, 936, ry + 38.2, out=0.3))
    return S


def tall(S: Scene, tiers: list[dict]) -> Scene:
    c, violet, (first, second) = S.c, S.c["violet"], hues(S)
    S.add(S.glow("mid", S.w / 2, 380, 220, 280, violet, c["glow"] * 0.75))
    cw, gap, th, ry, rh = 183, 14, 118, 290, 388
    leave = [tier(S, i, one, (i % 2) * (cw + gap), 6 + (i // 2) * (th + gap), cw, th, 0.7 + i * 0.12) for i, one in enumerate(tiers)]
    S.add(S.card(0, ry, S.w, rh, 20))
    # the wire runs between the lower two tiers
    mid = S.w / 2
    top = 6 + th + gap / 2
    for fx, a, b, color in ((leave[1][0], START - 0.55, START, first), (leave[1][1], SECOND - 0.6, SECOND, second)):
        S.add(S.comet(Wire.bend((fx, 6 + th), (fx, top), (mid, top), (mid, ry), r=7), a, b, color, 70, stay=(b + 0.35, b + 0.95), rest=0.8), S.ring(mid, ry, b - 0.03, color, 14))

    x, y0, step = 38, ry + 78, 38
    at = [y0 + i * step for i in range(8)]
    rx = 162
    S.add(S.icon("chat", 30, ry + 33, 17), S.text(49, ry + 38.4, tiers[1]["work"], 15, 600), S.path(f"M{x} {at[0]}V{at[-1]}", c["chip"] if c["name"] == "dark" else c["hair"], 5, cap="round"))
    for i in range(1, 8):
        S.add(S.g(S.rect(-2.5, 0, 5, step, 0, first if i < 5 else second, live=S.live(tall=[(DONE[i] - 0.52, 0.0), (DONE[i] - 0.12, 1, IO), (S.dur, 0.0, HOLD)], opacity=[(0, 1, LIN), (GONE, 1, LIN), (GONE + 0.35, 0, SOFT), (S.dur, 1, HOLD)])), x=x, y=at[i - 1]))
    for i, label in enumerate(names(S)):
        S.add(S.disc(x, at[i], 10, c["card"], c["line"], 1.5), S.tick(x, at[i], DONE[i], GONE, first if i < 5 else second, 10.75))
        S.add(S.g(S.text(x + 24, at[i] + 5, label, 14, 500), opacity=[(DONE[i] - 0.1, 0.42, LIN), (DONE[i] + 0.2, 1, SOFT), (GONE, 1, LIN), (GONE + 0.35, 0.42, SOFT)]))
    far = at[5] + 28
    runner(S, 0, [(rx, y) for y in at[:5]], DONE[:5])
    runner(S, 1, [(rx, y) for y in (far, at[5] + 28, at[6] + 6, at[7])], [0, *DONE[5:]])
    spent(S, rx + 88, at[4])
    w = S.say(164, 178)
    handover(S, w, 152, 1, (S.w - 14 - w / 2, at[1] + 10), (rx, at[4]), (rx, far), (0, 0))
    t, label = DONE[7] + 0.15, S.say("前 5 步没有重做", "No step done twice")
    S.add(S.ring(x, at[7], DONE[7], c["green"], 22), S.enter(S.icon("check", -S.wide(label, 14, 600) - 14, -5, 16, c["green"], 2.4) + S.text(0, 0, label, 14, 600, c["green"], "end"), t, GONE, S.w - 18, at[7] + 5, out=0.3))
    return S
