import { connect, pair } from "./device.js";
import { feishuTown, ownerInFeishu } from "./feishu-town.js";
import { test, expect, capture, visit } from "./fixture.js";
import { answers, count, here, inPanel, mine, openBar, place, runBy, settled } from "./home.js";
import { asks } from "./tools.js";
import { group, inGroup, itemRow, nextStep, openedItem, openItem } from "./items.js";

// 额度用完、又没有别家能接的，到它自己报的时刻接着做。替身几秒后就恢复，或者两小时后才恢复。
test.use({ initialPermission: "auto", entry: "domain" });

const twoHours = "[FAKE:LIMIT:1:7200]";
// Hub 的 clock 在跨日时加月日，跨年时还要写年份。
const waitsLine = /^额度用完了，约 (?:(?:\d{4}-)?\d{2}-\d{2} )?\d{2}:\d{2} 恢复，到点自己接着做/;
const stopped = (page) => page.locator("[data-stopped]").last();
const noNeed = (page) => page.getByRole("button", { name: "不用了", exact: true });
const goesOn = (page) => page.getByText("额度恢复了，接着做。", { exact: true });

async function say(page, words) {
  await page.locator("main .composer-editor [role=textbox]:visible").fill(words);
  await page.getByRole("button", { name: /^发送(消息)?$/ }).click(); // 首页上只写「发送」
}
const progress = async (request) => (await request.get("/api/v1/progress")).json();
const fits = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);

/** 在线上说一句，撞上限额。 */
async function hits(page, words) {
  await page.goto("/");
  await say(page, words);
  await expect(stopped(page)).toContainText(waitsLine);
  await settled(page);
  await expect(page.locator("main"), "执行器的原话收着").not.toContainText("[error");
}

