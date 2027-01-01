import { test, expect, capture } from "./fixture.js";
import { openedItem, part, spill } from "./items.js";

// 「/goal 做什么」一路推到做完：页面上立目标、看它一轮轮往前、中途补话、暂停和继续，最后由本人确认。
// 文件名是这个功能试用时起的，改名会被定向检查当成丢了用例。
// 执行器是个替身，每一轮按它收到的话做事：先列完成标准，之后每轮证明一条，第 3 轮只写「已完成」，被另一个没参与的退回，第 4 轮补上。它经过的是真的节点和 MCP。
const standIn = `#!${process.execPath}
const fs = require("node:fs"), { execFileSync } = require("node:child_process");
const args = process.argv, emit = (record) => console.log(JSON.stringify(record));
if (!args.includes("-p")) { console.log("offline"); process.exit(0); }
if (args.includes("--no-session-persistence")) { emit({ type: "result", result: JSON.stringify({ title: "两份报告" }) }); process.exit(0); }
const said = args.at(-1), round = Number(said.match(/这是第 (\\d+) 轮/)?.[1] ?? (said.includes("本人用 /goal 定下了") ? 1 : 0));
emit({ type: "system", subtype: "init", session_id: "two-reports", permissionMode: "auto" });
const call = (name, params) => {
  const peer = JSON.parse(fs.readFileSync(args[args.indexOf("--mcp-config") + 1], "utf8")).mcpServers.alex;
  const input = [["initialize", {}], ["tools/call", { name, arguments: params }]].map(([method, params], i) => JSON.stringify({ jsonrpc: "2.0", id: i + 1, method, params }) + "\\n").join("");
  execFileSync(peer.command, peer.args, { input, env: { ...process.env, ...peer.env } });
};
const proves = (n, title, note = "逐行对过，一致") => call("alex_product", { result: { title: "两份报告的核对" }, products: [{ kind: "finding", title, note, for: [n] }] });
if (said.includes("你来独立核对")) { // 没参与的那一个：只写「已完成」的不算
  const empty = said.includes('"note": "已完成"');
  const verdict = ["| 标准 | 结论 | 依据 |", "|---|---|---|", "| 1 | 过 | 打开看过，逐行一致 |", empty ? "| 2 | 没过 | 只写了已完成，没有核对记录 |" : "| 2 | 过 | 打开看过，逐行一致 |"].join("\\n");
  setTimeout(() => { emit({ type: "result", result: verdict }); process.exit(0); }, 300);
  return;
}
if (round === 1) call("alex_owner_request", { action: "goal", milestones: ["甲报告逐行对过", "乙报告逐行对过"] });
if (round === 2) proves(1, "甲报告核对记录");
if (round === 3) proves(2, "乙报告核对记录", "已完成");
if (round === 4) proves(2, "乙报告核对记录");
const reply = { 1: "标准列好了，两份都找到了。", 2: "甲对完了，乙还没开始。", 3: "乙也对完了。", 4: "乙的核对记录补上了。" }[round] ?? "记下了，按新表头来。";
const slow = fs.existsSync(__dirname + "/slow") ? 4000 : 300;
setTimeout(() => emit({ type: "result", result: reply, usage: { input_tokens: 4000, output_tokens: 1000 } }), slow);
`;
test.use({ claude: standIn, sealed: true, entry: "domain" });

const bar = (page) => page.locator("[data-goal-bar]");
const say = async (page, words) => {
  await page.locator(".composer-editor [role=textbox]:visible").fill(words);
  await page.getByRole("button", { name: "发送消息" }).click();
};
async function begin(page, request) {
  const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } });
  expect(tier.ok(), await tier.text()).toBeTruthy();
  await page.goto("/c");
  const box = page.locator(".composer-editor [role=textbox]:visible");
  await box.fill("/");
  await expect(page.getByRole("listbox", { name: "命令" }).getByRole("option", { name: /\/goal/ })).toBeVisible();
  await box.press("Tab");
  await expect(box).toHaveValue("/goal ");
  await say(page, "/goal 核对两份报告");
  await expect(page).toHaveURL(/\/c\/thr_/);
  return new URL(page.url()).pathname.split("/").pop();
}

