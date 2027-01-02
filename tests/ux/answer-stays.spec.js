import { test, expect, capture } from "./fixture.js";
import { copies } from "./home.js";

// Writes like the real one: a few words at a time. What comes after the text is
// named in the sentence it was given.
const claude = `#!${process.execPath}
if (process.argv.includes("--version")) process.exit(0);
const line = (v) => console.log(JSON.stringify(v));
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const words = process.argv.at(-1);
(async () => {
  line({ type: "system", subtype: "init", session_id: "native" });
  const asked = async (attempt) => {
    line({ type: "system", subtype: "api_retry", attempt, max_retries: 10, retry_delay_ms: 2000, error_status: 529, error: "overloaded" });
    await sleep(words.includes("[LONG]") ? 8000 : 2500);
  };
  if (words.includes("[BUSY]")) {
    for (const n of [1, 2]) await asked(n);
    line({ type: "stream_event", event: { type: "message_start", message: { model: "claude" } } });
    line({ type: "stream_event", event: { type: "content_block_start", content_block: { type: "thinking" } } });
    await sleep(3000); // thinks before it says anything
  }
  let text = "";
  for (let i = 1; i <= (words.includes("[SHORT]") ? 8 : 40); i++) {
    const more = "第" + i + "句说到这里。" + (i % 5 ? "" : "\\n\\n");
    text += more;
    line({ type: "stream_event", event: { type: "content_block_delta", delta: { type: "text_delta", text: more } } });
    await sleep(40);
  }
  if (words.includes("[PAUSE]")) await sleep(4000);
  if (words.includes("[BUSY]")) {
    await sleep(1500); // what the page shows meanwhile can be seen on a busy machine too
    await asked(1);
  }
  if (words.includes("[BROKEN]")) return line({ type: "result", is_error: true, api_error_status: 503, result: "503 upstream unavailable" });
  if (words.includes("[LIMIT]")) return line({ type: "result", is_error: true, api_error_status: 429, result: "429 rate_limit" });
  line({ type: "assistant", message: { content: [{ type: "text", text }] } });
  line({ type: "result", is_error: false, result: text, usage: { input_tokens: 1, output_tokens: 1 } });
})();
`;
test.use({ claude, trace: "off" });

const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const button = (page, name) => page.getByRole("button", { name, exact: true });
const say = async (page, text) => {
  await box(page).fill(text);
  await button(page, "发送消息").click();
};
/** 正在做的那一行现在写着什么，多久了写在它后面。 */
const busy = (page) => page.locator("[data-live-activity-header]");
const clock = (page) => page.locator("[data-live-activity] .hm-clock");
const written = (page, words) => expect(page.locator("[data-turn-answer]").last()).toContainText(words, { timeout: 15000 });

// Everything Alex has said in the conversation, looked at in every frame.
const watch = (page) => page.evaluate(() => {
  window.frames_ = [];
  const look = () => {
    const said = [...document.querySelectorAll("[data-turn-progress],[data-turn-answer]")].map((e) => e.textContent).join("").replace(/\s/g, "");
    const last = window.frames_.at(-1);
    const notice = !!document.querySelector("[data-system-notice],[data-stopped]");
    const cut = [...document.querySelectorAll("[data-trace-disclosure]")].some((e) => e.textContent.includes("已中断"));
    if (!last || last.said !== said || last.notice !== notice || last.cut !== cut)
      window.frames_.push({ at: Math.round(performance.now()), said, notice, cut });
    requestAnimationFrame(look);
  };
  look();
});
const frames = async (page) => {
  const all = await page.evaluate(() => window.frames_);
  await test.info().attach("frames.json", { body: JSON.stringify(all.map((f) => ({ ...f, said: f.said.length })), null, 1), contentType: "application/json" });
  return all;
};
// Each frame goes on from the one before: nothing gone, nothing back to an older half, nothing twice.
const shrunk = (all) => all.flatMap((f, i) => (i && !f.said.startsWith(all[i - 1].said) ? [`${f.at}ms：${all[i - 1].said.length} 字变成 ${f.said.length} 字`] : []));

// The conversation takes a moment to read, as it does on a busy machine or over the domain.
const slowly = (page, ms) => page.route("**/api/v1/threads/thr_*", async (route) => {
  await new Promise((r) => setTimeout(r, ms));
  await route.continue().catch(() => {});
});

