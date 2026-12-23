import { existsSync } from "node:fs";
import { join } from "node:path";
import { asking as claude } from "./asking.js";
import { test, expect, capture } from "./fixture.js";

// What waits for the owner's yes or no is in front of them, and what they said
// is told as that, not as something gone wrong.
test.use({ claude, trace: "off" });

const box = (page) => page.locator("main textarea:visible");
const button = (page, name) => page.getByRole("button", { name, exact: true });
const card = (page) => page.locator("[data-approval-card]");
const yes = (page) => card(page).first().getByRole("button", { name: "批准", exact: true });
const pill = (page) => page.locator("[data-to-approval]");
const trace = (page) => page.locator("[data-trace-disclosure]");
const say = async (page, text) => {
  await box(page).fill(text);
  await button(page, "发送消息").click();
};
const open = async (page, harness = "cc") => {
  await page.goto("/");
  const tier = await page.request.put("/api/v1/tiers/workhorse", {
    headers: { "X-Alex-Web": "1", Origin: new URL(page.url()).origin }, data: { candidates: [{ harness }], is_default: true },
  });
  expect(tier.ok(), await tier.text()).toBeTruthy();
  await page.goto("/c");
};
const wants = (command) => "工具请求 " + Buffer.from(JSON.stringify({ tool_name: "Bash", input: { command, description: "跑一下" } })).toString("base64");

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`要你批准时按钮就在眼前；往上翻着看就不拽你，留一个入口 ${entry} ${width}`, async ({ page, hubHome }) => {
      test.setTimeout(60000);
      await page.setViewportSize({ width, height: 844 });
      await open(page);
      await say(page, "写一段再打标记 [LONG] touch " + join(hubHome, "one"));
      await expect(yes(page)).toBeVisible();
      await expect(yes(page)).toBeInViewport({ ratio: 1 });
      await expect(card(page).getByRole("button", { name: "拒绝" })).toBeInViewport({ ratio: 1 });
      await expect(pill(page)).toHaveCount(0);
      await capture(page, "in-sight");
      await yes(page).click();
      await expect(page.getByText("标记打好了")).toBeVisible();

      await say(page, "再来一段 [LONG] [WAIT] touch " + join(hubHome, "two"));
      await expect(page.getByText("先说第 60 点。")).toHaveCount(2);
      await page.locator("[data-user-message]").first().hover();
      await page.mouse.wheel(0, -20000);
      const top = () => page.locator("[data-user-message]").first().boundingBox().then((b) => Math.round(b.y));
      await page.waitForTimeout(300);
      const there = await top();
      await expect(pill(page)).toHaveText("有 1 件等你批准", { timeout: 10000 });
      expect(await top(), "正在看的地方没有动").toBe(there);
      await expect(yes(page)).not.toBeInViewport();
      await expect(pill(page)).toBeInViewport({ ratio: 1 });
      await capture(page, "a-way-there");
      await pill(page).click();
      await expect(yes(page)).toBeInViewport({ ratio: 1 });
      await expect(pill(page)).toHaveCount(0);
      await yes(page).click();
      await expect.poll(() => existsSync(join(hubHome, "two"))).toBe(true);
    });

    test(`等你批准时又说一句，写明要先点批准，点过以后自己送到 ${entry} ${width}`, async ({ page, hubHome }) => {
      await page.setViewportSize({ width, height: 844 });
      await open(page);
      await say(page, "打个标记 touch " + join(hubHome, "three"));
      await expect(card(page)).toBeVisible();
      await expect(box(page)).toHaveAttribute("placeholder", /等你批准.*点过以后才送到/);
      await say(page, "顺便说说今天的安排");
      const waiting = page.locator("[data-waiting]");
      await expect(waiting.getByRole("status")).toHaveText("它在等你批准，请先点那张批准卡片，这句随后送到");
      await expect(yes(page)).toBeInViewport({ ratio: 1 });
      await capture(page, "words-wait");
      await yes(page).click();
      await expect(waiting).toHaveCount(0);
      await expect(page.getByText("办好了")).toBeVisible();
    });
  });
}

