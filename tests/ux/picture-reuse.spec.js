import { laptop } from "./device.js";
import { test, expect, capture } from "./fixture.js";

// 设备上的图：滚到跟前才取；取来过的，再打开时马上就有，没变就不重下。
test.use({ here: false, entry: "domain" });

/** 一台拿得出图的设备。had 是 Alex 问“还是这一份吗”时它认不认，旧版本不认，照样整张给。 */
function shelf(had = true) {
  const pictures = new Map(), sent = [], waits = new Map();
  return {
    sent,
    /** 这一张先不答，直到叫它答。 */
    hold: (path) => { const { promise, resolve } = Promise.withResolvers(); waits.set(path, promise); return resolve; },
    put: (path, data, at = Date.now(), broken) => pictures.set(path, { data, at, broken }),
    take: (path) => pictures.delete(path),
    answers: { "hub.turn_file": async ({ path, have, offset = 0 }) => {
      await waits.get(path);
      const it = pictures.get(path);
      if (!it || (offset && it.broken)) return;
      const same = had && have === it.data.length.toString(16) + "-" + (BigInt(it.at) * 1000000n).toString(16);
      if (!same && !offset) sent.push(path);
      return { name: path.split("/").at(-1), size: it.data.length, modified: new Date(it.at).toISOString(), age: 60e9, ...(!same && { data: it.data.subarray(offset, offset + (2 << 20)).toString("base64") }) };
    } },
  };
}

/** 不刷新，只在站内走开。 */
const go = (page, to) => page.evaluate((to) => history.pushState(null, "", to), to);
const leave = async (page) => {
  await go(page, "/settings");
  await expect(page.locator("[data-talk]")).toHaveCount(0);
};
const lines = (from, many = 80) => Array.from({ length: many }, (_, i) => `第 ${from + i} 段，写得长一些好把两张图隔开。`).join("\n\n");
const wide = (img) => img.evaluate((el) => el.naturalWidth);

for (const [width, had] of [[1440, true], [390, false]])
  test(`回答里的图滚到跟前才取，再打开不重下，变了就换，设备不在线也还在 ${width}${had ? "" : "，设备是旧版本"}`, async ({ page, request, site }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/");
    const shot = (height) => page.screenshot({ clip: { x: 0, y: 0, width: 300, height } });
    const on = shelf(had), got = [];
    on.put("上.png", await shot(200));
    on.put("下.png", await shot(160));
    const asked = [];
    page.on("request", (req) => /\/file\?path=/.test(req.url()) && asked.push(new URL(req.url()).searchParams.get("path")));
    page.on("response", (res) => /\/file\?path=/.test(res.url()) && got.push([new URL(res.url()).searchParams.get("path"), res.status()]));
    const device = await laptop(request, site, { answers: on.answers });
    try {
      const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { prompt: "两处都截个图", harness: "fake" } })).json();
      const turn = await device.turn();
      turn.ends(`${lines(1)}\n\n![上面](上.png)\n\n${lines(81)}\n\n![下面](下.png)`);
      await page.goto("/c/" + thread_id);
      const talk = page.locator("[data-talk]"), above = talk.getByRole("img", { name: "上面", exact: true }), below = talk.getByRole("img", { name: "下面", exact: true });
      await expect(below).toBeInViewport({ ratio: 0.9 });
      await page.waitForTimeout(500);
      expect(got, "看不见的那张没有去取").toEqual([["下.png", 200]]);

      // 一下翻到这一段，它上面出来一张图，它停在原处。
      const answer = on.hold("上.png");
      const reading = talk.getByText("第 83 段", { exact: false });
      await reading.evaluate((el) => {
        let pane = el.parentElement;
        while (!/auto|scroll/.test(getComputedStyle(pane).overflowY)) pane = pane.parentElement;
        pane.scrollTop += el.getBoundingClientRect().top - pane.getBoundingClientRect().top - 130;
      });
      await expect.poll(() => wide(below)).toBe(300);
      await expect.poll(() => asked).toContain("上.png");
      const before = (await reading.boundingBox()).y;
      await expect(above).toHaveCount(0);
      answer();
      await expect(above).toHaveCount(1);
      await page.waitForTimeout(200);
      expect(Math.abs((await reading.boundingBox()).y - before), "没有跳").toBeLessThanOrEqual(2);

      const back = async () => {
        await leave(page);
        got.length = on.sent.length = 0;
        await page.goBack();
        await expect(talk).toBeVisible();
      };
      await back();
      await expect(below).toBeInViewport({ ratio: 0.9 });
      await expect.poll(() => got, "只问了一句").toEqual([["下.png", 304]]);
      expect(on.sent).toEqual(had ? [] : ["下.png"]);
      await expect(above, "没滚到也已经摆好").toHaveCount(1);
      await talk.getByRole("button", { name: "放大 下面", exact: true }).click();
      const large = page.getByRole("dialog", { name: "下面", exact: true }).getByRole("img");
      await expect.poll(() => wide(large)).toBe(300);
      await capture(page, "picture-again-" + width);
      await page.keyboard.press("Escape");

      on.put("下.png", await page.screenshot({ clip: { x: 0, y: 0, width: 200, height: 120 } }));
      await back();
      await expect.poll(() => wide(below), "换成新的那张").toBe(200);
      await expect(below).toBeInViewport({ ratio: 0.9 });

      on.take("下.png");
      await back();
      await expect(talk.getByRole("alert"), "设备说没有了，就不再摆着旧的").toHaveCount(1);
      await expect(below).toHaveCount(0);
      on.put("下.png", await shot(160));
      await back();
      await expect.poll(() => wide(below)).toBe(300);

      device.leave();
      await expect.poll(async () => (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name === "laptop").Status).toBe("offline");
      await back();
      await expect.poll(() => got).toEqual([["下.png", 503]]);
      await expect.poll(() => wide(below), "设备不在线，取来过的还看得到").toBe(300);
      await expect(talk.getByRole("alert")).toHaveCount(0);

      // 退出登录以后，这一页不再留着。
      const src = await below.getAttribute("src"), still = () => page.evaluate((src) => { const it = new Image(); it.src = src; return it.decode().then(() => true, () => false); }, src);
      await leave(page);
      expect(await still()).toBe(true);
      await page.evaluate(() => dispatchEvent(new Event("pagehide")));
      expect(await still()).toBe(false);
    } finally {
      device.leave();
    }
  });

