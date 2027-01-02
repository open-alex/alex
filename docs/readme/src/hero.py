"""The things on your mind are drawn in, one after the other, until only the one you have to decide is left."""

import math
import random

from kit import DARK, HOLD, IO, LIN, OUT, PHONE, POP, SOFT, Scene

# The picture brings its own night, so it is the same on a light page.
NIGHT = {**DARK, "page": "#05070b", "raised": "#12161d", "card": "#0c1016", "line": "#2a313c", "ink": "#f6f8fb", "ink2": "#aab4c0", "ink3": "#7b8695"}
WARM, HOT, PALE = "#ff9d4d", "#ff6a3d", "#ffe3bd"
TILT, FLAT = -13, 0.30


def script(S: Scene) -> tuple[str, list[str], list[str], list[str]]:
    say = S.say
    head = say("关掉脑子里|那堆标签页。", "Close the tabs|in your head.").split("|")
    kind = say("开源 · 自托管 · 给 Claude Code 和 Codex 用", "Open source · Self-hosted · For Claude Code and Codex")
    sub = say("你的编程智能体，在你自己的机器上干活。|分拣、盯着、核对、记着，都归 Alex。|你只管拿主意。",
              "Your coding agents, on your own machines.|Alex sorts, watches, checks and remembers.|You decide.").split("|")
    mind = [say(*two) for two in (
        ("是不是又卡住了？", "Is it stuck again?"), ("CI 过了没？", "Is CI green yet?"), ("昨晚备份跑了吗？", "Did the backup run?"),
        ("真的修好了？", "Is it really fixed?"), ("额度又用完了", "Out of quota again"), ("在哪台机器上来着？", "Which machine was it?"),
        ("又要从头讲一遍", "Explain it all again"), ("那个分支合了没？", "Was that merged?"), ("这话我在哪说过？", "Where did I say that?"),
        ("证书该续了", "Renew the certificate"), ("我刚才做到哪了？", "What was I doing?"))]
    return kind, head, sub, mind


def streaks(seed: int, inner: float, outer: float, count: int, long: tuple[float, float]) -> list[tuple[str, str, float, float]]:
    """Short arcs on circles, as (path, colour, width, opacity). Hot and bright close in, pale and thin far out."""
    rnd, out = random.Random(seed), []
    for _ in range(count):
        u = rnd.random() ** 1.5
        r, a, span = inner + (outer - inner) * u, rnd.random() * math.tau, rnd.uniform(*long) * (1.25 - 0.7 * u)
        x0, y0, x1, y1 = r * math.cos(a), r * math.sin(a), r * math.cos(a + span), r * math.sin(a + span)
        color = PALE if u < 0.13 else WARM if u < 0.42 else HOT if u < 0.66 else "#8f7bff" if u < 0.84 else "#339cff"
        out.append((f"M{x0:.1f} {y0:.1f}A{r:.1f} {r:.1f} 0 0 1 {x1:.1f} {y1:.1f}", color, rnd.uniform(1.0, 2.9) * (1.15 - 0.5 * u), rnd.uniform(0.3, 0.95) * (1 - 0.55 * u)))
    return out


