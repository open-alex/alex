import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { openFixtureDatabase } from "./fixture-db.js";
import { test, expect, capture, settledPanel, wear, openSearch, searchBox, visit } from "./fixture.js";
import { decider, useDecider } from "./decider.js";
import { answers, enter, fresh, goes, openBar } from "./home.js";
import { itemRow, more } from "./items.js";

const button = (p, name) => p.getByRole("button", { name, exact: true });
const tab = (p, name) => p.getByRole("tab", { name });
const input = (p) => p.locator("main .composer-editor [role=textbox]:visible");
async function select(page, name, option) {
  await page.getByRole("combobox", { name }).click();
  await page.getByRole("option", { name: option }).click();
}
async function ask(page, text) {
  await input(page).fill(text);
  await button(page, "发送消息").click();
}
// Writes the lines into the open conversation, mine and the assistant's in turn.
function addTalk(page, hubHome, lines) {
  const thread = new URL(page.url()).pathname.split("/").pop();
  const db = openFixtureDatabase(join(hubHome, "alex.db"));
  try {
    db.exec("BEGIN IMMEDIATE");
    const add = db.prepare("INSERT INTO messages(id,thread_id,sender_type,sender_id,direction,content,created_at) VALUES(?,?,?,?,?,?,?)");
    lines.forEach((text, i) => {
      const mine = i % 2 === 0;
      add.run("msg_long" + i, thread, mine ? "user" : "assistant", mine ? "web" : "fake", mine ? "inbound" : "outbound",
        text, new Date(Date.now() + i).toISOString());
    });
    db.exec("COMMIT");
  } finally {
    db.close();
  }
  return thread;
}
async function searchFor(page, words) {
  await (await openSearch(page)).fill(words);
}

test("总台查询进度只留一条问答，不开任务也不调用模型，直派任务后可在总台处理审批", async ({ page, request }) => {
  const service = await decider({ "当前任务进度": ["overall"] });
  await useDecider(request, service);
  await page.goto("/");
  await input(page).fill("当前任务进度");
  await button(page, "发送").click();
  await expect(answers(page)).toContainText("现在没有在做的事，也没有在等你的。");
  const kept = (await (await request.get("/api/v1/threads")).json()).threads ?? [];
  expect(kept).toHaveLength(1);
  const record = await (await request.get("/api/v1/threads/" + kept[0].ID)).json();
  expect(record.messages.map((m) => m.SenderType)).toEqual(["user", "assistant"]);
  expect(record.session ?? null).toBeNull();
  expect((await (await request.get("/api/v1/missions")).json()).missions ?? []).toHaveLength(0);
  expect((await (await request.get("/api/v1/status")).json()).telemetry.event_count).toBe(0);
  await expect(goes(page)).toHaveText("自动归类");
  await fresh(page);
  await input(page).fill("验证权限 [FAKE:APPROVAL]");
  await button(page, "发送").click();
  await enter(page, "验证权限");
  await expect(page.locator("[data-approval-card]")).toBeVisible();
  const url = page.url();
  await page.goto("/");
  await openBar(page);
  await expect(page.getByText(/git push origin main/).first()).toBeVisible();
  await button(page.locator("[data-approval-row]"), "拒绝").click();
  await expect(button(page, "拒绝")).toHaveCount(0);
  await page.goto(url);
  await expect(page.getByText(/Action denied by operator/)).toBeVisible();
});

test("主题持久化、收放侧栏、通过命令面板按名称回车跳转", async ({ page }) => {
  await page.goto("/");
  await wear(page, "深色");
  await page.reload();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await page.keyboard.press("Control+b");
  await expect(page.getByRole("button", { name: "打开左侧栏" })).toBeVisible();
  await page.keyboard.press("Control+b");
  await page.keyboard.press("Control+k");
  await searchBox(page).fill("自动化");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/automations$/);
});

test("搜中文和版本号都能跳到那一句，查无结果时不误跳转", async ({ page }) => {
  await page.goto("/c");
  const send = async (text) => {
    await input(page).fill(text);
    await button(page, "发送消息").click();
    await expect(page.getByText("ack: " + text)).toBeVisible();
  };
  await send("请先回滚再部署");
  await send("README.md 改到 v0.2，BluePlanetRegression");
  const url = page.url();
  const search = searchBox(page);
  for (const [words, text] of Object.entries({
    回滚: "请先回滚再部署", "v0.2": "BluePlanetRegression", "README.md": "BluePlanetRegression", BluePlanetRegression: "BluePlanetRegression",
  })) {
    await page.goto("/");
    await openSearch(page);
    await search.fill(words);
    const hits = page.getByRole("option").filter({ hasText: text });
    await expect(hits).toHaveCount(2);
    await expect(hits.first()).toContainText(/月.*日 \d\d:\d\d/);
    await expect(page.locator("[data-search-chat]")).toContainText(/^请先回滚再部署/);
    await hits.filter({ hasNotText: "助手" }).click();
    await expect(page).toHaveURL(/[?]reply=msg_/);
    expect(page.url().startsWith(url)).toBeTruthy();
    const found = page.locator("#reply-" + new URL(page.url()).searchParams.get("reply"));
    await expect(found).toContainText(text);
    await expect(found).not.toContainText("ack:");
    await expect(found).toBeInViewport();
  }
  const last = page.url();
  await page.keyboard.press("Control+k");
  await search.fill("nohit987xyz");
  await expect(page.getByText("没有找到。换个词试试。")).toBeVisible();
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(last);
  await page.keyboard.press("Escape");
  await expect(search).toBeHidden();
});