async function open(page, candidates = [{ harness: "cc" }]) {
  await page.goto("/");
  const tier = await page.request.put("/api/v1/tiers/workhorse", {
    headers: { "X-Alex-Web": "1", Origin: new URL(page.url()).origin }, data: { candidates, is_default: true },
  });
  expect(tier.ok(), await tier.text()).toBeTruthy();
  await page.goto("/c");
  await slowly(page, 300);
  await watch(page);
}

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`写完那一刻，整段回答一直在，不消失也不出现两份 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await open(page);
      await say(page, "讲一段");
      await written(page, "第40句");
      await expect(copies(page)).toHaveCount(1);
      await page.waitForTimeout(600);
      expect(shrunk(await frames(page))).toEqual([]);
      await capture(page, "done");
    });
  });
}

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`模型没有回应时写明在重试、第几次、多久了，出字就收起 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await open(page);
      await say(page, "讲一段短的 [SHORT] [BUSY]");
      const now = busy(page);
      await expect(now).toHaveText("模型没有回应，正在重试（第 1 次）", { timeout: 15000 });
      await expect(clock(page)).toHaveText(/^0:\d\d$/);
      await expect(now).toHaveText("模型没有回应，正在重试（第 2 次）", { timeout: 5000 });
      await expect(clock(page)).toHaveText(/^0:\d\d$/);
      await capture(page, "asked-again");
      expect(await now.evaluate((e) => e.scrollWidth <= e.clientWidth), "一行放得下").toBe(true);
      await expect(now, "接上了，先想一会儿").toHaveText("思考中", { timeout: 5000 });
      await expect(clock(page)).toHaveText(/^0:\d\d$/);
      await written(page, "第1句");
      await expect(now).toHaveText(/^正在写/);
      await expect(now).toHaveText(/^模型没有回应，正在重试（第 1 次）/, { timeout: 5000 });
      await written(page, "第8句");
      await expect(copies(page)).toHaveCount(1, { timeout: 10000 });
      await expect(now).toHaveCount(0);
      await expect(page.locator("[data-system-notice]")).toHaveCount(0);
      expect(shrunk(await frames(page))).toEqual([]);
    });
  });
}

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`重试的时候刷新页面，还是写着第几次重试，接上以后才收起 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await open(page);
      await say(page, "讲一段短的 [SHORT] [BUSY] [LONG]");
      const now = page.locator("[data-live-activity-header]");
      await expect(now).toHaveText(/^模型没有回应，正在重试（第 1 次）/, { timeout: 15000 });
      await page.addInitScript(() => {
        window.lines_ = [];
        const look = () => {
          const line = document.querySelector("[data-live-activity-header]")?.textContent.replace(/ · .*/, "");
          if (line && line !== window.lines_.at(-1)) window.lines_.push(line);
          requestAnimationFrame(look);
        };
        look();
      });
      await page.reload();
      await expect(now).toHaveText(/^模型没有回应，正在重试（第 [12] 次）/, { timeout: 15000 });
      await capture(page, "asked-again-reloaded");
      await expect(now).toHaveText(/^思考中/, { timeout: 20000 });
      const lines = await page.evaluate(() => window.lines_);
      expect(lines[0], lines.join(" → ")).toContain("正在重试");
    });
  });
}

test("写到一半又说了一句，写完时不退回说那句话时的半截，接着做的下一轮也不把它挤掉", async ({ page }) => {
  await open(page);
  await say(page, "讲一段 [PAUSE]"); // time enough to say something in between
  await written(page, "第8句");
  await say(page, "再讲一段短的 [SHORT]");
  await expect(page.locator("[data-waiting]")).toHaveCount(1);
  await expect(page.locator("[data-waiting]")).toHaveCount(0, { timeout: 15000 });
  // What was being written is in two parts when the sentence came in the middle of it, and in one when it came late.
  const answers = page.locator("[data-turn-answer]");
  await expect(answers.last()).toHaveText(/^第1句.*第8句说到这里。$/s, { timeout: 15000 });
  await expect.poll(async () => await copies(page).count() - await answers.count(), { timeout: 15000 }).toBe(0);
  await page.waitForTimeout(600);
  expect(shrunk(await frames(page))).toEqual([]);
});

for (const [how, words] of [["点了停止", "讲一段 [PAUSE]"], ["中途出错", "讲一段短的 [SHORT] [BROKEN]"]]) {
  test(how + "，写出来的字留到写明结果为止，不先变空、不退回半截", async ({ page }) => {
    await open(page);
    await say(page, words);
    await written(page, "第6句");
    if (how === "点了停止") await button(page, "停止执行").click();
    await expect(page.locator("[data-system-notice],[data-stopped]")).toHaveCount(1, { timeout: 15000 });
    await page.waitForTimeout(600);
    const all = await frames(page);
    const told = all.findIndex((f) => f.notice);
    expect(told).toBeGreaterThan(-1);
    expect(shrunk(all), "写出来的字一个都不少").toEqual([]);
    // Whatever is kept of it is settled in one go, too.
    expect(new Set(all.slice(told).map((f) => f.said)).size).toBe(1);
  });
}

test("额度用完由别家接手，先前的半截收起以后不再冒出来", async ({ page }) => {
  await open(page, [{ harness: "cc" }, { harness: "fake" }]);
  await say(page, "讲一段短的 [SHORT] [LIMIT] [FAKE:STREAM]");
  await expect(page.locator("[data-turn-answer]").last()).toHaveText("检查完成，可以继续。", { timeout: 20000 });
  await expect(copies(page)).toHaveCount(1);
  await page.waitForTimeout(600);
  const all = await frames(page);
  const next = all.findIndex((f) => f.said.includes("我先检查"));
  const before = all.slice(0, next);
  expect(next).toBeGreaterThan(0);
  const gone = before.findIndex((f, i) => i && !f.said && before[i - 1].said);
  expect(shrunk(before.slice(0, gone < 0 ? next : gone))).toEqual([]);
  if (gone > 0) expect(before.slice(gone).some((f) => f.said)).toBe(false);
  expect(shrunk(all.slice(next))).toEqual([]);
});

test("它当场听到你插的话，先答一句，前后的字都不倒退，在跑的命令也不写成已中断", async ({ page }) => {
  await open(page, [{ harness: "fake" }]);
  await say(page, "看看项目 [FAKE:STREAM]");
  await expect(page.locator("[data-trace-disclosure]").first()).toContainText("正在运行");
  await say(page, "顺便看看测试");
  await button(page.locator("[data-waiting]"), "插话").click();
  await expect(page.getByText("检查完成，可以继续。")).toBeVisible({ timeout: 15000 });
  await expect(page.locator("[data-live-activity]")).toHaveCount(0);
  await page.waitForTimeout(600);
  const all = await frames(page);
  expect(all.filter((f) => f.cut)).toEqual([]);
  // 途中的说明跟着过程一起收，只在做完以后收一次；回答一直在。
  for (const [words, folds] of [["我先检查项目目录。", true], ["STEER_APPLIED:顺便看看测试", false], ["目录已核对。接下来跑测试。", true], ["检查完成，可以继续。", false]]) {
    const from = all.findIndex((f) => f.said.includes(words));
    expect(from, words).toBeGreaterThan(-1);
    const gone = all.slice(from).findIndex((f) => !f.said.includes(words));
    if (!folds) expect(gone, words + " 出现以后又不见了").toBe(-1);
    else if (gone > 0) expect(all.slice(from + gone).filter((f) => f.said.includes(words)), words + " 收起以后又冒出来").toEqual([]);
  }
});

test("字停住了还没完，末尾一直写着在做什么、多久了，写完就收起", async ({ page }) => {
  await open(page);
  await say(page, "讲一段短的 [SHORT] [PAUSE]");
  await written(page, "第8句");
  await expect(busy(page)).toHaveText("正在写");
  await expect(clock(page)).toHaveText("0:02", { timeout: 5000 });
  await expect(clock(page)).toHaveText("0:03", { timeout: 3000 });
  await expect(busy(page)).toHaveText("正在写");
  await capture(page, "still-at-it");
  await expect(copies(page)).toHaveCount(1, { timeout: 10000 });
  await expect(busy(page)).toHaveCount(0);
  expect(shrunk(await frames(page))).toEqual([]);
});

test.describe("两轮的回答开头一样", () => {
  test.use({ entry: "domain" });
  test("第二轮已开写，迟到的上一轮完成事件不重复显示旧回答", async ({ page }) => {
    test.setTimeout(45_000);
    // Hold the ordered stream just as the first answer lands. Let the normal
    // HTTP refresh see that answer, the next question and its partial reply.
    await page.addInitScript(() => {
      const listen = EventSource.prototype.addEventListener;
      const delayed = [];
      let hold = false, released = false;
      window.deliverAnswer = () => {
        released = true;
        delayed.splice(0).forEach((forward) => forward());
      };
      EventSource.prototype.addEventListener = function (name, fn, opts) {
        if (!["assistant.message", "session.completed", "assistant.delta", "session.started"].includes(name))
          return listen.call(this, name, fn, opts);
        return listen.call(this, name, (event) => {
          if (name === "assistant.message") hold = true;
          if (!hold || released) return fn.call(this, event);
          delayed.push(() => fn.call(this, event));
          if (name === "assistant.delta" && JSON.parse(event.data).text?.includes("第8句")) {
            this.dispatchEvent(new MessageEvent("thread.updated", { data: event.data }));
          }
        }, opts);
      };
    });
    await open(page);
    await say(page, "讲一段 [PAUSE]");
    await written(page, "第8句");
    await say(page, "再讲一段短的 [SHORT] [PAUSE]");
    await expect(page.locator("[data-waiting]")).toHaveCount(1);
    await expect(copies(page)).toHaveCount(1, { timeout: 15_000 });
    await expect(page.locator("[data-user-message]")).toHaveCount(2);
    // 第二句说出时第一段回答正写到一半，它按时间分在前后两处；两轮拼起来一句不多、一句不少。
    const sentences = (n) => Array.from({ length: n }, (_, i) => `第${i + 1}句说到这里。`).join("");
    const said = () => page.locator("[data-turn-answer]").allTextContents().then((all) => all.join("").replace(/\s/g, ""));
    await expect.poll(said).toBe(sentences(40) + sentences(8));
    await capture(page, "before-stream-catches-up");
    await page.evaluate(() => window.deliverAnswer());
    await expect(copies(page)).toHaveCount(2, { timeout: 15_000 });
    await page.waitForTimeout(600);
    expect(await said()).toBe(sentences(40) + sentences(8));
    expect(shrunk(await frames(page))).toEqual([]);
  });
});
