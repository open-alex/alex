"""The knowledge base: memories come along, the executor searches, what you say is kept."""

from kit import HOLD, IO, LIN, OUT, PHONE, SOFT, Scene, Wire

LONG = 13.8
GONE = 13.1

# When each of the three things happens.
BRING, SEEK, KEEP = 0.4, 4.6, 8.8


def notes(S: Scene) -> list[tuple[str, str]]:
    say = S.say
    return [
        (say("发版前的约定", "Before a release"), say("记忆", "memory")),
        (say("提交说明用中文", "Commit notes in Chinese"), say("记忆", "memory")),
        (say("发版避开周五", "No releases on Friday"), say("记忆", "memory")),
        (say("发布手册", "Release runbook"), say("文档", "doc")),
        (say("回滚步骤", "Rollback steps"), say("文档", "doc")),
        (say("值班名单", "On-call list"), say("文档", "doc")),
    ]


def steps(S: Scene) -> list[tuple[float, float, str, str, str]]:
    say = S.say
    return [
        (BRING, SEEK - 0.2, say("开工自动带上", "Brought along"), say("帮我发个版", "Ship a release"), say("相关的记忆跟着这句话一起给执行器", "Matching memories go with the sentence")),
        (SEEK, KEEP - 0.2, say("执行器自己去查", "Looked up"), say("出问题怎么退回去？", "How do we roll back?"), say("搜到文档，再沿链接走两跳", "A hit, then two hops along its links")),
        (KEEP, GONE, say("说一句就记下", "Kept"), say("记住：发版前先告诉值班的人", "Remember: tell on-call first"), say("写成文件，旧版本留着", "Written to a file, the old one is kept")),
    ]


def wrap(S: Scene, text: str, size: float, most: float) -> list[str]:
    lines = [""]
    for word in text.split(" "):
        longer = f"{lines[-1]} {word}".strip()
        if lines[-1] and S.wide(longer, size) > most:
            lines.append(word)
        else:
            lines[-1] = longer
    return lines