test("聊过「设置」之后，搜设置回车仍打开设置页，那句消息排在下面", async ({ page }) => {
  await page.goto("/c");
  await input(page).fill("帮我设置一下代理");
  await button(page, "发送消息").click();
  await expect(page.getByText(/ack: 帮我设置一下代理/)).toBeVisible();
  const search = searchBox(page);
  await page.keyboard.press("Control+k");
  await search.fill("设置");
  await expect(page.getByRole("option")).toHaveCount(3);
  await expect(page.getByRole("option").first()).toHaveText("设置在更多里");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/settings$/);
  await page.keyboard.press("Control+k");
  await search.fill("代理");
  await expect(page.getByRole("option")).toHaveCount(2);
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/[?]reply=msg_/);
});

for (const width of [390, 1440])
  test(width + "px 点开长对话中间的一句，停在那句，前后都能翻", async ({ page, hubHome }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/c");
    await ask(page, "开个长对话");
    await expect(page.getByText(/ack: 开个长对话/)).toBeVisible();
    const thread = addTalk(page, hubHome, Array.from({ length: 240 }, (_, i) =>
      "第 " + i + " 句。" + (i === 120 || i === 121 ? "支付页的加载动画卡住了。" : "") + "这里多说几行，让每条都占一点高度。".repeat(4)));
    const open = async (words, i) => {
      await searchFor(page, words);
      const hit = page.getByRole("option").filter({ hasText: "第 " + i + " 句" });
      await expect(hit).toBeInViewport();
      await capture(page, "hits-" + i);
      await hit.click();
      await expect(page).toHaveURL("/c/" + thread + "?reply=msg_long" + i);
      const found = page.locator("#reply-msg_long" + i);
      await expect(found).toContainText("找到的这条");
      await expect(found).toBeInViewport();
      await capture(page, "found-" + i);
      return found;
    };
    await page.goto("/");
    // Mine first, then the assistant's in the conversation that is already open.
    const mine = await open("加载动画 支付", 120);
    await expect(page.getByText("正在看这条消息前后的对话")).toBeVisible();
    await page.locator("main").getByText(/^第 160 句/).scrollIntoViewIfNeeded();
    await expect(page.locator("main").getByText(/^第 160 句/)).toBeInViewport();
    await page.locator("main").getByText(/^第 80 句/).scrollIntoViewIfNeeded();
    await expect(page.locator("main").getByText(/^第 80 句/)).toBeInViewport();
    await expect(mine).not.toBeInViewport();
    // Choosing the same result again still goes there.
    await open("加载动画 支付", 120);
    await open("加载动画 支付", 121);
    await button(page, "返回最新对话").click();
    await expect(page.getByText(/^第 239 句/)).toBeInViewport();
    expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
  });

for (const width of [390, 1440])
  test(width + "px 点开一条很长的消息，停在搜的那句话上", async ({ page, hubHome }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/c");
    await ask(page, "开个长对话");
    await expect(page.getByText(/ack: 开个长对话/)).toBeVisible();
    const step = (_, i) => "第 " + (i + 1) + " 步，照着做完再看下一步。";
    const thread = addTalk(page, hubHome, [
      Array.from({ length: 90 }, (_, i) => (i === 60 ? "14:02 磁盘写满，任务停住" : "14:02 第 " + i + " 行正常")).join("\n"),
      ["回滚方案放在最前面说。", ...Array.from({ length: 38 }, step),
        "```bash\n" + Array.from({ length: 60 }, (_, i) => (i === 50 ? "cp $HOME/alex.db /mnt/nas" : "echo " + i)).join("\n") + "\n```",
        ...Array.from({ length: 10 }, step), "**切换口令**写在最后一句。"].join("\n\n"),
    ]);
    await page.goto("/");
    for (const [name, words, i, line] of [
      ["start", "回滚方案", 1, "回滚方案放在最前面说"],
      ["end", "切换口令", 1, "写在最后一句"],
      ["code", "$HOME/alex.db", 1, "/alex.db /mnt/nas"],
      ["pasted-log", "磁盘写满", 0, "14:02 磁盘写满"],
      ["start-again", "回滚方案", 1, "回滚方案放在最前面说"],
    ]) {
      await searchFor(page, words);
      await page.locator("[data-search-chat]").filter({ hasText: "开个长对话" }).getByRole("option").click();
      await expect(page).toHaveURL("/c/" + thread + "?reply=msg_long" + i);
      // Nothing may cover or clip the middle of that line.
      await expect.poll(() => page.locator("#reply-msg_long" + i).evaluate((found, line) => {
        const walk = document.createTreeWalker(found, NodeFilter.SHOW_TEXT);
        while (walk.nextNode()) {
          const at = walk.currentNode.data.indexOf(line);
          if (at < 0) continue;
          const range = document.createRange();
          range.setStart(walk.currentNode, at);
          range.setEnd(walk.currentNode, at + line.length);
          const box = range.getClientRects()[0];
          return found.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2));
        }
      }, line), words).toBe(true);
      await capture(page, "line-" + name);
      if (name.startsWith("start")) await expect(page.getByText("找到的这条")).toBeInViewport();
    }
    // A link from a mission carries no words. It opens at the beginning of the reply.
    await page.goto("/");
    await page.goto("/c/" + thread + "?reply=msg_long1");
    await expect(page.getByText("找到的这条")).toBeInViewport();
    await expect(page.getByText("回滚方案放在最前面说")).toBeInViewport();
  });

