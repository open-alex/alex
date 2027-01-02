import { execFileSync } from "node:child_process";
import { mkdir, mkdtemp, realpath, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test as base, expect, capture, settledPanel } from "./fixture.js";
import { here, inPanel, openBar, panel, unfoldHere, openMade } from "./home.js";
import { batch, group, inGroup, itemRow, more, nextStep, noteOf, openedItem, part, view } from "./items.js";
import { publish } from "./publishing.js";
import { asks } from "./tools.js";

const test = base.extend({
  // 不放在 Alex 自己的数据目录里，那里的文件设备不交出来。
  repo: async ({}, use) => {
    const at = await realpath(await mkdtemp(join(tmpdir(), "alex-ux-shop-")));
    await use(at);
    await rm(at, { recursive: true, force: true });
  },
  roots: async ({ repo }, use) => use([repo]),
});
test.use({ entry: "domain" });

for (const width of [390, 1440]) {
  test(width + "px 一条对话做出两件事项：先看到做出了什么，图比前后，代码看差异，要改的送回原对话", async ({ page, request, hubHome, repo }) => {
    test.setTimeout(60_000);
    const git = (...args) => execFileSync("git", ["-C", repo, "-c", "user.name=a", "-c", "user.email=a@example.org", ...args]).toString().trim();
    git("init", "-q");
    await writeFile(join(repo, "cart.css"), ".pay { margin-left: 8px; }\n");
    git("add", ".");
    git("commit", "-qm", "begin");
    await writeFile(join(repo, "cart.css"), ".pay { margin-left: 0; }\n");
    git("commit", "-qam", "align");
    const commit = git("rev-parse", "HEAD");
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/");
    await page.screenshot({ path: join(repo, "before.png") });
    await page.goto("/progress");
    await page.screenshot({ path: join(repo, "after.png") });
    const tool = (result, products) => `[FAKE:TOOL:alex_product:${JSON.stringify({ result, products })}]`;
    const res = await request.post("/api/v1/chat/send", { data: { harness: "fake", cwd: repo, prompt: "结算按钮错开了，顺便查一下为什么会错开 " +
      tool({ title: "结算按钮不再错开", summary: "手机和桌面都对齐了，还没上线" }, [
        { kind: "code", title: "对齐按钮", note: "去掉多出来的边距", commit: commit.slice(0, 9), checked: "两种宽度都看过", unchecked: "真手机" },
        { kind: "picture", title: "结算页", note: "只截了按钮那一块", path: join(repo, "after.png"), before_path: join(repo, "before.png") },
      ]) + tool({ title: "查清为什么会错开", summary: "两处样式打架" }, [{ kind: "finding", title: "原因", note: "全局样式给按钮加了 8px 边距" }]) } });
    const { thread_id } = await res.json();
    const results = async () => (await (await request.get("/api/v1/results")).json()).results;
    await expect.poll(async () => (await results()).map((r) => r.state).join()).toBe("done,done");

    // 同一对话的两个明确产物分别列出。只有本地提交时，不能把结果页的 done 当成上线。
    expect((await request.put("/api/v1/desk", { data: { on: true } })).ok()).toBeTruthy();
    await page.goto("/");
    await openBar(page);
    await openMade(page);
    const code = here(page, "结算按钮不再错开"), at = (state) => code.locator(`[data-item][data-state=${state}]`);
    await expect(inPanel(page, "review").locator("[data-item]")).toHaveCount(2);
    await expect(at("review"), "只有本地提交，不算上线").toHaveCount(1);
    await unfoldHere(page, "结算按钮不再错开");
    await expect(code).toContainText("有一处没验证");
    await expect(code).toContainText("真手机");
    await expect(code).not.toContainText("已上线");
    await expect(code).toBeInViewport();
    await capture(page, "desk-commit-" + width);

    // 概览里直接看得到东西；全部事项也是它。
    const row = (title) => itemRow(page, title);
    await page.goto("/results?as=out");
    const shots = page.locator("[data-gallery] [data-item]");
    await expect(shots).toHaveCount(3);
    const shot = shots.filter({ hasText: "结算页" });
    await expect(shot).toContainText("结算按钮不再错开");
    await expect.poll(() => shot.locator("img").evaluate((el) => el.naturalWidth)).toBeGreaterThan(0);
    await capture(page, "results-overview-" + width);
    await page.getByRole("button", { name: "回到清单" }).click();
    await expect(itemRow(page)).toHaveCount(2);
    const search = page.getByRole("searchbox", { name: "搜标题、编号、成果或原话" });
    await search.fill(commit.slice(0, 16));
    await expect(itemRow(page)).toHaveCount(1);
    await search.fill("");
    await expect(itemRow(page)).toHaveCount(2);
    await row("结算按钮不再错开").click();

    const main = openedItem(page), shown = page.locator("[data-product-view]");
    await expect(main.getByRole("heading", { name: "结算按钮不再错开" })).toBeVisible();
    await expect(main.getByRole("region", { name: "靠得住吗" }).getByRole("listitem").filter({ hasText: "两种宽度都看过" })).toContainText("验证过");
    await expect(main.getByRole("region", { name: "靠得住吗" }).getByRole("listitem").filter({ hasText: "真手机" })).toContainText("没验证");
    await expect((await part(page, "对话与来源")).locator("[data-said]")).toContainText("结算按钮错开了，顺便查一下为什么会错开");
    await part(page, "成果");
    await main.getByRole("tab", { name: /结算页/ }).click();
    await expect(shown.locator("img")).toHaveCount(2);
    await expect(shown).toContainText("改前");
    await expect.poll(() => shown.locator("img").evaluateAll((all) => all.every((el) => el.naturalWidth > 0))).toBe(true);
    await capture(page, "results-picture-" + width);
    await main.getByRole("tab", { name: /对齐按钮/ }).click();
    await main.getByRole("button", { name: /cart\.css/ }).click();
    await expect(shown).toContainText("margin-left: 0;");
    await expect(shown).toContainText("margin-left: 8px;");
    await capture(page, "results-code-" + width);

    // 发布工具写了什么，页面自己跟上。
    const board = async (state, more) => { await mkdir(join(hubHome, "publishing"), { recursive: true }); await writeFile(join(hubHome, "publishing", "shop.json"), JSON.stringify({ items: [{ commit, title: "align", state, ...more }] })); };
    await board("queued");
    await expect(shown).toContainText("排队上线", { timeout: 10_000 });
    await expect(main).toContainText("对齐按钮：排队上线");
    await page.goto("/");
    await openBar(page);
    await expect(inPanel(page, "doing"), "排着队的还在路上").toContainText("结算按钮不再错开");
    await page.getByRole("link", { name: "全部事项" }).click();
    await view(page, "全部");
    await expect(inGroup(page, "doing")).toContainText("结算按钮不再错开");
    await expect(noteOf(inGroup(page, "doing"))).toContainText("正在等待发布");
    await expect(group(page, "review")).toContainText("查清为什么会错开");
    await expect(row("结算按钮不再错开")).toHaveCount(1);
    await capture(page, "progress-pending-" + width);
    await row("结算按钮不再错开").click();
    await board("live", { version: "3.1.4", at: new Date().toISOString() });
    await expect(shown).toContainText("上线 3.1.4", { timeout: 10_000 });
    await expect(shown.getByRole("group", { name: "已经上线" }).or(shown.locator("[data-track=live]")).first()).toBeVisible();

    await page.goto("/");
    await openBar(page);
    await openMade(page);
    await expect(at("review")).toHaveCount(1);
    await unfoldHere(page, "查清为什么会错开");
    await expect(noteOf(code)).toContainText(/上线前的回复.*\d+:\d+.*手机和桌面都对齐了，还没上线/);
    await unfoldHere(page, "结算按钮不再错开");
    await expect(code).toContainText("真手机");
    await capture(page, "desk-live-" + width);
    // 上线了的也收得掉，不用等它自己消失。
    for (const name of ["完成", "放下"]) await code.getByRole("button", { name, exact: true }).click({ trial: true });
    await page.getByRole("link", { name: "全部事项" }).click();
    await expect(group(page, "review")).toContainText("结算按钮不再错开");
    await expect(noteOf(row("结算按钮不再错开"))).toContainText(/上线前的回复.*\d+:\d+.*手机和桌面都对齐了，还没上线/);
    await expect(noteOf(row("查清为什么会错开"))).not.toContainText("上线前的回复");
    await row("查清为什么会错开").click();
    await expect(nextStep(page)).toBeVisible();
    await expect(main).not.toContainText("真手机");
    await expect(main).not.toContainText("上线前的回复");
    await page.goto("/missions");
    await row("结算按钮不再错开").click();
    await expect(nextStep(page)).toContainText("有一处没验证");
    await expect(nextStep(page)).toContainText("真手机");
    await expect(main.locator("dl")).toContainText("已上线");
    await expect(main.getByRole("region", { name: "说明" })).toContainText(/上线前写的.*手机和桌面都对齐了，还没上线/);
    await capture(page, "progress-live-" + width);
    await page.goto("/");
    await openBar(page);
    await (await unfoldHere(page, "结算按钮不再错开")).getByRole("link", { name: "看这件事的全部" }).click();
    await expect(main).toBeVisible();

    // 要改的送回做它的那条对话。
    await main.getByRole("textbox", { name: "哪里要改" }).fill("再往右 2px");
    await main.getByRole("button", { name: "发送" }).click();
    await expect(page.locator(".toast")).toContainText("已送到原来的对话");
    await expect.poll(async () => JSON.stringify((await (await request.get("/api/v1/threads/" + thread_id)).json()).messages)).toContain("里的「对齐按钮」要改：再往右 2px");

    // 改名，再去同一条对话的另一件，不要它了。
    await more(page, "改名");
    await page.getByRole("textbox", { name: "事项名称" }).fill("结算按钮对齐了");
    await page.getByRole("button", { name: "保存" }).click();
    await expect(main.getByRole("heading", { name: "结算按钮对齐了" })).toBeVisible();
    await (await part(page, "对话与来源")).getByRole("link", { name: "查清为什么会错开" }).click();
    await expect(main.getByRole("heading", { name: "查清为什么会错开" })).toBeVisible();
    await part(page, "成果");
    await expect(main).toContainText("全局样式给按钮加了 8px 边距");
    await more(page, "不要了");
    await expect(main).toHaveAttribute("data-state", "off");
    await expect(nextStep(page).getByRole("button", { name: "恢复" })).toBeVisible();
    await expect.poll(async () => (await results()).length).toBe(1);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
  });
}

