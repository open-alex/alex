import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { test, expect, capture, settingsSection } from "./fixture.js";
import { knownGap } from "./known.js";

const pages = ["/", "/progress", "/c", "/repositories", "/projects", "/missions", "/automations", "/channels", "/nodes", "/nodes/local",
  "/models", "/knowledge", "/telemetry", ...["profile", "scope", "instructions", "skills", "mcp", "hooks", "migration", "language", "more"].map((s) => "/settings?section=" + s)];

// Every word on screen, and the ones only a screen reader or a hover says.
const chinese = (page) => page.evaluate(() => {
  const said = new Set();
  const seen = (el) => el && el.checkVisibility({ visibilityProperty: true });
  const walk = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  for (let n; (n = walk.nextNode()); )
    if (!["SCRIPT", "STYLE"].includes(n.parentElement?.tagName) && seen(n.parentElement)) said.add(n.data.trim());
  for (const el of document.querySelectorAll("[aria-label],[title],[placeholder],[alt]"))
    if (seen(el)) for (const a of ["aria-label", "title", "placeholder", "alt"]) said.add(el.getAttribute(a) ?? "");
  // 语言卡上「中文」是故意留的，看不懂英文的人要能找回来。
  return [...said].filter((s) => /[\u3000-\u303f\u4e00-\u9fff\uff00-\uffef]/.test(s) && !["中文", "语言 / Language"].includes(s));
});

const pick = (page, name) => page.getByRole("radiogroup", { name: "语言 / Language" }).getByRole("radio", { name, exact: true }).click();

for (const entry of ["local", "domain"]) {
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry });
    test("在设置里换成英文，刷新后还是英文，别的浏览器打开也是，再换回中文", async ({ page, browser, storageState }) => {
      await page.goto("/");
      await expect(page.getByRole("link", { name: "设置", exact: true })).toBeVisible();
      await page.getByRole("link", { name: "设置", exact: true }).click();
      await settingsSection(page, "language", "语言 / Language");
      await pick(page, "English");
      await expect(page.getByRole("link", { name: "Settings", exact: true })).toBeVisible();
      await expect(page.locator("html")).toHaveAttribute("lang", "en-GB");
      await page.reload();
      await expect(page.getByRole("link", { name: "Settings", exact: true })).toBeVisible();
      await capture(page, "english-settings");

      const other = await browser.newContext({ storageState, ignoreHTTPSErrors: true, locale: "zh-CN" });
      const phone = await other.newPage();
      await phone.goto(page.url().split("/settings")[0]);
      await expect(phone.getByRole("link", { name: "Settings", exact: true })).toBeVisible();
      await other.close();

      await pick(page, "中文");
      await expect(page.getByRole("link", { name: "设置", exact: true })).toBeVisible();
      await page.goto("/");
      await expect(page.getByRole("link", { name: "总台", exact: true })).toBeVisible();
    });
  });
}

for (const width of [390, 1440]) {
  test(width + "px 换成英文后，每一页都没有剩下的中文，也不横向溢出", async ({ page, request }) => {
    test.setTimeout(60000);
    await page.setViewportSize({ width, height: 860 });
    const config = await (await request.get("/api/v1/config")).json();
    expect((await request.patch("/api/v1/config", { data: { ...config, language: "en" } })).ok()).toBeTruthy();
    await page.goto("/c");
    await page.locator("main textarea:visible").fill("Say hello");
    await page.keyboard.press("Enter");
    await expect(page.getByText("ack: Say hello")).toBeVisible();
    const left = {};
    for (const path of [...pages, new URL(page.url()).pathname]) {
      await page.goto(path);
      await expect(page.locator("main")).toBeVisible();
      await expect(page.locator("html")).toHaveAttribute("lang", "en-GB");
      await page.waitForLoadState("networkidle").catch(() => {});
      const words = await chinese(page);
      if (words.length) left[path] = words;
      expect.soft(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth), path).toBeLessThanOrEqual(1);
      await capture(page, "en" + path.replace(/\W+/g, "-"));
    }
    // 档位名和权限说明是 Hub 给的，它还只会说中文。
    const { "/": home, "/models": models, ...ours } = left;
    expect(ours).toEqual({});
    await knownGap("157", () => expect({ home, models }).toEqual({}));
  });
}

test("换成英文后重启 Alex，打开还是英文", async ({ page }) => {
  const binary = resolve(process.env.UX_BIN || "./bin/alex");
  const home = await mkdtemp(join(tmpdir(), "alex-language-"));
  const opts = { cwd: home, env: { PATH: process.env.PATH, HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home } };
  let hub;
  await page.unroute("**/*");
  const start = async () => {
    let log = "";
    hub = spawn(binary, ["hub", "serve", "--addr", "127.0.0.1:0", "--local-harnesses", "fake"], opts);
    hub.stderr.on("data", (b) => (log += b));
    const address = () => log.match(/hub listening on (http:\/\/127\.0\.0\.1:\d+)/)?.[1];
    await expect.poll(address).toBeTruthy();
    return address();
  };
  const stop = async () => {
    const exit = once(hub, "exit");
    hub.kill("SIGTERM");
    const timer = setTimeout(() => hub.kill("SIGKILL"), 6500);
    await exit;
    clearTimeout(timer);
  };
  try {
    execFileSync(binary, ["hub", "init"], opts);
    await page.goto((await start()) + "/settings?section=language");
    await pick(page, "English");
    await expect(page.getByRole("link", { name: "Settings", exact: true })).toBeVisible();
    await stop();
    // A new port is a new origin, so nothing in the browser remembers the choice.
    await page.goto((await start()) + "/settings");
    await expect(page.getByRole("link", { name: "Settings", exact: true })).toBeVisible();
  } finally {
    if (hub && hub.exitCode === null && hub.signalCode === null) await stop();
    await rm(home, { recursive: true, force: true });
  }
});
