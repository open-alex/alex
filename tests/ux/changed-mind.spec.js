import { existsSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { asking as claude } from "./asking.js";
import { decider, useDecider } from "./decider.js";
import { test, expect, capture } from "./fixture.js";

// A step waits for approval, and the owner says to do something else. That is as
// good as a no, and the words are what the no is about. A yes takes the button.
test.use({ initialPermission: "auto", claude, trace: "off" });

const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const button = (page, name) => page.getByRole("button", { name, exact: true });
const card = (page) => page.locator("[data-approval-card]");
const waiting = (page) => page.locator("[data-waiting]");
// The interrupted step is a separate segment before the correction.
// Collapsing and reopening it must retain the original approval outcome.
const reopen = async (page) => {
  const toggle = page.locator("[data-f=proc]").first();
  await expect(toggle).toBeVisible();
  if (await toggle.getAttribute("aria-expanded") === "true") await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
};
const say = async (page, text) => {
  await box(page).fill(text);
  await button(page, "发送消息").click();
};

let service;
test.afterEach(() => service?.close());

const asked = async (page, request, hears, work) => {
  await page.goto("/");
  const tier = await request.put("/api/v1/tiers/workhorse", {
    headers: { "X-Alex-Web": "1", Origin: new URL(page.url()).origin }, data: { candidates: [{ harness: "cc" }], is_default: true },
  });
  expect(tier.ok(), await tier.text()).toBeTruthy();
  service = await decider(hears);
  await useDecider(request, service);
  await page.goto("/c");
  await say(page, work);
  await expect(card(page).first()).toBeVisible();
};

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`等你批准时改口，卡片收掉、那一步没做，话直接送到 ${entry} ${width}`, async ({ page, request, hubHome }) => {
      const words = "标记不打了，改成说说今天几号";
      const file = join(hubHome, "marked");
      await page.setViewportSize({ width, height: 844 });
      await asked(page, request, { [words]: ["instead"] }, "打个标记 touch " + file);
      await expect(box(page)).toHaveAttribute("aria-placeholder", /等你批准.*改了主意就直接说/);
      await capture(page, "asked");
      await say(page, words);
      await expect(card(page)).toHaveCount(0);
      await expect(waiting(page)).toHaveCount(0);
      await expect(page.getByText("听到了：" + words)).toBeVisible();
      for (const again of [false, true]) {
        if (again) await page.reload();
        await expect(page.locator("[data-user-message]")).toHaveCount(2);
        await expect(page.locator("[data-user-message]").last()).toContainText(words);
        await expect(page.locator("[data-trace-disclosure]")).toContainText("你改了主意");
        await expect(page.locator("main")).not.toContainText("你没批准");
        const top = (what) => what.boundingBox().then((b) => b.y);
        expect(await top(page.locator("[data-trace-disclosure]")), "没做的那一步在改口的话上面").toBeLessThan(await top(page.locator("[data-user-message]").last()));
      }
      await reopen(page);
      await expect(page.locator("[data-trace-cmd]")).toHaveText(/^命令 touch .*你改了主意$/);
      await capture(page, "given-up");
      expect(existsSync(file)).toBe(false);
      expect(service.minds.map((m) => m.said)).toEqual([words]);
      expect(service.minds[0].state).toContain("touch " + file);
    });

    test(`两步要你批准，批了一步再改口，另一步也收掉 ${entry} ${width}`, async ({ page, request, hubHome }) => {
      const words = "推送先别做了，先看看改动";
      const goes = join(hubHome, "counted");
      const steps = [{ name: "Bash", input: { command: "wc -l a.txt" }, ask: true, until: goes }, { name: "Bash", input: { command: "git push" }, ask: true }];
      await page.setViewportSize({ width, height: 844 });
      await asked(page, request, { [words]: ["instead"] }, "几步一起 " + Buffer.from(JSON.stringify(steps)).toString("base64"));
      await expect(card(page)).toHaveCount(2);
      await card(page).filter({ hasText: "wc -l" }).getByRole("button", { name: "批准", exact: true }).click();
      await expect(card(page)).toHaveCount(1);
      await expect(page.locator("[data-trace-disclosure]")).toContainText("正在");
      await expect(box(page)).toHaveAttribute("aria-placeholder", /等你批准.*改了主意就直接说/);
      await capture(page, "one-approved");
      await say(page, words);
      await expect(card(page)).toHaveCount(0);
      await expect(waiting(page)).toHaveCount(0);
      expect(service.minds.map((m) => m.said)).toEqual([words]);
      expect(service.minds[0].state).toContain("git push");
      writeFileSync(goes, "");
      await expect(page.getByText("都结束了")).toBeVisible();
      await reopen(page);
      await expect(page.locator("[data-trace-cmd]").filter({ hasText: "git push" })).toHaveText(/^命令 git push\s*你改了主意$/);
      await expect(page.locator("[data-trace-cmd]").filter({ hasText: "wc -l" })).not.toContainText("你改了主意");
      await capture(page, "other-given-up");
    });

    test(`等你批准时说「可以」也不算批准，写明要点按钮，点了才做 ${entry} ${width}`, async ({ page, request, hubHome }) => {
      const file = join(hubHome, "marked");
      await page.setViewportSize({ width, height: 844 });
      await asked(page, request, {}, "打个标记 touch " + file);
      const decided = [];
      page.on("request", (r) => r.method() === "POST" && r.url().includes("/approvals/") && decided.push(r.url()));
      await say(page, "可以");
      await expect(waiting(page).getByRole("status")).toHaveText("它在等你批准，请先点那张批准卡片，这句随后送到");
      expect(service.minds.map((m) => m.said)).toEqual(["可以"]);
      await expect(card(page)).toHaveCount(1);
      await capture(page, "a-word-is-no-yes");
      expect(existsSync(file)).toBe(false);
      expect(decided).toEqual([]);
      await card(page).getByRole("button", { name: "批准", exact: true }).click();
      await expect(page.getByText("标记打好了")).toBeVisible();
      expect(existsSync(file)).toBe(true);
      await expect(waiting(page)).toHaveCount(0);
    });
  });
}
