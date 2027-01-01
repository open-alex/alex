import { checkCardWidth } from "./card-width.js";
import { test, expect, capture } from "./fixture.js";
import { arrange, inGroup, showAll } from "./sidebar.js";
import { asks } from "./tools.js";
import { execFileSync } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";

test.use({ initialPermission: "auto" });

test.use({ entry: "domain" });

async function says(page, text) {
  await page.locator(".composer-editor [role=textbox]:visible").fill(text);
  await page.getByRole("button", { name: "发送消息" }).click();
  await expect(page).toHaveURL(/\/c\/thr_/);
}

const wide = (page) => page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth);

for (const width of [1440, 390]) {
  test(width + "px 交接清单的条目用足整行，日期不断开", async ({ page, request }) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    const title = "检查本周所有交接记录的更新情况，截止 2026-12-31，确认附件齐全";
    // 早期交接清单只有登记的条目，没有一次执行。
    const sent = await request.post("/api/v1/chat/send", { data: { prompt: "列出待办事项", harness: "fake" } });
    const { thread_id } = await sent.json();
    await page.route("**/api/v1/threads/" + thread_id + "?*", async route => {
      const response = await route.fetch();
      const json = await response.json();
      json.handover = { state: "list", items: [{ mission_id: "manual", title, to: "/missions/manual", state: "idle", label: "待开始" }] };
      await route.fulfill({ response, json });
    });
    await page.goto("/c/" + thread_id);
    const list = page.locator('[data-handover="list"]');
    const row = list.getByRole("listitem").filter({ hasText: title });
    const link = row.getByRole("link");
    await expect(link).toBeInViewport();
    await capture(page, "handover-list");
    expect((await link.boundingBox()).width).toBeGreaterThanOrEqual((await row.boundingBox()).width - 1);
    expect(await link.getByText("2026-12-31", { exact: true }).evaluate(el => el.getClientRects().length)).toBe(1);
  });

  test(width + "px 说一句都做掉：看到名单，一件件做下去，中途叫停，留下一份回执，重启后还是这些", async ({ page, request, site }) => {
    test.setTimeout(120_000);
    await page.setViewportSize({ width, height: 900 });
    const goal = async (title) => {
      const r = await request.post("/api/v1/missions", { data: { title, goal: title } });
      expect(r.ok(), await r.text()).toBeTruthy();
      return (await r.json()).mission.ID;
    };
    // One that broke off, one that can be done, one that asks, two that take a while, and two that do not get their turn.
    await page.goto("/c");
    await says(page, "整理值班手册 [FAKE:503]");
    const broken = page.url().split("/").at(-1);
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + broken)).json()).thread.Status).toBe("failed");
    const goals = [];
    for (const title of ["核对附件", "发布新版本 [FAKE:APPROVAL]", "汇总本周反馈 [FAKE:SLOW]", "写一页说明 [FAKE:SLOW]", "清理旧分支", "补齐目录"])
      goals.push(await goal(title));

    await page.goto("/c");
    await says(page, asks("没完成的都做掉", "take_over"));
    const receipt = page.locator("[data-owner-receipt]");
    await expect(receipt).toContainText("没完成的有 7 件");
    await expect(receipt).toContainText("每件只做一轮");
    const list = page.locator("[data-handover]");
    const group = (state) => list.locator(`[data-handover-group=${state}]`);
    await expect(list).toContainText("正在接着做没完成的");
    await expect(page.locator(".composer-editor [role=textbox]:visible")).toHaveAttribute("aria-placeholder", /不用等这些做完/); // nothing runs here itself
    await expect(group("queued")).toContainText("清理旧分支");
    await checkCardWidth(list, "list");
    await capture(page, "list");

    // One is taken out before its turn.
    await list.getByRole("button", { name: "不做「补齐目录」" }).click();
    await expect(group("left")).toContainText("你说了不做这件");

    await expect(group("answered")).toContainText("核对附件", { timeout: 20_000 });
    await expect(group("failed")).toContainText("整理值班手册");
    await expect(group("owner")).toContainText("发布新版本", { timeout: 20_000 });
    await expect(group("doing").getByRole("listitem")).toHaveCount(2, { timeout: 20_000 });
    await expect(group("queued")).toContainText("清理旧分支");
    expect(await wide(page)).toBeLessThanOrEqual(1);
    await list.scrollIntoViewIfNeeded();
    await checkCardWidth(list, "under-way");
    await capture(page, "under-way");

    await list.getByRole("button", { name: "停止", exact: true }).click();
    const last = receipt.last();
    await expect(last).toContainText("你叫停了", { timeout: 20_000 });
    await expect(list).toHaveCount(0); // the receipt has it all
    for (const part of ["你叫停了", "做了一轮，等你看 · 1", "没做成 · 1", "停下了 · 3", "没轮到 · 1", "没动 · 1"]) await expect(last).toContainText(part);
    await last.scrollIntoViewIfNeeded();
    await capture(page, "receipt");
    const steps = async () => Promise.all(goals.map(async (id) => ((await (await request.get("/api/v1/missions/" + id)).json()).mailbox ?? []).length));
    const before = await steps();
    expect(before).toEqual([1, 1, 1, 1, 0, 0]);
    const said = await last.innerText();

    await site.restart();
    await page.reload();
    await expect(receipt).toHaveCount(2);
    expect(await receipt.last().innerText()).toBe(said);
    await expect(list).toHaveCount(0);
    await expect(page.getByRole("button", { name: "停止执行" })).toHaveCount(0);
    await page.waitForTimeout(11_000); // two more looks at what could begin
    expect(await steps()).toEqual(before);

    await receipt.last().getByRole("link", { name: "核对附件" }).click();
    await expect(page.locator("main")).toContainText("只做一轮，做完等你看");
    await expect(page.locator("[data-came-from]")).toContainText("没完成的都做掉");
    expect(await wide(page)).toBeLessThanOrEqual(1);
    await capture(page, "one-piece");
    await page.locator("[data-came-from]").click();
    await expect(receipt.last()).toBeVisible();
  });
}

