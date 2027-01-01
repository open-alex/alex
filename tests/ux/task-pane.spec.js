import { readFile } from "node:fs/promises";
import { test as base, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";
import { checkCardWidth } from "./card-width.js";
import { fits, openBar, unfoldHere } from "./home.js";
import { nextStep, openedItem, part } from "./items.js";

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
const composer = (page) => page.locator("main .composer-editor [role=textbox]:visible").first();
/** 设备照这段话答完这一轮。 */
const answer = (device, turn, text) => {
  device.report(turn, "session.started", {});
  device.report(turn, "assistant.message", { text, mission_item_id: turn.command_id });
  device.report(turn, "session.completed", { mission_item_id: turn.command_id });
};
/** 去写出这份结果的那句回复，看得见它，再回来。 */
async function traceReply(page, read, expected) {
  const from = page.url(), { thread_id, reply_message_id } = (await read()).mailbox.at(-1), to = "/c/" + thread_id + "?reply=" + reply_message_id;
  const link = openedItem(page).getByRole("link", { name: "定位回复" }).first();
  await expect(link).toHaveAttribute("href", to);
  await link.click();
  await expect(page).toHaveURL(to);
  const target = page.locator("#reply-" + reply_message_id + ".is-highlighted");
  await expect(target).toContainText(expected);
  await expect(target).toBeInViewport();
  await page.goBack();
  await expect(page).toHaveURL(from);
}

for (const width of [1440, 390]) {
  test("从总台去逐项验收，看完原回复回来，写到一半的话和核对过的都还在 " + width, async ({ page, request, reviewDevice }) => {
    await page.setViewportSize({ width, height: 900 });
    const seeded = seedReview(request);
    // 只有一张表、没有别的话，也照原样看得到。
    answer(reviewDevice, await reviewDevice.turn(), ["| 检查发布清单 | 核对结果 |", "| --- | --- |",
      "| 候选版本 | 与构建记录一致 |", "| 变更说明 | 缺少缓存迁移负责人 |"].join("\n"));
    const { read } = await seeded, mid = (await read()).mission.ID;
    await page.goto("/");
    await composer(page).fill("下次再讨论的草稿");
    await composer(page).blur();
    const panel = await openBar(page);
    await expect(panel.getByRole("link", { name: "还有 1 件在等条件或没开始" })).toBeVisible();
    const row = await unfoldHere(page, "发布准备");
    for (const text of ["等你确认", "已核对 0 / 2", "核对版本", "列出变更"]) await expect(row).toContainText(text);
    await expect(button(row, "确认做完")).toBeEnabled();
    await expect(row).not.toContainText(/cwd=|turn=|mis_|thr_|ack:|\/private\//);
    await fits(page);
    await capture(page, "review-beside");
    await button(row, "逐项验收").click();
    await expect(page).toHaveURL("/missions/" + mid + "?tab=check");
    const review = page.locator("[data-mission-review]");
    await review.getByRole("checkbox", { name: "核对版本" }).check();
    await expect.poll(async () => (await read()).workspace.checked).toEqual([0]);
    await expect(button(review, "验收并完成")).toBeDisabled();
    await expect(button(review, "标为需修改：列出变更")).toBeVisible();
    await expect((await part(page, "成果")).locator("[data-execution-result] table")).toContainText("缺少缓存迁移负责人");
    await traceReply(page, read, "缺少缓存迁移负责人");
    await capture(page, "item-review");

    await page.goto("/");
    await expect(composer(page)).toHaveValue("下次再讨论的草稿");
    await openBar(page);
    await unfoldHere(page, "发布准备");
    await expect(row).toContainText("已核对 1 / 2");
    await expect(button(row, "确认做完"), "核对过一部分的，只能逐项收").toHaveCount(0);
  });

  test("对话里的那张卡和正文对齐，写着核对了几条，逐项验收去事项页 " + width, async ({ page, request, reviewDevice }) => {
    await page.setViewportSize({ width, height: 900 });
    const seeded = seedReview(request);
    answer(reviewDevice, await reviewDevice.turn(), "**已核对发布版本，变更清单还缺一项。**\n\n- 版本号与构建记录一致。\n- 还需补上缓存迁移的负责人。\n\n```sh\ngit log -1\n```");
    const { tid, read } = await seeded;
    await page.goto("/c/" + tid);
    const inline = page.getByRole("region", { name: "这件事等你决定" });
    await checkCardWidth(inline, "review");
    for (const text of ["已核对 0 / 2", "核对版本"]) await expect(inline).toContainText(text);
    const draft = "确认负责人以后再发发布说明";
    await composer(page).fill(draft);
    await composer(page).blur();
    await expect(button(inline, "确认做完")).toBeEnabled();
    await button(inline, "逐项验收").click();
    await expect(page).toHaveURL(/\/missions\/mis_\w+\?tab=check$/);
    const result = (await part(page, "成果")).locator("[data-execution-result]");
    await expect(result.getByRole("listitem")).toHaveText(["版本号与构建记录一致。", "还需补上缓存迁移的负责人。"]);
    await expect(result).toContainText("git log -1");
    await (await part(page, "验收")).getByRole("checkbox", { name: "核对版本" }).check();
    await expect.poll(async () => (await read()).workspace.checked).toEqual([0]);
    await expect(nextStep(page)).toContainText("已核对 1 / 2");
    await page.goto("/c/" + tid);
    await expect(composer(page)).toHaveValue(draft);
    await expect(inline).toContainText("已核对 1 / 2");
    await expect(inline.getByRole("listitem")).toHaveCount(0);
    await checkCardWidth(inline, "checked-review");
    await capture(page, "readable");
  });
}

test("在事项页和执行记录里看长表，取完整回复并导出，原回复不完整时不让导出", async ({ page, request, reviewDevice }) => {
  const seeded = seedReview(request);
  answer(reviewDevice, await reviewDevice.turn(), ["已核对 100 个组件。", "", "| 组件 | 状态 | 负责人 |", "|---|---|---|",
    ...Array.from({ length: 100 }, (_, i) => "| 模块 " + (i + 1) + " | 已核对 | 平台组 |")].join("\n"));
  const { tid, read } = await seeded, info = await read();
  expect(info.latest_result).not.toContain("模块 100");
  const table = async (area) => {
    await button(area, "读取完整回复").click();
    await button(area, "查看完整表格").click();
    const dlg = page.getByRole("dialog", { name: "完整表格" });
    await expect(dlg).toContainText("100 / 100 行");
    await dlg.getByRole("searchbox").fill("模块 100");
    await expect(dlg.locator("tbody tr")).toHaveCount(1);
    const file = page.waitForEvent("download");
    await button(dlg, "导出 CSV").click();
    const content = await readFile(await (await file).path(), "utf8");
    expect(content).toContain("模块 100");
    expect(content).not.toContain("[clipped]");
    await button(dlg, "关闭").click();
  };
  const open = async () => {
    await page.goto("/missions/" + info.mission.ID);
    return (await part(page, "成果")).locator("[data-execution-result]").first();
  };
  await table(await open());
  const mails = (await part(page, "进展")).locator("[data-mail]");
  for (const one of await mails.all()) await button(one, "执行详情").click();
  await table(page.locator("[data-execution-result]").last());

  await page.route("**/api/v1/threads/" + tid + "?reply=*", async (route) => {
    const res = await route.fetch(), data = await res.json();
    for (const msg of data.messages) if (msg.SenderType === "assistant") msg.Truncated = true;
    await route.fulfill({ json: data });
  });
  const cut = await open();
  await button(cut, "读取完整回复").click();
  await expect(cut).toContainText("原回复不完整");
  await expect(button(cut, "查看完整表格")).toHaveCount(0);
});