def disc(S: Scene, x: float, y: float, k: float) -> None:
    """The disc of light around Alex. Its near half passes in front."""
    c, end = S.c, S.dur
    layers = [(1, 78, 150, 60, (0.25, 1.1), 4), (2, 84, 200, 62, (0.15, 0.8), 3), (3, 120, 268, 70, (0.06, 0.4), 2)]
    near = back = ""
    for seed, a, b, count, long, turns in layers:
        arcs = "".join(f'<path d="{d}" stroke="{color}" stroke-width="{w:.1f}" opacity="{o:.2f}"/>' for d, color, w, o in streaks(seed, a, b, count, long))
        S.defs[f"ring{seed}"] = f'<g id="ring{seed}" fill="none" stroke-linecap="round">{arcs}</g>'
        part = S.g(f'<use href="#ring{seed}"/>', turn=[(0, 0, LIN), (end, 360 * turns, LIN)])
        near, back = near + part, back + part
    S.seams[:] = [s for s in S.seams if not s.startswith("turn")]  # whole turns do close
    S.defs["near"] = '<clipPath id="near"><rect x="-300" y="0" width="600" height="300"/></clipPath>'
    S.defs["haze"] = (f'<radialGradient id="haze"><stop offset=".2" stop-color="{PALE}" stop-opacity=".6"/><stop offset=".38" stop-color="{WARM}" stop-opacity=".36"/>'
                      f'<stop offset=".62" stop-color="{HOT}" stop-opacity=".12"/><stop offset="1" stop-color="#6f55f2" stop-opacity="0"/></radialGradient>')
    S.defs["veil"] = '<linearGradient id="veil" gradientUnits="userSpaceOnUse" x1="0" y1="0" x2="0" y2="262"><stop offset=".22" stop-color="#000"/><stop offset=".5" stop-color="#fff"/></linearGradient><mask id="front" maskUnits="userSpaceOnUse" x="-262" y="0" width="524" height="262"><rect x="-262" width="524" height="262" fill="url(#veil)"/></mask>'
    S.defs["halo"] = f'<linearGradient id="halo" x1="0" y1="0" x2="1" y2="1"><stop stop-color="{PALE}"/><stop offset=".5" stop-color="{WARM}"/><stop offset="1" stop-color="{HOT}"/></linearGradient>'
    plane = f'transform="rotate({TILT}) scale(1 {FLAT})"'
    haze = '<circle r="262" fill="url(#haze)"/>'
    beat = [(0, 1, LIN), (end * 0.25, 1.05, IO), (end * 0.5, 1, IO), (end * 0.75, 1.05, IO), (end, 1, IO)]
    halo = "".join(f'<circle r="{r}" fill="none" stroke="url(#halo)" stroke-width="{w}" opacity="{o}"/>' for r, w, o in ((66, 26, 0.07), (64, 13, 0.16), (62.5, 5, 0.5), (61.5, 1.6, 1)))
    S.add(f'<g transform="translate({x:g} {y:g}) scale({k:g})">', S.glow("far", 0, 0, 330, 250, HOT, 0.16), S.glow("cold", 0, 0, 400, 300, "#339cff", 0.10),
          f"<g {plane}>{haze}{back}</g>", S.g(halo, scale=beat), S.rect(-60, -60, 120, 120, 60, "#020305"),
          f'<g {plane}><g mask="url(#front)" opacity=".55">{haze}</g><g clip-path="url(#near)">{near}</g></g>')
    m = 54 / 24
    S.add(f'<path d="M12 3.6 19.4 20h-3.5l-1.55-3.6H9.65L8.1 20H4.6L12 3.6Zm0 6.05L10.75 13.6h2.5L12 9.65Z" fill="#fff" transform="translate({-12 * m:g} {-12 * m - 10:g}) scale({m:g})"/>', "</g>")


def stars(S: Scene, w: float, h: float, count: int) -> None:
    rnd, groups = random.Random(7), ["", "", ""]
    for i in range(count):
        groups[i % 3] += f"M{rnd.uniform(8, w - 8):.0f} {rnd.uniform(8, h - 8):.0f}h0"
    for i, d in enumerate(groups):
        S.add(S.path(d, "#dfe8f5", (1.1, 1.5, 2.0)[i], cap="round", live=S.live(opacity=[(0, 0.35, LIN), (S.dur * (0.3 + 0.2 * i), 0.75 - 0.15 * i, IO), (S.dur, 0.35, IO)])))


def thought(S: Scene, label: str, size: float) -> tuple[str, float]:
    w, h = S.wide(label, size) + size * 1.9, size * 2.15
    return S.rect(-w / 2, -h / 2, w, h, h / 2, "#14181f", "#4a3a31", alpha=0.94) + S.disc(-w / 2 + size * 0.85, 0, 2.6, WARM) + S.text(-w / 2 + size * 1.35, size * 0.35, label, size, 500, S.c["ink"]), w


def fall(S: Scene, x: float, y: float, cx: float, cy: float, k: float, leave: float, land: float, wall: float) -> tuple[list, list, list]:
    """From where it floats into the middle, faster the closer it gets, round and round in the plane of the disc."""
    t0 = math.radians(TILT)
    dx, dy = x - cx, y - cy
    u, v = dx * math.cos(t0) + dy * math.sin(t0), (-dx * math.sin(t0) + dy * math.cos(t0)) / FLAT
    r, a = math.hypot(u, v), math.atan2(v, u)
    lift = max(1.0, r / (205 * k))  # what floats far above the plane sinks into it first
    move, size, show, steps = [(0, (x, y), LIN)], [(0, 1, LIN)], [], 15
    sway = [(leave * 0.5, (x + 5 * math.cos(a), y - 7), IO), (leave, (x, y), IO)]
    move += sway
    for i in range(1, steps + 1):
        s = i / steps
        q = 1 - s ** 1.7
        rr, aa = r * q / (1 + (lift - 1) * min(1, s * 2.2)) + 64 * k * s, a + 3.9 * s ** 1.5
        uu, vv = rr * math.cos(aa), rr * math.sin(aa) * FLAT
        t = leave + (land - leave) * s
        # it does not swing out over the words
        move.append((t, (max(wall, cx + uu * math.cos(t0) - vv * math.sin(t0)), cy + uu * math.sin(t0) + vv * math.cos(t0)), LIN))
        size.append((t, max(0.1, 1 - 0.9 * s ** 1.25), LIN))
    show = [(0, 1, LIN), (land - 0.45, 1, LIN), (land - 0.05, 0, LIN)]
    return move, size, show