for (const width of [390, 1440])
  test(width + "px 跳到早先的消息，只看到当时的内容，末尾能回到现在", async ({ page, hubHome }) => {
    await page.setViewportSize({ width, height: 844 });
    const steps = page.locator("[data-trace-disclosure]");
    const live = page.locator("[data-live-activity]");
    // This turn runs a command and is stopped before it replies.
    const stopped = async (text) => {
      await ask(page, text + " [FAKE:STREAM]");
      await expect(steps.filter({ hasText: "正在运行" })).toBeVisible();
      await button(page, "停止执行").click();
      await expect(live).toHaveCount(0);
      await expect(page.locator("[data-system-notice]").last()).toBeVisible();
    };
    await page.goto("/c");
    await stopped("先检查一遍");
    const thread = addTalk(page, hubHome, Array.from({ length: 240 }, (_, i) => "第 " + i + " 句。" + "这里多说几行。".repeat(8)));
    await page.reload();
    await expect(page.getByText(/^第 239 句/)).toBeInViewport();
    // The stopped turn is older than anything on the page.
    await expect(steps).toHaveCount(0);
    await stopped("再检查一遍");
    await expect(steps).toHaveCount(1);
    await ask(page, "现在做这件事 [FAKE:SLOW]");
    await expect(live).toBeVisible();

    await searchFor(page, "70");
    await page.getByRole("option").filter({ hasText: "第 70 句" }).click();
    await expect(page.locator("#reply-msg_long70")).toBeInViewport();
    const more = button(page, "后面还有更新的消息，返回最新对话");
    await more.scrollIntoViewIfNeeded();
    await expect(more).toBeInViewport();
    await capture(page, "earlier-end");
    await expect(live).toHaveCount(0);
    await expect(steps).toHaveCount(0);
    await more.click();
    await expect(page).toHaveURL("/c/" + thread);
    await expect(live).toBeInViewport();
    await expect(steps).toHaveCount(1);
    await expect(more).toHaveCount(0);
    await capture(page, "back-to-now");

    // Neither does a request of today wait for an answer under an old message.
    await button(page, "停止执行").click();
    await expect(live).toHaveCount(0);
    await ask(page, "推送上线 [FAKE:APPROVAL]");
    const request = page.locator("[data-approval-card]");
    await expect(request).toBeVisible();
    await page.goto("/c/" + thread + "?reply=msg_long70");
    await expect(more).toBeVisible();
    await expect(request).toHaveCount(0);
  });

test("390px 底栏与更多菜单可达全部页面，主题切换生效", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/");
  const routes = {
    对话: "/c",
    自动化: "/automations",
    设备: "/nodes",
    模型: "/settings?section=tiers",
    总台: "/",
    渠道: "/settings?section=feishu",
    事项: "/missions",
    机器人档案: "/settings?section=bots",
    项目: "/projects",
    仓库: "/nodes?view=repo",
    运行: "/health",
    用量与额度: "/health?view=use",
    知识库: "/knowledge",
    设置: "/settings",
  };
  for (const [label, path] of Object.entries(routes)) {
    await visit(page, label);
    await expect(page).toHaveURL(path);
    await expect(page.locator("main").locator("h1, .k-detail h2").first()).toBeVisible();
    expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
  }
  await openSearch(page);
  await capture(page, "mobile-search");
  await searchBox(page).fill("渠道");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL("/settings?section=feishu");
  await (await openSearch(page)).fill("深色");
  await page.keyboard.press("Enter");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await capture(page, "mobile-dark");
});

async function createMission(page, title) {
  await button(page, "新建事项").click();
  await expect(button(page, "创建事项")).toBeDisabled();
  await page.getByLabel("事项标题").fill(title);
  await page.getByLabel("初始目标描述").fill(title + "目标");
  await button(page, "创建事项").click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByRole("heading", { name: title, exact: true })).toBeVisible();
}

