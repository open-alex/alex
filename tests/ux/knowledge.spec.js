import { test, expect, capture, settingsSection, handedOver, visit } from "./fixture.js";
import { notes } from "./tools.js";
const button = (p, name) => p.getByRole("button", { name, exact: true });
for (const width of [390, 1440]) {
  test(
    width + "px 从入口管理知识，纠正、查看来源、忘记和撤销",
    async ({ page }) => {
      await page.setViewportSize({ width, height: 860 });
      await page.goto("/");
      await visit(page, "知识库");
      await expect(page).toHaveURL("/knowledge");
      await button(page, "新建页面").click();
      await page.getByRole("textbox", { name: "标题" }).fill("团队例会");
      await page
        .getByRole("textbox", { name: "知识内容" })
        .fill("每周五上午十点");
      await button(page, "保存记忆").click();
      const open = async () => {
        if(width===390){
   const directory=button(page,"目录");
   const item=page.getByRole("button",{name:/团队例会/});
   await expect(directory.or(item)).toBeVisible()
   if(await directory.isVisible()) await directory.click()
  }
        await page.getByRole("button", { name: /团队例会/ }).click();
      };
      await open();
      await button(page, "纠正").click();
      await page
        .getByRole("textbox", { name: "知识内容" })
        .fill("每周一上午十点");
      await button(page, "保存纠正").click();
      await expect(page.getByRole("status")).toContainText("已纠正");
      await expect(page.getByRole("dialog")).toHaveCount(0);
      await expect(
        page.getByText("每周一上午十点", { exact: true }),
      ).toBeVisible();
      await page.reload();
      await open();
      await expect(
        page.getByText("每周五上午十点", { exact: true }),
      ).not.toBeVisible();
      await page.getByText("查看来源与变更历史").click();
      await expect(
        page.getByText("每周五上午十点", { exact: true }),
      ).toBeVisible();
      await expect(page.getByText(/已替代 · 本人录入/)).toBeVisible();
      expect(
        await page
          .locator("main")
          .evaluate((e) => e.scrollWidth - e.clientWidth),
      ).toBeLessThanOrEqual(1);
      await capture(page, "correction");
      await button(page, "忘记").click();
      await button(page, "确认忘记").click();
      await expect(button(page, "撤销忘记")).toBeVisible();
      await page.reload();
      await expect(page.getByText(/每周一上午十点/)).toHaveCount(0);
      await button(page, "回收区").click();
      await open();
      await button(page, "撤销忘记").click();
      await button(page, "确认恢复").click();
      await expect(
        page.getByText("每周一上午十点", { exact: true }),
      ).toBeVisible();
      await page.goto("/settings?section=scope");
      await page.getByRole("link",{name:"去知识库"}).click();
      await expect(page).toHaveURL("/knowledge");await open();
      await expect(
        page.getByText("每周一上午十点", { exact: true }),
      ).toBeVisible();
      await expect(
        page.getByText("每周五上午十点", { exact: true }),
      ).not.toBeVisible();
    },
  );
}

test("维护记录支持增量复查与事项归档开关，刷新回读", async ({ page }) => {
  await page.goto("/knowledge");
  await page.getByText("维护记录", { exact: true }).click();
  const toggle = page.getByRole("switch", { name: "归档新完成事项" });
  await expect(toggle).not.toBeChecked();
  await page.getByText("归档新完成事项", { exact: true }).click();
  await expect(toggle).toBeChecked();
  await button(page, "立即检查").click();
  await expect(page.getByText(/增量检查/).first()).toBeVisible();
  await page.reload();
  await page.getByText("维护记录", { exact: true }).click();
  await expect(toggle).toBeChecked();
  await expect(page.getByText("模型用量 0 token")).toBeVisible();
  await expect(page.getByText(/重建核对通过/)).toBeVisible();
  await capture(page, "patrol");
});