def hero(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "Alex：关掉脑子里那堆标签页。动画：十一件惦记的事，比如 CI 过了没、是不是又卡住了，一件接一件被吸进 Alex，最后只剩一件要你拿主意的事：用 CSV 还是 Excel。",
        "en": "Alex. Close the tabs in your head. Animation: eleven things on your mind, such as whether CI is green or whether an agent is stuck, are drawn into Alex one after the other. Only the one you have to decide is left: CSV or Excel.",
    }[lang]
    S = Scene(PHONE, 664, 16, NIGHT, lang, 3.6, says) if phone else Scene(960, 520, 16, NIGHT, lang, 3.6, says)
    c, end, w, h = S.c, S.dur, S.w, S.h
    kind, head, sub, mind = script(S)
    frame = S.clip("frame", 0, 0, w, h, 20)
    S.add(f"<g {frame}>", S.rect(0, 0, w, h, 0, c["page"]))
    stars(S, w, h, 60 if phone else 130)
    if phone:
        cx, cy, k, size = w / 2, 416, 0.66, 13
        places = [(92, 274), (292, 286), (84, 320), (268, 330), (300, 374), (80, 376), (78, 476), (304, 464), (112, 520), (276, 510), (190, 554)]
        tx, ty, big, small, step = w / 2, 120, 44, 14.5, 21
        anchor = "middle"
    else:
        cx, cy, k, size = 690, 262, 0.98, 14.5
        places = [(556, 62), (742, 40), (862, 92), (540, 126), (704, 104), (850, 160), (528, 378), (862, 362), (566, 436), (836, 424), (708, 474)]
        tx, ty, big, small, step = 52, 212, 54, 17, 26
        anchor = "start"
    disc(S, cx, cy, k)

    # what you carry, and how it empties
    first, gap, long = 1.5, 0.52, 1.75
    lands = [first + i * gap + long for i in range(len(mind))]
    left_at, back_at = lands[-1], 13.9
    for i, (label, (x, y), land) in enumerate(zip(mind, places, lands)):
        part, wide = thought(S, label, size)
        move, scale, show = fall(S, x, y, cx, cy, k, land - long, land, wide / 2 if phone else 424 + wide / 2)
        home = back_at + 0.1 + i * 0.07
        move += [(home, (x, y + 10), HOLD), (home + 0.6, (x, y), OUT)]
        scale += [(home, 1, HOLD)]
        show += [(home, 0, LIN), (home + 0.45, 1, SOFT)]
        S.add(S.g(part, move=move, scale=scale, opacity=show))
        S.add(S.g(S.disc(0, 0, 62 * k, line=PALE, lw=2), x=cx, y=cy, scale=[(land - 0.05, 0.98), (land + 0.55, 1.32, OUT), (end, 0.98, HOLD)], opacity=[(land - 0.05, 0, LIN), (land, 0.75, LIN), (land + 0.55, 0, SOFT)]))

    # the one that is yours
    card_at, tap = left_at + 0.35, 11.0
    cw, ch = (316, 134) if phone else (336, 138)
    x, y = cx - cw / 2, cy + (62 if phone else 90)
    ask = S.say("账单导出默认用哪种格式？", "Which format should the export use?")
    bw = (cw - 44) / 2
    options = [("CSV", S.say("推荐", "recommended")), ("Excel", "")]
    body = S.rect(0, 0, cw, ch, 18, "#10151d", "#3b4758") + S.disc(24, 25, 3.5, c["blue"]) + S.text(36, 29.6, S.say("只有这件要你定", "Only this one is yours"), 13, 600, c["blue"])
    body += S.text(20, 57, ask, 15.5, 600)
    for i, (name, tag) in enumerate(options):
        bx = 18 + i * (bw + 8)
        body += S.rect(bx, 76, bw, 42, 11, "#1b222c", "#333e4c")
        if i == 0:
            body += S.g(S.rect(bx, 76, bw, 42, 11, c["blue"]), opacity=[(0, 0, LIN), (tap, 0, LIN), (tap + 0.18, 1, SOFT), (back_at, 1, LIN), (back_at + 0.3, 0, SOFT)])
        wide = S.wide(name, 15, 600) + (S.wide(tag, 12.5) + 8 if tag else 0)
        body += S.text(bx + (bw - wide) / 2, 102.4, name, 15, 600) + (S.text(bx + (bw + wide) / 2, 102, tag, 12.5, 500, "#c8d6e8", "end") if tag else "")
    S.add(S.g(S.g(body, x=-cw / 2, y=-ch / 2), x=x + cw / 2, y=y + ch / 2, move=[(card_at, (0, -46)), (card_at + 0.7, (0, 0), OUT), (end, (0, -46), HOLD)],
              scale=[(card_at, 0.55), (card_at + 0.7, 1, OUT), (end, 0.55, HOLD)], opacity=S.seen(card_at, back_at - 0.2, 0.3, 0.3)))
    S.add(S.ring(x + 18 + bw / 2, y + 97, tap, "#ffffff", 20))

    # the words
    if phone:
        S.add(S.tile(w / 2 - 34, 30, 26), S.text(w / 2 - 14, 37.5, "Alex", 21, 700, track=-0.02), S.text(w / 2, 68, kind, 12.5, 600, "#93a0af", "middle"))
    else:
        S.add(S.tile(tx + 16, 92, 32), S.text(tx + 42, 101, "Alex", 25, 700, track=-0.02), S.text(tx, 144, kind, 14, 600, "#93a0af"))
    for i, line in enumerate(head):
        S.add(S.text(tx, ty + i * big * 1.1, line, big, 700, anchor=anchor, track=-0.035 if lang == "en" else 0))
    y0 = ty + big * 1.1 + (34 if phone else 44)
    for i, line in enumerate(sub):
        last = i == len(sub) - 1
        S.add(S.text(tx, y0 + i * step, line, small, 600 if last else 500, c["ink"] if last else c["ink2"], anchor))

    # how many are still on your mind
    row = h - 28 if phone else y0 + step * len(sub) + 34
    label = S.say("还惦记着", "On your mind")
    gap_x, dots = 13, len(mind) + 1
    full = S.wide(label, 14) + 16 + dots * gap_x + 30
    sx = w / 2 - full / 2 if phone else tx
    S.add(S.text(sx, row + 5, label, 14, 500, c["ink3"]))
    px = sx + S.wide(label, 14) + 20
    for i in range(dots):
        S.add(S.disc(px + i * gap_x, row, 3.6, "#2b323d"))
        if i == 0:
            S.add(S.disc(px, row, 3.6, WARM, live=S.live(fill=[(0, WARM, LIN), (left_at, WARM, LIN), (left_at + 0.3, c["blue"], LIN), (tap, c["blue"], LIN), (tap + 0.3, "#2b323d", LIN), (back_at + 0.3, "#2b323d", LIN), (back_at + 0.6, WARM, LIN)])))
        else:
            go = lands[dots - 1 - i]
            S.add(S.disc(px + i * gap_x, row, 3.6, WARM, live=S.live(opacity=[(0, 1, LIN), (go - 0.1, 1, LIN), (go + 0.15, 0, LIN), (back_at + 0.2 + i * 0.05, 0, LIN), (back_at + 0.5 + i * 0.05, 1, LIN)])))
    nx, counts = px + dots * gap_x + 4, [(0.0, dots)] + [(land, dots - 1 - i) for i, land in enumerate(lands)] + [(tap + 0.1, 0), (back_at + 0.5, dots)]
    shown: dict[int, list] = {}
    for (t, v), until in zip(counts, [t for t, _ in counts[1:]] + [end]):
        shown.setdefault(v, []).append((t, until))
    for v, spans in shown.items():
        keys = [(0, 1 if spans[0][0] == 0 else 0, LIN)]
        for a, b in spans:
            keys += ([(a, 1, HOLD)] if a else []) + ([(b, 0, HOLD)] if b < end else [])
        S.add(S.text(nx, row + 5.6, str(v), 16, 700, c["blue"] if v == 1 else c["green"] if v == 0 else c["ink"], live=S.live(opacity=keys)))
    S.add("</g>", S.rect(0.5, 0.5, w - 1, h - 1, 20, line="#1d232c"))
    return S
