import { writeFile } from "node:fs/promises";
import { test, expect, capture, settledPanel } from "./fixture.js";
import { connect, pair } from "./device.js";
import { decider, useDecider } from "./decider.js";
import { mine } from "./home.js";

test.use({ entry: "domain", here: false });

const parts = ["整理骑行清单，", "另查展览时间。两份都用中文"];
const words = parts.join("");
const button = (el, name) => el.getByRole("button", { name, exact: true });
const draft = (page) => page.locator("main textarea:visible");
const titles = ["骑行计划", "展览安排"];

// The question, the owner's quotation and the action row belong to the
// same reading column. A wide outer row can still contain a narrow bubble.
async function checkWidth(page, ask, name) {
  const dock = page.locator("main .companion-composer-dock");
  await expect(ask).toBeVisible();
  await expect(page.locator("main .companion-stream-inner")).not.toContainText(/\[fake turn|cwd=|\[FAKE:/i);
  await capture(page, name + "-opening");
  await settledPanel(dock);
  await settledPanel(ask);
  const frames = await ask.evaluate(async (el) => {
    const frames = [];
    for (let i = 0; i < 3; i++) {
      await new Promise(requestAnimationFrame);
      const edges = (node) => {
        const b = node.getBoundingClientRect();
        return [b.left, b.right];
      };
      const bubble = el.querySelector("[data-intent=question]"), text = bubble.querySelector(".md p");
      const quote = el.querySelector(".hm-over"), actions = el.querySelector(".companion-choice-row");
      const controls = [...el.querySelectorAll("button, select")];
      frames.push({
        column: edges(el.closest(".companion-stream-inner")), composer: edges(document.querySelector("main .composer")),
        bubble: edges(bubble), quote: edges(quote), actions: edges(actions),
        starts: [edges(quote.querySelector("svg"))[0], edges(actions.querySelector("button"))[0]],
        align: getComputedStyle(text).textAlign,
        overflow: Math.max(document.documentElement.scrollWidth - innerWidth, el.scrollWidth - el.clientWidth),
        missed: controls.filter((node) => {
          const b = node.getBoundingClientRect();
          return !node.contains(document.elementFromPoint(b.x + b.width / 2, b.y + b.height / 2));
        }).map((node) => node.getAttribute("aria-label") || node.textContent),
      });
    }
    return frames;
  });
  const path = test.info().outputPath(name + ".json");
  await writeFile(path, JSON.stringify(frames, null, 2));
  await test.info().attach(name + "-geometry", { path, contentType: "application/json" });
  await capture(page, name + "-settled");
  const end = frames.at(-1);
  const gap = (a, b) => Math.max(...a.map((v, i) => Math.abs(v-b[i])));
  for (const key of ["bubble", "quote", "actions"]) {
    expect.soft(gap(end[key], end.column), name + " " + key + " 与阅读栏对齐").toBeLessThanOrEqual(1);
    expect.soft(frames.every((f) => gap(f[key], end[key]) < 1), name + " " + key + " 已停稳").toBe(true);
  }
  // The phone uses 16px reading margins and a 12px composer inset.
  expect.soft(gap(end.bubble, end.composer), name + " 与输入框两侧对齐").toBeLessThanOrEqual(page.viewportSize().width < 768 ? 4 : 1);
  expect.soft(Math.abs(end.bubble[0] + end.bubble[1] - end.composer[0] - end.composer[1]), name + " 与输入框同中心").toBeLessThanOrEqual(2);
  expect.soft(["start", "left"]).toContain(end.align);
  expect.soft(end.starts.map((x) => Math.round(x))).toEqual([Math.round(end.column[0]), Math.round(end.column[0])]);
  expect.soft(end.overflow).toBeLessThanOrEqual(0);
  expect.soft(end.missed, name + " 按钮和选择框按得到").toEqual([]);
}

const unclear = "再补一个检查点并说明雨天临时改线时怎样通知没看到群消息的成员";

for (const width of [390, 1024, 1440]) test(width + "px 两段各选去向，重启后按选择分送，在总台单独换一段仍带上共同条件", async ({ page, request, site }) => {
  test.setTimeout(50_000);
  const classifier = await decider({ [unclear]: ["say", titles[0], 0.4] });
  const token = await pair(request, "desk");
  let device = await connect(site.hub, "desk", token);
  try {
    const finish = (cmd, text) => {
      device.report(cmd, "session.started", { cli_session_ref: "native-" + cmd.session_id });
      device.report(cmd, "assistant.message", { text });
      device.report(cmd, "session.completed", {});
    };
    const ids = [];
    for (const title of titles) {
      const response = await request.post("/api/v1/chat/send", { data: { prompt: title, harness: "fake", new_thread: true } });
      expect(response.ok()).toBeTruthy();
      const id = (await response.json()).thread_id;
      ids.push(id);
      finish(await device.turn(), "已经记下" + title);
      await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("completed");
    }
    classifier.split = () => ["B1", 0.999];
    await useDecider(request, classifier);
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/");
    const ask = page.locator("[data-route-question]");
    await draft(page).fill(unclear);
    await button(page, "发送").click();
    await expect(ask).toContainText("没听准这句是说哪件事");
    await checkWidth(page, ask, "question");
    await button(ask, "不发了").click();
    await expect(ask).toHaveCount(0);
    await draft(page).fill(words);
    await button(page, "发送").click();
    await expect(ask.locator("[data-split-part]")).toHaveText(parts);
    await checkWidth(page, ask, "split");
    const picker = (n) => ask.getByRole("combobox", { name: "第 " + n + " 件的去向" });
    const choose = async (n, value) => {
      await expect(picker(n)).toBeVisible();
      const saved = page.waitForResponse((r) => r.url().endsWith("/pick") && r.request().method() === "POST");
      await picker(n).selectOption(value);
      expect((await saved).ok()).toBeTruthy();
      await expect(picker(n)).toHaveValue(value);
    };
    await choose(1, "say_" + ids[0]);
    await choose(2, "say_" + ids[1]);
    await choose(2, "say_new");
    await choose(2, "say_" + ids[1]);
    await expect(mine(page, words)).toHaveCount(0);
    await settledPanel(ask);
    await capture(page, "picked");
    const seq = device.seq();
    device.leave();
    await site.restart();
    device = await connect(site.hub, "desk", token, { seq });
    await page.reload();
    for (let i = 0; i < 2; i++) await expect(picker(i + 1)).toHaveValue("say_" + ids[i]);
    await button(ask, "分开做").click();
    const verify = (cmd, i) => {
      expect(cmd.user_prompt).toContain("本段原话：\n" + parts[i] + "\n");
      expect(cmd.user_prompt).toContain("完整原话（仅作上下文）：\n" + words);
    };
    const commands = [await device.turn(), await device.turn()];
    for (const [i, id] of ids.entries()) {
      const next = commands.find((cmd) => cmd.thread_id === id);
      expect(next).toBeTruthy();
      verify(next, i);
      finish(next, "处理好了第 " + (i+1) + " 件");
    }
    await expect(ask).toHaveCount(0);
    const said = mine(page, words);
    await expect(said).toBeVisible();
    const links = said.locator("[data-goes-to] a");
    await expect(links).toHaveText(titles);
    await expect(button(said, "换")).toHaveCount(2);
    await capture(page, "routed");
    const chosen = width === 390 ? 1 : 0;
    await button(said, "换").nth(chosen).click();
    const menu = page.getByRole("dialog", { name: "这句话该去哪儿" });
    await button(menu, "新开一条").click();
    const moved = await device.turn();
    expect(ids).not.toContain(moved.thread_id);
    verify(moved, chosen);
    finish(moved, "已单独换到新对话");
    await expect(page.getByText("已单独换到新对话").first()).toBeVisible();
    await page.reload();
    await expect(said).toBeVisible();
    await expect(links).toHaveCount(2);
    await expect(button(said, "换")).toHaveCount(2);
    await expect(links.nth(chosen)).toHaveAttribute("href", new RegExp("^/c/" + moved.thread_id + "(?:\\?|$)"));
    await expect(links.nth(1 - chosen)).toHaveText(titles[1 - chosen]);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await capture(page, "moved");
  } finally { device.leave(); classifier.close(); }
});