test("事项创建、追加修订、查看状态与不可变历史", async ({ page }) => {
  await page.goto("/missions");
  await createMission(page, "发布检查");
  await button(page,"调整目标").click();
  await page.getByLabel("修订后的目标描述").fill("检查两个版本");
  await page.getByPlaceholder("修订原因").fill("覆盖旧客户端");
  await button(page, "保存新版本").click();
  await expect(page.locator("[data-goal]")).toHaveText("检查两个版本");
  await page.reload();
  await button(page, "历史版本").click();
  const old = page.getByRole("dialog", { name: "历史版本" });
  await expect(old.getByText(/^第 \d+ 版$/)).toHaveText(["第 2 版", "第 1 版"]);
  await expect(old.getByText("覆盖旧客户端")).toBeVisible();
  await expect(old.getByText("发布检查目标")).toBeVisible();
  await capture(page, "history");
  await page.keyboard.press("Escape");
  await more(page, "原始状态 JSON");
  const raw = page.getByRole("dialog", { name: "原始状态 JSON" });
  await expect(raw.locator("pre")).toContainText("检查两个版本");
  await page.keyboard.press("Escape");
  await expect(raw).toHaveCount(0);
});

test("切换事项不会把未提交的目标或原因带入另一事项", async ({ page }) => {
  await page.goto("/missions");
  await createMission(page, "第一项");
  await createMission(page, "第二项");
  await button(page,"调整目标").click();
  const field = page.getByLabel("修订后的目标描述");
  await field.fill("仅供第二项");
  await expect(field).toHaveValue("仅供第二项");
  await page.getByPlaceholder("修订原因").fill("第二项原因");
  await page.keyboard.press("Escape");
  await itemRow(page, "第一项").getByRole("button").click();
  await expect(page.getByRole("heading", { name: "第一项" })).toBeVisible();
  await button(page,"调整目标").click();
  await expect(field).toHaveValue("");
  await expect(page.getByPlaceholder("修订原因")).toHaveValue("");
  await page.keyboard.press("Escape");
  await itemRow(page, "第二项").getByRole("button").click();
  await expect(page.getByRole("heading", { name: "第二项" })).toBeVisible();
  await button(page,"调整目标").click();
  await expect(field).toHaveValue("仅供第二项");
  await expect(page.getByPlaceholder("修订原因")).toHaveValue("第二项原因");
});

test("失效的事项链接需要显示错误，仍能切回有效事项", async ({ page }) => {
  await page.goto("/missions");
  await createMission(page, "现有事项");
  await page.goto("/missions/unknown");
  await expect(page.getByText("没找到这件事")).toBeVisible();
  await button(page.locator(".k-detail"), "看全部").click();
  await itemRow(page, "现有事项").getByRole("button").click();
  await expect(page.getByRole("heading", { name: "现有事项" })).toBeVisible();
});

test("定时任务几种时间、选档、运行、启停、删除及刷新", async ({ page }) => {
  await page.goto("/automations");
  for (const [every, shown] of [["每隔多久", "每隔 30 分钟"], ["只跑一次", "，一次"], ["每天", "每天 09:00"]]) {
    const name = "回归-" + every;
    await button(page, "新建定时任务").first().click();
    await page.getByLabel("任务名称").fill(name);
    await select(page, "什么时候跑", every);
    await select(page, "执行档位", /日常主力/);
    await page.getByPlaceholder(/到点后交给 Alex/).fill("自动检查");
    await button(page, "创建").click();
    const row = page.locator('[data-trigger-row="' + name + '"]');
    await expect(row).toContainText(shown);
    await expect(row).toContainText("日常主力");
    const on = row.getByRole("switch", { name: "启用 " + name });
    await on.click();
    await expect(on).not.toBeChecked();
    await on.click();
    await expect(on).toBeChecked();
    if (every === "每天") {
      await button(row, "现在跑一次").click();
      await expect(row).toContainText("已运行 1 次");
      await capture(page, "trigger");
    }
    await button(row, name + "，更多操作").click();
    await page.getByRole("menuitem", { name: "删掉", exact: true }).click();
    await button(page.getByRole("alertdialog"), "删掉").click();
    await expect(row).toHaveCount(0);
  }
  await page.reload();
  await expect(page.getByText("还没有定时任务")).toBeVisible();
});

test("输入非法定时表达式时提示，修正后可创建", async ({ page }) => {
  await page.goto("/automations");
  await button(page, "新建定时任务").first().click();
  await page.getByLabel("任务名称").fill("定时复查");
  await select(page, "什么时候跑", "自己写表达式");
  await page.getByLabel("调度表达式").fill("bad");
  await page.getByPlaceholder(/到点后交给 Alex/).fill("复查");
  await expect(page.locator("[data-next-run]")).toContainText(/看不懂时间 "bad"/);
  await button(page, "创建").click();
  await expect(page.getByRole("alert")).toContainText(/看不懂时间 "bad"/);
  await page.getByLabel("调度表达式").fill("*/30 9 * * *");
  await button(page, "创建").click();
  await expect(page.locator("[data-trigger-row]")).toContainText("每天 09:00、09:30");
  await button(page, "新建定时任务").first().click();
  await page.keyboard.press("Escape");
  await expect(page.getByLabel("任务名称")).toBeHidden();
});