test("步骤里看过的图，离开再回来不重下", async ({ page, request, site }) => {
  await page.goto("/");
  const on = shelf(), got = [];
  on.put("alex-picture:1.png", await page.screenshot());
  page.on("response", (res) => /\/file\?path=/.test(res.url()) && got.push(res.status()));
  const device = await laptop(request, site, { answers: on.answers });
  try {
    const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { prompt: "对着截图核对左栏", harness: "fake" } })).json();
    const turn = await device.turn();
    turn.looks("p1", "/tmp/list.png", [{ id: "1.png", name: "list.png" }]);
    await page.goto("/c/" + thread_id);
    const ready = page.locator("[data-talk] .ax-shot[data-state=ready]");
    await expect(ready).toHaveCount(1);
    await leave(page);
    await page.goBack();
    await expect(ready).toHaveCount(1);
    await expect.poll(() => got).toEqual([200, 304]);
    expect(on.sent).toHaveLength(1);
  } finally {
    device.leave();
  }
});

for (const width of [1440, 390])
  test(`往上翻一条带图的对话，图出来时正在读的不跳 ${width}`, async ({ page, request, site }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/");
    const on = shelf(), names = ["甲", "乙", "丙", "丁"];
    const picture = await page.screenshot({ clip: { x: 0, y: 0, width: 390, height: 300 } });
    const answer = Object.fromEntries(names.map((name) => (on.put(name + ".png", picture), [name, on.hold(name + ".png")])));
    const asked = [];
    page.on("request", (req) => /\/file\?path=/.test(req.url()) && asked.push(new URL(req.url()).searchParams.get("path")[0]));
    const device = await laptop(request, site, { answers: on.answers });
    try {
      const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { prompt: "几处都截个图", harness: "fake" } })).json();
      (await device.turn()).ends(names.map((name, i) => `${lines(i * 80 + 1)}\n\n![${name}](${name}.png)`).join("\n\n") + "\n\n" + lines(321));
      await page.goto("/c/" + thread_id);
      const talk = page.locator("[data-talk]");
      await expect(talk.getByText("第 400 段", { exact: false })).toBeInViewport();
      expect(asked).toEqual([]);

      // 匀速往上翻，翻到 name 离上沿 stop 屏为止。逐帧看屏幕上的每一段，除了翻的那一下还动了多少。
      const up = (name, stop, speed = 400) => page.evaluate(({ name, stop, speed }) => new Promise((done) => {
        const talk = document.querySelector("[data-talk]"), all = [...talk.querySelectorAll("p")];
        let pane = all[0];
        while (!/auto|scroll/.test(getComputedStyle(pane).overflowY)) pane = pane.parentElement;
        const edge = pane.getBoundingClientRect().top, place = all.find((p) => p.textContent.startsWith(name + " ") || p.querySelector(`img[alt="${name}"]`));
        let moved = 0, by = 0, seen = [], then = performance.now();
        const frame = (now) => {
          // 翻的那一下偶尔会被收回去，停一帧，那不是跳。
          for (const [p, top] of seen) {
            const off = p.getBoundingClientRect().top - top;
            moved = Math.max(moved, Math.min(Math.abs(off), Math.abs(off + by)));
          }
          if (place.getBoundingClientRect().top - edge >= stop * pane.clientHeight || !pane.scrollTop) return done(moved);
          // 和滚轮一样，在两帧之间动。
          setTimeout(() => {
            const at = pane.scrollTop;
            pane.scrollTop -= Math.max(1, ((now - then) / 1000) * speed);
            by = at - pane.scrollTop;
            then = now;
            seen = all.map((p) => [p, p.getBoundingClientRect().top]).filter(([, top]) => top > edge && top < edge + pane.clientHeight);
            requestAnimationFrame(frame);
          });
        };
        requestAnimationFrame(frame);
      }), { name, stop, speed });

      // 先用滚轮离开最下面，之后不再跟着最新的走。
      await talk.hover();
      await page.mouse.wheel(0, -200);
      await expect(talk.getByText("第 400 段", { exact: false })).not.toBeInViewport();
      await page.waitForTimeout(300);

      // 取一张要半秒多：翻到之前就摆好了，眼前什么都没动。
      page.on("request", (req) => req.url().includes(encodeURIComponent("丁")) && setTimeout(answer["丁"], 600));
      expect(await up("丁", 0.4), "图在看到之前已经摆好").toBeLessThanOrEqual(2);
      await expect(talk.getByRole("img", { name: "丁", exact: true })).toBeInViewport();

      // 更慢的，翻到了还没取到。图在上半屏出来，它下面的不动；在下半屏出来，它上面的不动。
      for (const [name, stop, still] of [["丙", 0.2, 241], ["乙", 0.7, 160]]) {
        await up(name, stop, 1500);
        const reading = talk.getByText(`第 ${still} 段`, { exact: false }), img = talk.getByRole("img", { name, exact: true });
        await expect(talk.getByText(name + " 正在取…")).toBeInViewport();
        const before = (await reading.boundingBox()).y;
        answer[name]();
        await expect(img).toHaveCount(1);
        await page.waitForTimeout(200);
        expect(Math.abs((await reading.boundingBox()).y - before), name + "出来时没有跳").toBeLessThanOrEqual(2);
        await expect(img).toBeInViewport();
      }
    } finally {
      for (const name of names) answer[name]();
      device.leave();
    }
  });

