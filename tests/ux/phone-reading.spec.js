import { laptop } from "./device.js";
import { test, expect } from "./fixture.js";

// 手机上看着 Alex 写长回答：新起一段不卡，插一句话、写完收尾，正看着的字不跳、不晃、不消失。
test.use({ here: false, entry: "domain", viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
test.describe.configure({ mode: "parallel" });

const headers = { "X-Alex-Web": "1" };
const para = (n) => `第${n}段开头。` + "这一段讲值班时怎么看告警、先查哪几项、查完以后写到哪里，交接时要留下什么话。".repeat(2) + `第${n}段写完。\n\n`;
const LAST = 11;

/** 一条说过一轮的对话，正在写长的一份，写到第 11 段。desk 是总台的主会话，在首页看。 */
async function writing(page, request, site, { desk, steps }) {
  if (desk) expect((await request.put("/api/v1/desk", { headers, data: { on: true } })).ok()).toBeTruthy();
  const device = await laptop(request, site, { desk });
  const ask = async (prompt, thread_id) => {
    const sent = await request.post(desk ? "/api/v1/intake/send" : "/api/v1/chat/send", { headers, data: desk ? { prompt } : { prompt, harness: "fake", thread_id } });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    return (await sent.json()).thread_id;
  };
  const first = device.turn(), id = await ask("整理值班手册"), one = await first;
  if (desk) await one.settles();
  one.ends("以前的回答。" + "这里写过一段旧的说明。".repeat(30));
  await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id, { headers })).json()).thread.Status).toBe("completed");
  const next = device.turn();
  expect(await ask("接着写长的一份", id)).toBe(id);
  const turn = await next;
  await page.goto(desk ? "/" : "/c/" + id);
  await expect(page.locator("main [data-writing]")).toBeVisible();
  if (steps) for (const it of ["a1", "a2"]) { turn.uses(it, "echo " + it); turn.used(it, "echo " + it, "ok"); }
  const text = Array.from({ length: LAST }, (_, i) => para(i + 1)).join("");
  for (const bit of text.match(/[^]{1,60}/gu)) { turn.writes(bit); await page.waitForTimeout(15); }
  await expect(page.locator("main p").filter({ hasText: `第${LAST}段写完` })).toBeInViewport();
  return { device, turn, text, ask };
}

/** 每画一帧记一次：第 11 段、插的那句话在屏幕上哪儿。 */
const film = (page) => page.evaluate((start) => {
  const pane = document.querySelector("[data-talk], [data-timeline]");
  window.film = [];
  const look = () => {
    const from = pane.getBoundingClientRect().top, top = (el) => el && el.getBoundingClientRect().top - from;
    window.film.push({
      words: [...pane.querySelectorAll("p")].filter((el) => el.textContent.startsWith(start)).map(top),
      said: top([...pane.querySelectorAll("[data-user-message]")].find((el) => el.textContent.includes("插一句话"))),
    });
    requestAnimationFrame(look);
  };
  look();
}, `第${LAST}段开头`);

/** 这一路上，那一段每一帧都在、只有一份；没有哪一帧跳过一大截；走到了就不往回晃。 */
async function smooth(page) {
  // 停住才算完：半秒里没再动。
  await page.waitForFunction(() => {
    const last = window.film.slice(-30).map((it) => it.words[0]);
    return window.film.length > 60 && last.every((at) => Math.abs(at - last[0]) < 1);
  });
  const frames = await page.evaluate(() => window.film), at = frames.map((it) => it.words[0]);
  expect(frames.filter((it) => it.words.length !== 1).length, "正看着的那一段少了或多了的帧数").toBe(0);
  const moves = at.slice(1).map((it, i) => it - at[i]), all = at[0] - at.at(-1);
  return { frames, all, most: Math.max(0, ...moves.map((it) => -it)), back: at.at(-1) - Math.min(...at) };
}