test("说完就离开，回来时已经做完，要批准的那件还等着，批准后接着做完", async ({ page, request }) => {
  for (const title of ["核对附件", "发布新版本 [FAKE:APPROVAL]"])
    expect((await request.post("/api/v1/missions", { data: { title, goal: title } })).ok()).toBeTruthy();
  await page.goto("/c");
  const desktop = page.viewportSize().width > 1000;
  if (desktop) {
    await expect(page.getByRole("group", { name: "按状态筛选" }).getByRole("button", { name: "最近" })).toHaveAttribute("aria-pressed", "true");
    await page.getByRole("button", { name: /^分组 ·/ }).click();
    const menu = page.getByRole("menu", { name: "分组" });
    await expect(menu.getByRole("menuitemradio", { name: "平铺" })).toBeVisible();
    await expect(menu.getByRole("menuitemradio", { name: "按状态" })).toHaveCount(0);
    await page.keyboard.press("Escape");
    await expect(menu).toBeHidden();
    await showAll(page);
    await arrange(page, "按状态");
  }
  await says(page, asks("没完成的都做掉，我去睡了", "take_over"));
  await expect(page.locator("[data-owner-receipt]")).toContainText("没完成的有 2 件");
  const at = page.url();
  // Wherever he goes meanwhile, it counts as going on.
  if (desktop) {
    await expect(inGroup(page, "s:run").locator(`[data-thread="${at.split("/").at(-1)}"]`)).toHaveAttribute("title", /正在接着做没完成的/);
  }
  await page.goto("/progress");
  await expect(page.locator("[data-progress-lane=doing]")).toContainText("正在接着做没完成的");
  await expect(page.locator("main").getByText("没完成的都做掉，我去睡了")).toHaveCount(1); // and not as just done as well
  await capture(page, "progress");
  const thread = async () => (await request.get("/api/v1/threads/" + at.split("/").at(-1))).json();
  await expect.poll(async () => (await thread()).handover.state, { timeout: 30_000 }).toBe("ended");
  await page.goto(at);
  const last = page.locator("[data-owner-receipt]").last();
  await expect(last).toContainText("做了一轮，等你看 · 1");
  await expect(last).toContainText("等你 · 1");
  await last.getByRole("link", { name: /发布新版本/ }).click();
  await page.locator("[data-approval-card]").getByRole("button", { name: "批准", exact: true }).click();
  await expect(page.locator("[data-approval-card]")).toHaveCount(0);
  await expect.poll(async () => (await thread()).handover.items.filter((it) => it.state === "answered").length, { timeout: 30_000 }).toBe(2);
  await page.goto(at);
  await expect(last).toContainText("等你 · 1"); // it tells how things stood then
  await expect(page.locator("[data-handover]")).toHaveCount(0);
  await capture(page, "after-approval");
});

