"""A reply is not a delivery: work goes round until an independent check passes, then waits asleep."""

from kit import HOLD, LIN, OUT, PHONE, POP, SOFT, Scene, Wire

GONE = 12.7
T = dict(told=0.35, work1=1.15, check1=2.45, fail=3.3, back=3.75, work2=4.55, check2=5.8, passed=6.65, commit=7.1, wait=8.0, wake=10.4, done=11.0)


def loop(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "托管闭环：动手之后由固定命令独立检查，没过就带着失败输出回去改，通过后提交，睡着等 CI 不耗 token，最后给出回执等你看。",
        "en": "The delivery loop. After each round fixed commands check the result. A failure goes back with its output, a pass is committed. Alex sleeps while CI runs, at zero tokens, and ends with a receipt.",
    }[lang]
    S = Scene(PHONE, 348, 13.6, theme, lang, 3.62, says) if phone else Scene(960, 262, 13.6, theme, lang, 3.62, says)
    c, say, end = S.c, S.say, S.dur
    green, red, sun, blue = c["green"], c["red"], c["sun"], c["blue"]
    w, h = 118 if phone else 132, 118 if phone else 128
    if phone:  # two rows, the second one runs back
        spots = [(i * 131, 58) for i in range(3)] + [(i * 131, 218) for i in (2, 1, 0)]
        S.add(S.glow("mid", S.w / 2, 190, 220, 150, green, c["glow"] * 0.6))
    else:
        spots = [(i * (w + (960 - 6 * w) / 5), 118) for i in range(6)]
        S.add(S.dots(12, 12, 948, 258, 24, reach=(500, 150)), S.glow("mid", 400, 170, 460, 120, green, c["glow"] * 0.6))
    side = lambda i, right: (spots[i][0] + (w if right else 0), spots[i][1] + h / 2)
    mid = lambda i: spots[i][0] + w / 2

    wires = [Wire.across(*side(i, True), *side(i + 1, False)) for i in range(5)]
    if phone:
        wires[2] = Wire.down(mid(2), spots[2][1] + h, mid(3), spots[3][1])
        wires[3], wires[4] = Wire.across(*side(3, False), *side(4, True)), Wire.across(*side(4, False), *side(5, True))
    S.add(*[S.path(wire.d, c["wire"], 1.5) for wire in wires])
    for i, to, color in ((0, "work1", blue), (1, "check1", blue), (1, "check2", blue), (2, "commit", green), (3, "wait", green), (4, "done", green)):
        S.add(S.comet(wires[i], T[to] - 0.42, T[to], color, 26, stay=(T[to] + 0.5, T[to] + 1.0), rest=0.8))
    # the way back, with what failed
    top = spots[1][1]
    arc = Wire((mid(2), top), (mid(2), top - (62 if phone else 84)), (mid(1), top - (62 if phone else 84)), (mid(1), top))
    S.add(S.path(arc.d, c["wire"], 1.5, dash="4 5"), S.comet(arc, T["back"], T["work2"], red, 80, stay=(T["check2"] - 0.6, T["check2"]), rest=0.8))
    note = say("没过，带着失败输出回去改", "Failed: back it goes" if phone else "Failed: back with the output")
    S.add(S.enter(S.text(0, 0, note, 13.5 if phone else 14, 500, red, "end" if phone else "middle"), T["back"] - 0.1, T["check2"], mid(1) - 12 if phone else (mid(1) + mid(2)) / 2, 38, by=(0, 8), out=0.4))

    asleep = [(T["wait"] + 0.25, 1, LIN), (T["wait"] + 0.9, 0.4, SOFT), (T["wake"], 0.4, LIN), (T["wake"] + 0.35, 1, SOFT)]
    stations = [
        ("chat", say("交代", "You ask"), [(blue, "told", "work1", 0)]),
        ("wrench", say("动手", "Work"), [(blue, "work1", "check1", -0.3), (blue, "work2", "check2", -0.3)]),
        ("shield", say("独立检查", "Check"), [(blue, "check1", "fail", 0), (red, "fail", "back", 0.3), (blue, "check2", "passed", 0), (green, "passed", "commit", 0)]),
        ("commit", say("提交", "Commit"), [(green, "commit", "wait", -0.2)]),
        ("moon", say("等 CI", "Wait for CI"), [(sun, "wait", "wake", 0), (green, "wake", "done", 0)]),
        ("note", say("回执", "Receipt"), [(green, "done", "", 0)]),
    ]
    icon_y, name_y, line_y = (30, 60, 90) if phone else (32, 64, 98)
    for i, (icon, name, lights) in enumerate(stations):
        x, y = spots[i]
        body = S.card(x, y, w, h, 16) + "".join(S.lit(x, y, w, h, 16, color, T[a], T.get(b, GONE) + more) for color, a, b, more in lights)
        body += S.icon(icon, mid(i), y + icon_y, 21, c["ink"], 1.7) + S.text(mid(i), y + name_y, name, 15, 600, anchor="middle")
        S.add(S.g(body, opacity=None if i == 4 else asleep))
    for i, text, a, b, color, mono in (
        (0, say("修好登录白屏", "Fix the login"), T["told"], GONE, c["ink2"], False),
        (1, say("第 1 轮", "Round 1"), T["work1"], T["work2"] - 0.2, c["ink2"], False),
        (1, say("第 2 轮", "Round 2"), T["work2"], GONE, c["ink2"], False),
        (3, "3f9c1e2", T["commit"] + 0.1, GONE, c["ink2"], True),
        (4, say("睡着，0 token" if phone else "睡着等，0 token", "asleep, 0 tokens"), T["wait"] + 0.1, T["wake"] - 0.05, c["amber"], False),
        (4, say("通过，醒来", "passed, awake"), T["wake"] + 0.1, GONE, green, False),
        (5, say("做完了，等你看", "Done. Your turn"), T["done"] + 0.1, GONE, green, False),
    ):
        part = S.enter(S.text(0, 0, text, 13, 500, color, "middle", mono=mono), a, b, mid(i), spots[i][1] + line_y, by=(0, 8), out=0.2)
        S.add(part if i == 4 else S.g(part, opacity=asleep))
    # three checks, twice
    cy = spots[2][1] + line_y - 4
    for q in range(3):
        x = mid(2) + (q - 1) * 27
        marks = S.disc(x, cy, 9.5, c["chip"])
        for a, good, z in ((T["check1"], q < 2, T["check2"] - 0.1), (T["check2"], True, GONE)):
            marks += S.tick(x, cy, a + 0.22 + q * 0.26, z, green if good else red, 10, "check" if good else "cross")
        S.add(S.g(marks, opacity=asleep))
    S.add(S.ring(mid(2) + 27, cy, T["fail"] - 0.3, red, 18))
    # a bar runs while a round is under way
    for a, b in ((T["work1"], T["check1"] - 0.42), (T["work2"], T["check2"] - 0.42)):
        S.add(S.g(S.rect(0, 0, w - 52, 3, 1.5, c["chip"]), S.rect(0, 0, w - 52, 3, 1.5, blue, live=S.live(wide=[(a, 0.02), (b, 1, SOFT), (end, 0.02, HOLD)])), x=spots[1][0] + 26, y=spots[1][1] + line_y + 14, opacity=S.seen(a, b, 0.2, 0.3)))
    # slow rings around the moon while it sleeps
    moon = (mid(4), spots[4][1] + icon_y)
    for k in range(3):
        a = T["wait"] + 0.35 + k * 0.66
        S.add(S.g(S.disc(0, 0, 20, line=sun, lw=1.4), x=moon[0], y=moon[1], scale=[(a, 0.7), (a + 0.95, 1.35, OUT), (end, 0.7, HOLD)], opacity=[(a, 0, LIN), (a + 0.2, 0.7, SOFT), (a + 0.95, 0, SOFT)]))
    S.add(S.ring(*moon, T["wake"], green, 26), S.ring(mid(5), spots[5][1] + icon_y, T["done"], green, 26))
    return S