test("单次提醒选日期和钟点，过去的时间当场说明", async ({ page }) => {
  await page.goto("/automations");
  await button(page, "新建定时任务").first().click();
  await page.getByLabel("任务名称").fill("交周报");
  await select(page, "什么时候跑", "只跑一次");
  await page.getByPlaceholder(/到点后交给 Alex/).fill("提醒我交周报");
  await page.getByLabel("哪一天").fill("2026-01-02");
  await page.getByLabel("几点").fill("20:00");
  await expect(page.locator("[data-next-run]")).toContainText("2026-01-02 20:00 已经过了");
  await button(page, "创建").click();
  await expect(page.getByRole("alert")).toContainText("2026-01-02 20:00 已经过了");
  await page.getByLabel("哪一天").fill("2037-01-02");
  await button(page, "创建").click();
  await expect(page.locator('[data-trigger-row="交周报"]')).toContainText("下次 2037年1月2日周五 20:00");
});

test.describe("浏览器在纽约", () => {
  test.use({ timezoneId: "America/New_York" });
  for (const width of [390, 1440])
    test(width + "px 下次运行按 Hub 的时区写明哪天几点", async ({ page }) => {
      // 01:00 on the 23rd in Shanghai, still the 22nd everywhere else in the table.
      await page.clock.install({ time: "2026-12-22T17:00:00Z" });
      const rows = {
        "2026-12-23T09:00:00+08:00": "今天 09:00（北京时间）",
        "2026-12-24T09:00:00+08:00": "明天 09:00（北京时间）",
        "2026-12-28T09:30:00+08:00": "12月28日周一 09:30（北京时间）",
        "2027-01-01T09:00:00+08:00": "2027年1月1日周五 09:00（北京时间）",
        "2026-12-23T09:00:00+05:30": "明天 09:00（UTC+05:30）",
        "2026-12-24T09:00:00-05:00": "后天 09:00（UTC-05:00）",
        "2026-12-23T09:00:00Z": "明天 09:00（UTC）",
      };
      await page.route("**/api/v1/triggers", (route) => route.fulfill({
        json: { triggers: Object.keys(rows).map((next_run_at) => ({
          id: next_run_at, name: next_run_at, kind: "cron", schedule_expr: "0 9 * * *", enabled: true, run_count: 0, next_run_at,
        })) },
      }));
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/automations");
      for (const [next, text] of Object.entries(rows))
        await expect(page.locator('[data-trigger-row="' + next + '"]')).toContainText("下次 " + text);
      await capture(page, "schedule-" + width);
      // The page stays in front overnight. Untouched, it must not still say "tomorrow".
      await page.clock.fastForward("24:00:00");
      await expect(page.locator('[data-trigger-row="2026-12-24T09:00:00+08:00"]')).toContainText("下次 今天 09:00（北京时间）");
    });
});

test("结果要发到飞书而飞书没接通时，新建里能跳到飞书连接", async ({ page }) => {
  await page.goto("/automations");
  await button(page, "新建定时任务").first().click();
  await select(page, "做完后", "发到飞书私聊");
  await page.getByRole("link", { name: "设置的「飞书」" }).click();
  await expect(page).toHaveURL("/settings?section=feishu");
});

test("用量切换全部时段、维度、下载有数据的 CSV，状况里巡检", async ({ page }) => {
  await page.goto("/c");
  await input(page).fill("检查用量");
  await button(page, "发送消息").click();
  await expect(page.getByText(/ack: 检查用量/)).toBeVisible();
  await page.goto("/health?view=use");
  const daily = page.locator("[data-usage-daily]");
  for (const [period, days] of [["近 24 小时"], ["近 30 天", 30], ["近 90 天", 90], ["近 7 天", 7]]) {
    await page.getByRole("combobox", { name: "时段" }).click();
    await page.getByRole("option", { name: period, exact: true }).click();
    await expect(page.getByRole("combobox", { name: "时段" })).toHaveText(period);
    await expect(button(page, "导出 CSV")).toBeEnabled();
    if (!days) continue;
    // 每天一根，没用过的日子也在。换成表格一天一行，指着最后一天写得出是哪天、多少。
    await button(daily, "看表格").click();
    await expect.soft(daily.getByRole("row")).toHaveCount(days + 1);
    const today = (await daily.getByRole("row").last().getByRole("cell").first().innerText()).trim();
    await button(daily, "看图").click();
    const plot = daily.locator(".recharts-surface").first(), { width, height } = await plot.boundingBox();
    await plot.hover({ position: { x: width - 3, y: height / 2 } });
    await expect(daily.locator(".recharts-tooltip-wrapper")).toContainText(today);
  }
  for (const [name, by] of [["模型", "model"], ["设备", "node"], ["执行器", "harness"]]) {
    const chip = page.getByRole("radiogroup", { name: "按什么分" }).getByRole("radio", { name });
    await chip.click();
    await expect(chip).toBeChecked();
    await expect(page.locator(`[data-usage-shares=${by}]`)).toBeVisible();
  }
  const download = page.waitForEvent("download");
  await button(page, "导出 CSV").click();
  const file = await download;
  expect(file.suggestedFilename()).toBe("alex-usage-7d.csv");
  const csv = await readFile(await file.path(), "utf8");
  expect(csv).toMatch(/by_harness,fake,/);
  expect(csv).toContain("by_model,");
  expect(csv).toContain("by_node,");
  await capture(page, "telemetry");
  await page.getByRole("tab", { name: /^状况/ }).click();
  await button(page, "立即巡检").click();
  await expect(page.getByText("没有发现要处理的。")).toBeVisible();
  await capture(page, "patrol-none");
});