test("先记着不开工：建成一件待开始的事，说都做掉时才开始", async ({ page }) => {
  await page.goto("/c");
  await says(page, asks("记一件事，先别开工：month 加 --json", "later", { goal: "month 加 --json" }));
  const receipt = page.locator("[data-owner-receipt]");
  await expect(receipt).toContainText("记下了，还没开工：「month 加 --json」");
  await capture(page, "noted");
  await receipt.getByRole("link", { name: "事项页" }).click();
  await expect(page).toHaveURL(/\/missions\/mis_/);
  await expect(page.locator("main")).toContainText("month 加 --json");
  await page.goto("/progress");
  await page.getByText("其他 · 1").click();
  await expect(page.locator("[data-progress-state=idle] article")).toContainText("month 加 --json");
  await page.goto("/c");
  await says(page, asks("把前面没做完的都做掉", "take_over"));
  await expect(receipt.first()).toContainText("还没开始");
  await expect(receipt.last()).toContainText("做了一轮，等你看 · 1", { timeout: 30_000 });
});

for (const width of [1440, 390]) {
  test(width + "px 叫停过的列出来不动，点名才接着做；它占着目录时在这里说话也马上有回应", async ({ page, request, hubHome }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width, height: 900 });
    const send = async (prompt) => {
      const r = await request.post("/api/v1/chat/send", { data: { prompt, cwd: hubHome } });
      expect(r.ok(), await r.text()).toBeTruthy();
      return (await r.json()).thread_id;
    };
    const thread = async (id) => (await request.get("/api/v1/threads/" + id)).json();
    const slow = await send("改首页文案 [FAKE:SLOW]");
    await page.goto("/c/" + slow);
    await page.getByRole("button", { name: "停止执行" }).click();
    await expect.poll(async () => (await thread(slow)).thread.Status).toBe("interrupted");
    const id = await send("看一眼目录");
    await expect.poll(async () => (await thread(id)).thread.Status).toBe("completed");

    await page.goto("/c/" + id);
    await says(page, asks("把前面没做完的都做掉", "take_over"));
    const receipt = page.locator("[data-owner-receipt]");
    await expect(receipt).toContainText("你叫停的");
    await expect(receipt).toContainText("要接着做哪件，说一声");
    await expect(receipt.getByRole("link", { name: /改首页文案/ })).toHaveAttribute("href", "/c/" + slow);
    await expect(page.locator("[data-handover]")).toHaveCount(0);
    expect(await wide(page)).toBeLessThanOrEqual(1);
    await capture(page, "stopped");

    await says(page, asks("改首页文案那件接着做", "take_over", { mission_id: slow }));
    const doing = page.locator("[data-handover] [data-handover-group=doing]");
    await expect(doing).toContainText("改首页文案", { timeout: 20_000 });
    await expect(page.locator(".composer-editor [role=textbox]:visible")).toHaveAttribute("aria-placeholder", /不用等这些做完/);
    await says(page, "现在到哪了 [FAKE:TIER]");
    await expect(page.locator("main")).toContainText("收到的档位：plan", { timeout: 5_000 });
    await expect(page.locator("main")).toContainText("这一轮不等它，只看不改");
    await expect(doing).toContainText("改首页文案"); // it still has the directory
    expect(await wide(page)).toBeLessThanOrEqual(1);
    await capture(page, "heard");
    await expect(receipt.last()).toContainText("做了一轮，等你看 · 1", { timeout: 30_000 });
    await expect(page.locator("[data-handover]")).toHaveCount(0);
    await says(page, "现在呢 [FAKE:TIER]");
    await expect(page.locator("main")).toContainText("收到的档位：auto", { timeout: 10_000 });
  });
}

