import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdir, readFile, readdir, rm, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { test, expect as patient, capture } from "./fixture.js";
import { attach } from "./node-list.js";

// 远程桌面：设备那头是一块画出来的假屏，蓝的没动过，绿的点过，橙的打过字，紫的是第二块。
// 从那以后的路都是真的：压好的 H.264、锁着的中转、直连、浏览器解码。
const expect = patient.configure({ timeout: 15_000 });
test.use({ desktop: true, entry: "domain" });
test.describe.configure({ timeout: 60_000, mode: "parallel" });

const section = (page) => page.getByRole("region", { name: "远程桌面" });
const row = (page) => page.locator("[data-connect=desktop]");
const local = async (request) => (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.InHub);
const did = async (home) => (await readFile(join(home, "desktop.log"), "utf8").catch(() => "")).split("\n");
/** 画面左下角是什么颜色，中间有一张白的 */
const color = (page) => page.evaluate(() => {
  const on = document.querySelector(".rd-pictures > [data-on]");
  if (!on) return "";
  const to = new OffscreenCanvas(8, 8).getContext("2d");
  to.drawImage(on, 0, 0, 8, 8);
  const [r, g, b] = to.getImageData(0, 7, 1, 1).data;
  return r > g && r > b && g > b ? "orange" : g > r && g > b ? "green" : b > r && r > g + 10 ? "violet" : b > r ? "blue" : `${r},${g},${b}`;
});
const shows = (page, want) => expect.poll(() => color(page)).toBe(want);
async function turnOn(request) {
  const { ID, Name } = await local(request);
  expect((await request.post(`/api/v1/nodes/${ID}/desktop/setup`, { data: { open: true } })).ok()).toBeTruthy();
  return { id: ID, name: Name };
}
/** 一张画面里的几小段，原样的和 base64 的都算。base64 从哪个字节开始编不一定，三种都要。 */
const partsOf = (raw) => [300, 900, 1500].flatMap((from) => [raw.subarray(from, from + 48), ...[0, 1, 2].map((by) => raw.subarray(from + by, from + by + 48).toString("base64"))]);
/** 这下面有哪些图片和录像，看内容的开头，不看名字 */
async function media(home) {
  const found = [];
  for (const file of await readdir(home, { recursive: true })) {
    const raw = file.includes("node_modules") ? undefined : await readFile(join(home, file)).catch(() => undefined), head = raw?.subarray(0, 12).toString("latin1") ?? "";
    if (/^(\x89PNG|\xff\xd8\xff|GIF8|RIFF....WEBP|....ftyp|\x1a\x45\xdf\xa3|\x00\x00(\x00)?\x01[\x67\x27\x09])/s.test(head)) found.push(file);
  }
  return found;
}
/** 这一页找不到直连的路：对方给的地址都不要。 */
const noWayOfTheirOwn = (page) => page.addInitScript(() => { RTCPeerConnection.prototype.addIceCandidate = async () => undefined; const set = RTCPeerConnection.prototype.setRemoteDescription; RTCPeerConnection.prototype.setRemoteDescription = function (it) { return set.call(this, { type: it.type, sdp: it.sdp.replace(/a=candidate.*\r\n/g, "") }); }; RTCPeerConnection.prototype.createOffer = undefined; Object.defineProperty(RTCPeerConnection.prototype, "onicecandidate", { set() {}, get: () => null }); });
const numbers = (page) => page.getByRole("button", { name: /操作到画面约/ });

