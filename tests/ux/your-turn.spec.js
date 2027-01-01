import { existsSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { asking as claude } from "./asking.js";
import { test, expect, capture } from "./fixture.js";
import { waits } from "./home.js";

// What waits for the owner's yes or no is in front of them, and what they said
// is told as that, not as something gone wrong.
test.use({ initialPermission: "auto", claude, trace: "off" });

const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const button = (page, name) => page.getByRole("button", { name, exact: true });
const card = (page) => page.locator("[data-approval-card]");
const yes = (page) => card(page).first().getByRole("button", { name: "批准", exact: true });
const pill = (page) => page.locator("[data-to-approval]");
const trace = (page) => page.locator("[data-trace-disclosure]");
/** 做完会自己收起，收好了再点开。 */
const unfold = async (page) => {
  const head = trace(page).locator("[data-f=proc]");
  await expect(head).toHaveAttribute("aria-expanded", "false");
  await head.click();
};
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
      // 刚出来时先不让点。等它能点再点，不然 Playwright 每试一次换个位置滚，算成他往上翻了，做完就不收。
      await expect(yes(page)).toBeEnabled();
      await yes(page).click();
      await expect(page.getByText("标记打好了")).toBeVisible();
      // 做完收成一行，写过的说明点开还在。
      await expect(page.getByText("先说第 60 点。")).toHaveCount(0);
      await unfold(page);
      await expect(page.getByText("先说第 60 点。")).toHaveCount(1);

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
      await expect(box(page)).toHaveAttribute("aria-placeholder", /等你批准.*点过以后才送到/);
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

test("有卡在等时按 ⌘↵ 不批准任何东西，页面上也不写这个键；输入框里的 ⌘↵ 照样是发送", async ({ page, hubHome }) => {
  await open(page);
  const file = join(hubHome, "keys");
  await say(page, "写一段再打标记 [LONG] touch " + file);
  await expect(yes(page)).toBeInViewport({ ratio: 1 });
  await expect(page.locator("main kbd")).toHaveCount(0);
  await expect(page.locator("main")).not.toContainText(/⌘|Ctrl/);
  const decided = [];
  page.on("request", (r) => r.method() === "POST" && r.url().includes("/approvals/") && decided.push(r.url()));

  await box(page).fill("先别急");
  await page.keyboard.press("ControlOrMeta+Enter");
  await expect(waits(page, "先别急")).toHaveCount(1);
  await page.keyboard.press("ControlOrMeta+Enter");
  await box(page).blur();
  await page.keyboard.press("ControlOrMeta+Enter");
  await page.locator("[data-user-message]").first().hover();
  await page.mouse.wheel(0, -20000);
  await expect(yes(page)).not.toBeInViewport();
  await page.keyboard.press("ControlOrMeta+Enter");
  await page.waitForTimeout(1000);
  expect(decided).toEqual([]);
  await expect(card(page)).toHaveCount(1);
  expect(existsSync(file)).toBe(false);
});

// Red is for what went wrong.
const reds = async (where) => {
  for (;;) {
    const found = await where.evaluate((root) => {
      const probe = Object.assign(document.createElement("i"), { style: "color:var(--danger-fg)" });
      root.append(probe);
      const red = getComputedStyle(probe).color;
      probe.remove();
      return red && [...root.querySelectorAll("*")].filter((e) => getComputedStyle(e).color === red).map((e) => e.textContent);
    });
    if (found) return found; // nothing has a colour once it is off the page
  }
};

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
    await expect(trace(page)).not.toContainText(/失败|已运行|\d+ ?(s|秒)/);
    expect(await reds(trace(page))).toEqual([]);
  }
  await unfold(page);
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
  await expect(trace(page)).toContainText("已工作");
  await expect(trace(page)).not.toContainText("失败");
  const took = (await trace(page).innerText()).match(/已工作 (\d+) ?秒/)?.[1] ?? "99";
  expect(Number(took), "自己用的时间").toBeLessThan(3);
  await unfold(page);
  await expect(trace(page)).toContainText(/另等你批准 [3-9] ?(秒|s)/);
  await expect(page.locator("[data-trace-cmd]")).toContainText("退出码非 0");
  expect(await reds(trace(page))).toEqual([]);
  await capture(page, "exit-1");
});

const together = (...steps) => "几步一起 " + Buffer.from(JSON.stringify(steps)).toString("base64");
const bash = (command, more) => ({ name: "Bash", input: { command, description: "跑一下" }, ...more });
const decide = (page, text, name) => card(page).filter({ hasText: text }).getByRole("button", { name, exact: true }).click();
const step = (page, text) => page.locator("[data-trace-cmd]").filter({ hasText: text });

test("几步同时等着都写等你批准，拒的那条才写你没批准，前面一大段一样的那条照写它自己的", async ({ page }) => {
  await open(page);
  const there = "cd /tmp/work/somewhere/rather/deep/in/a/tree/of/directories/that/goes/on/and/on/for/long && ";
  await say(page, together(bash(there + "go test ./...", { ask: true, run: 4000 }), bash(there + "git push --force", { ask: true, at: 300 })));
  await expect(card(page)).toHaveCount(2);
  await expect(step(page, "go test"), "最近几步直接看得到").toContainText("等你批准");
  await expect(step(page, "git push")).toContainText("等你批准");
  await decide(page, "git push", "拒绝");
  await expect(card(page)).toHaveCount(1);
  await decide(page, "go test", "批准");
  await expect(step(page, "git push")).toContainText("你没批准");
  await expect(step(page, "go test")).not.toContainText(/你没批准|等你批准/);
  await expect(page.getByText("都结束了")).toBeVisible();
  await expect(trace(page)).toContainText(/已工作.*1 次你没批准/);
  await unfold(page);
  await expect(step(page, "go test")).not.toContainText("你没批准");
  await capture(page, "one-of-two");
});