for (const { from, width, entry } of [
  { from: "时间线", width: 1440, entry: "domain" },
  { from: "对话", width: 390, entry: "domain" },
  { from: "进度页", width: 390, entry: "local" },
  { from: "进度页", width: 1440, entry: "domain" },
])
  test.describe(from, () => {
    test.use({ entry, viewport: { width, height: 844 } });

    test(`额度用完写明几点自己接着做，在${from}点「不用了」就不等了，三处一起变 ${entry} ${width}`, async ({ page, request }) => {
      test.setTimeout(60_000);
      await hits(page, "整理值班手册 " + twoHours);
      const see = {
        时间线: () => page.goto("/"),
        对话: async () => { await page.goto("/"); await settled(page); await place(page, "整理值班手册").click(); await expect(page).toHaveURL(/\/c\//); },
        进度页: () => page.goto("/progress?show=waiting"),
      };
      const lane = group(page, "wait");
      for (const where of ["时间线", "对话"]) {
        await see[where]();
        await expect(stopped(page)).toContainText(waitsLine);
        await expect(stopped(page).getByRole("button")).toHaveText(["看原因", "不用了"]);
        await fits(page);
        if (where === "时间线") await expect(page.getByText(/^local 上的 Fake 额度用完了，约 .+ 恢复$/)).toBeVisible(); // 不是「过一会儿再用」
        await capture(page, "waits-" + where);
      }
      await see.进度页();
      await expect(lane.locator("[data-item]")).toHaveCount(1);
      await expect(lane).toContainText(/额度用完了，约 .+ 恢复，到点自己接着做/);
      await lane.getByRole("button", { name: /整理值班手册/ }).click();
      await expect(nextStep(page)).toContainText(/额度用完了，约 .+ 恢复，到点自己接着做/);
      await expect(noNeed(page)).toBeVisible();
      await fits(page);
      await capture(page, "waits-lane");
      expect((await progress(request)).owner ?? [], "不算等他的").toEqual([]);

      await see[from]();
      if (from === "进度页") await lane.getByRole("button", { name: /整理值班手册/ }).click();
      await noNeed(page).click();
      if (from === "进度页") {
        await expect(page.locator(".toast").filter({ hasText: "好，到点不接着做了。" })).toBeVisible();
        await expect(openedItem(page), "说了不用，就收起来").toHaveAttribute("data-state", "off");
        await expect(nextStep(page), "没做完就写没做完").toContainText("没做完，先放着了");
        await see.进度页();
        await expect(page.getByText("没有在做的", { exact: true })).toBeVisible();
        await expect(lane.locator("[data-item]")).toHaveCount(0);
        await page.goto("/missions");
        await expect(page.getByText("没有要你处理的")).toBeVisible();
        await expect(page.getByRole("tab", { name: /^要你处理/ }), "也不算进数里").toHaveText("要你处理");
        await page.goto("/missions?view=all");
        await expect(itemRow(page), "全部里还找得到").toHaveCount(1);
        await expect(inGroup(page, "off")).toContainText("整理值班手册");
        await capture(page, "put-aside");
      }
      for (const where of from === "对话" ? ["对话", "时间线"] : ["时间线", "对话"]) {
        if (where !== from) await see[where](); // 点的那一处不用重开就变
        await expect(stopped(page)).toContainText(/^没做完：额度用完了，约 .+ 恢复/);
        await expect(stopped(page)).not.toContainText("自己接着做");
        await expect(noNeed(page)).toHaveCount(0);
        await capture(page, "called-off-" + where);
      }
      const left = await progress(request);
      expect([left.waiting ?? [], left.owner ?? []], "说了不用，也不再等他").toEqual([[], []]);
      if (from === "进度页") {
        await openItem(page, "整理值班手册", { state: "off" });
        await nextStep(page).getByRole("button", { name: "接着做", exact: true }).click();
        await expect(openedItem(page), "打开还能接着做").toHaveAttribute("data-state", "done");
        await page.goto("/missions?view=all");
        await expect(itemRow(page)).toHaveCount(1);
        await expect(inGroup(page, "off")).toHaveCount(0);
      }
    });
  });

test.describe("只有一家能做", () => {
  test.use({ here: false }); // 本机不接活，不然换它接着做，就不用等了

  test("到点在原来那条对话里自己接着做，等着的时候重启过也一样，只接一次", async ({ page, request, site }) => {
    test.setTimeout(60_000);
    const token = await pair(request, "office"), harnesses = [{ Harness: "cc", Status: "ready" }];
    let office = await connect(site.hub, "office", token, { harnesses });
    try {
      await page.goto("/");
      await runBy(page, { by: "Claude Code" });
      await say(page, "整理值班手册");
      const first = await office.turn();
      office.report(first, "session.started", { cli_session_ref: "cli-1" });
      office.report(first, "session.error", { error_class: "quota_exhausted", message: "You've hit your limit", resets_at: Math.floor(Date.now() / 1000) + 8 });
      await expect(stopped(page)).toContainText(waitsLine);

      await site.restart();
      office = await connect(site.hub, "office", token, { harnesses, seq: office.seq() });
      await page.goto("/");
      const next = await office.turn();
      expect([next.session_id, next.resume_ref]).toEqual([first.session_id, "cli-1"]);
      expect(next.user_prompt).toContain("整理值班手册");
      office.report(next, "session.started", { cli_session_ref: "cli-1" });
      office.report(next, "assistant.message", { text: "手册理好了" });
      office.report(next, "session.completed", {});
      await expect(answers(page, "手册理好了")).toBeVisible();
      await expect(page.locator("[data-mine]")).toHaveCount(1);
      await expect(page.locator("[data-stopped]"), "接着做完了，不再写没做完").toHaveCount(0);
      await capture(page, "went-on");
      await place(page, "整理值班手册").click();
      await expect(goesOn(page)).toHaveCount(1);
      await expect(page.locator("[data-user-message]"), "Alex 自己接的，不算他又说了一遍").toHaveCount(1);
      await expect(noNeed(page)).toHaveCount(0);
      await capture(page, "went-on-talk");
      expect((await (await request.get("/api/v1/threads")).json()).threads).toHaveLength(1);
    } finally { office.leave(); }
  });
});

test("等着的时候他先说了话，就照他说的做，不再自己接", async ({ page, request }) => {
  await hits(page, "整理值班手册 " + twoHours);
  await place(page, "整理值班手册").click();
  await say(page, "先看看别的");
  await expect(page.getByText(/ack: 先看看别的/)).toBeVisible();
  await expect(stopped(page)).toContainText(/^没做完：额度用完了/);
  await expect(page.locator("main")).not.toContainText("到点自己接着做");
  await expect(noNeed(page)).toHaveCount(0);
  expect((await progress(request)).waiting ?? []).toEqual([]);
});

test("再撞上按新的时刻再等，自己等过三回还不够用，就到「等你」里写明原因", async ({ page, request }) => {
  test.setTimeout(100_000); // Alex 每十秒看一次有没有到点的
  await page.goto("/");
  await say(page, "整理值班手册 [FAKE:LIMIT:9:2]");
  await expect(stopped(page)).toContainText(/^没做完：额度用完了，.+，已经自己等过 3 回，还是不够用/, { timeout: 80_000 });
  await expect(stopped(page).getByRole("button", { name: "接着做" })).toBeVisible();
  await expect(noNeed(page)).toHaveCount(0);
  await openBar(page);
  await expect(count(page, "needs")).toHaveCount(1);
  await expect(inPanel(page, "stuck").locator("[data-item]")).toHaveCount(1);
  await expect(here(page, "整理值班手册")).toContainText("已经自己等过 3 回，还是不够用");
  await expect(page.locator("main"), "执行器的原话收着").not.toContainText("[error");
  await capture(page, "three-times");
  await place(page, "整理值班手册").click();
  await expect(goesOn(page)).toHaveCount(3);
  await expect(stopped(page).getByRole("button", { name: "放回输入框" })).toBeVisible();
  expect((await progress(request)).owner).toHaveLength(1);
});

for (const width of [1440, 390])
  test.describe("后一件 " + width, () => {
    test.use({ viewport: { width, height: 844 } });

    test("前一件在等额度，后一件继续等，写明几点，不来问他，前一件接着做完它就开始 " + width, async ({ page, request }) => {
      test.setTimeout(120_000);
      // 只改替身报的恢复时刻。Hub 仍按真实时钟巡查，要留出完整的等待周期。
      await hits(page, "依赖升级 [FAKE:LIMIT:1:20]");
      const first = (await (await request.get("/api/v1/threads")).json()).threads[0].ID;
      const detail = async () => (await request.get("/api/v1/threads/" + first)).json();
      const resumed = (thread) => thread.messages.filter(m => m.SenderID === "hub-control" && m.Content === "额度恢复了，接着做。");
      const named = await request.patch("/api/v1/threads/" + first, { headers: { "X-Alex-Web": "1" }, data: { title: "依赖升级" } });
      expect(named.ok(), await named.text()).toBeTruthy();
      await page.goto("/c");
      await say(page, asks("等依赖升级那条做完，再发新版", "wait", { until: "conversation", thread_id: first, then: "发新版" }));
      await expect(page.getByText("那条做完，做完就开始这一件。它要是没做成，我会来问你。").first()).toBeVisible();
      const next = page.url();
      await page.goto("/progress?show=waiting");
      await expect(inGroup(page, "wait")).toHaveCount(2);
      await inGroup(page, "wait").filter({ hasText: "在等《依赖升级》那条做完" }).getByRole("button").click();
      const row = openedItem(page);
      await expect(row).toContainText("再发新版");
      await expect(row).toContainText(/《依赖升级》额度用完了，约 .+ 恢复，到点自己接着做/);
      await fits(page);
      await capture(page, "next-waits-too");
      const before = await progress(request);
      expect(before.owner ?? [], "不来问他").toEqual([]);
      const wait = before.waiting.find(i => i.thread_id === first && i.limit);
      const due = Date.parse(wait?.next_check);
      const paused = await detail();
      expect(paused.session.Status).toBe("paused_quota");
      expect(resumed(paused)).toHaveLength(0);
      expect(due, "核对等待状态时额度还没恢复").toBeGreaterThan(Date.now());
      await page.goto(next);
      await expect(page.getByText("《依赖升级》那条做完了，现在开始这一件。").first()).toBeVisible({ timeout: 80_000 });
      expect((await progress(request)).owner ?? []).toEqual([]);
      const finished = await detail();
      const continued = resumed(finished);
      expect(continued, "前一件只续跑一次").toHaveLength(1);
      expect(Date.parse(continued[0].CreatedAt)).toBeGreaterThanOrEqual(due);
      expect(finished.messages.filter(m => m.SenderType === "assistant" && !m.Unfinished)).toHaveLength(1);
      await capture(page, "next-begun");
    });
  });

test("推理服务说账号都用完、几点才有，也按那个时刻等", async ({ page }) => {
  const back = new Date(Date.now() + 2 * 3600_000);
  back.setMilliseconds(0);
  const said = `503 no eligible upstream account is currently available; the earliest account is expected to be available at ${back.toISOString().replace(".000", "")}`;
  await hits(page, `整理值班手册 [FAKE:FAIL:api_5xx:0:${said}]`);
  const day = [back.getFullYear(), back.getMonth() + 1, back.getDate()].map(n => String(n).padStart(2, "0")).join("-");
  const prefix = back.getFullYear() !== new Date().getFullYear() ? day + " " : "";
  await expect(stopped(page)).toContainText(prefix + back.toTimeString().slice(0, 5) + " 恢复");
  await stopped(page).getByRole("button", { name: "看原因" }).click();
  await expect(stopped(page).getByText(said)).toBeVisible();
  await capture(page, "no-account");
});

test("停下时有一步不知道做没做成，到点不自己接，写明是哪一步，等他核对", async ({ page, request }) => {
  await page.goto("/");
  await say(page, "把改动推上去 [FAKE:PUSH] [FAKE:FAIL:quota_exhausted:7200:usage limit]");
  await expect(stopped(page)).toContainText(/^没做完：额度用完了，约 .+ 恢复/);
  await expect(stopped(page)).toContainText("等额度恢复后说「继续」");
  await settled(page);
  await place(page, "把改动推上去").click();
  await expect(page.locator("[data-system-notice]")).toContainText(/停下的时候「.*git push origin main.*」还没有结果，不知道做没做成。先核对一下，再说「继续」/);
  await expect(noNeed(page)).toHaveCount(0);
  await capture(page, "unclear-step");
  const { owner, waiting } = await progress(request);
  expect([owner?.length, waiting ?? []]).toEqual([1, []]);
});

for (const width of [1440, 390])
  test.describe("用量页 " + width, () => {
    test.use({ viewport: { width, height: 844 } });

    test("写各家最近一次报的剩余、几点恢复、几点报的，没报过就写没报过 " + width, async ({ page, request, site }) => {
      const office = await connect(site.hub, "office", await pair(request, "office"), { harnesses: ["codex", "cc", "agy"].map((Harness) => ({ Harness, Status: "ready" })) });
      try {
        await page.goto("/c");
        await visit(page, "用量与额度");
        const card = page.locator("[data-quotas]"), of = (kind) => card.locator(`[data-quota=${kind}]`);
        for (const kind of ["codex", "cc", "agy"]) await expect(of(kind)).toHaveText(/没报过$/);
        await capture(page, "nothing-told");

        await page.goto("/c");
        await runBy(page, { on: "office", by: "Codex" });
        await say(page, "看一下 README");
        const turn = await office.turn(), hour = 3600, now = Math.floor(Date.now() / 1000);
        office.report(turn, "quota.reported", { windows: [
          { name: "codex/primary", minutes: 300, used: 0.42, resets_at: now + 90 * 60 },
          { name: "codex/secondary", minutes: 7 * 24 * 60, used: 0.07, resets_at: now + 72 * hour },
          { name: "codex_small/primary", minutes: 7 * 24 * 60, for: "小号模型", used: 1, resets_at: now - 60 },
        ] });
        office.report(turn, "assistant.message", { text: "看完了" });
        office.report(turn, "session.completed", {});
        await expect(page.getByText("看完了")).toBeVisible();

        await visit(page, "用量与额度");
        await expect(of("codex")).toHaveCount(3);
        await expect(of("codex").nth(0)).toHaveText(/^Codex 5 小时额度(\d+\/\d+ )?\d\d:\d\d 恢复，\d\d:\d\d 报的剩 58%$/);
        await expect(of("codex").nth(1)).toHaveText(/^Codex 每周额度\d+\/\d+ \d\d:\d\d 恢复，\d\d:\d\d 报的剩 93%$/);
        await expect(of("codex").nth(2)).toHaveText(/^Codex 每周额度（小号模型）报的是 .*\d\d:\d\d 恢复，之后没再报，\d\d:\d\d 报的剩 0%$/);
        await expect(of("cc")).toHaveText(/没报过$/);
        await fits(page);
        await card.scrollIntoViewIfNeeded();
        await capture(page, "told");
      } finally { office.leave(); }
    });
  });

test.describe("飞书", () => {
  test.use({ sealed: true });

  test("飞书里问的撞上限额，卡片写同一句、同一个按钮，点了网页上也不再等", async ({ page, request, hubHome }) => {
    test.setTimeout(60_000);
    const town = await feishuTown();
    try {
      const feishu = await ownerInFeishu(request, hubHome, town);
      await page.goto("/");
      feishu.says("整理值班手册 " + twoHours);
      await expect(stopped(page)).toContainText(waitsLine, { timeout: 15_000 });
      const line = (await stopped(page).getByText(waitsLine).first().textContent()).trim();
      await expect.poll(() => town.told, { timeout: 15_000 }).toContain(line);
      const buttons = () => town.told.replaceAll("\\", "").match(/\{[^{}]*"action":"no_need"[^{}]*\}/g) ?? [];
      expect(buttons().length).toBeGreaterThan(0);
      expect(town.told).toContain("不用了");
      const before = town.told.length;
      feishu.taps(JSON.parse(buttons().at(-1)));
      await expect(stopped(page)).toContainText(/^没做完：额度用完了/, { timeout: 15_000 });
      await expect(noNeed(page)).toHaveCount(0);
      expect(town.told.slice(before), "没有另发一条").not.toContain("到点自己接着做");
      expect((await progress(request)).waiting ?? []).toEqual([]);
      await expect(mine(page)).toHaveCount(1);
      await capture(page, "feishu");
    } finally { town.close(); }
  });
});

test.describe("同一句话连换两家", () => {
  test.use({ entry: "domain", here: false });

  test("前两家额度用完，第三家看到两边的进度，刷新后仍只有一条原话", async ({ page, request, site }) => {
    const kinds = ["codex", "cc", "agy"];
    const office = await connect(site.hub, "office", await pair(request, "office"), {
      harnesses: kinds.map((Harness) => ({ Harness, Status: "ready", Capabilities: { asks: true } })),
    });
    try {
      const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: kinds.map((harness) => ({ harness })), is_default: true } });
      expect(tier.ok()).toBeTruthy();
      const words = "核对四月值班表里的调班记录";
      await page.goto("/c");
      await say(page, words);
      await expect(page).toHaveURL(/\/c\/[^/]+$/);
      const steps = ["check-weekdays", "check-weekends"];
      const ids = new Set();
      for (const [i, kind] of kinds.entries()) {
        const cmd = await office.turn();
        expect(cmd.harness).toBe(kind);
        expect(cmd.user_prompt).toContain(words);
        expect(ids.has(cmd.command_id)).toBe(false);
        ids.add(cmd.command_id);
        office.report(cmd, "session.started", {});
        if (i < 2) {
          office.report(cmd, "tool.completed", { id: "trn_" + i, kind: "command", tool: "shell", target: steps[i], status: "ok" });
          office.report(cmd, "session.error", { error_class: "quota_exhausted", message: "usage limit", resets_at: Math.floor(Date.now() / 1000) + 7200 });
        } else {
          for (const step of steps) expect(cmd.ledger_block).toContain(step);
          office.report(cmd, "assistant.message", { text: "两次调班都已经登记" });
          office.report(cmd, "session.completed", {});
        }
      }
      for (const reload of [false, true]) {
        if (reload) await page.reload();
        await expect(page.getByText("两次调班都已经登记", { exact: true })).toBeVisible();
        await expect(page.locator("[data-user-message]")).toHaveCount(1);
        await expect(page.locator("[data-system-notice]").filter({ hasText: /被限流或额度用完了，改由/ })).toHaveCount(2);
        await expect(noNeed(page)).toHaveCount(0);
        await expect(page.locator("main")).not.toContainText("等额度恢复后说「继续」");
      }
    } finally {
      office.leave();
    }
  });
});