test("默认关着，打开以后看得到也点得到，直连和中转都能用，关掉就断", async ({ page, request, hubHome }) => {
  const { ID, Name } = await local(request);
  expect((await request.post(`/api/v1/nodes/${ID}/desktop`)).status()).toBe(409);
  await page.goto("/nodes/" + ID);
  await expect(row(page)).toContainText("关着");
  await row(page).getByRole("button", { name: "开启" }).click();
  await expect(page.getByRole("dialog")).toContainText("只有你本人登录的网页能打开");
  await capture(page, "turn-on");
  await page.getByRole("dialog").getByRole("button", { name: "开启" }).click();
  await expect(page.getByRole("dialog")).toContainText("已经可以看，也可以操作");
  await page.getByRole("dialog").getByRole("button", { name: "完成" }).click();
  await capture(page, "row");
  await row(page).getByRole("button", { name: "打开桌面" }).click();

  await shows(page, "blue");
  await expect(section(page)).toHaveAttribute("data-route", "direct");
  await expect(numbers(page)).toContainText("直连");
  // 点在四分之一处，那边收到的就是四分之一处。
  const box = await page.locator(".rd-screen").boundingBox();
  await page.mouse.click(box.x + box.width / 4, box.y + box.height / 2);
  await shows(page, "green");
  await expect.poll(() => did(hubHome)).toContainEqual(expect.stringMatching(/^press 0 true 1 (239|240|241) (299|300|301)$/));
  await page.keyboard.press("a");
  await shows(page, "orange");
  await page.keyboard.insertText("你好，世界");
  await page.keyboard.press("Shift+Tab");
  await page.mouse.wheel(0, 120);
  await expect.poll(async () => (await did(hubHome)).join("\n")).toMatch(/key KeyA true\nkey KeyA false\ntext 你好，世界\nkey ShiftLeft true\nkey Tab true\nkey Tab false\nkey ShiftLeft false[^]*scroll 0 120/);
  await capture(page, "desktop");

  await page.getByRole("button", { name: "选显示器" }).click();
  await page.getByRole("menuitemcheckbox", { name: /显示器 2/ }).click();
  await shows(page, "violet");
  await page.getByRole("button", { name: "选显示器" }).click();
  await page.getByRole("menuitemcheckbox", { name: /显示器 1/ }).click();
  await shows(page, "orange");

  await numbers(page).click();
  await page.getByRole("switch", { name: "只走中转" }).click();
  await capture(page, "numbers");
  await page.keyboard.press("Escape");
  await expect(section(page)).toHaveAttribute("data-route", "relay");
  await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2, { button: "right" });
  await shows(page, "green");
  await expect.poll(() => did(hubHome)).toContainEqual(expect.stringMatching(/^press 2 true 1 (479|480|481) /));
  // 菜单里的组合键
  await page.getByRole("button", { name: "桌面，更多操作" }).click();
  await capture(page, "menu");
  await page.getByRole("menuitem", { name: /切换应用/ }).click();
  await expect.poll(async () => (await did(hubHome)).join("\n")).toMatch(/key MetaLeft true\nkey Tab true\nkey Tab false\nkey MetaLeft false/);

  // 原始大小比窗口大，鼠标移到边上就看那一边；全屏时工具栏收在上面，移过去才出来。
  const size = async () => (await page.locator(".rd-screen").boundingBox()).width, fits = await size();
  await page.getByRole("button", { name: "桌面，更多操作" }).click();
  await page.getByRole("menuitemcheckbox", { name: "原始大小" }).click();
  await expect.poll(size).not.toBe(fits);
  await page.getByRole("button", { name: "桌面，更多操作" }).click();
  await page.getByRole("menuitemcheckbox", { name: "适应窗口" }).click();
  await expect.poll(size).toBe(fits);
  await page.getByRole("button", { name: "全屏", exact: true }).click();
  await expect(section(page)).toHaveAttribute("data-full", "true");
  await expect.poll(size).toBeGreaterThan(fits);
  await page.mouse.move(box.x + box.width / 2, 2);
  await capture(page, "full-screen");
  await page.getByRole("button", { name: "退出全屏" }).click();
  await expect.poll(size).toBe(fits);

  // 那边关掉，这一页马上停下，并说明为什么。
  await request.post(`/api/v1/nodes/${ID}/desktop/setup`, { data: { open: false } });
  await expect(section(page).getByRole("alert")).toContainText("这台设备的远程桌面已经关闭");
  await expect(row(page)).toHaveCount(0);
  await page.getByRole("button", { name: "回到" + Name }).click();
  await expect(row(page)).toContainText("关着");
});

