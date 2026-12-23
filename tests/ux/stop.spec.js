import { test, expect, capture } from "./fixture.js";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdir, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

// Pressing stop in the conversation: what is stopped, what the page says
// meanwhile, and what becomes of the words around it.
const button = (page, name) => page.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main textarea:visible");
const notice = (page) => page.locator("[data-system-notice]");
const web = { "X-Alex-Web": "1" };
const read = async (request, path) => (await request.get("/api/v1/" + path, { headers: web })).json();
const say = async (page, text) => {
  await box(page).fill(text);
  await button(page, "发送消息").click();
};
const ask = async (page, text) => {
  await page.goto("/c");
  await say(page, text);
  await expect(page).toHaveURL(/\/c\/[^/]+$/);
};

// Answers a turn once the file "go" exists, and is deaf until then like the real
// one. It ends with the case that wrote it, even when its device was killed.
const claude = `#!${process.execPath}
if (process.argv.includes("--version")) process.exit(0);
const fs = require("node:fs");
const line = (v) => console.log(JSON.stringify(v));
line({ type: "system", subtype: "init", session_id: "native" });
const text = "办好了：" + process.argv.at(-1).trim().split("\\n").at(-1);
(function finish() {
  if (!fs.existsSync(__filename)) return;
  if (!fs.existsSync(process.env.HOME + "/go")) return setTimeout(finish, 30);
  line({ type: "assistant", message: { content: [{ type: "text", text }] } });
  line({ type: "result", is_error: false, result: text, usage: { input_tokens: 1, output_tokens: 1 } });
})();
`;

// A second device beside the built-in one, the only one with Claude on it.
const laptop = test.extend({
  device: async ({ site, hubHome, request }, use) => {
    const home = join(hubHome, "laptop");
    await mkdir(home);
    await writeFile(join(home, "claude"), claude, { mode: 0o700 });
    const headers = { ...web, Origin: site.url };
    const pair = await request.post("/api/v1/nodes/pair/tokens", { headers, data: { node_id: "laptop", node_name: "笔记本" } });
    const env = { HOME: home, PATH: home + ":/usr/bin:/bin", TMPDIR: tmpdir(), ALEX_HOME: home };
    let child;
    const online = (n) =>
      expect.poll(async () => (await read(request, "status")).nodes_online, { timeout: 15000 }).toBe(n);
    const device = {
      home,
      signal: (name) => child.kill(name),
      async start(token) {
        child = spawn(
          resolve(process.env.UX_BIN || "./bin/alex"),
          ["node", "up", "--node-id", "laptop", "--name", "笔记本", "--hub-url", site.url, "--harnesses", "cc"],
          { cwd: home, env: { ...env, ...(token && { ALEX_PAIR_TOKEN: token }) }, stdio: "ignore" },
        );
        await online(2);
      },
      async leave() {
        const gone = once(child, "exit");
        child.kill("SIGKILL");
        await gone;
        await online(1);
      },
    };
    await device.start((await pair.json()).pairing_token);
    const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } });
    expect(tier.ok()).toBeTruthy();
    try {
      await use(device);
    } finally {
      if (child.exitCode === null && child.signalCode === null) {
        const gone = once(child, "exit");
        child.kill("SIGKILL");
        await gone;
      }
    }
  },
});

const calm = async (page, request) => {
  await expect(page.locator("main")).not.toContainText(/error|signal|killed|interrupted|失败/i);
  const id = page.url().split("/").pop();
  const { thread, session } = await read(request, "threads/" + id);
  expect([thread.Status, session.Status]).toEqual(["interrupted", "interrupted"]);
  expect((await read(request, "telemetry/usage")).totals.failed_runs).toBe(0);
};

for (const width of [390, 1440]) {
  test(width + "px 点停止后只写已停止，不当成出错，接着说就接着做", async ({ page, request }) => {
    await page.setViewportSize({ width, height: 844 });
    await ask(page, "整理值班手册 [FAKE:SLOW]");
    await button(page, "停止执行").click();
    await expect(notice(page)).toHaveText("已停止。");
    await expect(button(page, "中断执行")).toBeHidden();
    await calm(page, request);
    await capture(page, "stopped");
    await say(page, "先做第一章");
    await expect(page.getByText("ack: 先做第一章")).toBeVisible();
    await page.goto("/");
    await expect(page.locator("main")).not.toContainText(/已中断|执行失败/);
  });
}

test("还在排队的也能停：移出队列，前面的做完也不会再跑它", async ({ page, request }) => {
  const busy = [];
  for (const prompt of ["占位一 [FAKE:SLOW]", "占位二 [FAKE:SLOW]", "占位三 [FAKE:SLOW]", "占位四 [FAKE:SLOW]"]) {
    const sent = await request.post("/api/v1/chat/send", { data: { prompt, harness: "fake" } });
    busy.push((await sent.json()).thread_id);
  }
  await ask(page, "排在后面的事");
  const waiting = async () => (await read(request, "status")).slot_status;
  expect((await waiting()).queued).toBe(1);
  await button(page, "停止执行").click();
  await expect(notice(page)).toHaveText("已停止，还没开始做。");
  expect((await waiting()).queued).toBe(0);
  await calm(page, request);
  await capture(page, "left-the-queue");
  for (const id of busy) await request.post("/api/v1/threads/" + id + "/interrupt", { data: {} });
  await expect.poll(async () => (await waiting()).active).toBe(0);
  await page.reload();
  await expect(notice(page)).toHaveText("已停止，还没开始做。");
  await expect(page.getByText("ack: 排在后面的事")).toHaveCount(0);
});