test.describe("本人新会话", () => {
  test.use({ initialPermission: null, entry: "domain" });
  test("默认完全放开时额度恢复时间不是重试时间，重启后总台和会话仍说明如何继续", async ({ page, request, site }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/c");
    await expect(page.locator("[data-perm-trigger]:visible")).toHaveText("完全放开");
    await say(page, "请核对下周的值班表 " + twoHours);
    const check = async () => {
      await expect(stopped(page)).toContainText(/额度用完了，约 .+ 恢复/);
      await expect(stopped(page)).toContainText("本轮选择了「完全放开」，不会自动重试");
      await expect(stopped(page)).toContainText("继续");
      await expect(stopped(page)).not.toContainText("到点自己接着做");
      await expect(noNeed(page)).toHaveCount(0);
      await fits(page);
    };
    await check();
    const path = new URL(page.url()).pathname;
    expect(path).toMatch(/^\/c\/thr_/);
    const read = async () => (await request.get("/api/v1/threads/" + path.split("/").at(-1))).json();
    const before = await read();
    expect(before.permission_mode).toBe("bypass");
    await capture(page, "manual-quota-phone");
    await site.restart();
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto("/");
    await check();
    await capture(page, "manual-quota-home");
    await page.goto(path);
    await check();
    expect((await read()).session.ID).toBe(before.session.ID);
  });
});
