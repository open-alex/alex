import { test, expect, capture, wear } from "./fixture.js";
import { copies } from "./home.js";

// Writes what stands between ⟦ and ⟧ a few letters at a time, and stops for a while at every ◆.
const claude = `#!${process.execPath}
if (process.argv.includes("--version")) process.exit(0);
const line = (v) => console.log(JSON.stringify(v));
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const say = process.argv.at(-1).split("⟦").at(-1).split("⟧")[0];
(async () => {
  line({ type: "system", subtype: "init", session_id: "native" });
  let text = "";
  for (const part of say.split("◆")) {
    if (text) await sleep(1500);
    for (const more of part.match(/[^]{1,6}/g)) {
      text += more;
      line({ type: "stream_event", event: { type: "content_block_delta", delta: { type: "text_delta", text: more } } });
      await sleep(15);
    }
  }
  line({ type: "assistant", message: { content: [{ type: "text", text }] } });
  line({ type: "result", is_error: false, result: text, usage: { input_tokens: 1, output_tokens: 1 } });
})();
`;
test.use({ trace: "off" });

const flow = `flowchart TD
  A[打开对话页] --> B{连得上吗?}
  B -->|连得上| C[读取最近的消息]
  B -->|连不上| D[顶部写明，自己重连]
  D -.-> B`;
const sequence = `sequenceDiagram
  participant 我
  participant Alex
  participant 设备
  我->>Alex: 把周报标题改短
  Alex->>设备: 派发这一轮
  设备-->>Alex: 改好了`;
const wide = `flowchart LR
  A[页面] --> B[接口] --> C[排队] --> D[设备] --> E[执行器] --> F[写回] --> G[页面显示]`;
const fence = (code) => "```mermaid\n" + code + "\n```";
const lines = (n, from = 1) => Array.from({ length: n }, (_, i) => `第 ${i + from} 段：这里是一段普通的话。`).join("\n\n");

const button = (page, name) => page.getByRole("button", { name, exact: true });
const answer = (page) => page.locator("[data-turn-answer]").last();
const picture = (page) => answer(page).locator("[data-diagram] figure img");
// What is written in a drawing.
const words = (img) => img.evaluate((e) => new DOMParser().parseFromString(decodeURIComponent(e.src.split(",").slice(1).join(",")), "image/svg+xml").documentElement.textContent);
const fits = (e) => e.scrollWidth <= e.clientWidth && e.scrollHeight <= e.clientHeight;
const loaded = (img) => expect.poll(() => img.evaluate((e) => e.complete && e.naturalWidth > 0)).toBe(true);
async function say(page, text) {
  await page.locator("main .composer-editor [role=textbox]:visible").fill(text);
  await button(page, "发送消息").click();
}
async function told(page, text, end) {
  await page.goto("/c");
  await say(page, "照着说：\n\n" + text + "\n\n" + end);
  await expect(answer(page)).toContainText(end);
  await expect(copies(page)).toHaveCount(1);
}
const scroller = (page) => answer(page).evaluateHandle((e) => {
  while (!/auto|scroll/.test(getComputedStyle(e).overflowY)) e = e.parentElement;
  return e;
});
const fromEnd = async (page) => (await scroller(page)).evaluate((e) => Math.round(e.scrollHeight - e.scrollTop - e.clientHeight));