test("没停下来要说原因，按钮还能再点", async ({ page }) => {
  await ask(page, "整理值班手册 [FAKE:SLOW]");
  const reason = "没停下来：执行器没有回应停止请求";
  await page.route("**/interrupt", (route) => route.fulfill({ status: 502, body: reason }), { times: 1 });
  await button(page, "停止执行").click();
  await expect(page.getByText(reason)).toBeVisible();
  await expect(notice(page)).toHaveCount(0);
  await capture(page, "not-stopped");
  await button(page, "停止执行").click();
  await expect(notice(page)).toHaveText("已停止。");
  await expect(page.getByText(reason)).toHaveCount(0);
});

for (const width of [390, 1440]) {
  laptop(width + "px 中途听不到补充时如实说，字留在输入框，停止后能接着发", async ({ page, request, device }) => {
    await page.setViewportSize({ width, height: 844 });
    await ask(page, "整理值班手册");
    await expect(button(page, "停止执行")).toBeVisible();
    await say(page, "先做第一章");
    await expect(page.getByText("它正在干活，中途听不到补充；等它做完再说，或先点停止")).toBeVisible();
    await expect(box(page)).toHaveValue("先做第一章");
    const id = page.url().split("/").pop();
    expect((await read(request, "threads/" + id)).messages).toHaveLength(1);
    await capture(page, "words-kept");
    // The words stay in the box, so stop has to be there beside send.
    await button(page, "停止执行").click();
    await expect(notice(page)).toHaveText("已停止。");
    await calm(page, request);
    await writeFile(join(device.home, "go"), "");
    await expect(box(page)).toHaveValue("先做第一章");
    await button(page, "发送消息").click();
    await expect(page.getByText("办好了：先做第一章")).toBeVisible();
    await expect(box(page)).toHaveValue("");
  });
}

laptop("设备没反应时写正在停止，等它真停了才写已停止", async ({ page, request, device }) => {
  await ask(page, "整理值班手册");
  await expect(button(page, "停止执行")).toBeVisible();
  device.signal("SIGSTOP");
  try {
    await button(page, "停止执行").click();
    await expect(page.getByRole("status").filter({ hasText: "正在停止。" })).toBeVisible();
    await expect(button(page, "停止执行")).toBeDisabled();
    await page.waitForTimeout(2500);
    await expect(page.getByRole("status").filter({ hasText: "正在停止。" })).toBeVisible();
    await expect(notice(page)).toHaveCount(0);
    await capture(page, "stopping");
  } finally {
    device.signal("SIGCONT");
  }
  await expect(notice(page)).toHaveText("已停止。");
  await expect(page.getByText("正在停止。")).toHaveCount(0);
  await calm(page, request);
});

for (const width of [390, 1440]) {
  laptop(width + "px 设备不在线时写等设备回来再停，回来后才写已停止", async ({ page, request, device }) => {
    laptop.setTimeout(50000);
    await page.setViewportSize({ width, height: 844 });
    await ask(page, "整理值班手册");
    await expect(button(page, "停止执行")).toBeVisible();
    await device.leave();
    await button(page, "停止执行").click();
    const wait = page.getByText("设备 笔记本 不在线，等设备回来再停。");
    await expect(wait).toBeVisible();
    await page.reload();
    await expect(wait).toBeVisible();
    await expect(notice(page)).toHaveCount(0);
    await capture(page, "waiting-for-device");
    await device.start();
    await expect(notice(page)).toHaveText("已停止。", { timeout: 15000 });
    await expect(wait).toHaveCount(0);
    await calm(page, request);
  });
}

for (const width of [390, 1440]) {
  laptop(width + "px 设备掉线后换一台在线的接着说，之后一直在新的那台，旧的回来也不打岔", async ({ page, device }) => {
    laptop.setTimeout(50000);
    await page.setViewportSize({ width, height: 844 });
    await ask(page, "整理值班手册");
    await expect(button(page, "停止执行")).toBeVisible();
    await device.leave();
    await button(page, "停止执行").click();
    const wait = page.getByText("设备 笔记本 不在线，等设备回来再停。");
    await expect(wait).toBeVisible();

    await page.locator("[data-model-node-trigger]").click();
    for (const [name, value] of [
      ["覆盖设备", "local"],
      ["覆盖执行器", "Fake"],
    ]) {
      await page.getByRole("combobox", { name }).click();
      await page.getByRole("option", { name: value, exact: true }).click();
    }
    await page.keyboard.press("Escape");
    await say(page, "先整理第一章");
    await expect(page.getByText("ack: 先整理第一章")).toBeVisible();
    await expect(wait).toHaveCount(0);
    await say(page, "再整理第二章");
    await expect(page.getByText("ack: 再整理第二章")).toBeVisible();
    await capture(page, "went-on-elsewhere");

    await device.start();
    await expect(notice(page).last()).toHaveText("之前在 笔记本 上的那一轮已停止。", { timeout: 15000 });
    await say(page, "最后整理附录");
    // Its third turn there, so it is still the same session.
    await expect(page.getByText(/fake turn=3 .*ack: 最后整理附录/)).toBeVisible();
    await capture(page, "the-first-device-is-back");
  });
}
