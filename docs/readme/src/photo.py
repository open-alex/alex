"""The four pictures of the README that stand on photographs: the renders of studio.py, with words on them that move in step."""

import base64
import io
from functools import lru_cache
from pathlib import Path

from PIL import Image

from kit import HOLD, LIN, PHONE, SOFT, Scene, n

SHOTS = Path(__file__).resolve().parents[3] / "site/assets/shots"
TONES = {
    "dark": dict(page="#10141a", ink="#f4f5f7", soft="#b9bec7", dim="#959ba5", line="#2c2f35", blue="#5aa5ff", slot="#40444c", no="#ff8a7d", ok="#58cf95"),
    "light": dict(page="#f2f4f7", ink="#101114", soft="#4f555e", dim="#6b727c", line="#d9dde3", blue="#0a62d8", slot="#ccd1d8", no="#b3372c", ok="#14734a"),
}


@lru_cache(maxsize=None)
def data(view: str, mode: str, lang: str, state: str, wide: int, box: tuple) -> str:
    picture = Image.open(SHOTS / ("-".join(filter(None, (view, mode, lang, state))) + ".avif")).convert("RGB")
    w, h = picture.size
    picture = picture.crop((round(box[0] * w), round(box[1] * h), round(box[2] * w), round(box[3] * h)))
    picture = picture.resize((wide, round(wide * picture.height / picture.width)), Image.LANCZOS)
    out = io.BytesIO()
    picture.save(out, "WEBP", quality=88, method=6)
    return base64.b64encode(out.getvalue()).decode()


class Photo(Scene):
    def __init__(self, w, h, dur, theme, lang, poster, says):
        super().__init__(w, h, dur, {**theme, **TONES[theme["name"]]}, lang, poster, says)
        self.mode = theme["name"]
        self.add(f'<g {self.clip("frame", 0, 0, w, h, 14)}>', self.rect(0, 0, w, h, 0, self.c["page"]))

    def shot(self, x, y, w, view, state, lang="", box=(0, 0, 1, 1), fine=2.0, mask=None) -> str:
        size = Image.open(SHOTS / ("-".join(filter(None, (view, self.mode, lang, state))) + ".avif")).size
        h = w * (box[3] - box[1]) * size[1] / ((box[2] - box[0]) * size[0])
        held = f' mask="url(#{mask})"' if mask else ""
        return f'<image x="{n(x)}" y="{n(y)}" width="{n(w)}" height="{n(h)}"{held} href="data:image/webp;base64,{data(view, self.mode, lang, state, round(w * fine), box)}"/>'

    def fade(self, name, x, y, w, h, *stops, across=False) -> str:
        """A mask that lets a picture run out into the page."""
        to = 'x2="1" y2="0"' if across else 'x2="0" y2="1"'
        marks = "".join(f'<stop offset="{n(at)}" stop-color="#fff" stop-opacity="{n(v)}"/>' for at, v in stops)
        self.defs[name] = f'<linearGradient id="{name}-g" x1="0" y1="0" {to}>{marks}</linearGradient><mask id="{name}"><rect x="{n(x)}" y="{n(y)}" width="{n(w)}" height="{n(h)}" fill="url(#{name}-g)"/></mask>'
        return name

    def veil(self, name, x, y, w, h, top, bottom) -> str:
        """The colour of the page over a picture, from one strength to another."""
        self.defs[name] = f'<linearGradient id="{name}" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="{self.c["page"]}" stop-opacity="{n(top)}"/><stop offset="1" stop-color="{self.c["page"]}" stop-opacity="{n(bottom)}"/></linearGradient>'
        return self.rect(x, y, w, h, 0, f"url(#{name})")

    def done(self) -> "Photo":
        self.add("</g>")
        return self