test("被问的那步没有记录，旁边自己在跑的那条不会写成你没批准", async ({ page, hubHome }) => {
  await open(page);
  const over = join(hubHome, "over");
  await say(page, together(bash("npm run dev", { until: over }), { name: "mcp__alex__shell", input: { command: "rm -rf x" }, ask: true, unseen: true, at: 500 }));
  await expect(card(page)).toHaveCount(1);
  await expect(step(page, "npm run dev")).toBeVisible();
  await expect(step(page, "npm run dev")).not.toContainText("等你批准");
  await decide(page, "rm -rf x", "拒绝");
  await expect(card(page)).toHaveCount(0);
  await expect(step(page, "npm run dev")).toBeVisible();
  await expect(trace(page)).not.toContainText("你没批准");
  writeFileSync(over, "");
  await expect(page.getByText("都结束了")).toBeVisible();
  await expect(trace(page)).toContainText("已工作");
  await expect(trace(page)).not.toContainText("你没批准");
});

for (const [how, end] of [["你叫停了", (page) => button(page, "停止执行").click()], ["它自己断了", (_, home) => writeFileSync(join(home, "gone"), "")]]) {
  test(`等你批准时${how}，写已中断，不写成你没批准`, async ({ page, hubHome }) => {
    await open(page);
    await say(page, together(bash("git push --force", { ask: true }), { until: join(hubHome, "gone"), quits: true, unseen: true }));
    await expect(card(page)).toBeVisible();
    await end(page, hubHome);
    await expect(card(page)).toHaveCount(0);
    for (const again of [false, true]) {
      if (again) await page.reload();
      await expect(trace(page)).toHaveCount(1); // 停下来以前，正在做的那一行还在
      await expect(trace(page)).toContainText("已中断");
      await expect(trace(page)).not.toContainText("你没批准");
    }
  });
}

for (const entry of ["local", "domain"]) {
  test.describe(() => {
    test.use({ entry });

    test(`390 宽时操作摘要一项一项换行，不从字中间断开 ${entry}`, async ({ page, hubHome }) => {
      await page.setViewportSize({ width: 390, height: 844 });
      await open(page);
      const read = (name) => ({ name: "Read", input: { file_path: join(hubHome, name) } });
      await say(page, together(read("a"), read("b"), read("c"), { ...read("d"), fails: true },
        bash("git push --force", { ask: true, at: 500 }), bash("sleep 60", { at: 3000, ask: true, run: 60000 })));
      await decide(page, "git push", "拒绝");
      // 刚拒绝的那张先留在原地写着结果，过一会儿才收走。
      const next = card(page).filter({ hasText: "sleep 60" });
      await expect(next).toBeVisible();
      await page.waitForTimeout(1200);
      await next.getByRole("button", { name: "批准", exact: true }).click();
      await expect(card(page)).toHaveCount(0);
      await button(page, "停止执行").click();
      const line = trace(page).locator("[data-f=proc]");
      await expect(line).toContainText("已中断");
      for (const part of ["1 次失败", "1 次你没批准"]) await expect(line).toContainText(part);
      const broken = await line.locator("> span").evaluateAll((all) => all.filter((e) => {
        const range = document.createRange();
        range.selectNodeContents(e);
        return new Set([...range.getClientRects()].map((r) => Math.round(r.top))).size > 1;
      }).map((e) => e.textContent));
      expect(broken).toEqual([]);
      await line.click();
      await expect(trace(page)).toContainText("另等你批准");
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
      await capture(page, "summary-390");
    });
  });
}

for (const [harness, words] of [["cc", "写一段再打标记 [LONG] [WAIT] touch "], ["fake", "看看项目 [FAKE:STREAM] "]])
  test(`正在做的时候再说一句会怎样，输入框里先写明：${harness}`, async ({ page, hubHome }) => {
    await open(page, harness);
    await say(page, words + join(hubHome, "hint"));
    await expect(box(page)).toHaveAttribute("aria-placeholder", harness === "cc" ? "接着说，默认排队，发送后可选择停下当前轮…" : "接着说，默认排队，可手动插话…");
  });

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`被规则挡下的一步写不允许，没问过你就不说你没批准 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await open(page, "fake");
      await say(page, '看一眼 [FAKE:MCP:alex_read_file_scoped:{"path":"/etc/hosts"}]');
      for (const again of [false, true]) {
        if (again) await page.reload();
        await expect(trace(page)).toContainText("不允许", { timeout: 15000 });
        await expect(trace(page)).not.toContainText(/没批准|失败|已运行/);
      }
      await unfold(page);
      await expect(page.locator("[data-trace-tool]").filter({ hasText: "不允许" })).toHaveCount(1);
      await expect(trace(page)).not.toContainText("没批准");
      await capture(page, "not-allowed");
    });
  });
}