test("知识到期隔离，清理需要明确确认且撤销入口消失", async ({ page }) => {
  await page.goto("/knowledge");
  await button(page, "新建页面").click();
  await page.getByRole("textbox", { name: "标题" }).fill("临时地址");
  await page.getByRole("textbox", { name: "知识内容" }).fill("仅在周五有效");
  await button(page, "保存记忆").click();
  await button(page, "纠正").click();
  await page.getByLabel("有效至", { exact: true }).fill("2020-12-21");
  await button(page, "保存纠正").click();
  await expect(page.getByText(/有效期已过，不再使用/)).toBeVisible();
  await button(page, "待核实").click();
  await button(page, "忘记").click();
  await button(page, "确认忘记").click();
  await button(page, "彻底清理").click();
  await expect(button(page, "确认彻底清理")).toBeDisabled();
  await page.getByLabel("输入「彻底清理」确认").fill("彻底清理");
  await button(page, "确认彻底清理").click();
  await expect(page.getByRole("status")).toContainText("已清理回收区");
  await button(page, "回收区").click();
  await expect(page.getByText("暂无可恢复的记录")).toBeVisible();
});

// A model may write things down for others, but only the owner lets them out.
for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`Alex 想标成可对外的，等我点了同意才算 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 860 });
      const writes = async (title, content) => {
        await page.goto("/c");
        await page.locator("main textarea:visible").fill(notes(title + "记下来，同事也会问", { title, content, visibility_rank: 0 }));
        await button(page, "发送消息").click();
        await expect(page).toHaveURL(/\/c\/thr_/);
        await expect.poll(async () => (await (await page.request.get("/api/v1/settings/knowledge", { headers: { "X-Alex-Web": "1" } })).json()).map((d) => d.title)).toContain(title);
      };
      const article = page.locator("[data-wiki-article]");
      const question = page.getByRole("group", { name: "能不能对外" });

      await writes("退款规则", "原路退回，三个工作日到账");
      await page.goto("/");
      await visit(page, "知识库");
      await expect(article).toContainText("退款规则");
      await expect(article.getByText("私密", { exact: true })).toBeVisible();
      await expect(question).toContainText("现在只有你查得到");
      expect(await page.locator("main").evaluate((e) => e.scrollWidth - e.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "asks-public");
      await button(page, "同意对外").click();
      await expect(page.getByRole("status")).toContainText("已设为可对外");
      await expect(question).toHaveCount(0);
      await page.reload();
      await expect(article.getByText("可对外", { exact: true })).toBeVisible();

      // 同意过的也能收回。
      await capture(page, "public");
      await button(page, "改回私密").click();
      await expect(page.getByRole("status")).toContainText("已改回私密");
      await page.reload();
      await expect(article).toContainText("退款规则");
      await expect(article.getByText("私密", { exact: true })).toBeVisible();
      await expect(button(page, "改回私密")).toHaveCount(0);

      await writes("值班表", "周三换班");
      await page.goto("/knowledge");
      if (await button(page, "去看看").isVisible()) await button(page, "去看看").click();
      await expect(article).toContainText("值班表");
      await button(page, "保持私密").click();
      await expect(question).toHaveCount(0);
      await page.reload();
      await expect(article).toContainText("值班表");
      await expect(article.getByText("私密", { exact: true })).toBeVisible();
      await expect(button(page, "同意对外")).toHaveCount(0);
    });
  });
}

test.describe("从域名进来", () => {
  test.use({ entry: "domain" });
  test("Alex 改写同一条两次，两个旧版本都能翻到，忘记和清理时一起带走", async ({ page }) => {
    const all = async () => (await page.request.get("/api/v1/settings/knowledge", { headers: { "X-Alex-Web": "1" } })).json();
    const texts = ["机房在三号楼", "机房在五号楼", "机房在七号楼"];
    for (const content of texts) {
      await page.goto("/c");
      await page.locator("main textarea:visible").fill(notes("把机房位置记下来", { id: "doc_room", title: "机房位置", content }));
      await button(page, "发送消息").click();
      await expect.poll(async () => (await all()).find((d) => d.id === "doc_room")?.content).toBe(content);
    }
    await page.goto("/");
    await visit(page, "知识库");
    const article = page.locator("[data-wiki-article]");
    await expect(article.locator(".wiki-body")).toHaveText(texts[2]);
    await expect(article).toContainText("版本 3");
    await article.getByText("查看来源与变更历史").click();
    await expect(article.locator("details p.whitespace-pre-wrap")).toHaveText([texts[1], texts[0]]);
    await capture(page, "written-over");
    await button(page, "忘记").click();
    await button(page, "确认忘记").click();
    await expect(button(page, "撤销忘记")).toBeVisible();
    expect((await all()).map((d) => d.status)).toEqual(["forgotten"]);
    await button(page, "彻底清理").click();
    await page.getByLabel("输入「彻底清理」确认").fill("彻底清理");
    await button(page, "确认彻底清理").click();
    await expect(page.getByRole("status")).toContainText("旧版本");
    expect(await all()).toEqual([]);
  });

  test("同名记了两条，对话里用最新的一条；忘记它以后用回上一条", async ({ page }) => {
    const write = async (text) => {
      await button(page, "新建页面").click();
      await page.getByRole("textbox", { name: "标题" }).fill("团队例会");
      await page.getByRole("textbox", { name: "知识内容" }).fill(text);
      await button(page, "保存记忆").click();
      await expect(page.getByRole("dialog")).toHaveCount(0);
    };
    const brought = async (yes, no) => {
      await page.goto("/c");
      await page.locator("main textarea").fill("团队例会是什么时候？[FAKE:NOTE]");
      await button(page, "发送消息").click();
      const notes = handedOver(page);
      await expect(notes).toContainText(yes);
      await expect(notes).not.toContainText(no);
    };
    await page.goto("/settings?section=profile");
    await page.getByLabel("我的称呼").fill("小舟");
    await settingsSection(page, "scope", "使用范围");
    await page.getByText("对我生效", { exact: true }).click();
    await button(page, "保存设置").click();
    await expect(page.getByRole("status")).toContainText("已保存");

    await page.goto("/knowledge");
    await write("每周五上午十点");
    await write("每周一上午十点");
    await brought("每周一上午十点", "每周五上午十点");

    await page.goto("/knowledge");
    await page.getByText("维护记录", { exact: true }).click();
    await button(page, "立即检查").click();
    await expect(page.getByText("下列同名记忆内容不同，现在以最新的一条为准。")).toBeVisible();
    await capture(page, "same-title");
    await expect(page.getByText("每周一上午十点", { exact: true })).toBeVisible(); // the latest is the one that is open
    await button(page, "忘记").click();
    await button(page, "确认忘记").click();
    await expect(button(page, "撤销忘记")).toBeVisible();
    await brought("每周五上午十点", "每周一上午十点");
  });
});

// What the stand-in executor writes about a message: kind, title, text, search words,
// and which of the known entries it replaces.
const knows = (kind, title, text, words = "", over = "") => `[FAKE:KNOW:${kind}|${title}|${text}|${words}${over && "|" + over}]`;
const byFake = (request) => request.put("/api/v1/tiers/fast", { data: { candidates: [{ harness: "fake" }] } });
const learned = async (request) => (await (await request.get("/api/v1/settings/knowledge/learning", { headers: { "X-Alex-Web": "1" } })).json()).Points;

test.describe("从本人新对话提取", () => {
  test.use({ entry: "domain" });
  test("一句随口的话写成能单独看懂的条目，重启后按别名搜得到，能纠正、暂停和忘记", async ({ page, request, site }) => {
    test.setTimeout(65000);
    expect((await byFake(request)).ok()).toBeTruthy();
    const title = "报销页导出格式", text = "报销页导出的发票默认是图片。";
    await page.goto("/c");
    await page.locator("main textarea:visible").fill("就按图片来吧 " + knows("requirement", title, text, "invoice 发票"));
    await button(page, "发送消息").click();
    await expect(page).toHaveURL(/\/c\/thr_/);
    await expect.poll(async () => (await learned(page.request)).map((p) => [p.Subject, p.Text]), { timeout: 30000 }).toEqual([[title, text]]);
    await site.restart();
    await page.goto("/");
    await visit(page, "知识库");
    const open = () => page.getByText("从对话提取", { exact: true }).click();
    await open();
    const card = page.locator("main article");
    // 标题和正文里不再有随口的那句，它收在依据里。
    await expect(card.locator("[data-learning-subject]")).toHaveText(title);
    await expect(card.getByText(text, { exact: true })).toBeVisible();
    await expect(card.getByText(/就按图片来吧/)).not.toBeVisible();
    await card.getByText("依据的原话").click();
    await expect(card.getByText(/就按图片来吧/)).toBeVisible();
    await expect(page.getByRole("link", { name: "查看原话" })).toHaveAttribute("href", /reply=msg_/);
    const search = page.getByLabel("搜索提取记录");
    await search.fill("INVOICE 导出");
    await expect(card).toHaveCount(1);
    await search.fill("invoice 报税");
    await expect(card).toHaveCount(0);
    await search.fill("");
    await page.setViewportSize({ width: 390, height: 860 });
    await button(page, "纠正").click();
    await page.getByLabel("纠正内容").fill("发票默认导出为 PDF");
    await button(page, "保存纠正").click();
    await expect(card.getByText("发票默认导出为 PDF", { exact: true })).toBeVisible();
    await page.getByText("提取设置与用量").click();
    const on = page.getByRole("switch", { name: "自动提取新对话" });
    await on.click();
    await expect(page.getByText("已暂停", { exact: true })).toBeVisible();
    await capture(page, "learning-mobile");
    await page.reload();
    await open();
    await page.getByText("提取设置与用量").click();
    await expect(on).not.toBeChecked();
    await button(page, "忘记").click();
    await button(page, "确认忘记关联版本").click();
    await expect(page.getByText("当前没有匹配的提取记录")).toBeVisible();
    expect(await page.locator("main").evaluate((e) => e.scrollWidth - e.clientWidth)).toBeLessThanOrEqual(1);
  });

  test("短要求写清对象后带到同项目，跨项目隔离，纠正替换旧要求", async ({ page, request }) => {
    test.setTimeout(85000);
    const title = "标签打印方向", line = "标签打印默认横向。", correction = "标签打印改为纵向。";
    expect((await byFake(request)).ok()).toBeTruthy();
    const post = async (path, data) => {
      const r = await request.post("/api/v1/" + path, { data });
      expect(r.ok(), await r.text()).toBeTruthy();
      return r.json();
    };
    const first = (await post("projects", { name: "库房" })).id;
    const other = (await post("projects", { name: "票务" })).id;
    const filed = async (project, prompt) => {
      const { thread_id } = await post("chat/send", { prompt, harness: "fake", tier: "workhorse" });
      const path = "/api/v1/threads/" + thread_id;
      await expect.poll(async () => (await (await request.get(path)).json()).thread.Status).toBe("completed");
      expect((await request.put(path + "/project", { data: { project } })).ok()).toBeTruthy();
      return thread_id;
    };
    const source = await filed(first, "准备配置 [FAKE:SAY:纸张默认怎么摆放？]");
    const say = async (id, text) => {
      await page.goto("/c/" + id);
      await page.locator("main textarea:visible").fill(text);
      await button(page, "发送消息").click();
    };
    const active = async (said, text, over) => {
      await say(source, said + " " + knows("requirement", title, text, "label", over));
      await expect.poll(async () => (await learned(request)).filter((p) => p.State === "active").map((p) => [p.Subject, p.Text]), { timeout: 30000 }).toEqual([[title, text]]);
    };
    await active("横向", line);
    await page.goto("/");
    await visit(page, "知识库");
    await page.getByText("从对话提取", { exact: true }).click();
    const card = page.locator("main article").filter({ has: page.locator("[data-learning-subject]") });
    await expect(card.locator("[data-learning-subject]")).toHaveText(title);
    await expect(card.getByRole("link", { name: "查看原话" })).toHaveAttribute("href", new RegExp("/c/" + source + "\\?reply=msg_"));
    await capture(page, "learned-subject");
    const delivered = async (project, yes, no) => {
      const target = await filed(project, "开始核对 [FAKE:SAY:就绪]");
      await say(target, "核对标签打印方向 [FAKE:NOTE]");
      const ledger = handedOver(page);
      await expect(ledger).toBeVisible();
      if (yes) await expect(ledger).toContainText(title + "：" + yes);
      await expect(ledger).not.toContainText(no);
      await capture(page, "dispatch-" + (yes ? "same" : "other"));
    };
    await delivered(first, line, correction);
    await delivered(other, "", line);
    await active("改为纵向", correction, 1);
    await delivered(first, correction, line);
  });
});