test("预算保存、取消及清空防误操作", async ({ page }) => {
  await page.goto("/health?view=use");
  await button(page, "改上限").click();
  const limit = page.getByLabel("每日费用上限（美元）");
  await limit.fill("4.25");
  await page.getByLabel("连续几轮拿不到用量时提醒").fill("6");
  await button(page, "保存").click();
  await expect(page.getByText(/\$4\.25/)).toBeVisible();
  await page.reload();
  await button(page, "改上限").click();
  await expect(limit).toHaveValue("4.25");
  await expect(page.getByLabel("连续几轮拿不到用量时提醒")).toHaveValue("6");
  await limit.clear();
  await expect(button(page, "保存")).toBeDisabled();
  await limit.fill("-1");
  await expect(button(page, "保存")).toBeDisabled();
  await button(page, "取消").click();
  await expect(page.getByText(/\$4\.25/)).toBeVisible();
});

test("报表加载失败时可重试，成功恢复后可以导出", async ({ page }) => {
  await page.route("**/telemetry/usage?range=7d", (r) => r.fulfill({ status: 503, body: "报表不可用" }));
  await page.goto("/health?view=use");
  await expect(button(page, "导出 CSV")).toBeDisabled();
  await expect(page.locator("main").getByText(/没读到/).first()).toBeVisible();
  await page.unroute("**/telemetry/usage?range=7d");
  await button(page, "重试").click();
  await expect(button(page, "导出 CSV")).toBeEnabled();
});

// A wrapping readout must not push a neighboring day beneath a stationary
// pointer. Measure centers because the hovered square itself scales slightly.
async function hoverLastDay(page) {
  const grid = page.getByRole("group", { name: "近 72 天用量热力图" });
  await expect(grid.locator("button")).toHaveCount(72);
  const cell = grid.locator("button").last();
  await page.mouse.move(0, 0);
  const mobile = page.viewportSize().width < 768;
  const nav = page.locator(".mob-bnav");
  if (mobile) await expect(nav).toBeVisible();
  // A viewport change leaves the previous square shrinking under the pointer.
  // Wait for the responsive layout and that transition before placing the grid.
  await settledPanel(grid);
  const date = (await cell.getAttribute("aria-label")).split(" ")[0];
  const readout = day => page.getByText(day, { exact: false }).filter({ hasText: /token（缓存/ });
  const clearOfBar = async reading => {
    await expect(reading).toBeVisible();
    const label = await reading.boundingBox();
    const safeBottom = mobile ? (await nav.boundingBox()).y : page.viewportSize().height;
    expect(label.y + label.height, "底栏不遮挡日期和用量").toBeLessThanOrEqual(safeBottom);
    expect(await reading.evaluate(el => el.scrollWidth - el.clientWidth), "读数完整可见").toBeLessThanOrEqual(1);
    return { bottom: label.y + label.height, safeBottom };
  };
  const focused = [];
  if (mobile) {
    // All squares are on screen, with the reading behind the floating bar.
    // The last day is the one stop for Tab, the arrows go on from it. Both must reveal the reading.
    for (const index of [-1, -3]) {
      const target = grid.locator("button").nth(index);
      if (index === -1) {
        await target.focus(); // the group remembers where it was left
        await page.locator("[data-usage-shares] [role=radio][aria-checked=true]").focus();
      }
      else await grid.locator("button").nth(index - 1).focus();
      await grid.evaluate(el => el.scrollIntoView({ block: "end", behavior: "instant" }));
      await page.keyboard.press(index === -1 ? "Tab" : "ArrowDown");
      await expect(target).toBeFocused();
      const day = (await target.getAttribute("aria-label")).split(" ")[0];
      focused.push({ day, ...await clearOfBar(readout(day)) });
      if (index === -1) await capture(page, "heat-keyboard-" + page.viewportSize().width);
      await target.blur();
    }
  }
  await grid.evaluate(el => el.scrollIntoView({ block: "center", behavior: "instant" }));
  await expect(cell).toBeInViewport({ ratio: 1 });
  const sample = count => cell.evaluate(async (el, count) => {
    const card = el.closest("[data-heat]");
    const frames = [];
    for (let i = 0; i < count; i++) {
      await new Promise(requestAnimationFrame);
      const rect = el.getBoundingClientRect();
      const box = card.getBoundingClientRect();
      frames.push({
        y: (rect.top + rect.bottom) / 2 - box.top,
        center: (rect.top + rect.bottom) / 2,
        scroll: el.closest(".k-scroll-pane").scrollTop,
        height: box.height,
        header: card.querySelector(".k-sec > :first-child").getBoundingClientRect().height,
        hovered: el.matches(":hover"),
      });
    }
    return frames;
  }, count);
  const [before] = await sample(1);
  // A real pointer does not re-align the last square to the viewport edge.
  await cell.hover({ scroll: "none" });
  const frames = await sample(6);
  await test.info().attach("day-" + page.viewportSize().width + ".json", { body: JSON.stringify({ date, focused, before, frames }), contentType: "application/json" });
  expect(Math.max(...frames.map(f => Math.abs(f.y - before.y))), "悬停的格子位置保持不变").toBeLessThanOrEqual(1);
  expect(frames.every(f => f.hovered), "鼠标下始终是同一天").toBe(true);
  expect(Math.max(...frames.map(f => Math.abs(f.height - before.height))), "读数换行不挤动下方的卡片").toBeLessThanOrEqual(1);
  expect(Math.max(...frames.map(f => Math.abs(f.center - before.center))), "悬停时格子在屏幕上的位置保持不变").toBeLessThanOrEqual(1);
  expect(frames.every(f => f.scroll === before.scroll), "悬停不滚动报表").toBe(true);
  await clearOfBar(readout(date));
}

