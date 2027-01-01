import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { test, expect, settledPanel, capture, settingsSection, inMenu, visit } from "./fixture.js";
import { asks } from "./tools.js";
import { bar, openBar } from "./home.js";

<<<<<<< HEAD
const pages = ["/", "/progress", "/c", "/repositories", "/projects", "/missions", "/missions?view=all", "/missions?view=all&as=out", "/automations", "/channels", "/profiles", "/profiles/new", "/nodes", "/nodes/local",
  "/models", "/knowledge", "/health", "/health?view=use", "/health?view=day", ...["profile", "scope", "permission", "instructions", "skills", "mcp", "hooks", "migration", "appearance", "language", "menu", "identity", "desk", "login", "backup"].map((s) => "/settings?section=" + s)];
=======
const pages = ["/", "/progress", "/c", "/repositories", "/projects", "/missions", "/automations", "/channels", "/profiles", "/profiles/new", "/nodes", "/nodes/local",
  "/models", "/knowledge", "/knowledge?view=ask", "/knowledge?view=bin", ...["talk", "done", "feishu", "daily"].map((s) => "/knowledge?view=from&sec=" + s), "/health", "/health?view=use", "/health?view=day", ...["profile", "scope", "permission", "instructions", "skills", "mcp", "hooks", "migration", "appearance", "language", "menu", "identity", "desk", "login", "backup"].map((s) => "/settings?section=" + s)];
>>>>>>> feat/ui-v6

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
      await visit(page, "设置");
      await settingsSection(page, "language", "语言 / Language");
      await pick(page, "English");
      await expect(await inMenu(page, "Settings")).toBeVisible();
      await expect(page.locator("html")).toHaveAttribute("lang", "en-GB");
      await page.reload();
      await expect(await inMenu(page, "Settings")).toBeVisible();
      await capture(page, "english-settings");

      const other = await browser.newContext({ storageState, ignoreHTTPSErrors: true, locale: "zh-CN" });
      const phone = await other.newPage();
      await phone.goto(page.url().split("/settings")[0]);
      await expect(await inMenu(phone, "Settings")).toBeVisible();
      await other.close();

      await pick(page, "中文");
      await expect(await inMenu(page, "设置")).toBeVisible();
      await page.goto("/");
      await expect(page.getByRole("link", { name: "总台", exact: true })).toBeVisible();
    });
  });
}

for (const width of [390, 1440]) {
  test(width + "px 换成英文后，每一页都没有剩下的中文，也不横向溢出", async ({ page, request }) => {
    test.setTimeout(120_000);
    await page.setViewportSize({ width, height: 860 });
    const config = await (await request.get("/api/v1/config")).json();
    expect((await request.patch("/api/v1/config", { data: { ...config, language: "en" } })).ok()).toBeTruthy();
    await page.goto("/c");
    await expect(page.locator("html")).toHaveAttribute("lang", "en-GB"); // it loads twice to get there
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
    expect(left).toEqual({});
  });
}

test("英文界面里，全部事项的状态也有颜色", async ({ page, request }) => {
  const make = async (title) => (await (await request.post("/api/v1/missions", { data: { title, goal: title } })).json()).mission.ID;
  const done = await make("Tidy the handbook");
  await make("Plan next week");
  expect((await request.post("/api/v1/missions/" + done + "/workspace", { data: { action: "complete", checked: [], revision: 1 } })).ok()).toBeTruthy();
  await switchTo(request, "en");
  await page.goto("/missions?view=all");
  await expect(page.locator("html")).toHaveAttribute("lang", "en-GB");
  const state = (title) => page.locator("[data-item-group]").filter({ hasText: title });
  const mark = (title) => state(title).locator(".k-mark").first();
  const colour = (name) => page.evaluate((name) => {
    const el = document.body.appendChild(Object.assign(document.createElement("i"), { style: "color:var(" + name + ")" })), { color } = getComputedStyle(el);
    el.remove();
    return color;
  }, name);
  await expect(state("Tidy the handbook")).toHaveAccessibleName("Done");
  await expect(mark("Tidy the handbook")).toHaveCSS("color", await colour("--skin-dot-ok"));
  await expect(mark("Plan next week")).not.toHaveCSS("color", await colour("--skin-dot-ok"));
});

const switchTo = async (request, language) => {
  const config = await (await request.get("/api/v1/config")).json();
  expect((await request.patch("/api/v1/config", { data: { ...config, language } })).ok()).toBeTruthy();
};

