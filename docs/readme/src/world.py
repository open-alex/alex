"""The world all pictures share with the website: a light sky, the dark ground with your machines in it, and the mark of Alex standing on it.

Work falls as balls. Each rolls into a machine, and the blue one is yours to decide.
"""

import math
import random

from kit import HOLD, LIGHT, LIN, MARK, OUT, SOFT, Scene

SKY = {**LIGHT, "name": "sky", "page": "#f3f5f7", "ink": "#10151e", "ink2": "#47505e", "ink3": "#5b6472", "line": "#d3dae2", "chip": "#e2e7ed", "blue": "#339cff"}
INK, PAPER, DIM, SEAT, GOOD, BAD = "#10151e", "#f3f5f7", "#a9b3c0", "#333e4d", "#5fd693", "#ff8f83"
CORNERS = [(25.9, 9), (37.3, 9), (49.1, 35.2), (37, 35.2), (31.4, 22.8), (17.1, 55.5), (5.2, 55.5)]
BLUE, DOT = "#339cff", (52, 48.7, 7.6)


def machines(S: Scene) -> list[tuple[str, str, int, set]]:
    say = S.say
    return [(say("公司 MacBook", "Work Mac"), say("12 核 · 36 GB", "12 cores"), 6, {"corp", "display"}), ("Mac mini", say("10 核 · 16 GB", "10 cores"), 4, {"display"}),
            (say("迷你主机", "Mini PC"), say("4 核 · 16 GB", "4 cores"), 2, {"always"}), (say("旧笔记本", "Old laptop"), say("4 核 · 8 GB", "4 cores"), 2, set()), (say("云主机", "Cloud VM"), say("2 核 · 4 GB", "2 cores"), 1, {"always"})]


def stand(S: Scene, x: float, floor: float, k: float) -> str:
    """The mark without its point, its left foot at x on the ground."""
    return f'<path transform="translate({x - 5.2 * k:.2f} {floor - 56.3 * k:.2f}) scale({k:.4f})" d="{MARK}" fill="{INK}" stroke="{INK}" stroke-width="1.6" stroke-linejoin="round"/>'


def ball(S: Scene, r: float, label: str = "", look: int = 0) -> str:
    fill, ink = ((INK, "#ffffff"), ("#c9d1da", INK), ("#ffffff", INK), (BLUE, "#07182b"))[look]
    out = S.disc(0, 0, r, fill, "#c3ccd6" if look == 2 else None, 1.2)
    if label:
        size = min(r * 0.6, r * 1.68 / max(1.9, S.wide(label, 1, 700)))
        out += S.text(0, size * 0.36, label, size, 700, ink, "middle")
    return out


def thin(points: list[tuple], slack: float) -> list[tuple]:
    """Leaves out the samples that a straight line between the others gives anyway. A point is a time and values."""
    if len(points) < 3:
        return points
    (t0, *a), (t1, *b) = points[0], points[-1]
    far, at = 0.0, 0
    for i, (t, *v) in enumerate(points[1:-1], 1):
        u = (t - t0) / ((t1 - t0) or 1)
        d = math.dist(v, [p + (q - p) * u for p, q in zip(a, b)])
        if d > far:
            far, at = d, i
    return points if far <= slack and len(points) < 3 else [points[0], points[-1]] if far <= slack else thin(points[: at + 1], slack)[:-1] + thin(points[at:], slack)