for (const width of [1440, 390]) {
  test(width + "px 目标的第一批没上成，接着在做：总台和事项页都只在一组里有一行", async ({ page, request, hubHome, repo }) => {
    await page.setViewportSize({ width, height: 900 });
    const git = (...args) => execFileSync("git", ["-C", repo, "-c", "user.name=a", "-c", "user.email=a@example.org", ...args]).toString().trim();
    git("init", "-q");
    git("commit", "-qm", "first", "--allow-empty");
    const commit = git("rev-parse", "HEAD");
    expect((await request.put("/api/v1/desk", { data: { on: true } })).ok()).toBeTruthy();
    await publish(hubHome, [{ commit, title: "第一批", state: "failed", reason: "首次检查没有通过" }]);
    const say = async (prompt, thread_id) => {
      const sent = await request.post("/api/v1/chat/send", { data: { harness: "fake", cwd: repo, prompt, thread_id } });
      expect(sent.ok(), await sent.text()).toBeTruthy();
      return (await sent.json()).thread_id;
    };
    const material = { result: { title: "第一批", summary: "提交了" }, products: [{ kind: "code", title: "第一批", note: "提交了", commit }] };
    const thread = await say(asks("分三批做", "goal", { goal: "三批都上线" }) + " [FAKE:TOOL:alex_product:" + JSON.stringify(material) + "]");
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + thread)).json()).thread.Status).toBe("completed");
    const product = async () => (await (await request.get("/api/v1/results")).json()).results[0].products[0].state;
    await expect.poll(product, { timeout: 10000 }).toBe("failed");
    await say("改好再上一次 [FAKE:SLOW]", thread);
    await page.goto("/");
    await openBar(page);
    await expect(inPanel(page, "doing").locator("[data-item]")).toHaveCount(1);
    await expect(panel(page).locator("[data-item]"), "同一件事不在两组里").toHaveCount(1);
    await capture(page, "goal-one-row-" + width);
    await page.goto("/missions?view=all");
    await expect(inGroup(page, "doing")).toHaveCount(1);
    await expect(itemRow(page), "同一件事不在两组里").toHaveCount(1);
  });
}

