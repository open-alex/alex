import { laptop } from "./device.js";
import { test, expect, capture } from "./fixture.js";

// 设备上的图：滚到跟前才取；取来过的，再打开时马上就有，没变就不重下。
test.use({ here: false, entry: "domain" });

/** 一台拿得出图的设备。had 是 Alex 问“还是这一份吗”时它认不认，旧版本不认，照样整张给。 */
function shelf(had = true) {
  const pictures = new Map(), sent = [];
  return {
    sent,
    put: (path, data, at = Date.now()) => pictures.set(path, { data, at }),
    take: (path) => pictures.delete(path),
    answers: { "hub.turn_file": ({ path, have }) => {
      const it = pictures.get(path);
      if (!it) return;
      const same = had && have === it.data.length.toString(16) + "-" + (BigInt(it.at) * 1000000n).toString(16);
      if (!same) sent.push(path);
      return { name: path.split("/").at(-1), size: it.data.length, modified: new Date(it.at).toISOString(), age: 60e9, ...(!same && { data: it.data.toString("base64") }) };
    } },
  };
}

/** 不刷新，只在站内走开。 */
const leave = async (page) => {
  await page.evaluate(() => history.pushState(null, "", "/settings"));
  await expect(page.locator("[data-talk]")).toHaveCount(0);
};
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
    page.on("response", (res) => /\/file\?path=/.test(res.url()) && got.push([new URL(res.url()).searchParams.get("path"), res.status()]));
    const device = await laptop(request, site, { answers: on.answers });
    try {
      const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { prompt: "两处都截个图", harness: "fake" } })).json();
      const turn = await device.turn();
      const lines = (from) => Array.from({ length: 40 }, (_, i) => `第 ${from + i} 段，写得长一些好把两张图隔开。`).join("\n\n");
      turn.ends(`${lines(1)}\n\n![上面](上.png)\n\n${lines(41)}\n\n![下面](下.png)`);
      await page.goto("/c/" + thread_id);
      const talk = page.locator("[data-talk]"), above = talk.getByRole("img", { name: "上面", exact: true }), below = talk.getByRole("img", { name: "下面", exact: true });
      await expect(below).toBeInViewport({ ratio: 0.9 });
      await page.waitForTimeout(500);
      expect(got, "看不见的那张没有去取").toEqual([["下.png", 200]]);

      // 正在读的这一段上面出来一张图，它停在原处。
      const reading = talk.getByText("第 43 段", { exact: false });
      await reading.evaluate((el) => {
        let pane = el.parentElement;
        while (!/auto|scroll/.test(getComputedStyle(pane).overflowY)) pane = pane.parentElement;
        pane.scrollTop += el.getBoundingClientRect().top - pane.getBoundingClientRect().top - 130;
      });
      const before = (await reading.boundingBox()).y;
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