class Fall:
    """The same small piece of physics as on the website, worked out once and kept as keyframes."""

    def __init__(self, x: float, floor: float, k: float, doors: list[tuple[float, float]], top: float, seed: int, pull: float = 1500):
        self.k, self.floor, self.doors, self.top, self.pull = k, floor, doors, top, pull
        self.X, self.Y = x - 5.2 * k, floor - 56.3 * k
        p = [self.at(*c) for c in CORNERS]
        self.sides = list(zip(p, p[1:] + p[:1]))
        self.rnd, self.balls, self.time, self.goal = random.Random(seed), [], 0.0, self.at(*DOT[:2])

    def at(self, x: float, y: float) -> tuple[float, float]:
        return self.X + x * self.k, self.Y + y * self.k

    def drop(self, r: float, door: int, blue: bool = False, **more) -> dict:
        x = self.at(33.4 if blue else self.rnd.uniform(18, 27), 0)[0]
        b = dict(x=x, y=self.top - r - 2, vx=0 if blue else self.rnd.uniform(-60, -20), vy=0.0, r=r, a=self.rnd.uniform(-20, 20), door=door, blue=blue, mode="fall", wait=0.0, into=False, back=False, path=[], gone=None, **more)
        self.balls.append(b)
        return b

    def hit(self, b: dict, bounce: float) -> None:
        for (x1, y1), (x2, y2) in self.sides:
            dx, dy = x2 - x1, y2 - y1
            u = max(0, min(1, ((b["x"] - x1) * dx + (b["y"] - y1) * dy) / (dx * dx + dy * dy)))
            nx, ny = b["x"] - x1 - dx * u, b["y"] - y1 - dy * u
            d, reach = math.hypot(nx, ny), b["r"] + 0.8 * self.k
            if d >= reach or not d:
                continue
            ux, uy = nx / d, ny / d
            b["x"], b["y"] = x1 + dx * u + ux * reach, y1 + dy * u + uy * reach
            if (v := b["vx"] * ux + b["vy"] * uy) < 0:
                b["vx"] -= (1 + bounce) * v * ux
                b["vy"] -= (1 + bounce) * v * uy
            b["top"] = uy < -0.9

    def step(self, dt: float) -> None:
        here = [b for b in self.balls if b["gone"] is None]
        for b in here:
            b["top"] = False
            if b["blue"]:
                self.roll(b, dt)
                continue
            door, half = self.doors[b["door"]]
            r, ground = b["r"], self.floor - b["r"]
            if b["y"] > ground - 60:
                b["vx"] = max(b["vx"], -250)
            b["vy"] += self.pull * dt
            b["x"] += b["vx"] * dt
            b["y"] += b["vy"] * dt
            if not b["into"]:
                self.hit(b, 0.26)
            if b["top"] and b["vx"] > -140:
                b["vx"] -= 1300 * dt
            if b["into"]:
                room = max(0, half - r)
                b["x"] = max(door - room, min(door + room, b["x"]))
                if b["y"] > self.floor + r + 4:
                    b["gone"] = self.time
            elif b["x"] < r:
                b["x"], b["vx"] = r, abs(b["vx"]) * 0.3
            elif b["y"] > ground - 4 and abs(b["x"] - door) < max(half - r * 0.55, 3):
                b["into"], b["vx"] = True, b["vx"] * 0.25
            elif b["y"] > ground:
                b["y"], b["vy"] = ground, b["vy"] * -0.28 if b["vy"] > 0 else b["vy"]
                b["back"] = b["x"] < door - half * 0.6
                b["vx"] += ((140 if b["back"] else -170) - b["vx"]) * min(1, 2.6 * dt)
            b["a"] += math.degrees(b["vx"] / r * dt)
        for i, p in enumerate(here):
            for q in here[i + 1:]:
                if p["into"] or q["into"] or p["back"] or q["back"] or p["gone"] or q["gone"]:
                    continue
                dx, dy, r = q["x"] - p["x"], q["y"] - p["y"], p["r"] + q["r"]
                d = math.hypot(dx, dy)
                if d >= r or not d:
                    continue
                ux, uy, mp, mq = dx / d, dy / d, 1e9 if p["blue"] else p["r"] ** 2, 1e9 if q["blue"] else q["r"] ** 2
                s = mp + mq
                for b, sign, other in ((p, -1, mq), (q, 1, mp)):
                    b["x"] += sign * ux * (r - d) * other / s
                    b["y"] += sign * uy * (r - d) * other / s
                v = (q["vx"] - p["vx"]) * ux + (q["vy"] - p["vy"]) * uy
                if v < 0:
                    for b, sign, other in ((p, 1, mq), (q, -1, mp)):
                        b["vx"] += sign * 1.2 * v * other / s * ux
                        b["vy"] += sign * 1.2 * v * other / s * uy

    def roll(self, b: dict, dt: float) -> None:
        if b["mode"] == "rest":
            return
        ground = self.floor - b["r"]
        b["vy"] += self.pull * dt
        b["x"] += b["vx"] * dt
        b["y"] += b["vy"] * dt
        if b["mode"] != "go":
            self.hit(b, 0.28)
        if b["top"]:
            b["wait"] += dt
            if b["wait"] > 0.3 and b["vx"] < 110:
                b["vx"] += 480 * dt
        if b["y"] > ground:
            b["y"] = ground
            if b["vy"] > 0:
                b["vy"] *= -0.34 if b["vy"] > 90 else 0
            if b["mode"] == "go":
                b["vx"] += (430 - b["vx"]) * 3 * dt
            else:
                b["mode"] = "roll"
        if b["mode"] == "roll":
            b["vx"] += (-(b["x"] - self.goal[0]) * 34 - b["vx"] * 10.5) * dt
            if abs(b["x"] - self.goal[0]) < 0.5 and abs(b["vx"]) < 4 and abs(b["vy"]) < 25:
                b.update(x=self.goal[0], y=self.goal[1], vx=0, vy=0, mode="rest", rested=self.time)

    def run(self, until: float, each=lambda t: None, rate: int = 20) -> None:
        sub = 12
        while self.time < until - 1e-9:
            each(self.time)
            for b in self.balls:
                if b["gone"] is None:
                    b["path"].append((self.time, b["x"], b["y"], b["a"]))
            for _ in range(sub):
                self.step(1 / rate / sub)
            self.time += 1 / rate

    def draw(self, S: Scene, b: dict, part: str, end: float) -> str:
        """The ball with its way as keyframes. Before and after it is out of sight."""
        path = b["path"] + ([(b["gone"], b["x"], b["y"], b["a"])] if b["gone"] and b["gone"] > b["path"][-1][0] else [])
        move = [(t, (round(x, 1), round(y, 1)), LIN) for t, x, y in thin([p[:3] for p in path], 0.7)]
        first, last = move[0], move[-1]
        move = [(0, first[1], HOLD)] * (first[0] > 0) + move + [(end, first[1], HOLD)]
        show = [(0, 0, LIN), (first[0], 1, HOLD), (min(last[0], end - 0.01), 0, HOLD)] if first[0] > 0 else None
        turn = None
        if not b["blue"] and "label" in b and b["label"]:
            turn = [(t, round(a), LIN) for t, a in thin([(p[0], p[3]) for p in path], 5)]
            turn = [(0, turn[0][1], HOLD)] * (turn[0][0] > 0) + turn + [(end, turn[0][1], HOLD)]
        return S.g(part, move=move, opacity=show, turn=turn)


def ground(S: Scene, floor: float, doors=(), opened=()) -> str:
    """The ground, with a door over each machine that opens while something falls in."""
    out = S.rect(0, floor, S.w, S.h - floor, 0, INK)
    for (x, half), times in zip(doors, opened):
        hole = f'<path d="M{x - half:.1f} {floor - 0.6:.1f}l{half * 0.3:.1f} 11h{half * 1.4:.1f}l{half * 0.3:.1f}-11z" fill="{PAPER}"/>'
        keys = []
        for a, b in times:
            keys += [(a, 0, LIN), (a + 0.12, 1, OUT), (b, 1, LIN), (b + 0.2, 0, SOFT)]
        if keys:
            out += S.g(hole, x=0, y=0, opacity=keys)
    return out


def merge(times: list[tuple[float, float]], gap: float = 0.36, end: float = 99) -> list[tuple[float, float]]:
    out: list[tuple[float, float]] = []
    for a, b in sorted(times):
        a, b = max(0.0, a), min(b, end - 0.25)
        if out and a <= out[-1][1] + gap:
            out[-1] = (out[-1][0], max(out[-1][1], b))
        elif b > a:
            out.append((a, b))
    return out