test("在目录里记下的事回到那个目录做；副本里改过东西的才列出来，只问了一句的不列", async ({ page, request, hubHome }) => {
  test.setTimeout(100_000);
  const repo = join(hubHome, "calendar");
  mkdirSync(repo);
  const git = (...args) => execFileSync("git", ["-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", ...args]);
  git("init", "-q", "-b", "main");
  writeFileSync(join(repo, "index.html"), "<h1>日历</h1>\n");
  git("add", ".");
  git("commit", "-qm", "base");
  const headers = { "X-Alex-Web": "1" };
  const { nodes } = await (await request.get("/api/v1/nodes", { headers })).json();
  const project = await request.post("/api/v1/projects", { headers, data: { name: "日历", folders: [{ node_id: nodes[0].ID, path: repo }] } });
  expect(project.ok(), await project.text()).toBeTruthy();
  const send = async (prompt) => {
    const r = await request.post("/api/v1/chat/send", { data: { prompt, cwd: repo } });
    expect(r.ok(), await r.text()).toBeTruthy();
    return (await r.json()).thread_id;
  };
  const thread = async (id) => (await request.get("/api/v1/threads/" + id)).json();
  const done = async (id) => expect.poll(async () => (await thread(id)).thread.Status, { timeout: 30_000 }).toBe("completed");

  // While one conversation has the directory, the others get a copy of it.
  const first = await send("看看首页 [FAKE:SLOW]");
  await expect.poll(async () => (await thread(first)).thread.Status).toBe("running");
  const asked = await send("这个仓库有几个文件？"), changed = await send("把首页标题改短");
  for (const id of [asked, changed, first]) await done(id);
  const [copy] = (await thread(changed)).copies;
  expect((await thread(asked)).copies).toHaveLength(1);
  writeFileSync(join(copy.worktree_path, "index.html"), "<h1>历</h1>\n");
  await done(await send(asks("记一件事，先别开工：month 加 --json", "later", { goal: "month 加 --json" })));

  await page.goto("/c");
  await says(page, asks("把前面没做完的都做掉", "take_over"));
  const id = page.url().split("/").at(-1);
  const receipt = page.locator("[data-owner-receipt]");
  await expect(receipt.first()).toContainText("没完成的有 2 件", { timeout: 20_000 });
  await expect(receipt.first()).toContainText("month 加 --json");
  await expect(receipt.first().getByRole("link", { name: /把首页标题改短/ })).toHaveAttribute("href", "/c/" + changed);
  await expect(receipt.first()).toContainText("改动在副本里，还没放回你的目录");
  await expect(receipt.first()).not.toContainText("这个仓库有几个文件");
  await capture(page, "copies");

  await expect(receipt.last()).toContainText("做了一轮，等你看 · 1", { timeout: 40_000 });
  const step = await thread((await thread(id)).handover.items.find((it) => it.title.includes("month")).thread_id);
  expect(step.session.CWD).toBe(repo);
  expect(step.copies ?? []).toHaveLength(0);
  await expect(receipt.last().getByRole("listitem").filter({ hasText: "month" })).not.toContainText("副本");
});

test("看到名单以后，一句话点名两件都接着做，回执只算这两件", async ({ page, request }) => {
  test.setTimeout(100_000);
  const thread = async (id) => (await request.get("/api/v1/threads/" + id)).json();
  const stopped = [];
  for (const title of ["搬迁数据 [FAKE:SLOW]", "改首页文案 [FAKE:SLOW]", "清理旧分支 [FAKE:SLOW]"]) {
    await page.goto("/c");
    await says(page, title);
    stopped.push(page.url().split("/").at(-1));
    await page.getByRole("button", { name: "停止执行" }).click();
    await expect.poll(async () => (await thread(stopped.at(-1))).thread.Status, { timeout: 15_000 }).toBe("interrupted");
  }
  await page.goto("/c");
  await says(page, asks("把前面没做完的都做掉", "take_over"));
  const receipt = page.locator("[data-owner-receipt]");
  await expect(receipt.first()).toContainText("要接着做哪件，说一声", { timeout: 15_000 });
  await says(page, asks("搬迁和首页那两件都接着做", "take_over", { mission_id: stopped[0] }) + asks("", "take_over", { mission_id: stopped[1] }));
  const doing = page.locator("[data-handover] [data-handover-group=doing]");
  await expect(doing).toContainText("搬迁数据", { timeout: 20_000 });
  await expect(doing).toContainText("改首页文案");
  await capture(page, "two-named");
  await expect(receipt.last()).toContainText("交给我的 2 件过了一遍，接着做了 2 件", { timeout: 40_000 });
  await expect(receipt.last()).not.toContainText("清理旧分支");
  await capture(page, "two-done");
});
