import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { test, expect, capture } from "./fixture.js";

// 一台 Mac 的系统授权。那边的系统是装出来的：用例写下哪些已经允许，网页让它问了什么记在 desktop.log 里。
test.use({ desktop: true, entry: "domain" });
test.describe.configure({ mode: "parallel" });

const list = (page) => page.locator("[data-consents]");
const item = (page, name) => page.locator(`[data-consent=${name}]`);
const asked = async (log) => (await readFile(log, "utf8").catch(() => "")).split("\n").filter((it) => it.startsWith("ask "));
const local = async (request) => (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.InHub);

test("设备页写明推荐的还差哪几项，去允许以后自己跟着变，不会顺手打开远程桌面", async ({ page, request, hubHome }) => {
  const log = join(hubHome, "desktop.log"), allow = (...names) => writeFile(log + ".allowed", names.join(" "));
  await allow("files");
  const { ID } = await local(request), row = page.locator("[data-node-consents]");
  await page.goto("/nodes/" + ID);
  await expect(row).toContainText("推荐的还差：远程桌面：看画面、远程桌面：用鼠标和键盘");
  await row.getByRole("button").click();
  await expect(item(page, "files")).toContainText("已允许");
  await expect(item(page, "screen")).toContainText("推荐");
  await expect(item(page, "control")).toContainText("按需");
  await expect(list(page)).toContainText("只能在 local 的屏幕上点");
  expect(await asked(log)).toEqual([]); // 只是看看，那边什么都不弹
  await capture(page, "missing");
  await item(page, "screen").getByRole("button").click();
  await expect.poll(() => asked(log)).toEqual(["ask screen"]);
  await expect(item(page, "screen")).toHaveAttribute("data-state", "missing");
  await allow("files", "screen");
  await expect(item(page, "screen")).toHaveAttribute("data-state", "given");
  await item(page, "control").getByRole("button").click();
  await expect.poll(() => asked(log)).toEqual(["ask screen", "ask control"]);
  await allow("files", "screen", "hands", "control");
  await expect(list(page)).toContainText("都允许了");
  await expect(list(page).getByRole("button", { name: /去允许/ })).toHaveCount(0);
  await capture(page, "given");
  await page.getByRole("dialog").getByRole("button", { name: "完成" }).click();
  await expect(row).toContainText("都允许了");
  await expect(page.locator("[data-connect=desktop]")).toHaveAttribute("data-way", "off");
});

test("新配对一台 Mac，连上以后当场就能办系统授权", async ({ page, site, hubHome }) => {
  const home = join(hubHome, "studio"), log = join(home, "desktop.log");
  await mkdir(home, { recursive: true });
  await writeFile(log + ".allowed", "");
  await page.goto("/nodes");
  await page.getByRole("button", { name: "配对设备" }).click();
  await page.getByLabel("设备名称").fill("studio");
  const made = page.waitForResponse("**/nodes/pair/tokens");
  await page.getByRole("button", { name: "生成配对命令" }).click();
  const { pairing_token } = await (await made).json();
  const device = spawn(resolve(process.env.UX_BIN || "./bin/alex"), ["node", "up", "--hub-url", site.hub, "--node-id", "studio", "--name", "studio", "--harnesses", "fake"],
    { cwd: home, env: { PATH: process.env.PATH, HOME: home, ALEX_HOME: home, TMPDIR: tmpdir(), ALEX_DESKTOP_PRETEND: log, ALEX_PAIR_TOKEN: pairing_token }, stdio: "ignore" });
  try {
    await expect(page.getByText("studio 已连接上线")).toBeVisible();
    await expect(list(page).locator("[data-consent]")).toHaveCount(4);
    await expect(list(page)).toContainText("先装成后台服务再来允许"); // 它在终端里前台跑，授权会算在终端上
    await capture(page, "paired");
    await item(page, "files").getByRole("button").click();
    await expect.poll(() => asked(log)).toEqual(["ask files"]);
    await writeFile(log + ".allowed", "files");
    await expect(item(page, "files")).toContainText("已允许");
  } finally {
    const gone = once(device, "exit");
    device.kill("SIGTERM");
    await gone;
  }
});

test.describe("手机", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, colorScheme: "dark" });
  test("四项都看得全，不横向滚动", async ({ page, request, hubHome }) => {
    await writeFile(join(hubHome, "desktop.log.allowed"), "screen");
    const { ID } = await local(request);
    await page.goto("/nodes/" + ID);
    await page.locator("[data-node-consents]").getByRole("button").click();
    await expect(list(page).locator("[data-consent]")).toHaveCount(4);
    for (const part of await list(page).locator("[data-consent], [data-consent] button").all()) {
      const box = await part.boundingBox();
      expect(box.x >= 0 && box.x + box.width <= 390).toBe(true);
    }
    await capture(page, "phone");
  });
});

test("Alex 自己的浏览器办不了系统授权", async ({ request, hubHome }) => {
  const { ID } = await local(request);
  const res = await request.post(`/api/v1/nodes/${ID}/consents`, { headers: { "User-Agent": "Mozilla/5.0 AlexBrowser/1" }, data: { ask: "files" } });
  expect(res.status()).toBe(403);
  expect(await asked(join(hubHome, "desktop.log"))).toEqual([]);
});
