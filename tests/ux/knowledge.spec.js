import { test, expect, capture, settingsSection, handedOver, visit } from "./fixture.js";
import { notes } from "./tools.js";
import { body, forget, inList, list, more, note, open, purge, record, source } from "./knowledge.js";
const button = (p, name) => p.getByRole("button", { name, exact: true });
for (const width of [390, 1440]) {
  test(
    width + "px 从入口管理知识，纠正、查看来源、忘记和撤销",
    async ({ page }) => {
      await page.setViewportSize({ width, height: 860 });
      await page.goto("/");
      await visit(page, "知识库");
      await expect(page).toHaveURL("/knowledge");
      await note(page, "团队例会", "每周五上午十点");
      await expect(page).toHaveURL(/\/knowledge\/[\w-]+$/);
      await open(page, /团队例会/);
      await button(page, "纠正").click();
      await page.getByRole("textbox", { name: "内容" }).fill("每周一上午十点");
      await button(page, "保存纠正").click();
      await expect(page.locator(".toast")).toContainText("已纠正");
      await expect(page.getByRole("dialog")).toHaveCount(0);
      await expect(body(page)).toHaveText("每周一上午十点");
      // 选中的那条写在地址里，刷新还是它。
      await page.reload();
      await expect(body(page)).toHaveText("每周一上午十点");
      await expect(page.getByText("每周五上午十点", { exact: true })).toHaveCount(0);
      await expect(record(page)).toContainText("本人录入");
      await button(page, "历史版本").click();
      const dialog = page.getByRole("dialog", { name: "历史版本" });
      await expect(dialog.locator("[data-version=old]")).toHaveText("每周五上午十点");
      await expect(dialog.getByText(/已被替换 · .*本人录入/)).toBeVisible();
      await dialog.getByRole("button", { name: "关闭" }).or(dialog.getByRole("button", { name: "Close" })).first().click();
      expect(
        await page
          .locator("main")
          .evaluate((e) => e.scrollWidth - e.clientWidth),
      ).toBeLessThanOrEqual(1);
      await forget(page);
      await page.reload();
      await expect(page.getByText(/每周一上午十点/)).toHaveCount(0);
      await open(page, /团队例会/, "回收区");
      await button(page, "撤销忘记").click();
      await expect(body(page)).toHaveText("每周一上午十点");
      await page.goto("/settings?section=scope");
      await page.getByRole("link",{name:"去知识库"}).click();
      await expect(page).toHaveURL("/knowledge");
      await open(page, /团队例会/);
      await expect(body(page)).toHaveText("每周一上午十点");
      await expect(page.getByText("每周五上午十点", { exact: true })).toHaveCount(0);
    },
  );
}

test("退回旧版本会成为新的一版，中间那版还在", async ({ page }) => {
  await page.goto("/knowledge");
  await note(page, "值班电话", "先打一号机");
  await button(page, "纠正").click();
  await page.getByRole("textbox", { name: "内容" }).fill("先打二号机");
  await button(page, "保存纠正").click();
  await expect(body(page)).toHaveText("先打二号机");
  await more(page, "查看历史版本");
  await button(page, "退回这一版").click();
  await expect(body(page)).toHaveText("先打一号机");
  await expect(record(page)).toContainText("版本3");
  await button(page, "历史版本").click();
  await expect(page.locator("[data-version=old]")).toHaveText(["先打二号机", "先打一号机"]);
});

test("维护记录支持增量复查与事项归档开关，刷新回读", async ({ page }) => {
  await page.goto("/knowledge?view=from&sec=done");
  const toggle = page.getByRole("switch", { name: "归档新完成事项" });
  await expect(toggle).not.toBeChecked();
  await page.getByText("归档新完成事项", { exact: true }).click();
  await expect(toggle).toBeChecked();
  await source(page, "日常检查");
  await expect(page.locator("[data-report=full]")).toHaveCount(1); // 打开归档时先全部核对了一遍
  await button(page, "立即检查").click();
  await expect(page.locator("[data-report=daily]")).toHaveCount(1);
  await page.goto("/knowledge?view=from&sec=done");
  await expect(toggle).toBeChecked();
  await source(page, "日常检查");
  await expect(page.locator("[data-report=full]")).toContainText("全部核对通过");
  await expect(page.locator("[data-report=daily]")).toContainText("日常");
  await expect(record(page)).not.toContainText(/读了 [1-9]/); // 没有用模型
  await capture(page, "patrol");
});

test("知识到期隔离，清理需要明确确认且撤销入口消失", async ({ page }) => {
  await page.goto("/knowledge");
  await note(page, "临时地址", "仅在周五有效");
  await more(page, "更新有效期");
  await page.getByLabel("有效至", { exact: true }).fill("2020-12-21");
  await button(page, "更新").click();
  await expect(record(page)).toContainText("已过期");
  await expect(record(page)).toContainText("有效期已过，不再带进对话");
  await list(page, "待你确认");
  await expect(record(page)).toContainText("还用得上吗？");
  await expect(button(page, "更新有效期").first()).toBeVisible();
  await capture(page, "expired");
  await button(record(page), "忘记").click();
  await button(page.getByRole("alertdialog"), "忘记").click();
  await expect(button(page, "撤销忘记")).toBeVisible();
  await purge(page);
  await expect(page.getByText("回收区是空的")).toBeVisible();
  await expect(button(page, "撤销忘记")).toHaveCount(0);
});