test("合批发布只算线上版本实际包含的提交，首页和结果页一致", async ({ page, request, hubHome, repo }) => {
  const git = (...args) => execFileSync("git", ["-C", repo, "-c", "user.name=a", "-c", "user.email=a@example.org", ...args]).toString().trim();
  git("init", "-q", "-b", "main");
  git("remote", "add", "origin", "https://example.org/team/site.git");
  const save = (title) => {
    git("commit", "-qm", title, "--allow-empty");
    return git("rev-parse", "HEAD");
  };
  const previous = save("previous");
  git("switch", "-qc", "work");
  const change = save("change");
  git("switch", "-q", "main");
  save("another change");
  git("merge", "-q", "--no-ff", "-m", "batch", "work");
  const batch = git("rev-parse", "HEAD");
  expect((await request.put("/api/v1/desk", { data: { on: true } })).ok()).toBeTruthy();
  const material = { result: { title: "打印页" }, products: [{ kind: "code", title: "打印布局", note: "修复分页", commit: change }] };
  expect((await request.post("/api/v1/chat/send", { data: { harness: "fake", cwd: repo, prompt: "修复分页 [FAKE:TOOL:alex_product:" + JSON.stringify(material) + "]" } })).ok()).toBeTruthy();
  await page.goto("/");
  await openBar(page);
  await openMade(page);
  const row = here(page, "打印页"), is = (state) => expect(row.locator(`[data-item][data-state=${state}]`)).toHaveCount(1, { timeout: 10000 });
  await is("review");
  const publish = async (commit, version, ...attempts) => {
    await mkdir(join(hubHome, "publishing"), { recursive: true });
    await writeFile(join(hubHome, "publishing", "print.json"), JSON.stringify({ repository: "example.org/team/site", items: [{ commit, state: "live", version }, ...attempts] }));
  };
  await publish(previous, "1.0");
  await is("stuck");
  await expect(row).toContainText("未在发布记录中匹配到这个提交");
  const failed = { commit: change, state: "failed", reason: "首次检查没有通过" };
  await publish(previous, "1.0", failed);
  await expect(row).toContainText(failed.reason, { timeout: 10000 });
  await is("stuck");
  await page.getByRole("link", { name: "全部事项" }).click();
  await expect(group(page, "stuck")).toContainText(failed.reason);
  await expect(group(page, "you")).toHaveCount(0);
  await page.goto("/");
  await openBar(page);
  await publish(batch, "2.0", failed);
  await is("review");
  await capture(page, "batch-delivered");
  await (await unfoldHere(page, "打印页")).getByRole("link", { name: "看这件事的全部" }).click();
  await expect(openedItem(page).locator("dl")).toContainText("已上线");
  await expect(page.locator("[data-product-view]")).toContainText("上线 2.0");
});