test("点一问跳过去，它的回答里图才取到，那一问还在原处", async ({ page, request, site }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/");
  const on = shelf();
  on.put("图.png", await page.screenshot({ clip: { x: 0, y: 0, width: 390, height: 300 } }));
  const answer = on.hold("图.png"), device = await laptop(request, site, { answers: on.answers });
  try {
    const ask = async (prompt, text, thread_id) => {
      const sent = await (await request.post("/api/v1/chat/send", { data: { prompt, harness: "fake", ...(thread_id && { thread_id }) } })).json();
      (await device.turn()).ends(text);
      return sent.thread_id;
    };
    const thread = await ask("第一问", `先看图。\n\n![图](图.png)\n\n${lines(1)}`);
    await page.goto("/c/" + thread);
    const talk = page.locator("[data-talk]");
    await expect(talk.getByText("第 80 段", { exact: false })).toBeInViewport();
    await ask("第二问", lines(81), thread);
    await expect(talk.getByText("第 160 段", { exact: false })).toBeInViewport();
    await page.locator("[data-asks-rail]").getByRole("button", { name: "第一问", exact: true }).click();
    const first = talk.locator("[data-user-message]").first();
    await expect(first).toBeInViewport();
    await page.waitForTimeout(800);
    await expect(talk.getByText("图 正在取…")).toBeInViewport();
    const before = (await first.boundingBox()).y;
    answer();
    await expect(talk.getByRole("img", { name: "图", exact: true })).toBeInViewport();
    await page.waitForTimeout(200);
    expect(Math.abs((await first.boundingBox()).y - before)).toBeLessThanOrEqual(2);
  } finally {
    answer();
    device.leave();
  }
});