test("英文下定时任务的每一种时间、上次结果、表单和删除确认都是英文", async ({ page, request }) => {
  await switchTo(request, "en");
  const plans = { Digest: ["cron", "0 9 * * 1-5"], Backup: ["cron", "30 18 * * 5"], Report: ["cron", "0 9 1 * *"], Alerts: ["interval", "2h"], Passport: ["once", "2037-01-02T09:00:00+08:00"], Odd: ["cron", "*/7 3 * * *"] };
  for (const [name, [kind, schedule_expr]] of Object.entries(plans))
    expect((await request.post("/api/v1/triggers", { data: { name, kind, schedule_expr, prompt: "Look at it", tier: "workhorse", enabled: true } })).ok()).toBeTruthy();
  const button = (name) => page.getByRole("button", { name, exact: true });
  const drawer = page.getByRole("dialog", { name: /scheduled task$/i });
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/automations");
    const row = page.locator('[data-trigger-row="Digest"]');
    await row.getByRole("button", { name: "Run now" }).click();
    await expect(row).toContainText(/Last run: Today \d\d:\d\d/);
    expect.soft(await chinese(page), "rows " + width).toEqual([]);
    await capture(page, "tasks-" + width);
    for (const name of Object.keys(plans)) {
      await button("Edit " + name).click();
      await expect(drawer).toBeVisible();
      expect.soft(await chinese(page), name + " " + width).toEqual([]);
      if (name === "Backup") {
        await expect(drawer.getByText(/^Next: .* 18:30 \(/)).toBeVisible();
        await settledPanel(drawer);
        await capture(page, "form-" + width);
      }
      await drawer.getByRole("button", { name: "Cancel" }).click();
      await expect(drawer).toHaveCount(0);
    }
    await button("Digest: more actions").click();
    await page.getByRole("menuitem", { name: "Delete" }).click();
    await expect(page.getByRole("alertdialog")).toContainText("Digest");
    expect.soft(await chinese(page), "delete " + width).toEqual([]);
    await page.getByRole("alertdialog").getByRole("button", { name: "Cancel" }).click();
  }
});

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry });
    test("英文下 Alex 自己写的审批、停止、等待和派不出去都是英文，换回中文后又写中文 " + width, async ({ page, request }) => {
      test.setTimeout(60000);
      await page.setViewportSize({ width, height: 860 });
      const button = (name) => page.getByRole("button", { name, exact: true });
      let lang = "en-GB";
      const ask = async (text) => {
        // The page loads once more when it learns of another language, and what is sent before that is not sent.
        // That load can also cut off this one. Only then is it asked for again.
        await page.goto("/c").catch((err) => {
          if (!String(err).includes("net::ERR_ABORTED")) throw err;
          return page.goto("/c");
        });
        await expect(page.locator("html")).toHaveAttribute("lang", lang);
        await page.locator("main textarea:visible").fill(text);
        await page.keyboard.press("Enter");
      };
      // 对话页、总台和进度页一起看，看完回到对话页。替身助手自己的回答是中文的，不算。
      // 事项用本人的原话做标题，给替身的指令也在里面，它的方括号会显示成全角，也不算。
      const english = async (name) => {
        const chat = page.url();
        for (const path of [chat, "/", "/progress", chat]) {
          await page.goto(path);
          await page.waitForLoadState("networkidle").catch(() => {});
          if (path === "/" && (await bar(page).count())) await openBar(page);
          expect.soft((await chinese(page)).filter((s) => s !== "已经照办。" && !s.includes("［FAKE:TOOL")), name + " " + path).toEqual([]);
          await capture(page, name + (path === chat ? "-chat" : path === "/" ? "-home" : "-progress"));
        }
      };
      await switchTo(request, "en");

      await ask("Push the release branch [FAKE:APPROVAL]");
      await expect(page.locator("[data-approval-card]")).toContainText("git push origin main");
      await english("approval");
      await page.locator("[data-approval-card]").getByRole("button", { name: "Approve", exact: true }).click();
      await expect(page.getByText("ack: Push the release branch")).toBeVisible();

      await ask("Tidy the handbook [FAKE:SLOW]");
      await button("Stop run").click();
      await expect(page.locator("[data-system-notice]")).toHaveText("Stopped.");
      await english("stopped");

      await ask(asks("Check the result in two hours", "wait", { until: "time", seconds: 7200, then: "Check the result" }));
      await expect(page.locator("[data-owner-receipt]")).toContainText("Check the result");
      await english("waiting");

      const tier = (harness) => request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness }], is_default: true } });
      expect((await tier("codex")).ok()).toBeTruthy(); // the only device has no Codex
      await ask("Look at the alerts");
      await expect(page.getByText(/local does not have Codex installed/).first()).toBeVisible();
      expect.soft(await chinese(page)).toEqual([]);
      await capture(page, "not-sent");

      await switchTo(request, "");
      lang = "zh-CN";
      await ask("看一下告警");
      await expect(page.getByText(/^没送到：local 上没有装 Codex/).first()).toBeVisible();
      expect((await tier("fake")).ok()).toBeTruthy();
      await ask("整理值班手册 [FAKE:SLOW]");
      await button("停止执行").click();
      await expect(page.locator("[data-system-notice]")).toHaveText("已停止。");
    });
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
    await expect(await inMenu(page, "Settings")).toBeVisible();
    await stop();
    // A new port is a new origin, so nothing in the browser remembers the choice.
    await page.goto((await start()) + "/settings");
    await expect(await inMenu(page, "Settings")).toBeVisible();
  } finally {
    if (hub && hub.exitCode === null && hub.signalCode === null) await stop();
    await rm(home, { recursive: true, force: true });
  }
});