test("直连不通时一直走中转，Alex 重启后自己接回，别的页面拿走了会说", async ({ page, context, request, site }) => {
  const { id } = await turnOn(request);
  await noWayOfTheirOwn(page);
  await page.goto(`/nodes/${id}/desktop`);
  await shows(page, "blue");
  await expect(section(page)).toHaveAttribute("data-route", "relay");
  await site.restart();
  await expect(section(page)).toHaveAttribute("data-desktop", "live");
  const box = await page.locator(".rd-screen").boundingBox();
  await page.mouse.click(box.x + 40, box.y + 40);
  await shows(page, "green");
  const other = await context.newPage();
  await other.goto(`/nodes/${id}/desktop`);
  await shows(other, "green");
  await expect(section(page)).toContainText("别的页面在看这台设备");
  await section(page).getByRole("button", { name: "拿回来" }).click();
  await shows(page, "green");
  await expect(section(other)).toContainText("别的页面在看这台设备");
  await other.close();
});

test("设备上的 Alex 换版重启，开着的桌面自己接回来，还能操作", async ({ page, request, site, hubHome }) => {
  const { token, node } = await (await request.post("/api/v1/nodes/pair", { data: { name: "studio" } })).json(), home = join(hubHome, "studio"), log = join(home, "desktop.log");
  await mkdir(home, { recursive: true });
  const up = () => spawn(resolve(process.env.UX_BIN || "./bin/alex"), ["node", "up", "--hub-url", site.hub, "--node-id", node.ID, "--name", "studio", "--harnesses", "fake", "--token", token],
    { cwd: home, env: { PATH: process.env.PATH, HOME: home, ALEX_HOME: home, TMPDIR: tmpdir(), ALEX_DESKTOP_PRETEND: log }, stdio: "ignore" });
  const down = async (it) => { const gone = once(it, "exit"); it.kill("SIGTERM"); await gone; };
  let device = up();
  try {
    await expect.poll(async () => (await request.post(`/api/v1/nodes/${node.ID}/desktop/setup`, { data: { open: true } })).ok()).toBe(true);
    await page.goto(`/nodes/${node.ID}/desktop`);
    await shows(page, "blue");
    await expect(section(page)).toHaveAttribute("data-route", "direct");
    await down(device);
    await expect(section(page)).toContainText("连接断了，正在接回");
    device = up();
    await expect(section(page)).toHaveAttribute("data-desktop", "live");
    const box = await page.locator(".rd-screen").boundingBox();
    await page.mouse.click(box.x + 40, box.y + 40);
    await shows(page, "green");
  } finally {
    await down(device);
  }
});

test.describe("手机", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, colorScheme: "dark" });
  test("点、长按、滚动、放大和键盘", async ({ page, request, hubHome }) => {
    const { id } = await turnOn(request);
    await page.goto(`/nodes/${id}/desktop`);
    await shows(page, "blue");
    const box = await page.locator(".rd-screen").boundingBox(), x = box.x + box.width / 2, y = box.y + box.height / 2;
    await page.touchscreen.tap(x, y);
    await shows(page, "green");
    await expect.poll(() => did(hubHome)).toContainEqual(expect.stringMatching(/^press 0 true 1 4(79|80|81) /));
    const cdp = await page.context().newCDPSession(page), touch = (type, ...points) => cdp.send("Input.dispatchTouchEvent", { type, touchPoints: points.map(([x, y], id) => ({ x, y, id })) });
    await touch("touchStart", [x, y]);
    await expect(page.locator(".rd-stage")).toHaveAttribute("data-held", "");
    await touch("touchEnd");
    await expect.poll(() => did(hubHome)).toContainEqual(expect.stringMatching(/^press 2 true /));
    await touch("touchStart", [x, y]);
    for (const by of [12, 30, 50]) await touch("touchMove", [x, y - by]);
    await touch("touchEnd");
    await expect.poll(async () => (await did(hubHome)).join("\n")).toMatch(/scroll 0 [1-9]/);
    await capture(page, "phone");
    await touch("touchStart", [x - 30, y], [x + 30, y]);
    for (const by of [50, 80, 120]) await touch("touchMove", [x - by, y], [x + by, y]);
    await touch("touchEnd");
    expect((await page.locator(".rd-screen").boundingBox()).width).toBeGreaterThan(box.width * 2);
    await page.getByRole("button", { name: "键盘", exact: true }).click();
    await page.getByRole("button", { name: "⌘", exact: true }).click();
    await capture(page, "phone-keys");
    await page.keyboard.insertText("c");
    await expect.poll(async () => (await did(hubHome)).join("\n")).toMatch(/key MetaLeft true\nkey KeyC true\nkey KeyC false\nkey MetaLeft false/);
    await expect(page.getByRole("button", { name: "⌘", exact: true })).toHaveAttribute("aria-pressed", "false");
    await shows(page, "orange");
  });
});

