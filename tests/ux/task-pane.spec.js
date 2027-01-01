import { readFile } from "node:fs/promises";
import { test as base, expect, settledPanel, capture } from "./fixture.js";
import { connect, pair } from "./device.js";
import { checkCardWidth } from "./card-width.js";
import { openBar, more } from "./home.js";
import { part } from "./items.js";

const test = base.extend({
  reviewDevice: async ({ request, site }, use) => {
    const device = await connect(site.hub, "review", await pair(request, "review"), {
      harnesses: [{ Harness: "cc", Status: "ready", Capabilities: { asks: true } }],
    });
    try {
      const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } });
      expect(tier.ok(), await tier.text()).toBeTruthy();
      await use(device);
    } finally { device.leave(); }
  },
});
test.use({ entry: "domain", here: false });

async function seedReview(request) {
  const post = async (route, data) => {
    const response = await request.post("/api/v1/" + route, { data });
    expect(response.ok(), await response.text()).toBeTruthy();
    return response.json();
  };
  const { mission } = await post("missions", { title: "发布准备", goal: "核对发布范围", milestones: ["核对版本", "列出变更"] });
  const mid = mission.ID;
  await post("missions/" + mid + "/instruct", { request_id: "read-" + mid, instruction: "检查发布清单" });
  const next = await post("missions", { title: "写发布说明", goal: "把结论写入文档" });
  await post("missions/" + next.mission.ID + "/wait", { kind: "mission", mission_id: mid, instruction: "再写最终说明" });
  const state = async () => (await request.get("/api/v1/progress")).json();
  await expect.poll(async () => (await state()).owner.find(i => i.mission_id === mid)?.phase).toBe("confirm");
  const read = async () => (await request.get("/api/v1/missions/" + mid)).json();
  return { read, tid: (await read()).threads[0].ID };
}
const button = (el, name) => el.getByRole("button", { name, exact: true });
const original = (outcome) => outcome.getByRole("link", { name: "查看原回复", exact: true });
const composer = (page) => page.locator("main textarea:visible").first();

async function traceReply(page, read, draft, expected) {
  const from = page.url();
  const { thread_id, reply_message_id } = (await read()).mailbox.at(-1);
  const to = "/c/" + thread_id + "?reply=" + reply_message_id;
  const outcome = page.locator("[data-task-outcome]");
  await expect(button(outcome, "展开回复")).toHaveAttribute("aria-expanded", "false");
  await expect(original(outcome)).toHaveAttribute("href", to);
  await expect(original(outcome)).toBeInViewport();
  await original(outcome).click();
  await expect(page).toHaveURL(to);
  // Wait for the sheet itself to leave, not just for it to become inert.
  await expect(page.locator('.rsheet[aria-label="现在"]')).toHaveCount(0);
  const target = page.locator("#reply-" + reply_message_id + ".is-highlighted");
  await expect(target).toContainText(expected);
  await expect(target).toBeInViewport();
  if (new URL(from).pathname !== "/c/" + thread_id) await expect(composer(page)).not.toHaveValue(draft);
  await page.goBack();
  await expect(page).toHaveURL(from);
  await expect(composer(page)).toHaveValue(draft);
  await expect.poll(async () => (await read()).workspace.checked).toEqual([0]);
}