for (const width of [1440, 390]) {
  test(width + "px 清单列出未验证项，逐条证据与本人勾选分开", async ({ page, request }) => {
    const title = "核对到货清单", missing = "核实签收数量";
    const milestones = ["核对品名", "核对数量", "计算合计", missing];
    const created = await request.post("/api/v1/missions", { data: { title, goal: title, milestones } });
    const mission = (await created.json()).mission.ID;
    const unchecked = "仓库没有上传签收单，尚不能核实实际收到的数量，需要收货人提供签收记录。";
    const report = {
      result: { title, summary: "两种水果，账面合计 10 件" },
      products: [{ kind: "finding", title: "库存汇总", note: "青柠 4 件，苹果 6 件", unchecked }],
      milestones: [
        { number: 1, evidence: "inventory.txt 有青柠和苹果" },
        { number: 2, evidence: "第 1 行 4 件，第 2 行 6 件" },
        { number: 3, evidence: "4 + 6 = 10" },
        { number: 4, reason: "没验证，缺少签收单" },
      ],
    };
    expect((await request.put("/api/v1/desk", { data: { on: true } })).ok()).toBeTruthy();
    const sent = await request.post("/api/v1/chat/send", { data: { harness: "fake", mission_id: mission,
      prompt: "核对库存 [FAKE:TOOL:alex_product:" + JSON.stringify(report) + "]" } });
    expect(sent.ok()).toBeTruthy();
    await page.setViewportSize({ width, height: 900 });
    const shots = async (name) => {
      for (const colorScheme of ["light", "dark"]) {
        await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
        await expect(page.locator("html")).toHaveAttribute("data-theme", colorScheme);
        await settledPanel(page.locator("body"));
        await capture(page, name + "-" + width + "-" + colorScheme);
      }
    };
    await page.goto("/");
    await openBar(page);
    const row = await unfoldHere(page, title);
    await expect(inPanel(page, "review").locator("[data-item]")).toHaveCount(1);
    await expect(row).toContainText("还缺 1 条证据");
    await expect(row).toContainText(missing);
    await expect(row.getByRole("button", { name: "完成", exact: true }), "没逐条核对过，不能一下就收掉").toHaveCount(0);
    expect(await panel(page).evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    await shots("evidence-home");
    await page.getByRole("link", { name: "全部事项" }).click();
    await expect(itemRow(page, title)).toHaveAttribute("data-state", "review");
    await itemRow(page, title).click();
    await expect(nextStep(page)).toContainText("还缺 1 条证据");
    await expect(nextStep(page)).toContainText(missing);
    // 有完成标准的，打开先看标准；做出来的东西在旁边那一页。
    await expect(openedItem(page).getByRole("tab", { name: /^目标与验收/ })).toHaveAttribute("aria-selected", "true");
    await part(page, "成果");
    const trust = openedItem(page).getByRole("region", { name: "靠得住吗" });
    await expect(trust).toContainText("3 / 4 条标准有证据");
    await expect(trust).toContainText("缺：4. " + missing);
    await expect(trust.getByRole("listitem").filter({ hasText: unchecked })).toContainText("没验证");
    await shots("evidence-result");
    await trust.getByRole("button", { name: "看完成标准" }).click();
    const review = page.locator("[data-mission-review]");
    await expect(review).toHaveAttribute("data-milestone-evidence", "");
    await expect(review).toContainText("3/4 条有证据");
    await expect(review, "执行器给的证据，不算本人核对过").toContainText("你已核对 0 / 4");
    await expect(review.getByRole("listitem").filter({ hasText: missing })).toContainText(report.milestones[3].reason);
    await expect(review.getByRole("listitem").filter({ hasText: milestones[2] })).toContainText("4 + 6 = 10");
    await expect(review.locator("input:checked, [role=checkbox][aria-checked=true]")).toHaveCount(0);
    await expect(page.getByRole("checkbox", { name: missing, exact: true })).not.toBeChecked();
    await review.scrollIntoViewIfNeeded();
    await shots("evidence-review");
    // An open result and the owner's checklist must both follow the new wording.
    const changed = await request.post("/api/v1/missions/" + mission + "/revise", {
      data: { goal: title, milestones: [milestones[2], "核对批次"] },
    });
    expect(changed.ok()).toBeTruthy();
    await expect(review).toContainText("1/2 条有证据");
    await expect(review.getByRole("listitem").filter({ hasText: milestones[2] })).toContainText("4 + 6 = 10");
    await expect(review.getByRole("listitem").filter({ hasText: "核对批次" })).toContainText("未提供证据");
    await part(page, "成果");
    await expect(trust).toContainText("1 / 2 条标准有证据");
    await expect(trust).toContainText("缺：2. 核对批次");
  });
}

for (const guarded of [false, true]) test(guarded ? "一起算完成，没逐项确认的那件留下并说明原因" : "上线了的一起算完成，刷新后仍清空", async ({ page, request, hubHome, repo }) => {
  const git = (...args) => execFileSync("git", ["-C", repo, "-c", "user.name=a", "-c", "user.email=a@example.org", ...args]).toString().trim();
  git("init", "-q", "-b", "main");
  const items = [];
  const post = async (path, data) => {
    const response = await request.post("/api/v1/" + path, { data });
    expect(response.ok(), await response.text()).toBeTruthy();
    return response.json();
  };
  for (const title of ["运单导出", "运单筛选", "运单打印", "运单详情"]) {
    git("commit", "-qm", title, "--allow-empty");
    const commit = git("rev-parse", "HEAD");
    const mission_id = guarded && !items.length
      ? (await post("missions", { title, goal: title, milestones: ["逐张核对运单"] })).mission.ID : undefined;
    const material = { result: { title, summary: title + "已更新" }, products: [{ kind: "code", title, note: "已提交", commit }] };
    const sent = await post("chat/send", { harness: "fake", cwd: repo, mission_id, prompt: title + " [FAKE:TOOL:alex_product:" + JSON.stringify(material) + "]" });
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + sent.thread_id)).json()).thread.Status).toBe("completed");
    items.unshift({ title, state: "live", version: "1.2", commit });
  }
  await mkdir(join(hubHome, "publishing"), { recursive: true });
  await writeFile(join(hubHome, "publishing", "orders.json"), JSON.stringify({ items }));
  expect((await request.put("/api/v1/desk", { data: { on: true } })).ok()).toBeTruthy();
  const receipts = async () => ((await (await request.get("/api/v1/progress")).json()).desk ?? []).filter(item => item.released);
  await expect.poll(async () => (await receipts()).length).toBe(4);
  await page.goto("/");
  await openBar(page);
  await expect(inPanel(page, "review").locator("[data-count]")).toHaveText("4");
  await page.getByRole("link", { name: "全部事项" }).click();
  const left = inGroup(page, "review");
  await expect(left).toHaveCount(4);
  await (await batch(page, ...items.map((it) => it.title))).getByRole("button", { name: "完成", exact: true }).click();
  if (guarded) {
    await expect(page.locator("main").getByRole("alert")).toContainText(/运单导出.*请逐项确认验收条件/);
    await capture(page, "not-reviewed");
  }
  await expect(left).toHaveCount(guarded ? 1 : 0);
  if (guarded) await expect(left).toContainText("运单导出");
  expect((await receipts()).map(item => item.title)).toEqual(guarded ? ["运单导出"] : []);
  await page.goto("/");
  await openBar(page);
  if (guarded) await openMade(page);
  await expect(here(page)).toHaveCount(guarded ? 1 : 0);
});