for (const desk of [false, true]) for (const steps of [false, true])
test(`插一句话，正看着的那一段滑到位，不跳也不消失：${desk ? "首页的主会话" : "对话页"}${steps ? "，用过步骤" : ""}`, async ({ page, request, site }) => {
  const { device } = await writing(page, request, site, { desk, steps });
  try {
    await page.locator("main .composer-editor [role=textbox]:visible").fill("插一句话");
    await page.waitForTimeout(1200);
    await film(page);
    await page.getByRole("button", { name: desk ? "发送" : "发送消息", exact: true }).tap();
    await expect(page.locator("main [data-user-message]").filter({ hasText: "插一句话" })).toBeInViewport();
    const { frames, all, most, back } = await smooth(page);
    expect(all, "给这句话让出了地方").toBeGreaterThan(80);
    expect(most, "一帧里最多走了多远").toBeLessThan(all * 0.55);
    expect(back, "走过头又退回来").toBeLessThan(8); // 机器忙时，输入框收完比滑到位晚一两帧
    // 气泡一冒出来就在它最后的位置：离上面那一段多远，从头到尾不变。
    const apart = frames.filter((it) => it.said !== undefined).map((it) => it.said - it.words[0]);
    expect(Math.max(...apart) - Math.min(...apart)).toBeLessThan(3);
  } finally { device.leave(); }
});

for (const desk of [false, true])
test(`写完收尾，正文不往上移：${desk ? "首页的主会话" : "对话页"}`, async ({ page, request, site }) => {
  const { device, turn, text } = await writing(page, request, site, { desk });
  try {
    if (desk) await turn.settles();
    await page.waitForTimeout(1200);
    await film(page);
    turn.ends(text.trim());
    await expect(page.locator("main [data-line^=msg_] [data-turn-answer]").filter({ hasText: `第${LAST}段写完` })).toHaveCount(1);
    expect((await smooth(page)).all).toBeLessThan(5);
  } finally { device.leave(); }
});

test("写完以后下面又多出一件，正文滑上去，不是跳上去", async ({ page, request, site }) => {
  const { device, turn, text, ask } = await writing(page, request, site, { desk: true });
  try {
    await page.waitForTimeout(1200);
    await film(page);
    await turn.settles();
    turn.ends(text.trim());
    await expect(page.locator("main [data-line^=msg_] [data-turn-answer]").filter({ hasText: `第${LAST}段写完` })).toHaveCount(1);
    await ask("另外看一件"); // 在别处说的，这一页没有动手
    await expect(page.locator("main [data-user-message]").filter({ hasText: "另外看一件" })).toBeInViewport();
    const { all, most } = await smooth(page);
    expect(all).toBeGreaterThan(80);
    expect(most).toBeLessThan(all * 0.55);
  } finally { device.leave(); }
});

// 只数元素，不数毫秒：机器忙的时候毫秒说明不了什么。有一条规则曾让每个新段落都把整页八百多个元素重算一遍。
for (const desk of [false, true])
test(`新起一段只算新的那几行，不把整页的样式重算一遍：${desk ? "首页的主会话" : "对话页"}`, async ({ page, request, site }) => {
  const { device, turn } = await writing(page, request, site, { desk });
  try {
    await page.waitForTimeout(1200);
    const cdp = await page.context().newCDPSession(page), events = [];
    cdp.on("Tracing.dataCollected", ({ value }) => events.push(...value));
    await cdp.send("Tracing.start", { traceConfig: { includedCategories: ["devtools.timeline", "blink"] } });
    const nodes = await page.evaluate(() => document.querySelectorAll("*").length);
    for (let n = LAST + 1; n < LAST + 7; n++) { turn.writes(para(n)); await expect(page.locator("main p").filter({ hasText: `第${n}段写完` })).toBeVisible(); }
    const done = new Promise((ok) => cdp.once("Tracing.tracingComplete", ok));
    await cdp.send("Tracing.end");
    await done;
    const counts = events.filter((e) => e.name === "UpdateLayoutTree").map((e) => e.args?.elementCount ?? 0).sort((a, b) => b - a);
    expect(counts.length).toBeGreaterThan(5);
    // 页面十秒问一次状态，那一下可能整页画一次。六个新段落，第四多的就该是新段落自己的。
    expect(counts[3], `整页 ${nodes} 个元素`).toBeLessThan(nodes / 4);
  } finally { device.leave(); }
});
