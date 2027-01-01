import { test, expect, capture } from "./fixture.js";

// What an executor has written in front of the owner stays there, whatever
// becomes of its turn.
test.use({ entry: "domain" });

const button = (page, name) => page.getByRole("button", { name, exact: true });
const answers = (page) => page.locator("[data-turn-answer]");
const half = "手册分三章，第二";
const say = async (page, text) => {
  await page.locator("main .composer-editor [role=textbox]:visible").fill(text);
  await button(page, "发送消息").click();
};
const begin = async (page, text) => {
  await page.goto("/c");
  await say(page, text);
  await expect(page).toHaveURL(/\/c\/[^/]+$/);
};
const twice = async (page, check) => {
  await check();
  await page.reload();
  await check();
};

for (const width of [390, 1440]) {
  test(width + "px 写到一半点停止，半截留在原位并标明，刷新和接着说之后都还在", async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await begin(page, "整理值班手册 [FAKE:HALF]");
    await expect(page.getByRole("main").getByText(half, { exact: true })).toBeVisible();
    await button(page, "停止执行").click();
    await twice(page, async () => {
      await expect(page.locator("[data-system-notice]")).toHaveText("已停止。");
      await expect(answers(page)).toHaveText([half]);
      await expect(page.locator("[data-unfinished]")).toHaveText(["停在半截"]);
    });
    await capture(page, "stopped-halfway");
    await say(page, "先做第一章");
    await twice(page, async () => {
      await expect(answers(page)).toHaveText([half, /ack: 先做第一章/]);
      await expect(page.locator("[data-unfinished]")).toHaveCount(1);
    });
  });
}

test("写到一半插一句，前半截留在那句话上面，新的回答另起，两段不粘在一起", async ({ page }) => {
  await begin(page, "整理值班手册 [FAKE:HALF]");
  await expect(page.getByRole("main").getByText(half, { exact: true })).toBeVisible();
  await say(page, "加上附录。");
  await button(page.locator("[data-waiting]"), "插话").click();
  await twice(page, async () => {
    const feed = page.locator("[data-user-message], [data-turn-answer]");
    await expect(feed).toHaveText([/整理值班手册/, half, "加上附录。", "手册分四章。加上附录。"]);
    await expect(page.locator("[data-unfinished]")).toHaveCount(1);
  });
  await capture(page, "cut-in");
});

// The order in which the real Claude tells these things: it answers while a
// command runs in the background, and once that is done it looks at the output
// and answers again, or finds its account at the limit.
const claude = `#!${process.execPath}
if (process.argv[2] !== "-p") process.exit(0);
const line = (v) => console.log(JSON.stringify(v));
const nap = (ms) => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
const say = (text) => line({ type: "assistant", message: { content: [{ type: "text", text }] } });
const asked = process.argv.at(-1);
const run = (id, command, background) => {
  line({ type: "assistant", message: { content: [{ type: "tool_use", id, name: "Bash", input: { command, run_in_background: !!background } }] } });
  if (background) line({ type: "system", subtype: "task_started", task_id: "b1", tool_use_id: id, is_backgrounded: true, task_type: "local_bash" });
  line({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: id, is_error: false, content: "好" }] } });
};
const first = "手册改好了：第一章重写，第二章补了表。测试在后台跑。";
line({ type: "system", subtype: "init", session_id: "s1" });
if (asked.includes("先说一句")) say("我先改手册。");
run("t1", "sed -i s/a/b/ handbook.md");
run("t2", "make test", true);
say(first);
line({ type: "result", subtype: "success", is_error: false, result: first });
nap(1500);
line({ type: "system", subtype: "task_notification", task_id: "b1", tool_use_id: "t2", status: "completed" });
line({ type: "system", subtype: "init", session_id: "s1" });
if (asked.includes("再写一遍")) {
  say(first + "都过了。");
  line({ type: "result", subtype: "success", is_error: false, result: first + "都过了。" });
  process.exit(0);
}
say("看看测试的输出。");
run("t3", "cat test.log");
if (asked.includes("撞额度")) {
  line({ type: "assistant", error: "rate_limit", message: { content: [{ type: "text", text: "You have hit your limit" }] } });
  line({ type: "result", subtype: "success", is_error: true, api_error_status: 429, result: "You have hit your limit" });
  process.exit(1);
}
say("测试都过了。");
line({ type: "result", subtype: "success", is_error: false, result: "测试都过了。" });
`;