// The part that draws is only fetched when the first diagram shows up. This holds it back until told.
async function holdDrawing(page) {
  let go;
  const wait = new Promise((r) => { go = r; });
  await page.route("**/assets/*.js", async (route) => {
    if (await page.evaluate(() => !!document.querySelector("#root")?.childElementCount).catch(() => false)) await wait;
    await route.fallback();
  });
  return go;
}

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry, permissions: ["clipboard-read", "clipboard-write"] });

    test(`流程图和时序图都画出来，用到时才加载；能看源码、复制、放大，宽图横着滚 ${entry} ${width}`, async ({ page }) => {
      const scripts = [];
      page.on("request", (r) => r.url().includes("/assets/") && r.url().endsWith(".js") && scripts.push(r.url()));
      await page.setViewportSize({ width, height: 900 });
      await page.goto("/c");
      await expect(button(page, "发送消息")).toBeVisible();
      // The library names itself in what it draws.
      const library = async (all) => (await Promise.all(all.map(async (url) => (await (await page.request.get(url)).text()).includes("data-mermaid-version")))).some(Boolean);
      expect(await library(scripts), "首屏加载的脚本里没有画图的部分").toBe(false);
      await say(page, "照着说：\n\n" + [flow, sequence, wide].map(fence).join("\n\n") + "\n\n三张都在上面");
      await expect(answer(page)).toContainText("三张都在上面");
      await expect(picture(page)).toHaveCount(3);
      expect(await library(scripts), "要画了才加载").toBe(true);
      expect(await words(picture(page).nth(0))).toMatch(/打开对话页.*顶部写明，自己重连/);
      expect(await words(picture(page).nth(1))).toContain("把周报标题改短");
      for (const i of [0, 1, 2]) await loaded(picture(page).nth(i));
      await expect(answer(page)).not.toContainText("flowchart");
      const [open, all] = await answer(page).locator("[data-diagram] .ui-codec__scroll").first().evaluate((e) => [e.clientHeight, e.scrollHeight]);
      // Made as narrow as a phone, this one is lower than that.
      if (width >= 768) expect(all, "比折起来的代码高").toBeGreaterThan(400);
      expect(open, "图不折叠").toBe(all);

      // As wide as it is drawn: never squeezed into letters nobody can read, never wider than the page.
      // A phone shows all of each at once, for a corner tells nothing, and a tap makes it large.
      const box = answer(page).locator("[data-diagram]").nth(2);
      const [seen, whole] = await box.locator(".ui-codec__scroll").evaluate((e) => [e.clientWidth, e.scrollWidth]);
      expect(seen).toBeLessThan(width);
      if (width < 768) {
        for (const i of [0, 1, 2]) {
          const frame = answer(page).locator("[data-diagram] .ui-codec__scroll").nth(i);
          expect(await frame.evaluate((e) => e.scrollWidth - e.clientWidth), "不用左右拖").toBe(0);
          const [image, around] = [await picture(page).nth(i).boundingBox(), await frame.boundingBox()];
          expect(image.x >= around.x && image.x + image.width <= around.x + around.width, "整张都在框里").toBe(true);
          // Drawn w wide and h high, without the space around it.
          const [w, h, high] = await picture(page).nth(i).evaluate((e) => {
            const { width, height } = e.getBoundingClientRect(), space = 2 * parseFloat(getComputedStyle(e).paddingLeft);
            return [width - space, height - space, e.getAttribute("height") / e.getAttribute("width")];
          });
          expect(Math.abs(h / (w * high) - 1), `没有压扁：${w} × ${h}`).toBeLessThan(0.03);
        }
      } else {
        expect(whole).toBeGreaterThan(1000);
        await box.locator(".ui-codec__scroll").evaluate((e) => { e.scrollLeft = e.scrollWidth; });
        expect(await box.locator(".ui-codec__scroll").evaluate((e) => e.scrollLeft)).toBe(whole - seen);
      }
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
      await capture(page, "diagrams");

      const copied = () => page.evaluate(() => navigator.clipboard.readText());
      const first = answer(page).locator("[data-diagram]").first();
      await first.getByRole("button", { name: "复制", exact: true }).click();
      expect(await copied()).toBe(flow);
      await first.getByRole("button", { name: "看源码", exact: true }).click();
      await expect(first.locator("pre")).toContainText("A[打开对话页] --> B{连得上吗?}");
      await expect(first.locator("figure img")).toHaveCount(0);
      await first.getByRole("button", { name: "看图", exact: true }).click();
      await expect(first.locator("figure img")).toBeVisible();

      await box.locator("figure img").click();
      const dialog = page.getByRole("dialog");
      const large = dialog.getByRole("img");
      await expect(large).toBeVisible();
      await loaded(large);
      const view = dialog.locator("div:has(> img)");
      // All of it at once would be smaller than it is in the page.
      expect((await large.boundingBox()).width, "比页面里的大").toBeGreaterThan(whole);
      await view.evaluate((e) => { e.scrollLeft = e.scrollWidth; });
      expect(await view.evaluate((e) => e.scrollLeft), "横着滚").toBeGreaterThan(100);
      await expect(view).toBeInViewport({ ratio: 1 });
      await capture(page, "enlarged");
      await dialog.getByRole("button", { name: "看整张", exact: true }).click();
      expect(await view.evaluate(fits)).toBe(true);
      await dialog.getByRole("button", { name: "看细节", exact: true }).click();
      expect((await large.boundingBox()).width).toBeGreaterThan(whole);
      await page.keyboard.press("Escape");
      await expect(dialog).toHaveCount(0);
    });

    test(`写到一半先显示源码，写完整了才画，画好以后不再变回去 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/");
      const tier = await page.request.put("/api/v1/tiers/workhorse", {
        headers: { "X-Alex-Web": "1", Origin: new URL(page.url()).origin }, data: { candidates: [{ harness: "cc" }], is_default: true },
      });
      expect(tier.ok(), await tier.text()).toBeTruthy();
      await page.goto("/c");
      await page.evaluate(() => {
        window.states = [];
        const look = () => {
          const block = document.querySelector("[data-turn-answer] [data-diagram]");
          const now = block?.dataset.diagram ?? "nothing";
          if (window.states.at(-1) !== now) window.states.push(now);
        };
        look();
        new MutationObserver(look).observe(document.body, { subtree: true, childList: true, attributeFilter: ["data-diagram"] });
      });
      await say(page, `画一张 ⟦流程是这样：\n\n${"```mermaid"}\n${flow.replace("{连得上吗?}", "{连得◆上吗?}")}\n${"```"}\n\n${lines(30)}⟧`);
      await expect(answer(page).locator("[data-diagram] pre")).toContainText("B{连得");
      await expect(answer(page).locator("[data-diagram] pre")).not.toContainText("上吗?");
      await expect(picture(page)).toHaveCount(0);
      await capture(page, "half");
      await expect(picture(page)).toBeVisible({ timeout: 15000 });
      await expect(copies(page)).toHaveCount(1, { timeout: 15000 });
      await page.waitForTimeout(500);
      expect(await page.evaluate(() => window.states)).toEqual(["nothing", "code", "drawn"]);
      expect(await fromEnd(page), "一直跟着最新的一行").toBeLessThan(3);
    });

    for (const [where, path] of [["", "/c"], ["首页", "/"]]) test(`${where}画出来的那一刻后面的字一起到，页面还是跟着最新的一行 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      // 机器忙的时候，要写到页面上的字会排着队，正好和换成图的那一下一起出来。
      await page.addInitScript(() => {
        const post = MessagePort.prototype.postMessage;
        MessagePort.prototype.postMessage = function (...what) { setTimeout(() => post.apply(this, what), window.busy ?? 0); };
      });
      await page.goto("/");
      const tier = await page.request.put("/api/v1/tiers/workhorse", {
        headers: { "X-Alex-Web": "1", Origin: new URL(page.url()).origin }, data: { candidates: [{ harness: "cc" }], is_default: true },
      });
      expect(tier.ok(), await tier.text()).toBeTruthy();
      await page.goto(path);
      const draw = await holdDrawing(page);
      await page.locator("main .composer-editor [role=textbox]:visible").fill(`画一张 ⟦流程是这样：\n\n${"```mermaid"}\n${flow}\n${"```"}\n\n${lines(120)}⟧`);
      await button(page, where ? "发送" : "发送消息").click();
      await expect(answer(page)).toContainText("第 10 段");
      await page.evaluate(() => { window.busy = 1500; });
      await page.waitForTimeout(600);
      draw();
      await expect(picture(page)).toBeVisible();
      await page.evaluate(() => { window.busy = 0; });
      await expect(answer(page)).toContainText("第 120 段", { timeout: 15000 });
      await expect(where ? page.locator("[data-answer]") : copies(page)).toHaveCount(1, { timeout: 15000 });
      await expect.poll(() => fromEnd(page), "一直跟着最新的一行").toBeLessThan(3);
    });
    test.use({ claude });
  });
}