def hero(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "Alex：事情交给它，主意留给你。Alex 把你所有的电脑，连成一朵个人智云。画面：MacBook、Mac mini、迷你主机、旧笔记本和云主机围着 Alex 的标志。登录白屏交给最闲的 Mac mini，公司报表交给连着公司网络的 MacBook，夜里的备份交给旧笔记本，它们依次亮起。最后亮的是标志上的蓝色圆球：Alex 只回来问你一句，CSV 还是 Excel？",
        "en": "Alex. Hand it over. You decide. Alex turns all your computers into one personal cloud. A MacBook, a Mac mini, a mini PC, an old laptop and a cloud machine stand around the mark of Alex. The blank login page goes to the Mac mini, the least busy right now, the company report to the MacBook on the company network, the nightly backup to the old laptop, and each lights up in turn. Last is the blue ball of the mark: Alex comes back with one question, CSV or Excel?",
    }[lang]
    EACH = 3.6
    END = 4 * EACH
    S = Photo(PHONE, 560, END, theme, lang, 2.0, says) if phone else Photo(960, 560, END, theme, lang, 2.0, says)
    c, say, w, h = S.c, S.say, S.w, S.h
    acts = [  # who, what is said, and what Alex does with it
        ("mini", say("你说「登录页偶尔白屏，修一下」", "You: “The login page is blank sometimes, fix it”"), say("Alex 把它交给 ", "Alex gives it to the "), "Mac mini", say("，眼下它最闲。", ", the least busy right now.")),
        ("mac", say("你说「公司报表加一列毛利」", "You: “Add a margin column to the company report”"), say("Alex 把它交给", "Alex gives it to the "), say("公司 MacBook", "work MacBook"), say("，只有它连着公司网络。", ", the only one on the company network.")),
        ("old", say("你说「每晚三点备份一次」", "You: “Back up every night at three”"), say("Alex 把它交给", "Alex gives it to the "), say("旧笔记本", "old laptop"), say("，反正它一直闲着。", ", which sits idle anyway.")),
        ("orb", say("你说「把账单导出做完」", "You: “Finish the invoice export”"), say("Alex 只回来问你一句：", "Alex comes back with one question: "), say("CSV，还是 Excel？", "CSV or Excel?"), ""),
    ]
    view, x, y, size, end = ("tall", -4, 82, PHONE + 8, 525) if phone else ("wide", 0, -66, 960, 534)  # the last: where the picture ends
    look = dict(lang=lang, fine=2.4, box=(0, 0, 1, 1) if phone else (1 / 6, 960 / 3136, 5 / 6, 2880 / 3136))  # of the large picture only the part where things stand
    S.add(S.shot(x, y, size, view, "none", **look))
    for i, (state, *_) in enumerate(acts):
        a, b = i * EACH + 0.1, (i + 1) * EACH
        keys = [(a, 0, LIN), (a + 0.9, 1, SOFT), (b, 1, LIN), (b + 0.85, 0, SOFT)] if i < 3 else [(a, 0, LIN), (a + 0.9, 1, SOFT), (END - 0.9, 1, LIN), (END, 0, SOFT)]
        S.add(S.g(S.shot(x, y, size, view, state, **look), opacity=keys))
    S.add(S.veil("top", 0, 80 if phone else -2, w, 110, 1, 0), S.veil("low", 0, end - 110, w, 110.5, 0, 1))
    mid = w / 2
    if phone:
        for i, line in enumerate(say("事情交给它，|主意留给你。", "Hand it over.|You decide.").split("|")):
            S.add(S.text(mid, 62 + i * 50, line, 41 if S.zh else 43, 600, c["ink"], "middle", track=0 if S.zh else -0.035))
        for i, line in enumerate(say("Alex 把你所有的电脑，连成一朵个人智云。", "Alex turns all your computers|into one personal cloud.").split("|")):
            S.add(S.text(mid, 146 + i * 22, line, 15.5, 400, c["soft"], "middle"))
    else:
        S.add(S.text(mid, 96, say("事情交给它，主意留给你。", "Hand it over. You decide."), 56, 600, c["ink"], "middle", track=0 if S.zh else -0.035))
        S.add(S.text(mid, 138, say("Alex 把你所有的电脑，连成一朵个人智云。", "Alex turns all your computers into one personal cloud."), 18, 400, c["soft"], "middle"))
    for i, (_, job, *parts) in enumerate(acts):
        words = S.text(0, 0, job, 13 if phone else 14.5, 400, c["soft"], "middle")
        lines = [parts] if not phone or S.zh or not parts[2] else [[parts[0], parts[1], ","], parts[2:]]  # the English does not fit on one line of a phone
        size = 13 if phone else 16
        for k, line in enumerate(lines):
            line = [(text.lstrip(", ") if k else text, 600 if text is parts[1] else 400) for text in line if text]
            x0 = -sum(S.wide(text, size, weight) for text, weight in line) / 2
            for text, weight in line:
                words += S.text(x0, (23 if phone else 27) + k * 19, text, size, weight, c["ink"])
                x0 += S.wide(text, size, weight)
        S.add(S.g(words, x=mid, y=h - (58 if phone else 46), opacity=[(i * EACH + 0.35, 0, LIN), (i * EACH + 0.9, 1, SOFT), ((i + 1) * EACH - 0.25, 1, LIN), (min((i + 1) * EACH + 0.15, END), 0, SOFT)]))
    return S.done()