const name = (i) => "整理第 " + i + " 份账单";
/** 先读四十件。比它们都早的那一件，进展里虽然有，也等读到那里再列，不单独跳到前面来。 */
const FIRST = 40;
/** 一条对话先对最早那份，另一条一次对完剩下的。 */
async function bills(request, many) {
  const made = Array.from({ length: many }, (_, i) => "[FAKE:TOOL:alex_product:" + JSON.stringify({ result: { title: name(i), summary: "第 " + i + " 份已对好" }, products: [{ kind: "finding", title: "对账 " + i, note: i ? "金额一致" : "差了一张 Receipt" }] }) + "]");
  const done = async () => (await (await request.get("/api/v1/results")).json()).results.filter((r) => r.state === "done").length;
  for (const [prompt, all] of [["先对最早那份 " + made[0], 1], ["把剩下的账单都对一遍 " + made.slice(1).join(""), many]]) {
    expect((await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt } })).ok()).toBeTruthy();
    await expect.poll(done, { timeout: 30_000 }).toBe(all);
  }
}

for (const width of [1440, 390]) {
  test(width + "px 事项多了也一件不少：先看最前面的，再看、搜索和上下件都找得到最早那件", async ({ page, request }) => {
    const many = 45;
    await bills(request, many);
    // 哪一页都不该把全部事项读回来。
    const sent = [];
    page.on("response", async (res) => { if (new URL(res.url()).pathname === "/api/v1/results") sent.push((await res.json()).results.length); });
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/missions?view=done");
    const rows = itemRow(page);
    await expect(rows.first()).toContainText(name(many - 1));
    await expect(rows).toHaveCount(FIRST);
    await capture(page, "results-many-" + width);
    expect(sent.length).toBeGreaterThan(0);
    expect(Math.max(...sent)).toBeLessThanOrEqual(40);

    const search = page.getByRole("searchbox", { name: "搜标题、编号、成果或原话" });
    await search.fill("receipt");
    await expect(rows).toHaveCount(1);
    await expect(rows).toContainText(name(0));
    await search.fill("没有这回事");
    await expect(page.getByText("没有匹配的事项")).toBeVisible();
    await search.fill("");
    await expect.poll(() => rows.count(), "清空以后原来的都在").toBeGreaterThanOrEqual(FIRST);
    await rows.last().scrollIntoViewIfNeeded();
    await expect(rows, "拉到底就接着读").toHaveCount(many);
    await expect(page.locator("[data-older]")).toHaveCount(0);

    // 最早那件是最后一件：没有下一件，往上一件件走得回去。
    await rows.last().click();
    const main = openedItem(page), up = page.getByRole("button", { name: "上一件" }), down = page.getByRole("button", { name: "下一件" });
    await expect(main).toContainText("差了一张 Receipt");
    await expect(down).toBeDisabled();
    for (const i of [1, 2]) {
      await up.click();
      await expect(main.getByRole("heading", { name: name(i) })).toBeVisible();
    }
    await down.click();
    await expect(main.getByRole("heading", { name: name(1) })).toBeVisible();
  });
}

