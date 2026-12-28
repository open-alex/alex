import { test, expect, capture } from "./fixture.js";
import { count, mine, openBar, place, tally } from "./home.js";
import { openTree } from "./sidebar.js";

// 首页、导航、进度页和对话列表说的是同一份“等你”。
// 名字带“约定的数据”的拦下 /progress 给定内容，只看网页怎么显示。其余走真实 Hub，归到哪一栏由服务端定。
const button = (root, name) => root.getByRole("button", { name, exact: true });
const cards = (page, lane) => page.locator(`[data-progress-lane=${lane}] [data-progress-card]`);
const homeCards = (page) => page.locator("[data-owner-card] [data-progress-card]");
const fits = async (page) =>
  expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
const ago = (minutes) => new Date(Date.now() - minutes * 60_000).toISOString();
const headers = { "X-Alex-Web": "1" };

const send = async (request, prompt, more) => {
  const res = await request.post("/api/v1/chat/send", { headers, data: { prompt, harness: "fake", ...more } });
  expect(res.ok(), await res.text()).toBeTruthy();
  return (await res.json()).thread_id;
};
const post = async (request, path, data) => {
  const res = await request.post("/api/v1/" + path, { headers, data });
  expect(res.ok(), await res.text()).toBeTruthy();
  return res.json();
};
const settled = (request, id, status) =>
  expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe(status);

/** 换掉 /progress 里的几栏，其余照真实 Hub 的。 */
async function given(page, lanes) {
  await page.route("**/api/v1/progress", async (route) => {
    const real = await (await route.fetch()).json();
    await route.fulfill({ json: { ...real, ...lanes() } });
  });
}

// A late progress refresh may still be reading the Hub's response after
// the last screenshot. Drain only this spec's routes before closing its page.
test.afterEach(async ({ page }) => {
  await page.unrouteAll({ behavior: "wait" });
});

/** 做完了一轮、后面还有一件在等它，所以要问本人算不算做完。 */
async function ready(request, title) {
  const { mission } = await post(request, "missions", { title, goal: title, milestones: ["接口文档改完"] });
  await post(request, `missions/${mission.ID}/instruct`, { request_id: "ready", instruction: title });
  const next = (await post(request, "missions", { title: "部署新版本", goal: "部署新版本" })).mission.ID;
  await post(request, `missions/${next}/wait`, { kind: "mission", mission_id: mission.ID, instruction: "开始部署" });
  await expect.poll(async () => (await (await request.get("/api/v1/progress", { headers })).json()).owner.map((i) => i.mission_id + " " + i.phase)).toContain(mission.ID + " confirm");
  return mission.ID;
}

async function agree(page, width, names) {
  const n = String(names.length);
  const same = async (list) => {
    await expect(list).toHaveCount(names.length);
    for (const name of names) await expect(list.filter({ hasText: name })).toHaveCount(1);
  };
  await page.goto("/");
  await expect(count(page, "owner")).toHaveText(tally("等你", n));
  await openBar(page);
  await same(homeCards(page));
  await expect(page.locator("[data-owner-count]:visible")).toHaveText(n);
  await expect(page).toHaveTitle(`(${n}) Alex`);
  await fits(page);
  await capture(page, "home");
  await page.goto("/progress");
  await same(cards(page, "owner"));
  await fits(page);
  await capture(page, "progress");
  await page.goto("/c");
  await openTree(page);
  const wait = page.getByRole("group", { name: "按状态筛选" }).getByRole("button", { name: /^等你/ });
  await expect(wait).toHaveText("等你" + n);
  await wait.click();
  await same(page.locator("#hm-threads [data-thread]"));
  await capture(page, "conversations");
}