for (const width of [1440,390]) {
  test("总台旁查看任务、等待条件和逐项验收，切回对话后保留输入 " + width, async ({ page, request, reviewDevice }) => {
    await page.setViewportSize({width,height:900});
    const seeded = seedReview(request);
    const turn = await reviewDevice.turn();
    // A report that only contains rows has no prose to quote in the sidebar.
    // Keep its original table in the conversation and in the disclosure.
    const text = ["| 检查发布清单 | 核对结果 |", "| --- | --- |",
      "| 候选版本 | 与构建记录一致 |", "| 变更说明 | 缺少缓存迁移负责人 |"].join("\n");
    reviewDevice.report(turn, "session.started", {});
    reviewDevice.report(turn, "assistant.message", { text, mission_item_id: turn.command_id });
    reviewDevice.report(turn, "session.completed", { mission_item_id: turn.command_id });
    const { read, tid } = await seeded;
    await page.goto("/");
    const compose = page.locator("main textarea:visible").first();
    await compose.fill("下次再讨论的草稿");
    if (width === 390) await compose.blur();
    await openBar(page);
    const panel = page.locator("[data-work-panel]");
    await button(panel,"任务清单").click({timeout:4000});
    await expect(panel.getByText("写发布说明", {exact:true})).toBeVisible();
    await capture(page, "task-list");
    await button(panel,"查看任务：写发布说明").click();
    await expect(panel.locator("[data-wait-context]")).toContainText("发布准备");
    await button(panel,"返回清单").click();
    await button(panel,"查看任务：发布准备").click();
    await expect(panel).toContainText("核对发布范围");
    const result = panel.locator("[data-task-outcome]");
    await expect(result).toContainText("没有独立检查记录");
    await expect(result).toContainText("已回复「检查发布清单」");
    await expect(result).not.toContainText(/cwd=|turn=|mis_|thr_|ack:|\/private\//);
    await button(result, "展开回复").click();
    await expect(result).toContainText("检查发布清单");
    await expect(result.locator("table")).toContainText("缺少缓存迁移负责人");
    await button(result, "收起回复").click();
    const review = panel.locator("[data-mission-review]");
    await review.getByRole("checkbox").first().check();
    await expect.poll(async () => (await read()).workspace.checked).toEqual([0]);
    await expect(button(review, "验收并完成")).toBeDisabled();
    await expect(page).toHaveURL("/");
    expect(await panel.evaluate(el=>el.scrollWidth-el.clientWidth)).toBeLessThanOrEqual(1);
    await expect(result).toContainText("还需核对「列出变更」");
    await expect(result).not.toContainText("缺少缓存迁移负责人");
    await expect(page.locator("body")).not.toContainText(/\[fake|cwd=|ack:|thr_[a-z0-9]+|\/private\/var/i);
    await settledPanel(result, { parentDialog: true });
    await capture(page, "review-beside");
    await button(panel,"返回清单").click();
    await button(panel,"返回现在").click();
    await expect(panel.getByText("已核对 1 / 2", {exact:true})).toBeVisible();
    await expect(button(panel,"确认做完")).toHaveCount(0);
    if (width === 390) await button(page.getByRole("dialog", {name:"现在"}),"关闭").click();
    await expect(compose).toHaveValue("下次再讨论的草稿");
    await page.goto("/c/" + tid);
    const draft = "确认负责人以后再发发布说明";
    await compose.fill(draft);
    await compose.blur();
    await more(page, "任务详情");
    await expect(review.getByRole("checkbox").first()).toBeChecked();
    await expect(page).toHaveURL("/c/" + tid);
    await expect(panel).toContainText("核对发布范围");
    await settledPanel(page.locator("[data-task-outcome]"), { parentDialog: true });
    await capture(page,"chat-review");
    await traceReply(page, read, draft, "缺少缓存迁移负责人");
  });
}

test.describe("阅读实际回复", () => {
  for (const width of [1440,390]) test("结论和待核对项优先，技术细节展开后再读 " + width, async ({ page, request, reviewDevice: device }) => {
    await page.setViewportSize({width,height:900});
    const seeded = seedReview(request);
    const turn = await device.turn();
    const text = "**已核对发布版本，变更清单还缺一项。**\n\n- 版本号与构建记录一致。\n- 还需补上缓存迁移的负责人。\n\n操作记录\n\n```sh\ngit log -1\n```";
    device.report(turn,"session.started",{});
    device.report(turn,"assistant.message",{text,mission_item_id:turn.command_id});
    device.report(turn,"session.completed",{mission_item_id:turn.command_id});
    const {tid,read} = await seeded;
    await page.goto("/c/"+tid);
    const inline = page.getByRole("region", { name: "这件事等你决定" });
    await checkCardWidth(inline, "review");
    await expect(inline.getByText("核对版本", { exact:true })).toBeHidden();
    const criteria = inline.locator("summary");
    await expect(criteria).toContainText("已核对 0 / 2");
    await criteria.click();
    await expect(inline.getByText("核对版本", { exact:true })).toBeVisible();
    await checkCardWidth(inline, "expanded-review");
    await criteria.click();
    await button(page.locator("main"),"逐项验收").click();
    const panel = page.locator("[data-work-panel]");
    const outcome = panel.locator("[data-task-outcome]");
    await expect(outcome).toContainText("已核对发布版本，变更清单还缺一项。");
    await expect(outcome.getByRole("listitem")).toHaveText(["版本号与构建记录一致。", "还需补上缓存迁移的负责人。"]);
    await expect(outcome.getByText("还需补上缓存迁移的负责人。")).toBeInViewport();
    await expect(outcome).not.toContainText("git log");
    const review = panel.locator("[data-mission-review]");
    await review.getByRole("checkbox").first().check();
    await expect.poll(async ()=>(await read()).workspace.checked).toEqual([0]);
    await expect(outcome).toContainText("还需核对「列出变更」");
    await expect(panel).not.toContainText("未通过");
    await expect(outcome).not.toContainText(/已完成|操作记录/);
    await expect(button(review, "标为需修改：列出变更")).toBeInViewport();
    await settledPanel(page.locator("[data-task-outcome]"), { parentDialog: true });
    if (width===1440) {
      await expect(criteria).toContainText("已核对 1 / 2");
      await expect(inline.locator("li:visible")).toHaveCount(0);
      expect((await inline.boundingBox()).height).toBeLessThan(190);
    }
    await capture(page,"readable");
    await button(outcome,"展开回复").click();
    await expect(outcome).toContainText("git log -1");
    await expect(outcome.getByText("还需补上缓存迁移的负责人。")).toHaveCount(1);
    await button(outcome,"收起回复").click();
    await expect(review.getByRole("checkbox").first()).toBeChecked();

    // From an unrelated conversation the source must still be the reply
    // attached to the instruction, not the latest answer on the page.
    const other = await request.post("/api/v1/chat/send", { data: { prompt: "另查值班表", node: "review", harness: "cc" } });
    expect(other.ok(), await other.text()).toBeTruthy();
    const { thread_id: elsewhere } = await other.json();
    expect(elsewhere).not.toBe(tid);
    const next = await device.turn();
    expect(next.thread_id).toBe(elsewhere);
    device.report(next, "session.started", {});
    device.report(next, "assistant.message", { text: "下周值班安排已核对。" });
    device.report(next, "session.completed", {});
    await page.goto("/c/" + elsewhere);
    await expect(page.locator("[data-turn-answer]").last()).toContainText("下周值班安排已核对");
    const draft = "周四换班还需确认";
    await composer(page).fill(draft);
    await composer(page).blur();
    await openBar(page);
    await button(panel, "任务清单").click();
    await button(panel, "查看任务：发布准备").click();
    await traceReply(page, read, draft, "还需补上缓存迁移的负责人。");
  });

  test("只有清单的回复保留原话和顺序，不露出路径、命令或多余条目", async ({ page, request, reviewDevice: device }) => {
    const pending = seedReview(request);
    const turn = await device.turn();
    const text = [
      "## 核对记录", "", "1. cwd=/tmp/work", "2. `git status`", "3. /tmp/trace.log",
      "4. **版本正确**。", "5. [迁移表](https://example.org/private) 缺负责人。",
      "6. `release.json` 已复核。", "7. 其他信息请查附件。",
    ].join("\n");
    device.report(turn,"session.started",{});
    device.report(turn,"assistant.message",{text,mission_item_id:turn.command_id});
    device.report(turn,"session.completed",{mission_item_id:turn.command_id});
    const {tid} = await pending;
    await page.goto("/c/"+tid);
    await button(page.locator("main"),"逐项验收").click();
    const outcome = page.locator("[data-task-outcome]");
    await expect(outcome.getByRole("listitem")).toHaveText(["版本正确。","迁移表 缺负责人。","release.json 已复核。"]);
    await expect(outcome).not.toContainText(/tmp|git status|example\.org|其他信息|已回复/);
    await button(outcome,"展开回复").click();
    await expect(outcome).toContainText("其他信息请查附件。");
    await expect(outcome).toContainText("/tmp/trace.log");
  });

  test("跳过前置日志、代码块和孤立标题，原文仍能看到", async ({ page, request, reviewDevice: device }) => {
    const pending = seedReview(request);
    const turn = await device.turn();
    const text = ["[job turn=42 cwd=/tmp/studio]","", "```text", "不要拿这行作结论", "", "这里仍在代码块里。", "```", "", "## 发布检查", "", "**本轮只核对了版本。** `release.json` 与 [构建报告](https://example.org/checks/preview) 一致。", "", "还需要值班人确认范围。"].join("\n");
    device.report(turn,"session.started",{});
    device.report(turn,"assistant.message",{text,mission_item_id:turn.command_id});
    device.report(turn,"session.completed",{mission_item_id:turn.command_id});
    const {tid} = await pending;
    await page.goto("/c/"+tid);
    await button(page.locator("main"),"逐项验收").click();
    const outcome = page.locator("[data-task-outcome]");
    await expect(outcome).toContainText("本轮只核对了版本。");
    await expect(outcome).toContainText("release.json 与 构建报告 一致。");
    await expect(outcome).not.toContainText(/example\.org|checks\/preview|\*\*|`/);
    await expect(outcome).not.toContainText(/cwd=|turn=|不要拿|代码块|发布检查/);
    await button(outcome,"展开回复").click();
    await expect(outcome).toContainText("不要拿这行作结论");
    await expect(outcome).toContainText("还需要值班人确认范围。");
  });

  test("在右栏、事项页及执行历史查看长表，取完整回复并导出，原回复不完整时禁止误导出", async ({ page, request, reviewDevice: device }) => {
    const seeded = seedReview(request);
    const turn = await device.turn();
    const text = ["已核对 100 个组件。", "", "| 组件 | 状态 | 负责人 |", "|---|---|---|",
      ...Array.from({length:100}, (_,i)=>"| 模块 "+(i+1)+" | 已核对 | 平台组 |")].join("\n");
    device.report(turn, "session.started", {});
    device.report(turn, "assistant.message", { text, mission_item_id:turn.command_id });
    device.report(turn, "session.completed", { mission_item_id:turn.command_id });
    const {tid,read} = await seeded;
    const info = await read();
    expect(info.latest_result).not.toContain("模块 100");
    await page.goto("/");
    await openBar(page);
    const panel = page.locator("[data-work-panel]");
    await button(panel,"逐项验收").click();
    const out = panel.locator("[data-task-outcome]");
    await expect(original(out)).toBeInViewport();
    await expect(original(out)).toHaveAttribute("href", "/c/" + tid + "?reply=" + info.mailbox.at(-1).reply_message_id);
    await button(out,"展开回复").click();
    await expect(original(out)).toHaveCount(1);
    const table = async (area)=>{
      await button(area,"查看完整表格").click();
      const dlg = page.getByRole("dialog",{ name:"完整表格" });
      await expect(dlg).toContainText("100 / 100 行");
      await dlg.getByRole("searchbox").fill("模块 100");
      await expect(dlg.locator("tbody tr")).toHaveCount(1);
      const file = page.waitForEvent("download");
      await button(dlg,"导出 CSV").click();
      const content = await readFile(await (await file).path(),"utf8");
      expect(content).toContain("模块 100");
      expect(content).not.toContain("[clipped]");
      await button(dlg,"关闭").click();
    };
    await table(out);
    await button(out,"收起回复").click();
    await page.route("**/api/v1/threads/" + tid + "?reply=*", async route => {
      const res = await route.fetch(), data = await res.json();
      for (const msg of data.messages) if (msg.SenderType === "assistant") msg.Truncated = true;
      await route.fulfill({json:data});
    });
    await button(out,"展开回复").click();
    await expect(out).toContainText("原回复不完整");
    await expect(button(out,"查看完整表格")).toHaveCount(0);
    await page.unroute("**/api/v1/threads/" + tid + "?reply=*");
    await page.goto("/missions/"+info.mission.ID);
    await part(page, "成果");
    const latest = page.locator("[data-execution-result]").first();
    await button(latest,"读取完整回复").click();
    await table(latest);
    const mails = (await part(page, "进展")).locator("[data-mail]");
    for (const one of await mails.all()) await button(one,"执行详情").click();
    const historic = page.locator("[data-execution-result]").last();
    await button(historic,"读取完整回复").click();
    await table(historic);
  });
});