/** 开着列表，读得到。cut 断网，again 恢复后按重试。 */
async function opened(page, request, many) {
  await bills(request, many);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/results");
  const url = "**/api/v1/results?*", cut = (route) => route.abort(), lost = page.locator("[data-older], [role=alert]").filter({ has: page.getByRole("button", { name: "重试" }) }).first();
  const at = {
    url, lost, rows: itemRow(page), search: page.getByRole("searchbox", { name: "搜标题、编号、成果或原话" }), none: page.getByText("没有匹配的事项"),
    cut: () => page.route(url, cut),
    again: async () => { await page.unroute(url, cut); await lost.getByRole("button", { name: "重试" }).click(); },
  };
  await expect(at.rows).toHaveCount(Math.min(many, FIRST));
  return at;
}

test("390px 再看一些没读到时，看到的那些还在，重试接着看", async ({ page, request }) => {
  const { cut, again, lost, rows } = await opened(page, request, 45);
  await cut();
  await rows.last().scrollIntoViewIfNeeded();
  await expect(lost).toBeVisible({ timeout: 15_000 });
  await expect(rows).toHaveCount(FIRST);
  await capture(page, "results-more-lost");
  await again();
  await expect(rows).toHaveCount(45);
  await expect(lost).toHaveCount(0);
});