/** 那台设备的系统从现在起怎么说，空的是一切正常 */
const system = (home, says) => says ? writeFile(join(home, "desktop.log.state"), says) : rm(join(home, "desktop.log.state"));

test("系统撤了授权：点开说明原因，设备页那一行跟着变；正在看时撤掉也一样", async ({ page, context, request, hubHome }) => {
  const { id } = await turnOn(request), beside = await context.newPage();
  await beside.goto("/nodes/" + id);
  await expect(row(beside).getByRole("button", { name: "打开桌面" })).toBeVisible();

  await system(hubHome, "not-allowed");
  // 设备页一打开就会看一次系统授权，那一行不等人点进去才说。
  await page.goto("/nodes/" + id);
  await expect(row(page).getByRole("button", { name: "去允许" })).toBeVisible();
  await page.goto(`/nodes/${id}/desktop`);
  await expect(section(page).getByRole("alert")).toContainText("还没有允许 Alex 看屏幕");
  // 旁边那一页没有刷新过。
  await expect(row(beside)).toHaveAttribute("data-way", "asks");
  await expect(row(beside)).toContainText("还差那台设备的系统同意");
  await expect(row(beside).getByRole("button", { name: "打开桌面" })).toHaveCount(0);

  // 重新允许以后，在这一页重试就行。
  await system(hubHome);
  await section(page).getByRole("button", { name: "重试" }).click();
  await shows(page, "blue");
  await expect(row(beside)).toHaveAttribute("data-way", "open");

  await system(hubHome, "not-allowed");
  await expect(section(page).getByRole("alert")).toContainText("还没有允许 Alex 看屏幕");
  await expect(row(beside)).toHaveAttribute("data-way", "asks");
  await capture(page, "no-longer-allowed");
});

test("合上盖子没有显示器：说清楚怎么办，接上以后入口自己回来", async ({ page, context, request, hubHome }) => {
  const { id } = await turnOn(request), beside = await context.newPage();
  await beside.goto("/nodes/" + id);
  await page.goto(`/nodes/${id}/desktop`);
  await shows(page, "blue");
  await system(hubHome, "no-display");
  await expect(section(page).getByRole("alert")).toContainText("现在没有可用的显示器，打开盖子或接上显示器");
  await expect(row(beside)).toHaveAttribute("data-way", "dark");
  await expect(row(beside)).toContainText("打开盖子或接上显示器就能用");
  await expect(row(beside)).not.toContainText("没有图形桌面");
  await expect(row(beside).getByRole("button", { name: /打开桌面|去允许/ })).toHaveCount(0);
  await capture(beside, "no-display");
  await system(hubHome);
  await expect(row(beside).getByRole("button", { name: "打开桌面" })).toBeVisible();
  await section(page).getByRole("button", { name: "重试" }).click();
  await shows(page, "blue");
});

test("用不了的设备说明为什么，不给入口", async ({ page, request, site }) => {
  const close = [];
  for (const [name, desktop, why] of [["windows", "unfit", "还不支持这种系统"], ["server", "none", "没有图形桌面"], ["older", undefined, "版本太旧"]]) {
    const device = await (await request.post("/api/v1/nodes/pair", { data: { name } })).json();
    close.push(await attach(site, device, { desktop }, () => undefined));
    await page.goto("/nodes/" + device.ID);
    await expect(row(page)).toContainText(why);
    await expect(row(page).getByRole("button")).toHaveCount(0);
    expect((await request.post(`/api/v1/nodes/${device.ID}/desktop`)).status()).toBe(409);
  }
  close.forEach((stop) => stop());
});