for (const width of [1440, 390])
  test.describe("域名入口 " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 844 } });

    test(width + "px 等你的三件在首页、导航、进度页和对话列表是同一份（约定的数据）", async ({ page, request }) => {
      const asks = await send(request, "推送发布分支 [FAKE:APPROVAL]");
      const broke = await send(request, "同步账单 [FAKE:503]");
      const tidy = await send(request, "整理发布说明");
      const pending = async () => (await (await request.get("/api/v1/approvals?status=pending")).json()).approvals ?? [];
      await expect.poll(pending).toHaveLength(1);
      const approvals = await pending();
      await given(page, () => ({
        owner: [
          { thread_id: asks, approval_id: approvals[0].ID, title: "推送发布分支", phase: "approval", detail: "批准或拒绝：git push origin main · local", since: ago(130), unassigned: true },
          { thread_id: broke, message_id: "msg_x", title: "同步账单", phase: "failed", detail: "模型服务暂时不可用。稍后再说一次就会接着做。", since: ago(8), unassigned: true },
          { thread_id: tidy, mission_id: "mis_ready", generation: "g", revision: 1, title: "整理发布说明", phase: "confirm", detail: "检查通过，已提交到本机的 main，没有推送。等你确认是否做完。", since: ago(45), holds: ["部署新版本"] },
        ],
        idle: [
          { mission_id: "mis_a", title: "补一份巡检手册", phase: "idle", detail: "目标已记下，还没有安排下一步。", since: ago(300) },
          { mission_id: "mis_b", title: "等压测结束再扩容", phase: "idle", detail: "你取消了等待。", since: ago(400) },
        ],
        recent: undefined,
      }));
      await agree(page, width, ["推送发布分支", "同步账单", "整理发布说明"]);
    });

    test(width + "px 等你的三件在首页、导航、进度页和对话列表是同一份，没安排的不算", async ({ page, request }) => {
      await send(request, "推送发布分支 [FAKE:APPROVAL]");
      const broke = await send(request, "同步账单 [FAKE:503]");
      await settled(request, broke, "failed");
      await ready(request, "整理发布说明");
      await post(request, "missions", { title: "补一份巡检手册", goal: "补一份巡检手册" });
      const { mission } = await post(request, "missions", { title: "等压测结束再扩容", goal: "等压测结束再扩容" });
      const at = new Date(Date.now() + 3_600_000).toISOString();
      await post(request, `missions/${mission.ID}/wait`, { kind: "time", instruction: "扩容", at, deadline: at });
      const { waiting } = await (await request.get("/api/v1/progress", { headers })).json();
      await post(request, `missions/${mission.ID}/cancel-wait`, { generation: waiting.find((i) => i.mission_id === mission.ID).generation });
      await agree(page, width, ["推送发布分支", "同步账单", "整理发布说明"]);
    });

    test(width + "px 出错停下的一件，在首页的「等你」里就能接着做，送回原来那条对话", async ({ page, request }) => {
      const broke = await send(request, "同步账单 [FAKE:503]");
      await settled(request, broke, "failed");
      await page.goto("/");
      await openBar(page);
      const row = homeCards(page).filter({ hasText: "同步账单" });
      await expect(button(row, "先放着")).toBeVisible();
      await capture(page, "go-on");
      await button(row, "接着做").click();
      await expect(mine(page)).toContainText("继续");
      await expect(place(page)).toContainText("同步账单");
      await settled(request, broke, "completed");
      await expect(count(page, "owner").filter({ hasText: /\d/ })).toHaveCount(0);
    });

    test(width + "px 在进度页看到命令直接批准，设备照做", async ({ page, request }) => {
      const thread = await send(request, "推送发布分支 [FAKE:APPROVAL]");
      await page.goto("/progress");
      const row = cards(page, "owner");
      await expect(row).toContainText("git push origin main");
      await expect(row).toContainText("推送发布分支");
      await button(row, "批准").click();
      await expect(row).toHaveCount(0);
      await settled(request, thread, "completed");
      await page.goto("/c/" + thread);
      await expect(page.getByText("ack: 推送发布分支")).toBeVisible();
    });

    test(width + "px 正在做的写做了多久、到哪一步，首页和进度页一样（约定的数据）", async ({ page, request }) => {
      const busy = await send(request, "跑一遍全部测试 [FAKE:SLOW]");
      const waits = await send(request, "生成月报 [FAKE:SLOW]");
      await given(page, () => ({
        doing: [
          { thread_id: busy, title: "跑一遍全部测试", phase: "running", detail: "正在执行", since: ago(12.5), step: "运行 go test ./...", unassigned: true },
          { thread_id: waits, title: "生成月报", phase: "queued", detail: "排队中，第 1 个", since: ago(90), unassigned: true },
        ],
      }));
      await page.goto("/");
      await expect(count(page, "doing")).toHaveText(tally("正在做", 2));
      await openBar(page);
      const recent = (text) => page.locator("[data-doing-card] article").filter({ hasText: text });
      await expect(recent("跑一遍全部测试")).toContainText(/运行 go test .\/\.\.\.\s*12:\d\d/);
      await expect(recent("生成月报")).toContainText("排队中，第 1 个");
      await expect(recent("生成月报")).not.toContainText(/小时|分钟|\d:\d\d/);
      await recent("跑一遍全部测试").scrollIntoViewIfNeeded();
      await fits(page);
      await capture(page, "pace-home");
      await page.goto("/progress");
      await expect(cards(page, "doing").first()).toContainText("正在做 · 12 分钟 · 运行 go test ./...");
      await expect(cards(page, "doing").last().locator("[data-pace]")).toHaveCount(0);
      await expect(cards(page, "doing").last()).toContainText("排队中，第 1 个");
      await capture(page, "pace-progress");
    });

    test(width + "px 每栏先列五条，点查看全部就地展开（约定的数据）", async ({ page }) => {
      const many = (n, more) => Array.from({ length: n }, (_, i) => ({ thread_id: "thr_" + i, title: "第 " + (i + 1) + " 件", since: ago(i + 1), unassigned: true, ...more }));
      await given(page, () => ({
        done: many(7, { phase: "completed", detail: "已回复" }),
        owner: many(6, { phase: "failed", detail: "额度用完了，恢复后再说一次。" }).map((item) => ({ ...item, message_id: "msg_" + item.thread_id })),
        recent: undefined,
      }));
      await page.goto("/");
      await openBar(page);
      await expect(homeCards(page)).toHaveCount(5);
      await page.locator("[data-owner-card]").getByRole("link", { name: "查看全部 · 6" }).click();
      await expect(page).toHaveURL("/progress?show=owner");
      await expect(cards(page, "owner")).toHaveCount(6);
      await expect(cards(page, "done")).toHaveCount(5);
      await button(page, "查看全部 · 7").click();
      await expect(cards(page, "done")).toHaveCount(7);
      await expect(cards(page, "done").first()).toContainText("已回复");
      await expect(page.getByText("已结束的未关联对话")).toHaveCount(0);
      await fits(page);
      await capture(page, "all");
    });

    test(width + "px 检查过了等你确认，一次确认做完，或者说下一步（约定的数据）", async ({ page }) => {
      const item = { mission_id: "mis_ready", generation: "gen_ready", revision: 3, criteria: ["接口文档改完", "示例能跑通"], title: "整理接口文档", phase: "confirm", detail: "检查通过，已提交到本机的 main，没有推送。等你确认是否做完。", since: ago(130), holds: ["部署新版本", "通知使用方"] };
      let owner = [item];
      const sent = [];
      await given(page, () => ({ owner, can_answer: true }));
      await page.route("**/api/v1/missions/mis_ready/**", async (route) => {
        sent.push([route.request().url().split("/").at(-1), route.request().postDataJSON()]);
        if (sent.at(-1)[0] === "workspace") owner = [];
        await route.fulfill({ json: { mission_id: "mis_ready", receipt: "已把这句话交给原事项。" } });
      });
      await page.goto("/progress");
      const card = cards(page, "owner");
      for (const text of ["等你确认", "没有推送", "接口文档改完", "示例能跑通", "等了 2 小时 10 分钟", "后面的「部署新版本」「通知使用方」在等它"])
        await expect(card).toContainText(text);
      await expect(button(card, "再等多久")).toHaveCount(0);
      await fits(page);
      await capture(page, "confirm");
      await button(card, "说下一步").click();
      const dialog = page.getByRole("dialog", { name: "说下一步" });
      await dialog.getByLabel("你希望怎么做").fill("再补一段鉴权说明");
      await button(dialog, "交给原事项").click();
      await expect(page.getByRole("status")).toContainText("已把这句话交给原事项。");
      await page.goto("/");
      await openBar(page);
      await button(homeCards(page), "确认做完").click();
      await expect(page.getByRole("status").filter({ hasText: "已确认做完「整理接口文档」" })).toBeVisible();
      await expect(homeCards(page)).toHaveCount(0);
      expect(sent).toEqual([
        ["answer", { generation: "gen_ready", instruction: "再补一段鉴权说明" }],
        ["workspace", { revision: 3, action: "complete", checked: [0, 1], expected_checked: [] }],
      ]);
      await capture(page, "confirmed");
    });

    test(width + "px 没做完的写原因，点先放着就收走，再失败又出现", async ({ page, request }) => {
      const thread = await send(request, "同步账单 [FAKE:503]");
      await page.goto("/");
      await openBar(page);
      const mine = homeCards(page).filter({ hasText: "同步账单" });
      await expect(mine).toContainText("没做完");
      await expect(page.locator("[data-answer][data-kind=failed]")).toContainText("没做完");
      await expect(place(page, "同步账单")).toHaveAttribute("href", "/c/" + thread);
      await expect(page.locator("main")).not.toContainText(/执行失败|已中断/);
      await capture(page, "failed");
      await button(mine, "先放着").click();
      await expect(mine).toHaveCount(0);
      await expect(page.locator("[data-owner-card]").getByRole("status")).toContainText("「同步账单");
      await expect(page).toHaveTitle("Alex");
      await page.reload();
      await expect(place(page, "同步账单")).toBeVisible();
      await expect(count(page, "owner")).toHaveCount(0);
      await send(request, "再同步一次 [FAKE:503]", { thread_id: thread });
      await expect(count(page, "owner")).toHaveText(tally("等你", 1));
      await openBar(page);
      await expect(mine).toContainText("没做完");
      await page.goto("/progress");
      await expect(cards(page, "owner")).toContainText("没做完");
      await expect(button(cards(page, "owner"), "先放着")).toBeVisible();
    });
  });

test.describe("域名入口", () => {
  test.use({ entry: "domain" });

  test("刚答完的普通对话在刚完成里，写已回复", async ({ page, request }) => {
    await settled(request, await send(request, "珠峰有多高"), "completed");
    await page.goto("/progress");
    await expect(cards(page, "done")).toContainText("珠峰有多高");
    await expect(cards(page, "done")).toContainText("已回复");
  });

  test("本人确认做完的那件进刚完成", async ({ page, request }) => {
    const id = await ready(request, "整理接口文档");
    await page.goto("/progress");
    for (const text of ["等你确认", "接口文档改完", "后面的「部署新版本」在等它"]) await expect(cards(page, "owner")).toContainText(text);
    await button(cards(page, "owner"), "确认做完").click();
    await expect(cards(page, "owner")).toHaveCount(0);
    await expect(cards(page, "done")).toContainText("整理接口文档");
    const { mission, workspace } = await (await request.get("/api/v1/missions/" + id, { headers })).json();
    expect([mission.Status, workspace.checked]).toEqual(["completed", [0]]);
  });
});