def cloud(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "五台机器，三件活。修登录白屏哪台都行，给了最闲的 Mac mini。改公司报表要公司网络，只有公司 MacBook 连得上，给它。Mac mini 关机以后，升级依赖自己去了空着的迷你主机。",
        "en": "Five machines, three jobs. The blank login page can go anywhere and goes to the Mac mini, which is used least. The company report needs the company network, which only the work MacBook has. After the Mac mini is switched off, the upgrade goes to the mini PC, which is free.",
    }[lang]
    END, EACH = 15.0, 5.0
    S = Photo(PHONE, 620, END, theme, lang, 3.0, says) if phone else Photo(960, 420, END, theme, lang, 3.0, says)
    c, say, w = S.c, S.say, S.w
    fleet = [("mac", say("公司 MacBook", "Work MacBook"), 6), ("mini", "Mac mini", 4), ("pc", say("迷你主机", "Mini PC"), 2), ("old", say("旧笔记本", "Old laptop"), 2), ("cloud", say("云主机", "Cloud VM"), 1)]
    half, full, away = say("一半在用", "half in use"), say("满了", "full"), say("连不上公司", "not on it")
    jobs = [
        (say("登录页偶尔白屏，修一下", "Fix the blank login page"), say("哪台都行，去最闲的那台。", "Any machine will do. The one with most room gets it."), 1, [half, say("最闲，给它", "most room"), half, half, full], set()),
        (say("公司报表加一列毛利", "Add a margin to the work report"), say("要公司网络，只去连得上的那台。", "It needs the company network. Only one has it."), 0, [say("连得上，给它", "has it"), *[away] * 4], {1, 2, 3, 4}),
        (say("把依赖升一下", "Upgrade the dependencies"), say("Mac mini 关机了，不用你改派。", "The Mac mini is off. You need not reassign."), 2, [say("大半在用", "mostly used"), say("关机了", "switched off"), say("空着，给它", "free"), half, full], {1}),
    ]
    # the slots that are taken: machine, slot, from, until. What holds at the end holds at the start
    taken = [(0, s, 0, END) for s in range(3)] + [(0, 3, EACH + 2.0, END - 0.4), (1, 0, 0, 8.6), (1, 0, END - 0.3, END), (1, 1, 2.0, 9.3), (2, 0, 0, 7.2), (2, 0, 2 * EACH + 2.0, END), (3, 0, 0, END), (4, 0, 0, END)]
    off = (9.6, END - 0.6)
    for j, (title, need, *_) in enumerate(jobs):
        title, size = say(f"「{title}」", f"“{title}”"), 21 if phone else 31
        while S.wide(title, size, 600) > w - 28:
            size -= 0.5
        words = S.text(w / 2, 48 if phone else 66, title, size, 600, c["ink"], "middle", track=0 if S.zh else -0.02)
        words += S.text(w / 2, 76 if phone else 98, need, 13.5 if phone else 16.5, 400, c["soft"], "middle")
        S.add(S.enter(words, j * EACH + 0.05, (j + 1) * EACH - 0.3, by=(0, 6)))
    step = 104 if phone else 184
    for i, (view, name, seats) in enumerate(fleet):
        if phone:
            pw, px, py, tx, ty, side = 132, 8, 98 + i * step, 156, 98 + i * step + 46, "start"
        else:
            pw, px, tx = 208, 20 + i * step - 12, 20 + i * step + 92
            py, ty, side = 134, 316, "middle"
        ph = pw * 0.75
        ours = lang if view == "mac" else ""
        edge = 0.16 if view in ("mac", "old") else 0.32  # the small ones leave room for a longer way out of the light
        mask = S.fade(f"m{i}", px, py, pw, ph, (0, 0), (edge, 1), (1 - edge, 1), (1, 0), across=True)
        low = S.fade("low" + str(i), px, py, pw, ph, (0, 0), (0.2, 1), (0.74, 1), (0.99, 0))
        looks = S.shot(px, py, pw, view, "none", ours, fine=2.2, mask=mask)
        if i == 1:
            looks += S.g(S.shot(px, py, pw, view, "off", ours, fine=2.2, mask=mask), opacity=[(off[0], 0, LIN), (off[0] + 0.5, 1, SOFT), (off[1], 1, LIN), (END, 0, SOFT)])
        for j, job in enumerate(jobs):
            if job[2] == i:
                looks += S.g(S.shot(px, py, pw, view, view, ours, fine=2.2, mask=mask), opacity=S.seen(j * EACH + 1.8, (j + 1) * EACH - 0.5, 0.7, 0.45))
        keys = [(0, 1, LIN)]
        for j, job in enumerate(jobs):
            if i in job[4] and not (i == 1 and j == 2):
                keys += [(j * EACH + 0.8 + i * 0.1, 1, LIN), (j * EACH + 1.2 + i * 0.1, 0.4, SOFT), ((j + 1) * EACH - 0.5, 0.4, LIN), ((j + 1) * EACH - 0.15, 1, SOFT)]
        looks = f'<g mask="url(#{low})">{looks}</g>'
        S.add(S.g(looks, opacity=keys) if len(keys) > 1 else looks)
        S.add(S.text(tx, ty, name, 16.5 if phone else 17, 600, c["ink"], side))
        sw, gap = 15, 5
        sx, sy = (tx, ty + 11) if phone else (tx - (seats * sw + (seats - 1) * gap) / 2, ty + 14)
        for s in range(seats):
            S.add(S.rect(sx + s * (sw + gap), sy, sw, 4, 2, c["slot"]))
        for m, s, a, b in taken:
            if m == i:
                keys = [(a, 0, LIN), (a + 0.25, 1, SOFT), (b - 0.01, 1, LIN), (min(b + 0.25, END), 0, SOFT)]
                keys = None if (a, b) == (0, END) else [(0, 1, LIN), *keys[2:], (END, 1, HOLD)] if a == 0 else [(0, 1, LIN), (0.01, 0, HOLD), *keys[:2], (END, 1, LIN)] if b == END else keys
                S.add(S.g(S.rect(sx + s * (sw + gap), sy, sw, 4, 2, c["ink"]), opacity=keys))
        for j, job in enumerate(jobs):
            a, mine = off[0] if i == 1 and j == 2 else j * EACH + 0.8 + i * 0.1, job[2] == i
            a += 0.9 if mine else 0
            look = c["blue"] if mine else c["no"] if i in job[4] else c["soft"]
            S.add(S.enter(S.text(tx, ty + (37 if phone else 42), job[3][i], 14 if phone else 15, 600 if mine else 400, look, side), a, (j + 1) * EACH - 0.5 if j < 2 or i != 1 else off[1], by=(0, 4)))
    return S.done()