// A model may write things down for others, but only the owner lets them out.
for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`Alex 想标成可对外的，等我点了同意才算 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 860 });
      const writes = async (title, content) => {
        await page.goto("/c");
        await page.locator("main .composer-editor [role=textbox]:visible").fill(notes(title + "记下来，同事也会问", { title, content, visibility_rank: 0 }));
        await button(page, "发送消息").click();
        await expect(page).toHaveURL(/\/c\/thr_/);
        await expect.poll(async () => (await (await page.request.get("/api/v1/settings/knowledge", { headers: { "X-Alex-Web": "1" } })).json()).map((d) => d.title)).toContain(title);
      };
      const question = page.locator("[data-slot=card]").filter({ hasText: "同意给群里的人看吗？" });
      const answer = (name) => button(record(page), name).click();
      // 手机上先看到清单，点开才是正文。
      const look = async () => { if (width < 768) await page.locator("main .k-list [data-wish=public]").getByRole("button").first().click(); };

      await writes("退款规则", "原路退回，三个工作日到账");
      await page.goto("/");
      await visit(page, "知识库");
      await look();
      await expect(record(page)).toContainText("退款规则");
      await expect(body(page)).toHaveText("原路退回，三个工作日到账");
      await expect(question).toContainText("现在只有你查得到");
      expect(await page.locator("main").evaluate((e) => e.scrollWidth - e.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "asks-public");
      await answer("同意对外");
      // 放出去之前再看一眼放的是什么。
      const sure = page.getByRole("alertdialog");
      await expect(sure).toContainText("原路退回，三个工作日到账");
      await button(sure, "同意对外").click();
      await expect(page.locator(".toast")).toContainText("已设为可对外");
      await expect(question).toHaveCount(0);
      await page.reload();
      await open(page, "退款规则");
      await expect(record(page).getByText("可对外", { exact: true })).toBeVisible();

      // 同意过的也能收回。
      await capture(page, "public");
      await more(page, "改回私密");
      await expect(page.locator(".toast")).toContainText("已改回私密");
      await page.reload();
      await expect(record(page)).toContainText("退款规则");
      await expect(record(page).getByText("私密", { exact: true })).toBeVisible();
      await button(page, "更多操作").click();
      await expect(page.getByRole("menuitem", { name: "忘记" })).toBeVisible();
      await expect(page.getByRole("menuitem", { name: "改回私密" })).toHaveCount(0);

      await writes("值班表", "周三换班");
      await page.goto("/knowledge");
      await look();
      await expect(record(page)).toContainText("值班表");
      await answer("保持私密");
      await expect(question).toHaveCount(0);
      await page.reload();
      await open(page, "值班表");
      await expect(record(page).getByText("私密", { exact: true })).toBeVisible();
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
      await page.locator("main .composer-editor [role=textbox]:visible").fill(notes("把机房位置记下来", { id: "doc_room", title: "机房位置", content }));
      await button(page, "发送消息").click();
      await expect.poll(async () => (await all()).find((d) => d.id === "doc_room")?.content).toBe(content);
    }
    await page.goto("/");
    await visit(page, "知识库");
    await expect(body(page)).toHaveText(texts[2]);
    await expect(record(page)).toContainText("版本3");
    await button(page, "历史版本").click();
    await expect(page.locator("[data-version=old]")).toHaveText([texts[1], texts[0]]);
    await capture(page, "written-over");
    await page.keyboard.press("Escape");
    await forget(page);
    expect((await all()).map((d) => d.status)).toEqual(["forgotten"]);
    await purge(page);
    await expect(page.locator(".toast")).toContainText("旧版本");
    expect(await all()).toEqual([]);
  });

  test("同名记了两条，对话里用最新的一条；忘记它以后用回上一条", async ({ page }) => {
    const brought = async (yes, no) => {
      await page.goto("/c");
      await page.locator("main .composer-editor [role=textbox]").fill("团队例会是什么时候？[FAKE:NOTE]");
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
    await note(page, "团队例会", "每周五上午十点");
    await note(page, "团队例会", "每周一上午十点");
    await brought("每周一上午十点", "每周五上午十点");

    await page.goto("/knowledge");
    await expect(record(page)).toContainText("没定之前，用最新的一条");
    await capture(page, "same-title");
    await expect(body(page), "最新的排第一").toHaveText(["每周一上午十点", "每周五上午十点"]);
    await source(page, "日常检查");
    await button(page, "立即检查").click();
    await expect(page.locator("[data-report]").first()).toContainText("冲突 1 组");
    await page.getByRole("button", { name: "同名但内容不同" }).click();
    await record(page).locator(".k-sec").filter({ hasText: "每周一上午十点" }).getByRole("button", { name: "忘记" }).click();
    await button(page.getByRole("alertdialog"), "忘记").click();
    await expect(button(page, "撤销忘记")).toBeVisible();
    await brought("每周五上午十点", "每周一上午十点");
  });

  test("同名的一次只留最新一条，旧的进回收区", async ({ page }) => {
    await page.goto("/knowledge");
    await note(page, "发布时间", "周三下午");
    await note(page, "发布时间", "周四下午");
    await list(page, "待你确认");
    await button(record(page), "保留新的").click();
    await button(page.getByRole("alertdialog"), "保留新的").click();
    await expect(page.getByText("没有要你确认的")).toBeVisible();
    await open(page, "发布时间");
    await expect(body(page)).toHaveText("周四下午");
    await expect(inList(page, "发布时间")).toHaveCount(1);
    await open(page, "发布时间", "回收区");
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
    await page.locator("main .composer-editor [role=textbox]:visible").fill("就按图片来吧 " + knows("requirement", title, text, "invoice 发票"));
    await button(page, "发送消息").click();
    await expect(page).toHaveURL(/\/c\/thr_/);
    await expect.poll(async () => (await learned(page.request)).map((p) => [p.Subject, p.Text]), { timeout: 30000 }).toEqual([[title, text]]);
    await site.restart();
    await page.goto("/");
    await visit(page, "知识库");
    // 标题和正文里不再有随口的那句，它收在依据里。
    await open(page, title);
    await expect(body(page)).toHaveText(text);
    await expect(body(page)).not.toContainText("就按图片来吧");
    await expect(record(page).locator("[data-said]")).toContainText("就按图片来吧");
    await expect(record(page).getByRole("link", { name: "看原话" })).toHaveAttribute("href", /reply=msg_/);
    const search = page.getByRole("searchbox", { name: "搜知识、项目或原话" }), card = inList(page, title);
    await search.fill("INVOICE 导出");
    await expect(card).toHaveCount(1);
    await search.fill("invoice 报税");
    await expect(card).toHaveCount(0);
    await search.fill("");
    // 提取记录里也找得到，能按类型和状态筛。
    await source(page, "从对话提取");
    await button(page, "搜索提取记录").click();
    const dialog = page.getByRole("dialog", { name: "提取记录" }), rows = dialog.locator("[data-extract]");
    await dialog.getByRole("searchbox").fill("invoice 报税");
    await expect(dialog).toContainText("没有匹配的提取记录");
    await dialog.getByRole("searchbox").fill("INVOICE 导出");
    await expect(rows).toHaveCount(1);
    await dialog.getByRole("combobox", { name: "状态" }).click();
    await page.getByRole("option", { name: "已忽略" }).click();
    await expect(rows).toHaveCount(0);
    await dialog.getByRole("combobox", { name: "状态" }).click();
    await page.getByRole("option", { name: "已采用" }).click();
    await rows.getByRole("button", { name: title, exact: true }).click();
    await expect(dialog).toHaveCount(0);
    await page.setViewportSize({ width: 390, height: 860 });
    await button(page, "纠正").click();
    await page.getByRole("textbox", { name: "内容" }).fill("发票默认导出为 PDF");
    await button(page, "保存纠正").click();
    await expect(body(page)).toHaveText("发票默认导出为 PDF");
    await expect(record(page), "纠正以前那句还能对照").toContainText(text);
    await source(page, "从对话提取");
    const on = page.getByRole("switch", { name: "自动提取新对话" });
    await on.click();
    await expect(page.locator("[data-source-state]")).toHaveText("已暂停");
    await capture(page, "learning-mobile");
    await page.reload();
    await expect(on).not.toBeChecked();
    await open(page, title);
    await more(page, "忘记");
    await expect(page.getByRole("alertdialog")).toContainText("原对话保留");
    await button(page.getByRole("alertdialog"), "忘记").click();
    await expect(page.getByText("还没有知识")).toBeVisible();
    expect(await learned(page.request)).toEqual([]);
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
      await page.locator("main .composer-editor [role=textbox]:visible").fill(text);
      await button(page, "发送消息").click();
    };
    const active = async (said, text, over) => {
      await say(source, said + " " + knows("requirement", title, text, "label", over));
      await expect.poll(async () => (await learned(request)).filter((p) => p.State === "active").map((p) => [p.Subject, p.Text]), { timeout: 30000 }).toEqual([[title, text]]);
    };
    await active("横向", line);
    await page.goto("/");
    await visit(page, "知识库");
    await open(page, title);
    await expect(record(page)).toContainText("「库房」里的对话");
    await expect(record(page).getByRole("link", { name: "看原话" })).toHaveAttribute("href", new RegExp("/c/" + source + "\\?reply=msg_"));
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