test.describe("先答一段，后台命令完了再看一眼，前面那段只有一遍", () => {
  test.use({ claude });
  const ask = async (page, text) => {
    await page.goto("/c");
    const tier = await page.request.put("/api/v1/tiers/workhorse", {
      headers: { "X-Alex-Web": "1", Origin: new URL(page.url()).origin },
      data: { candidates: [{ harness: "cc" }], is_default: true },
    });
    expect(tier.ok(), await tier.text()).toBeTruthy();
    await say(page, text);
    await expect(page).toHaveURL(/\/c\/[^/]+$/);
  };
  test("命令完了又从头写一遍，多了一句", async ({ page }) => {
    await ask(page, "整理手册，再写一遍");
    await expect(page.getByText("第一章重写").first()).toBeVisible();
    await expect(button(page, "停止执行")).toHaveCount(0);
    await twice(page, async () => {
      await expect(answers(page)).toHaveText(["手册改好了：第一章重写，第二章补了表。测试在后台跑。都过了。"]);
      expect((await page.locator("main").innerText()).split("第一章重写").length - 1).toBe(1);
    });
    await capture(page, "answered-twice");
  });
  for (const how of ["先说一句", "直接动手", "先说一句，撞额度", "直接动手，撞额度"]) {
    test(how, async ({ page }) => {
      await ask(page, "整理手册，" + how);
      const words = page.locator("[data-turn-progress], [data-turn-answer]");
      await expect(words.filter({ hasText: "第一章重写" })).toHaveCount(1);
      await expect(button(page, "停止执行")).toHaveCount(0);
      await twice(page, async () => {
        const proc = page.locator("[data-f=proc]").last();
        if (await proc.getAttribute("aria-expanded") === "false") await proc.click();
        await expect(page.locator("[data-turn-answer]")).toContainText(how.includes("撞额度") ? "第一章重写" : /第一章重写.*测试都过了。/s);
        await expect(page.getByText(/看看测试的输出。/)).toHaveCount(1);
        expect((await page.locator("main").innerText()).split("第一章重写").length - 1).toBe(1);
      });
      await capture(page, "answered-before-a-step");
    });
  }
});

// A long answer may be complete in the DOM but clipped on a phone. Use the
// actual line boxes and hit testing, then take the normal jump back to the end.
async function readOnPhone(page, phase) {
  await expect(page.locator('[id^="reply-"] [data-turn-answer]')).toContainText("TAIL_MARKER");
  const marker = (word, scroll = false) => answers(page).evaluate((answer, { word, scroll }) => {
    const pane = answer.closest("[data-talk]");
    const view = pane.getBoundingClientRect();
    const nodes = document.createTreeWalker(answer, NodeFilter.SHOW_TEXT);
    for (let node = nodes.nextNode(); node; node = nodes.nextNode()) {
      const i = word === "TAIL_MARKER" ? node.data.lastIndexOf(word) : node.data.indexOf(word);
      if (i < 0) continue;
      const line = document.createRange();
      line.setStart(node, i);
      line.setEnd(node, i + word.length);
      const b = line.getBoundingClientRect();
      if (scroll) pane.scrollTop += (b.top + b.bottom - view.top - view.bottom) / 2;
      return b.width > 0 && b.left >= view.left && b.right <= view.right &&
        b.top >= view.top && b.bottom <= view.bottom &&
        answer.contains(document.elementFromPoint(b.left + b.width / 2, b.top + b.height / 2));
    }
    return false;
  }, { word, scroll });
  await expect.poll(() => marker("TAIL_MARKER"), { message: phase + " · 已读到末尾" }).toBe(true);
  for (const word of ["NOISE_BLOCK", "HEAD_MARKER"]) {
    await marker(word, true);
    await expect.poll(() => marker(word), { message: phase + " · " + word }).toBe(true);
    await capture(page, phase + "-" + word);
  }
  const jump = button(page, "滚动到最新消息");
  await jump.tap();
  await expect(jump).toHaveCount(0);
  await expect.poll(() => marker("TAIL_MARKER"), { message: phase + " · 回到最新" }).toBe(true);
  await capture(page, phase + "-tail");
}

test("长回答写完后和刷新后都是全文，不挖掉中间", async ({ page, isMobile }) => {
  await begin(page, "写长一点 [FAKE:OVERSIZE]");
  let phase = "finished";
  await twice(page, async () => {
    await expect(answers(page)).toContainText("TAIL_MARKER");
    expect((await answers(page).textContent()).split("NOISE_BLOCK").length - 1).toBe(4500);
    await expect(page.locator("main")).not.toContainText(/截断|truncated/);
    if (isMobile) await readOnPhone(page, phase);
    phase = "reloaded";
  });
});