test("预算暂停后巡检说得出原因，并恢复自动派发", async ({ page, request }) => {
  const budget = await request.patch("/api/v1/budget", {
    data: { daily_cost_limit_usd: 0.001, max_consecutive_usage_unknown: 3 },
  });
  expect(budget.ok()).toBeTruthy();
  await page.goto("/c");
  await input(page).fill("预算测试");
  await input(page).press("Control+Enter");
  await expect(page.getByText(/ack: 预算测试/)).toBeVisible();
  await page.getByRole("button", { name: /近 24 小时用量/ }).click();
  await button(page, "查看用量").click();
  await expect(page.locator("[data-budget-stopped]")).toContainText("已自动暂停");
  await page.getByRole("tab", { name: /^状况/ }).click();
  await button(page, "立即巡检").click();
  await expect(page.locator("[data-finding=budget]")).toContainText("自动派发已停下");
  await page.getByRole("tab", { name: "用量与额度" }).click();
  await button(page, "恢复自动派发").click();
  await expect(page.locator("[data-budget-stopped]")).toHaveCount(0);
  await expect(page.locator("[data-budget-spent]")).not.toContainText("已暂停");
  const status = await (await request.get("/api/v1/budget")).json();
  expect(status.paused).toBe(false);
  await hoverLastDay(page);
  await capture(page, "patrol");
  await page.setViewportSize({ width: 390, height: 900 });
  await hoverLastDay(page);
});

test("建完一个再建，时间从默认的每天九点开始", async ({ page }) => {
  await page.goto("/automations");
  await button(page, "新建定时任务").first().click();
  await select(page, "什么时候跑", "每隔多久");
  await page.getByRole("textbox", { name: "隔多久", exact: true }).fill("15");
  await page.getByPlaceholder(/到点后交给 Alex/).fill("间隔检查");
  await button(page, "创建").click();
  await expect(page.locator("[data-trigger-row]")).toContainText("每隔 15 分钟");
  await button(page, "新建定时任务").first().click();
  await expect(page.getByRole("combobox", { name: "什么时候跑" })).toHaveText("每天");
  await expect(page.getByLabel("几点")).toHaveValue("09:00");
});

test("巡检的结果直接列出来，不用批准，也不算等你的事", async ({ page, request }) => {
  for (const prompt of ["第一条", "第二条", "第三条"]) {
    await request.post("/api/v1/chat/send", { headers: { "X-Alex-Requested-With": "web" }, data: { prompt: prompt + " [FAKE:503]" } });
  }
  await expect.poll(async () => (await (await request.get("/api/v1/progress")).json()).owner.filter(x => x.phase === "failed").length).toBe(3);
  await page.goto("/health");
  const found = page.locator("[data-finding]");
  await expect(found).toHaveCount(0);
  await button(page, "立即巡检").click();
  await expect(found.filter({ hasText: "有任务没做完" })).toContainText("3 件");
  await expect(button(page, "批准")).toHaveCount(0);
  await expect(button(page, "拒绝")).toHaveCount(0);
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    await found.last().scrollIntoViewIfNeeded();
    await capture(page, "patrol-" + width);
  }
  await page.reload();
  await expect(found.filter({ hasText: "有任务没做完" })).toBeVisible();
  expect((await (await request.get("/api/v1/approvals")).json()).approvals ?? []).toHaveLength(0);
  expect((await (await request.get("/api/v1/progress")).json()).owner).toHaveLength(3);
});