test("390px 搜索没读到时，搜索框、打的字和原来的列表都还在，重试找得到", async ({ page, request }) => {
  const { cut, again, lost, rows, search, none } = await opened(page, request, 3);
  await cut();
  await search.fill("receipt");
  await expect(lost).toBeVisible();
  await expect(search).toHaveValue("receipt");
  await expect(rows, "已经读到的里面照样找得到").toHaveCount(1);
  await expect(none).toHaveCount(0);
  await capture(page, "results-search-lost");
  await again();
  await expect(rows).toHaveCount(1);
  await expect(lost).toHaveCount(0);
});

test("390px 上一个词没找到，换个词还在找时不说没有", async ({ page, request }) => {
  const { url, rows, search, none } = await opened(page, request, 3);
  await search.fill("没有这回事");
  await expect(none).toBeVisible();
  let answer;
  const asked = new Promise((asks) => page.route(url, (route) => { answer = () => route.fallback(); asks(); }));
  await search.fill("也没有这回事");
  await asked;
  await expect(none).toHaveCount(0);
  await expect(page.getByText("正在找…")).toBeVisible();
  await answer();
  await expect(none).toBeVisible();
  await search.fill("账单");
  await expect(rows, "读到过的不用等").toHaveCount(3);
});

test("390px 下一件还没读到时连按，走到哪件就是哪件，返回一次就回到清单", async ({ page, request }) => {
  await bills(request, 4);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/results");
  await expect(itemRow(page)).toHaveCount(4);
  const list = page.url();
  await itemRow(page).first().click();
  const down = page.getByRole("button", { name: "下一件" }), heading = (i) => openedItem(page).getByRole("heading", { name: name(i) });
  await expect(heading(3)).toBeVisible();
  const first = page.url();
  await expect(down).toBeVisible();
  let answer;
  const held = new Promise((done) => { answer = done; });
  await page.route("**/api/v1/results/*", async (route) => { await held; await route.fallback(); });
  for (let i = 0; i < 3; i++) await down.click();
  answer();
  await expect(heading(0), "按了三下就往下走了三件").toBeVisible();
  await expect(openedItem(page)).toContainText("差了一张 Receipt");
  expect(page.url()).not.toBe(first);
  await page.goBack();
  await expect(page).toHaveURL(list);
  await expect(itemRow(page)).toHaveCount(4);
});

test("进度页开着时在别处关掉总台，做出来的那些马上补上", async ({ page, request }) => {
  await bills(request, 2);
  const desk = async (on) => expect((await request.put("/api/v1/desk", { data: { on } })).ok()).toBeTruthy();
  await desk(true);
  await page.goto("/missions?view=all");
  await expect(inGroup(page, "review"), "总台开着时等他看过").toHaveCount(2);
  await desk(false);
  await expect(inGroup(page, "done")).toHaveCount(2);
  await expect(itemRow(page)).toHaveCount(2);
});