def way(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "动画：一件活的执行记录。21:04 你说登录页偶尔白屏，修一下，Mac mini 接下。Codex 做完第五步额度用完，Claude Code 从第六步接着做。第一次检查没过，退回去改，第二次通过，提交，不花 token 地等 CI，最后给出照记录写的回执。",
        "en": "Animation: the record of one job. At 21:04 you ask for a fix of the blank login page and the Mac mini takes it. Codex runs out of quota after step five and Claude Code goes on from step six. The first check fails and sends the job back. The second one passes, the job is committed, waits for CI without tokens and ends with a receipt written from the record.",
    }[lang]

    def say(zh: str, en: str) -> str:
        return zh if lang == "zh" else en

    rows = [
        ("21:04", say("你", "You"), say("「登录页偶尔白屏，修一下」", "“The login page is blank sometimes, fix it”"), "ink"),
        ("21:04", "Mac mini", say("接下，眼下它最闲", "takes it: the least busy right now"), "soft"),
        ("21:05", "Codex", say("找到竞态，动手改。第 5 步做完，额度用完", "finds the race. Out of quota after step 5"), "soft"),
        ("21:11", "Claude Code", say("从第 6 步接着做", "goes on from step 6"), "ink"),
        ("21:19", say("检查", "Check"), say("1 个用例没过，带着输出退回去改", "1 test failed, back with the output"), "no"),
        ("21:26", say("检查", "Check"), say("全部通过", "all pass"), "ok"),
        ("21:26", say("提交", "Commit"), "3f9c1e2", "soft"),
        ("21:38", "CI", say("通过。等了 12 分钟，花了 0 个 token", "green. 12 minutes of waiting, 0 tokens"), "ok"),
        ("21:38", say("回执", "Receipt"), say("改了什么、查了什么、还缺什么", "what changed, what was checked, what is left"), "ink"),
    ]
    END = 15.0
    S = Photo(PHONE, 644, END, theme, lang, 12.5, says) if phone else Photo(960, 664, END, theme, lang, 12.5, says)
    c, w = S.c, S.w
    if phone:
        box, pw, top, step, x1, x2 = (0.2, 0.28, 0.84, 0.9), w, 232, 46, 20, 76
    else:
        box, pw, top, step, x1, x2 = (0, 0.27, 1, 0.92), w, 358, 34, 150, 224
    sw, sh = Image.open(SHOTS / f"lamp-{S.mode}-mini.avif").size
    ph = pw * (box[3] - box[1]) * sh / ((box[2] - box[0]) * sw)
    S.add(S.shot(0, 0, pw, "lamp", "mini", box=box, fine=2.4 if phone else 1.7, mask=S.fade("out", 0, 0, pw, ph, (0, 1), (0.82, 1), (1, 0))))
    for i, (time, who, what, tone) in enumerate(rows):
        y, t = top + i * step, 0.6 + i * 1.05 + (0.5 if i > 3 else 0) + (0.6 if i > 6 else 0)
        if phone:
            row = S.text(x1, y, time, 12.5, 400, c["dim"], mono=True) + S.text(x2, y, who, 14.5, 600, c["ink"]) + S.text(x2, y + 19, what, 13.5, 400, c[tone], mono=what == "3f9c1e2")
        else:
            row = S.text(x1, y, time, 14, 400, c["dim"], mono=True) + S.text(x2, y, who, 16, 600, c["ink"]) + S.text(x2 + 128, y, what, 16, 400, c[tone], mono=what == "3f9c1e2")
        S.add(S.g(row, opacity=[(0, 0.4, LIN), (t, 0.4, LIN), (t + 0.5, 1, SOFT), (END - 0.7, 1, LIN), (END, 0.4, SOFT)]))
    return S.done()