test("区分输入缓存命中率和有读取的记录占比，首条与后续分别展示", async ({page,request})=>{
  await page.goto("/c");
  for (const prompt of ["短问题 [FAKE:TITLE:核对缓存]", "第二轮输入比第一轮长一些，用来验证分母".repeat(5)]) {
    await input(page).fill(prompt);
    await button(page,"发送消息").click();
    await expect(page.getByText("ack: "+prompt)).toBeVisible();
  }
  const {totals,by_work}=await (await request.get("/api/v1/telemetry/usage?range=7d")).json();
  // The title is a question by itself: on record, but neither the first nor a later one of the conversation.
  expect(by_work.find(r=>r.key==="thread-title")).toMatchObject({runs:1});
  expect(totals.runs).toBe(3);
  expect(totals.first.records).toBe(1);
  expect(totals.subsequent.records).toBe(1);
  expect(totals.prefix_reuse_rate).toBeCloseTo(1/3,6);
  const pct=100*totals.cached_input_tokens/totals.input_tokens;
  expect(Math.round(pct)).not.toBe(50);
  await page.goto("/health?view=use");
  const sums = page.locator("[data-totals]"), fact = (name) => sums.locator("dl").nth(1).locator("div").filter({ has: page.getByText(name, { exact: true }) });
  await expect(sums.locator("dl").first()).toContainText("缓存命中 " + pct.toFixed(1) + "%");
  await button(page, "缓存和结果的明细").click();
  await expect(fact("会话首条命中")).toContainText("0.0%，1 条");
  await expect(fact("后续命中")).toContainText("1 条");
  await expect(fact("有缓存读取的记录")).toContainText("33.3%");
  await page.getByRole("button",{name:/近 24 小时用量/}).click();
  await expect(page.getByText(Math.round(pct)+"%",{exact:true})).toBeVisible();
  await capture(page,"cache-rates");
});

test.describe("域名入口的侧栏用量", () => {
  // Keep the Hub between 06:00 and 18:00. The 23-hour-old event belongs to
  // yesterday on its clock regardless of when this test runs.
  test.use({ entry: "domain", hubZone: new Date().getUTCHours() < 12 ? "Etc/GMT-6" : "Etc/GMT+6" });
  test("跨日只计近 24 小时，未上报费用时不写零", async ({ page, request, hubHome }) => {
    const db = openFixtureDatabase(join(hubHome, "alex.db"));
    try {
      const add = db.prepare("INSERT INTO usage_events(id,session_id,thread_id,node_id,harness,model,input_tokens,output_tokens,cost_usd,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)");
      const report = (id, hours, tokens, cost) => add.run(id, "ses_" + id, "thr_" + id, "nod_usage", "codex", "fake", tokens, 1, cost, new Date(Date.now() - hours * 3600_000).toISOString());
      report("outside", 25, 5000, 3);
      report("yesterday", 23, 300, 0);
      report("today", 1, 20, 0);
      const json = await (await request.get("/api/v1/telemetry/usage?range=24h")).json();
      expect(json.daily.map((day) => day.input_tokens)).toEqual([300, 20]);
      expect(json.totals.total_cost_usd).toBe(0);
      await page.goto("/");
      const usage = page.locator(".sb-dock .hm-usage");
      await expect.soft(usage).toContainText("24 小时 322", { timeout: 3000 });
      await usage.click();
      const popup = page.getByRole("dialog").filter({ hasText: "输入缓存命中率" });
      await expect.soft(popup).toHaveAccessibleName("近 24 小时用量", { timeout: 2000 });
      await expect.soft(popup).toContainText("当前区间未上报费用", { timeout: 2000 });
      await expect.soft(popup).not.toContainText("$0.00", { timeout: 2000 });
      await expect(popup).toContainText("322 · 2 条记录");
      await capture(page, "rolling-day-unreported");
      report("reported", 0, 10, 0.25);
      await page.reload();
      await expect(usage).toContainText("24 小时 333");
      await usage.click();
      await expect(popup).toContainText("$0.25");
      await expect(popup).not.toContainText("当前区间未上报费用");
      await capture(page, "rolling-day-reported");
      await button(page, "查看用量").click();
      for (const width of [1440, 390, 320]) {
        await page.setViewportSize({ width, height: 900 });
        await hoverLastDay(page);
        expect(await page.locator("main").evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
        await capture(page, "heat-" + width);
      }
    } finally {
      db.close();
    }
  });
});