test("几张图读屏时分得清，图自己写了名字就用它；Mermaid 大写也画", async ({ page }) => {
  await told(page, [fence(sequence.replace("\n", "\n  accTitle: 改标题怎么走\n")).replace("mermaid", "Mermaid"), fence(sequence), fence(wide)].join("\n\n"), "三张都在上面");
  await expect(picture(page)).toHaveCount(3);
  const names = await picture(page).evaluateAll((all) => all.map((e) => e.alt));
  expect(names[0]).toBe("改标题怎么走");
  expect(names[1]).toMatch(/^时序图：.*Alex.*把周报标题改短/);
  expect(names[2]).toBe("流程图：页面 接口 排队 设备 执行器 写回 页面显示");
  await expect(answer(page).locator("[data-diagram]").first()).toContainText("改标题怎么走");
  await answer(page).getByRole("button", { name: "放大", exact: true }).first().click();
  const large = page.getByRole("dialog", { name: "改标题怎么走" }).getByRole("img", { name: "改标题怎么走" });
  await expect(large).toBeVisible();
  expect(await large.locator("..").evaluate(fits), "放得下就先看整张").toBe(true);
  expect((await large.boundingBox()).width).toBeGreaterThan((await picture(page).first().boundingBox()).width);
});

test("好几张很密的图一张一张画，中间页面照常动", async ({ page }) => {
  await page.addInitScript(() => {
    const seen = (window.seen = new Set());
    const look = () => { seen.add(document.querySelectorAll('[data-diagram="drawn"]').length); requestAnimationFrame(look); };
    look();
  });
  const many = (from, side) => Array.from({ length: 30 }, (_, i) => `${side}${from}x${i}`).join(" & ");
  await told(page, Array.from({ length: 6 }, (_, i) => fence(`flowchart TD\n  ${many(i, "a")} --> ${many(i, "b")}`)).join("\n\n"), "六张都在上面");
  await expect(picture(page)).toHaveCount(6, { timeout: 15000 });
  // Drawn in one go, there is only 0 and 6. A computer with much to do leaves out frames.
  expect(await page.evaluate(() => window.seen.size), "画到一半时页面动过几次").toBeGreaterThan(2);
});