def slots(x: float, y: float, w: float, h: float, gap: float, across: int) -> list[tuple[float, float]]:
    return [(x + (i % across) * (w + gap), y + (i // across) * (h + gap)) for i in range(6)]


def library(S: Scene, spots: list[tuple[float, float]], w: float, h: float, size: float) -> None:
    c, end = S.c, S.dur
    blue, violet, green = c["blue"], c["violet"], c["green"]
    for i, ((x, y), (title, kind)) in enumerate(zip(spots, notes(S))):
        S.add(S.card(x, y, w, h, 12), S.icon("note", x + 20, y + 24, 15), S.text(x + 14, y + h - 14, kind, 11.5, 500, c["ink3"]))
        S.add(S.text(x + 34, y + 28.5, title, size, 500))
        if i == 0:  # the one that gets a new version: same title, new text, the old one kept
            S.add(S.g(S.text(x + w - 12, y + h - 14, "v2", 11.5, 600, green, "end", mono=True), opacity=S.seen(KEEP + 1.65, GONE, 0.3, 0.4)))
            S.add(S.lit(x, y, w, h, 12, green, KEEP + 1.4, KEEP + 3.4, 0.5), S.ring(x + w / 2, y + h / 2, KEEP + 1.4, green, 30))
    # memories are matched with the sentence
    for k, i in enumerate((0, 2)):
        x, y = spots[i]
        S.add(S.lit(x, y, w, h, 12, blue, BRING + 0.9 + k * 0.15, BRING + 3.2, 0.4))
    # a document is found, and its links lead on
    for k, i in enumerate((3, 4, 5)):
        x, y = spots[i]
        a = SEEK + 0.9 + k * 0.55
        S.add(S.lit(x, y, w, h, 12, violet, a, SEEK + 3.5, 0.4), S.ring(x + w / 2, y + h / 2, a, violet, 26))
        S.add(S.g(S.text(x + w - 12, y + h - 14, S.say("命中", "hit") if k == 0 else S.say(f"第 {k} 跳", f"hop {k}"), 11.5, 600, violet, "end"), opacity=S.seen(a, SEEK + 3.5, 0.2, 0.3)))


def know(theme: dict, lang: str, phone: bool = False) -> Scene:
    says = {
        "zh": "知识库：相关的记忆在开工时自动带给执行器；需要时执行器搜索文档并沿链接走两跳；说一句记住就写成带版本的 Markdown 文件。检索在本机完成，不调用模型。",
        "en": "Knowledge. Matching memories go along with what you say, the executor searches documents and follows their links, and what you ask to be kept becomes a versioned Markdown file. All on your machine, without a model.",
    }[lang]
    S = Scene(PHONE, 632, LONG, theme, lang, 3.0, says) if phone else Scene(960, 372, LONG, theme, lang, 3.0, says)
    c, say, end = S.c, S.say, S.dur
    blue, violet, green = c["blue"], c["violet"], c["green"]
    colors = (blue, violet, green)
    S.add(S.glow("mid", S.w / 2, S.h / 2, S.w * 0.34, S.h * 0.5, violet, c["glow"] * 0.7))
    local = say("中文全文检索 · 本机完成 · 不调模型", "Full-text search on your machine, no model")
    if phone:
        S.add(S.card(0, 6, S.w, 112, 16))
        for k, (a, b, head, said, what) in enumerate(steps(S)):
            S.add(S.g(S.text(18, 34, head, 13, 600, colors[k]), S.text(18, 66, said, 15.5, 600), S.text(18, 96, what, 12.5, 500, c["ink2"]), opacity=S.seen(a, b, 0.3, 0.2)))
        S.add(S.card(0, 134, S.w, 340, 18), S.text(18, 164, say("知识库 · Markdown 文件", "Knowledge, in Markdown files"), 13, 600, c["ink2"]))
        spots = slots(14, 180, 171, 82, 10, 2)
        library(S, spots, 171, 82, 12.5)
        S.add(S.text(S.w / 2, 460, local, 12, 500, c["ink3"], "middle"))
        ex, ey, ew = 0, 500, S.w
        down = Wire.down(S.w / 2, 474, S.w / 2, ey)
        S.add(S.path(down.d, c["wire"], 1.5))
        for k, (start, land) in enumerate(((BRING + 1.7, BRING + 2.3), (SEEK + 2.5, SEEK + 3.1))):
            S.add(S.comet(down, start, land, colors[k], 20))
    else:
        S.add(S.card(0, 14, 236, 344, 20), S.card(260, 14, 448, 344, 20))
        for k, (a, b, head, said, what) in enumerate(steps(S)):
            y = 30 + k * 108
            S.add(S.lit(10, y, 216, 100, 13, colors[k], a, b, 0.3))
            S.add(S.text(24, y + 26, head, 13, 600, colors[k]))
            S.add(S.g(S.text(24, y + 55, said, 13 if len(said) > 24 else 14.5, 600), opacity=[(0, 0.35, LIN), (a, 0.35, LIN), (a + 0.3, 1, SOFT), (b, 1, LIN), (b + 0.2, 0.35, SOFT)]))
            for j, line in enumerate(wrap(S, what, 11.5, 196)):
                S.add(S.text(24, y + 78 + j * 15, line, 11.5, 500, c["ink3"]))
        S.add(S.text(282, 46, say("知识库 · Markdown 文件", "Knowledge, in Markdown files"), 13, 600, c["ink2"]))
        spots = slots(274, 62, 204, 78, 12, 2)
        library(S, spots, 204, 78, 13)
        S.add(S.text(484, 342, local, 12, 500, c["ink3"], "middle"))
        ex, ey, ew = 732, 14, 228
        over = Wire.across(708, 186, ex, 186)
        S.add(S.path(over.d, c["wire"], 1.5))
        for k, (start, land) in enumerate(((BRING + 1.7, BRING + 2.3), (SEEK + 2.5, SEEK + 3.1))):
            S.add(S.comet(over, start, land, colors[k], 22))
        back = Wire.across(236, 296, 260, 296)
        S.add(S.path(back.d, c["wire"], 1.5), S.comet(back, KEEP + 0.8, KEEP + 1.4, green, 20))

    # what the executor is handed
    eh = 126 if phone else 344
    S.add(S.card(ex, ey, ew, eh, 20), S.icon("terminal", ex + 28, ey + 30, 17), S.text(ex + 48, ey + 35, say("执行器拿到", "The executor gets"), 14, 600))
    handed = [
        (BRING + 2.3, SEEK - 0.2, blue, [say("发版前的约定", "Before a release"), say("发版避开周五", "No releases on Friday")]),
        (SEEK + 3.1, KEEP - 0.2, violet, [say("发布手册", "Release runbook"), say("回滚步骤", "Rollback steps"), say("值班名单", "On-call list")]),
        (KEEP + 2.0, GONE, green, [say("已记下，带出处", "Kept, with its source")]),
    ]
    for a, b, color, lines in handed:
        for j, line in enumerate(lines):
            y = ey + 62 + j * (21 if phone else 40)
            chip = S.rect(ex + 16, y, ew - 32, 30, 9, c["raised"], c["line"]) if not phone else ""
            S.add(S.enter(chip + S.disc(ex + 30, y + 15 if not phone else y + 4, 3.5, color) + S.text(ex + 42, y + 19.5 if not phone else y + 9, line, 12.5, 500), a + j * 0.12, b, by=(-12, 0)))
    return S