test("别的程序和 Alex 自己的浏览器打不开，画面和输入不留下来", async ({ page, context, request, outsider, site, hubHome, playwright }) => {
  const { id } = await turnOn(request), ways = [`/api/v1/nodes/${id}/desktop`, `/api/v1/nodes/${id}/desktop/setup`];
  const state = await page.context().storageState(), web = { Origin: site.url, "X-Alex-Web": "1" };
  const agents = await playwright.request.newContext({ baseURL: site.url, ignoreHTTPSErrors: true, storageState: state, userAgent: "Mozilla/5.0 Chrome/159.0.0.0 Safari/537.36 AlexBrowser/1", extraHTTPHeaders: web });
  const stranger = await playwright.request.newContext({ baseURL: site.url, ignoreHTTPSErrors: true, storageState: { cookies: [], origins: [] }, extraHTTPHeaders: web });
  for (const path of ways) {
    for (const [who, by] of [["它的浏览器", agents], ["没登录的", stranger]]) expect((await by.post(path, { data: { open: true } })).status(), who + path).toBeGreaterThanOrEqual(401);
    expect((await outsider.post(site.hub + path, { data: { open: true } })).status(), "命令行 " + path).toBe(403);
  }
  await agents.dispose();
  await stranger.dispose();

  const secret = "只在屏上出现的一句话", before = new Set(await media(hubHome)), passed = [], plain = [];
  // 中转和直连各看一遍，画面是同一批。中转时锁着从 Hub 经过，那个样子也不该留下；页面解开以后的原样，趁它交给浏览器解码时记下。
  const relayed = await context.newPage();
  await noWayOfTheirOwn(relayed);
  await relayed.addInitScript(() => {
    const seen = window.seenPictures = new Set(), Chunk = EncodedVideoChunk;
    window.EncodedVideoChunk = class extends Chunk { constructor(it) { super(it); seen.add(btoa(String.fromCharCode(...it.data))); } };
  });
  relayed.on("websocket", (ws) => ws.on("framereceived", ({ payload }) => { if (typeof payload !== "string" && payload.length > 2000) passed.push(payload); }));
  for (const [by, route, said] of [[relayed, "relay", secret], [page, "direct", secret + "，又一句"]]) {
    await by.goto(`/nodes/${id}/desktop`);
    await expect(section(by)).toHaveAttribute("data-route", route);
    await expect.poll(() => color(by)).not.toBe("");
    await by.locator(".rd-screen").click();
    await shows(by, "green");
    await by.keyboard.insertText(said);
    await shows(by, "orange");
    await expect.poll(() => did(hubHome)).toContain("text " + said);
    if (by === relayed) plain.push(...(await by.evaluate(() => [...window.seenPictures])).map((it) => Buffer.from(it, "base64")));
    await by.goto("/nodes/" + id);
    await expect.poll(async () => (await did(hubHome)).filter((it) => it.startsWith("seen ")).at(-1)).toBe("seen false");
  }
  expect(passed.length, "经过 Hub 的画面").toBeGreaterThan(0);
  expect(plain.length, "解开以后的画面：没动过、点过、打过字").toBe(3);
  // 从头到尾取十二张来比
  const some = Array.from({ length: 12 }, (_, i) => passed[Math.round((i * (passed.length - 1)) / 11)]);
  const parts = [...plain, ...some].flatMap(partsOf), read = [], found = [];
  const look = (raw, where) => { if (raw.includes(secret)) found.push(where + "：打的字"); if (parts.some((it) => raw.includes(it))) found.push(where + "：画面"); };
  for (const file of await readdir(hubHome, { recursive: true })) {
    // desktop.log 是假屏自己记的收到了什么，用例靠它核对，真的设备没有。
    const at = join(hubHome, file), is = await stat(at).catch(() => undefined);
    if (!is?.isFile() || file === "desktop.log" || file.includes("node_modules")) continue;
    read.push(file);
    look(await readFile(at), file);
  }
  look(Buffer.from(site.log(), "latin1"), "Hub 的日志");
  look(Buffer.from(site.log()), "Hub 的日志");
  expect(read).toContain("alex.db");
  expect(found).toEqual([]);
  // 换一种格式另存的，认不出内容，就看有没有多出图片和录像。
  expect((await media(hubHome)).filter((it) => !before.has(it))).toEqual([]);
});