def plan(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "架构：手机和平板是渠道，连到 Hub。Hub 是一个托着 Alex 标志的圆台，边上嵌着 Skill、MCP、Plugin 和 Hook 四块方片。蓝色的线从 Hub 通到五台机器，每台机器上有一个 Node，运行 Claude Code、Codex 或 Antigravity。",
        "en": "Architecture: a phone and a tablet are channels and are wired to the Hub, a round base that carries the mark of Alex. Four tiles are docked on it: Skill, MCP, Plugin and Hook. Blue cables run from the Hub to five machines, each with a Node that runs Claude Code, Codex or Antigravity.",
    }[lang]
    S = Photo(PHONE, 590, 10.0, theme, lang, 0, says) if phone else Photo(960, 520, 10.0, theme, lang, 0, says)
    c, say, w = S.c, S.say, S.w

    def label(x, y, head, *lines):
        size = 16 if phone else 18
        S.add(S.text(x, y, head, size, 600, c["ink"], "middle"), *[S.text(x, y + 20 + i * 18, line, 12.5 if phone else 13.5, 400, c["soft"], "middle") for i, line in enumerate(lines)])

    channel, hub = say("渠道", "Channel"), say("判断和记录", "decides and records")
    node, runs = say("Node + 执行器", "Node + executor"), say("每台机器上一个，跑 Claude Code 或 Codex", "one on every machine, runs Claude Code or Codex")
    if phone:
        S.add(S.shot(-16, 46, w + 32, "hub-tall", "none", lang, fine=2.2, mask=S.fade("out", -16, 46, w + 32, (w + 32) * 1.2778, (0, 0), (0.08, 1), (0.9, 1), (1, 0))))
        label(w / 2, 34, node, runs)
        label(w / 2, 540, channel, say("网页、手机、命令行、IM", "web, phone, terminal, IM"))
        S.add(S.text(326, 352, "Hub", 16, 600, c["ink"], "middle"), S.text(326, 370, say("判断和记录", "decides"), 12.5, 400, c["soft"], "middle"))
        S.add(S.text(54, 352, "Skill · MCP", 12.5, 400, c["soft"], "middle"), S.text(54, 369, "Plugin · Hook", 12.5, 400, c["soft"], "middle"))
    else:
        S.add(S.shot(0, 0, w, "hub", "none", lang, fine=2, mask=S.fade("out", 0, 0, w, 500, (0, 0), (0.1, 1), (0.9, 1), (1, 0))))
        label(110, 412, channel, say("网页、手机、命令行、IM", "web, phone, terminal, IM"))
        label(362, 88, "Hub", hub)
        S.add(S.text(362, 402, "Skill  ·  MCP  ·  Plugin  ·  Hook", 14.5, 500, c["ink"], "middle"), S.text(362, 422, say("由 Hub 管着，装上时都关着", "managed by the Hub, off until you approve"), 13.5, 400, c["soft"], "middle"))
        label(734, 438, node, runs)
    return S.done()