test("语法不对就留着源码，一句话写明第几行、为什么", async ({ page }) => {
  await told(page, "```mermaid\nflowchart TD\n  A[开始 --> B{{{\n  ???\n```", "图在上面");
  const block = answer(page).locator("[data-diagram]");
  await expect(block).toContainText(/这张图画不出来，第 2 行有问题：Expected .*got `\{`/);
  await expect(block.locator("pre")).toContainText("A[开始 --> B{{{");
  await expect(answer(page).locator("img, svg[aria-roledescription]")).toHaveCount(0);
  await expect(page.locator("body")).not.toContainText(/syntax error/i);
  await capture(page, "invalid");
});

test("图里带的脚本不会跑，链接点不开，也不向外面要东西", async ({ page, context }) => {
  const away = [];
  page.on("request", (r) => r.url().includes("evil.example") && away.push(r.url()));
  page.on("dialog", (d) => { away.push("dialog " + d.message()); void d.dismiss(); });
  const bad = `%%{init: {"securityLevel": "loose", "theme": "dark", "flowchart": {"htmlLabels": true}}}%%
flowchart TD
  A["<script>window.bad = 1</script>第一步"] --> B["<img src='https://evil.example/a.png' onerror='window.bad = 1'>第二步"]
  B --> C[第三步]
  click A "javascript:window.bad = 1"
  click B "https://evil.example/b"
  click C call alert("bad")
  C --> D@{ img: "https://evil.example/c.png", label: "第四步", w: 60, h: 60 }`;
  await told(page, fence(bad), "图在上面");
  await expect(picture(page)).toBeVisible();
  await loaded(picture(page));
  expect(await words(picture(page))).toContain("第三步");
  const here = page.url();
  // One press on each of the four steps, which stand below each other.
  const { width, height } = await picture(page).boundingBox();
  for (const step of [0, 1, 2, 3]) {
    await picture(page).click({ position: { x: width / 2, y: ((step + 0.5) * height) / 4 } });
    const dialog = page.getByRole("dialog");
    await expect(dialog.getByRole("img")).toBeVisible();
    await dialog.getByRole("img").click();
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
  }
  await expect(answer(page).locator("[data-diagram]").locator("a, script, iframe, foreignObject")).toHaveCount(0);
  expect(await page.evaluate(() => window.bad)).toBeUndefined();
  expect(page.url()).toBe(here);
  expect(context.pages()).toHaveLength(1);
  expect(away).toEqual([]);
});