test("⌘↵ 就是批准，正在写的话照样是发送；翻远了先带你过去", async ({ page, hubHome }) => {
  await open(page);
  const file = join(hubHome, "keys");
  await say(page, "写一段再打标记 [LONG] touch " + file);
  await expect(card(page).locator("kbd").first()).toBeVisible();
  await box(page).fill("先别急");
  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(page.locator("[data-waiting]")).toContainText("先别急");
  await expect(card(page)).toBeVisible();
  expect(existsSync(file)).toBe(false);

  await page.locator("[data-user-message]").first().hover();
  await page.mouse.wheel(0, -20000);
  await expect(yes(page)).not.toBeInViewport();
  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(yes(page)).toBeInViewport({ ratio: 1 });
  await expect(pill(page)).toHaveCount(0);
  expect(existsSync(file)).toBe(false);

  await box(page).focus();
  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(card(page)).toHaveCount(0);
  await expect.poll(() => existsSync(file)).toBe(true);
});

test("手机上不写键盘快捷键", async ({ browser, baseURL, page, hubHome }) => {
  await open(page);
  await say(page, "打个标记 touch " + join(hubHome, "phone"));
  await expect(card(page).locator("kbd").first()).toBeVisible();
  const phone = await browser.newContext({ baseURL, locale: "zh-CN", viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  try {
    const small = await phone.newPage();
    await small.goto(page.url());
    await expect(yes(small)).toBeVisible();
    await expect(card(small).locator("kbd").first()).toBeHidden();
    await capture(small, "phone");
  } finally {
    await phone.close();
  }
});

// Red is for what went wrong.
const reds = (where) => where.evaluate((root) => {
  const probe = Object.assign(document.createElement("i"), { style: "color:var(--danger-fg)" });
  root.append(probe);
  const red = getComputedStyle(probe).color;
  probe.remove();
  return [...root.querySelectorAll("*")].filter((e) => getComputedStyle(e).color === red).map((e) => e.textContent);
});

test("你没批准就写你没批准，不说失败也不标红，没做就不写用时", async ({ page, hubHome }) => {
  await open(page);
  await say(page, "打个标记 touch " + join(hubHome, "no"));
  await expect(card(page)).toBeVisible();
  await expect(trace(page)).toContainText("等你批准");
  await page.waitForTimeout(1500);
  await card(page).getByRole("button", { name: "拒绝" }).click();
  await expect(page.locator("[data-turn-answer]")).toContainText("没有执行");
  for (const again of [false, true]) {
    if (again) await page.reload();
    await expect(trace(page)).toContainText("你没批准");
    await expect(trace(page)).not.toContainText(/失败|执行了|\d+ ?s/);
    expect(await reds(trace(page))).toEqual([]);
  }
  await trace(page).getByRole("button").click();
  await page.locator("[data-trace-cmd]").click();
  await expect(page.locator("[data-shell-card]")).toContainText("你没批准，没有执行");
  await capture(page, "refused");
});

test("批准过的一步，用时里不含等你的那几秒；退出码不是 0 不算红字失败，展开才看得到", async ({ page }) => {
  await open(page);
  await say(page, "[EXIT1] " + wants("true"));
  await expect(card(page)).toBeVisible();
  await page.waitForTimeout(3000);
  await yes(page).click();
  await expect(page.getByText("标记打好了")).toBeVisible();
  await expect(trace(page)).toContainText("执行了 1 条命令");
  await expect(trace(page)).toContainText(/另等你批准 [3-9] ?(秒|s)/);
  await expect(trace(page)).not.toContainText("失败");
  const took = (await trace(page).innerText()).match(/条命令\s*(\d+)/)?.[1] ?? "0";
  expect(Number(took), "自己用的时间").toBeLessThan(3);
  await trace(page).getByRole("button").click();
  await expect(page.locator("[data-trace-cmd]")).toContainText("退出码非 0");
  expect(await reds(trace(page))).toEqual([]);
  await capture(page, "exit-1");
});

for (const [harness, words, hint] of [["cc", "写一段再打标记 [LONG] [WAIT] touch ", "接着说，等它做完这一轮就交给它…"], ["fake", "看看项目 [FAKE:STREAM] ", "接着说，它马上就能听到…"]])
  test(`正在做的时候再说一句会怎样，输入框里先写明：${harness}`, async ({ page, hubHome }) => {
    await open(page, harness);
    await say(page, words + join(hubHome, "hint"));
    await expect(box(page)).toHaveAttribute("placeholder", hint);
  });