for (const width of [1440, 390]) {
  test(`域名入口 ${width}px 用 /goal 立目标，推到做完，中途补一句不断，只写「已完成」的被退回，最后由本人确认`, async ({ page, request, site }) => {
    test.setTimeout(150_000);
    await page.setViewportSize({ width, height: 870 });
    const id = await begin(page, request);
    // 他看到的是自己写的那句，给模型的那一长段不出现。
    await expect(page.locator("main")).toContainText("/goal 核对两份报告");
    await expect(bar(page)).toContainText("核对两份报告");
    await expect(bar(page)).toContainText("目标 0/2", { timeout: 20_000 });
    await expect(page.locator(".composer-editor [role=textbox]:visible")).toHaveAttribute("aria-placeholder", "补一句，目标不会断。说「停下」才停");
    // 第 1 轮收了尾再补话，这句才单独留下一行。
    await expect(bar(page)).toContainText("第 2 轮", { timeout: 20_000 });
    await say(page, "按新表头对");
    await expect(bar(page)).toContainText("目标 1/2", { timeout: 25_000 });
    await bar(page).getByRole("button", { name: "展开目标" }).click();
    await expect(bar(page).locator('[data-criterion="1"]')).toContainText("甲报告核对记录");
    await expect(bar(page).locator('[data-criterion="2"]')).toContainText("还没有证据");
    await expect(bar(page).locator("[data-goal-used]")).toContainText(/用了 \d.* token/);
    await capture(page, "goal-half");
    await expect(bar(page)).toContainText("另一个模型在逐条核对", { timeout: 25_000 });
    await capture(page, "goal-checked");
    await expect(bar(page)).toHaveAttribute("data-goal-bar", "reached", { timeout: 40_000 });
    await expect(bar(page)).toContainText("目标 2/2");
    await expect(page.locator("main")).toContainText("逐条打开成果核对过了，等你确认。");
    expect(await spill(bar(page))).toBeLessThanOrEqual(1);
    await expect(page.locator("main")).not.toContainText("本人用 /goal 定下了");
    await expect(page.locator("main")).not.toContainText("他不一定在看");
    await capture(page, "goal-reached");

    const thread = await (await request.get("/api/v1/threads/" + id)).json(), path = "/api/v1/missions/" + thread.thread.MissionID;
    const detail = async () => (await request.get(path)).json(), before = await detail();
    expect(before.pursuit.round).toBe(4);
    expect(before.mission.Status).toBe("active");
    expect(JSON.stringify(before.pursuit)).not.toMatch(/fingerprint|"word"|"tier"|"mark"/);

    // 换版重启以后不重做，也不再多做一轮。
    await site.restart();
    await page.reload();
    await expect(bar(page)).toHaveAttribute("data-goal-bar", "reached");
    await page.waitForTimeout(5500);
    expect((await detail()).pursuit.round).toBe(4);

    await bar(page).getByRole("link", { name: "去确认" }).click();
    await expect(page).toHaveURL(new RegExp("/missions/" + thread.thread.MissionID));
    await expect(openedItem(page)).toHaveAttribute("data-state", "review");
    await part(page, "进展");
    const rounds = page.getByRole("region", { name: "自动推进", exact: true });
    await expect(rounds).toContainText("看起来做完了");
    await expect(rounds.locator("[data-round]")).toHaveCount(4);
    await expect(rounds.locator('[data-round="2"]')).toContainText("甲对完了");
    await expect(rounds.locator('[data-round="3"]')).toContainText("乙也对完了");
    await expect(rounds.locator("[data-word]")).toContainText("记下了");
    await expect(rounds.locator('[data-check="refused"]')).toContainText("第 2 条：只写了已完成，没有核对记录");
    await expect(rounds.locator('[data-check="passed"]')).toHaveCount(1);
    await capture(page, "goal-rounds");
    await rounds.locator('[data-check="refused"]').getByText("看核对过程").click();
    await expect(page.locator("main").getByRole("row", { name: /2 没过 只写了已完成/ })).toBeVisible();
    await capture(page, "goal-check");
    await page.goBack();
    const check = await part(page, "验收");
    await check.getByRole("checkbox", { name: "甲报告逐行对过", exact: true }).check();
    await check.getByRole("checkbox", { name: "乙报告逐行对过", exact: true }).check();
    await check.getByRole("button", { name: "验收并完成" }).click();
    await expect.poll(async () => (await detail()).mission.Status).toBe("completed");
  });
}

test("域名入口 推到一半暂停，重启后还停着，点继续接着推；多少轮问一次能改，旁人看不到", async ({ page, request, site, outsider }) => {
  test.setTimeout(150_000);
  const id = await begin(page, request);
  await expect(bar(page)).toContainText("目标 0/2", { timeout: 20_000 });
  await bar(page).getByRole("button", { name: "暂停" }).click();
  await expect(bar(page)).toHaveAttribute("data-goal-bar", "paused");
  await expect(bar(page)).toContainText("你暂停了。");
  const mission = (await (await request.get("/api/v1/threads/" + id)).json()).thread.MissionID;
  const pursuit = async () => (await (await request.get("/api/v1/missions/" + mission)).json()).pursuit;
  const { round } = await pursuit();
  await site.restart();
  await page.reload();
  await page.waitForTimeout(6000);
  await expect(bar(page)).toHaveAttribute("data-goal-bar", "paused");
  expect((await pursuit()).round).toBe(round);
  await capture(page, "goal-paused");

  await bar(page).getByRole("button", { name: "展开目标" }).click();
  await bar(page).getByRole("button", { name: "满 20 轮问我" }).click();
  await page.getByRole("menuitemcheckbox", { name: "每 40 轮问我一次" }).click();
  await expect(bar(page).getByRole("button", { name: "满 40 轮问我" })).toBeVisible();

  const other = await outsider.get(site.hub + "/api/v1/missions/" + mission);
  if (other.ok()) expect((await other.json()).pursuit).toBeUndefined();
  else expect([401, 403]).toContain(other.status());
  expect([401, 403]).toContain((await outsider.post(site.hub + `/api/v1/missions/${mission}/pursuit`, { data: { action: "resume" } })).status());

  await bar(page).getByRole("button", { name: "继续" }).click();
  await expect(bar(page)).toHaveAttribute("data-goal-bar", "reached", { timeout: 80_000 });
  await expect(bar(page)).toContainText("目标 2/2");
});