test("换成深色，图跟着换，图里写死的主题不作数，大小不变", async ({ page }) => {
  await told(page, fence(`%%{init: {"theme": "forest", "themeVariables": {"mainBkg": "#000000"}}}%%\n` + flow), "图在上面");
  await expect(picture(page)).toBeVisible();
  // How bright the darkest and the lightest spot of the drawing are, as shown.
  const range = async () => {
    await loaded(picture(page));
    return picture(page).evaluate((img) => {
      const at = Object.assign(document.createElement("canvas"), { width: img.width, height: img.height }).getContext("2d");
      at.drawImage(img, 0, 0, img.width, img.height);
      const { data } = at.getImageData(0, 0, img.width, img.height);
      const seen = [];
      for (let i = 0; i < data.length; i += 4) if (data[i + 3] > 250) seen.push((data[i] + data[i + 1] + data[i + 2]) / 3);
      seen.sort((a, b) => a - b);
      return [seen[0], seen[Math.floor(seen.length / 2)], seen.at(-1)].map(Math.round);
    });
  };
  const size = await picture(page).boundingBox();
  const [ink, card] = await range();
  expect(ink, "浅色界面里字是深的").toBeLessThan(60);
  expect(card, "底是浅的").toBeGreaterThan(200);
  await wear(page, "深色");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  // Sooner than the page draws itself anew for another reason.
  await expect.poll(async () => (await range())[1], { message: "深色界面里底是深的", timeout: 2000 }).toBeLessThan(60);
  expect((await range())[2], "字是浅的").toBeGreaterThan(200);
  expect(await picture(page).boundingBox()).toEqual(size);
  await capture(page, "dark");
});

const coloured = `sequenceDiagram
  box rgb(240, 248, 255) 前台
  participant 我
  participant 页面
  end
  box rgb(20, 20, 30) 后台
  participant Alex
  end
  我->>页面: 写一句话
  rect rgb(240, 248, 255)
  页面->>Alex: 交给它
  rect rgb(255, 230, 150)
  Alex-->>页面: 收到了
  end
  end
  rect rgb(0, 0, 60)
  Alex-->>页面: 办好了
  end`;
// How far a word stands out from what is behind it, as the picture shows it.
const contrast = async (img, word) => {
  await loaded(img);
  return img.evaluate((img, word) => {
    const svg = new DOMParser().parseFromString(decodeURIComponent(img.src.split(",").slice(1).join(",")), "image/svg+xml").documentElement;
    const label = [...svg.querySelectorAll("text")].find((e) => e.textContent === word);
    const [left, top, width] = svg.getAttribute("viewBox").split(" ").map(Number);
    const scale = (3 * img.width) / width;
    const at = Object.assign(document.createElement("canvas"), { width: 3 * img.width, height: 3 * img.height }).getContext("2d");
    at.fillStyle = getComputedStyle(document.documentElement).getPropertyValue("--card");
    at.fillRect(0, 0, 3 * img.width, 3 * img.height);
    at.drawImage(img, 0, 0, 3 * img.width, 3 * img.height);
    const { data } = at.getImageData((label.getAttribute("x") - left - 12) * scale, (label.getAttribute("y") - top - 10) * scale, 24 * scale, 12 * scale);
    const light = (i) => [0.2126, 0.7152, 0.0722].reduce((sum, part, k) => {
      const c = data[i + k] / 255;
      return sum + part * (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4);
    }, 0);
    const all = Array.from({ length: data.length / 4 }, (_, i) => light(4 * i));
    const often = new Map();
    for (const l of all) often.set(l, (often.get(l) ?? 0) + 1);
    const [behind] = [...often].sort((a, b) => b[1] - a[1])[0];
    return Math.max(...all.map((l) => (Math.max(l, behind) + 0.05) / (Math.min(l, behind) + 0.05)));
  }, word);
};