test("图占满了地方要腾，正在问变没变的那张不丢", async ({ page, request, site }) => {
  test.setTimeout(60_000);
  await page.goto("/settings"); // 首页也会把答完的图读一遍，不在那里等它们答完
  const on = shelf(), got = [], shot = (width) => page.screenshot({ clip: { x: 0, y: 0, width, height: 200 } });
  const small = await shot(300), big = Buffer.concat([small, Buffer.alloc(33 << 20)]); // 图后面多出来的，浏览器不看
  on.put("甲.png", small);
  on.put("乙.png", big);
  on.put("丙.png", big);
  page.on("response", (res) => /\/file\?path=/.test(res.url()) && got.push([new URL(res.url()).searchParams.get("path"), res.status()]));
  const device = await laptop(request, site, { answers: on.answers });
  try {
    const at = {};
    for (const name of ["甲", "乙", "丙"]) {
      at[name] = "/c/" + (await (await request.post("/api/v1/chat/send", { data: { prompt: name + "那张图", harness: "fake" } })).json()).thread_id;
      (await device.turn()).ends(`![${name}](${name}.png)`);
    }
    const img = (name) => page.locator("[data-talk]").getByRole("img", { name, exact: true });
    const drawn = (name) => img(name).evaluate((el) => el.decode().then(() => el.naturalWidth, () => "坏了"));
    const open = async (name) => { await go(page, at[name]); await expect(img(name)).toBeVisible({ timeout: 20_000 }); };
    await page.goto(at["甲"]);
    await expect(img("甲")).toBeVisible();
    await open("乙");
    const answer = on.hold("甲.png"), asking = page.waitForRequest((req) => req.url().includes(encodeURIComponent("甲")));
    await open("甲");
    await asking;
    await open("丙");
    answer();
    await expect.poll(() => got).toEqual([["甲.png", 200], ["乙.png", 200], ["丙.png", 200], ["甲.png", 304]]);
    await open("甲");
    expect(await drawn("甲")).toBe(300);
    await expect.poll(() => got.at(-1)).toEqual(["甲.png", 304]);
    await open("乙");
    expect(got.at(-1), "两张大的放不下，先丢的是早看的那张").toEqual(["乙.png", 200]);
  } finally {
    device.leave();
  }
});

// 用例里的域名入口是个简单的转发，里面断了它不往外断。
test.describe(() => {
  test.use({ entry: "local" });
  test("图变了，新的取到一半断了，旧的还在，下次接着取", async ({ page, request, site }) => {
    await page.goto("/");
    const on = shelf(), shot = (width) => page.screenshot({ clip: { x: 0, y: 0, width, height: 200 } });
    on.put("图.png", await shot(300));
    const device = await laptop(request, site, { answers: on.answers });
    try {
      const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { prompt: "截个图", harness: "fake" } })).json();
      (await device.turn()).ends("![图](图.png)");
      await page.goto("/c/" + thread_id);
      const talk = page.locator("[data-talk]"), img = talk.getByRole("img", { name: "图", exact: true });
      await expect(img).toBeVisible();
      const other = Buffer.concat([await shot(200), Buffer.alloc(3 << 20)]); // 分两次才给得完
      on.put("图.png", other, Date.now(), true);
      await leave(page);
      const broke = page.waitForEvent("requestfailed", (req) => /\/file\?path=/.test(req.url()));
      await page.goBack();
      await broke;
      await page.waitForTimeout(300);
      expect(await wide(img)).toBe(300);
      await expect(talk.getByRole("alert")).toHaveCount(0);
      on.put("图.png", other);
      await leave(page);
      await page.goBack();
      await expect.poll(() => wide(img)).toBe(200);
    } finally {
      device.leave();
    }
  });
});