for (const [entry, theme] of [["local", "light"], ["domain", "dark"]]) {
  test.describe(() => {
    test.use({ entry });

    test(`时序图里自己配了底色的地方，字也看得清 ${entry} ${theme}`, async ({ page }) => {
      await page.addInitScript((theme) => localStorage.setItem("alex-theme", theme), theme);
      await told(page, fence(coloured), "图在上面");
      await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
      await expect(picture(page)).toBeVisible();
      await capture(page, "coloured-" + theme);
      const seen = {};
      for (const word of ["前台", "后台", "写一句话", "交给它", "收到了", "办好了"]) seen[word] = Math.round(10 * (await contrast(picture(page), word))) / 10;
      console.log(theme, JSON.stringify(seen));
      for (const word in seen) expect(seen[word], word + " 和它的底色的对比度").toBeGreaterThan(4.5);
    });
  });
}

const tall = fence(flow + "\n  C --> E[(存下来)] --> F[回到页面] --> G[结束]");

// Opens the conversation anew and holds the drawing back while the reader looks for a line. How far that line then moves.
async function moved(page, reading, { helps = true, where }) {
  await page.unrouteAll();
  const go = await holdDrawing(page);
  await page.reload();
  if (!helps) await page.addStyleTag({ content: "* { overflow-anchor: none !important }" });
  const block = answer(page).locator("[data-diagram]");
  await expect(block.locator("pre")).toBeVisible();
  const line = answer(page).getByText(reading);
  if (where) {
    // 先是他自己往上翻，页面才知道他在看别处。
    await answer(page).hover();
    await page.mouse.wheel(0, -200);
    await expect.poll(() => fromEnd(page)).toBeGreaterThan(150);
    await line.evaluate((e, block) => e.scrollIntoView({ block }), where);
  }
  const height = async () => (await block.boundingBox()).height;
  const [before, code] = [(await line.boundingBox()).y, await height()];
  go();
  await expect(block).toHaveAttribute("data-diagram", "drawn");
  expect((await height()) - code, "图比源码高，不扶就看得出来").toBeGreaterThan(100);
  await page.waitForTimeout(200);
  return Math.abs((await line.boundingBox()).y - before);
}

// Safari does not keep the place by itself when something above it grows.
for (const helps of [true, false]) {
  test(`正在读的那一行不被画好的图顶走 ${helps ? "浏览器自己会扶" : "浏览器不扶"}`, async ({ page }) => {
    await told(page, lines(12) + "\n\n" + tall + "\n\n" + lines(40, 21), "写完了");
    expect(await moved(page, "第 26 段", { helps, where: "start" }), "读着图下面的话").toBeLessThan(2);
    expect(await fromEnd(page), "不是停在最后").toBeGreaterThan(100);
    expect(await moved(page, "第 11 段", { helps, where: "start" }), "读着图上面的话").toBeLessThan(2);
  });
}

test("停在最后的，图画好以后还停在最后", async ({ page }) => {
  await told(page, lines(30) + "\n\n" + tall, "写完了");
  expect(await moved(page, "写完了", {})).toBeLessThan(2);
  expect(await fromEnd(page)).toBeLessThan(3);
});

test("画图的部分没加载到，源码还在，写明刷新再试，刷新后画出来", async ({ page }) => {
  await told(page, "先不画。", "好了");
  await page.route("**/assets/*.js", (route) => route.abort());
  await say(page, "照着说：\n\n" + fence(flow));
  await expect(answer(page).locator("[data-diagram]")).toContainText("这张图这次没有画出来，刷新页面会再试。");
  await expect(answer(page).locator("[data-diagram] pre")).toContainText("A[打开对话页]");
  await page.unrouteAll();
  await page.reload();
  await expect(picture(page)).toBeVisible();
});
