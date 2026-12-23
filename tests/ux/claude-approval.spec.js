import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";

// Shaped like the real one: a command outside its rules is put to the tool it
// was given, and does not run when there is none or the answer is no.
const claude = `#!${process.execPath}
const { randomUUID } = require("node:crypto");
const { spawn, execSync } = require("node:child_process");
const id = "toolu_" + randomUUID();
const args = process.argv.slice(2);
if (args[0] !== "-p") process.exit(0);
const value = (flag) => (args.includes(flag) ? args[args.indexOf(flag) + 1] : "");
const line = (v) => console.log(JSON.stringify(v));
const spelled = args.at(-1).match(/工具请求 ([\\w+/=]+)/);
const wanted = spelled ? JSON.parse(Buffer.from(spelled[1], "base64")) : { tool_name: "Bash", input: { command: args.at(-1).match(/touch \\S+/)[0], description: "打一个标记" } };
const { command } = wanted.input;
function ask() {
  const [, server, tool] = value("--permission-prompt-tool").split("__");
  if (!tool) return { behavior: "deny" };
  const { command: program, args: rest } = JSON.parse(require("node:fs").readFileSync(value("--mcp-config"), "utf8")).mcpServers[server];
  const child = spawn(program, rest, { stdio: ["pipe", "pipe", "inherit"] });
  const input = { ...wanted, tool_use_id: id };
  child.stdin.write([{ id: 1, method: "initialize" }, { id: 2, method: "tools/call", params: { name: tool, arguments: input } }].map((m) => JSON.stringify(m) + "\\n").join(""));
  return new Promise((done) => require("node:readline").createInterface({ input: child.stdout }).on("line", (l) => {
    const msg = JSON.parse(l);
    if (msg.id !== 2) return;
    child.stdin.end();
    done(JSON.parse(msg.result.content[0].text));
  }));
}
(async () => {
  line({ type: "system", subtype: "init", session_id: randomUUID() });
  line({ type: "assistant", message: { content: [{ type: "tool_use", id, name: wanted.tool_name, input: wanted.input }] } });
  const { behavior, message = "没有人能批准" } = await ask();
  if (behavior === "allow" && command) execSync(command);
  line({ type: "user", message: { content: [{ type: "tool_result", tool_use_id: id, is_error: behavior !== "allow", content: message } ] } });
  const text = behavior === "allow" ? "标记打好了" : "没有执行：" + message;
  line({ type: "assistant", message: { content: [{ type: "text", text }] } });
  line({ type: "result", is_error: false, result: text, usage: { input_tokens: 1, output_tokens: 1 } });
})();
`;

test.use({ claude, trace: "off" });

const web = { "X-Alex-Web": "1" };
const read = async (request, path) => (await request.get("/api/v1/" + path, { headers: web })).json();

// The owner picks Claude for the job and says it on the conversation page.
async function ask(page, request, text) {
  const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } });
  expect(tier.ok()).toBeTruthy();
  await page.goto("/c");
  await page.locator("main textarea:visible").fill(text);
  await page.getByRole("button", { name: "发送消息", exact: true }).click();
  await expect(page).toHaveURL(/\/c\/[^/]+$/);
  return page.url().split("/").at(-1);
}

const wants = (tool_name, input) => "工具请求 " + Buffer.from(JSON.stringify({ tool_name, input })).toString("base64");

function asks(entry, width) {
  test(`Claude 要跑命令时先来问，同意才执行，拒绝就说没执行 ${entry} ${width}`, async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 880 });
    const yes = join(hubHome, "yes"), no = join(hubHome, "no");
    const first = await ask(page, request, "打个标记 touch " + yes);
    const card = page.locator("[data-approval-card]");
    await expect(card).toContainText("touch " + yes);
    await capture(page, "asked-chat");
    expect(existsSync(yes)).toBe(false);

    await page.goto("/");
    const row = page.locator("[data-approval-row]");
    await expect(row).toContainText("touch " + yes);
    await capture(page, "asked-home");
    await row.getByRole("button", { name: "批准" }).click();
    await expect(row).toHaveCount(0);
    await expect.poll(() => existsSync(yes)).toBe(true);
    await page.goto("/c/" + first);
    await expect(page.getByText("标记打好了")).toBeVisible();
    await expect(card).toHaveCount(0);

    await ask(page, request, "再打个标记 touch " + no);
    await expect(card).toContainText("touch " + no);
    await card.getByRole("button", { name: "拒绝" }).click();
    await expect(page.getByText(/没有执行：本人没有同意/).first()).toBeVisible();
    await capture(page, "declined");
    expect(existsSync(no)).toBe(false);
  });
}

// What was typed while it asked is the reason, and it is heard with the answer.
function reasons(entry, width) {
  test(`等批准时补的话，点拒绝就一起带给它，不再另发一次 ${entry} ${width}`, async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 880 });
    const file = join(hubHome, "old");
    const thread = await ask(page, request, "打个标记 touch " + file);
    const card = page.locator("[data-approval-card]");
    await expect(card).toContainText("touch " + file);
    await page.locator("main textarea:visible").fill("说明文件不用动，那段改回去");
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    const waiting = page.locator("[data-waiting]");
    await expect(waiting).toContainText("说明文件不用动，那段改回去");
    await expect(waiting.getByRole("status")).toHaveText("等它做完就发，点「拒绝」会一起带给它");
    await capture(page, "words-wait");
    await card.getByRole("button", { name: "拒绝" }).click();
    await expect(page.getByText(/没有执行：本人没有同意[\s\S]*说明文件不用动，那段改回去/).first()).toBeVisible();
    await expect(waiting).toHaveCount(0);
    await expect(page.locator("[data-user-message]").filter({ hasText: "说明文件不用动，那段改回去" })).toHaveCount(1);
    await capture(page, "words-went-along");
    await expect.poll(async () => (await read(request, "threads/" + thread)).session.Status).toBe("completed");
    await expect(page.locator("[data-turn-answer]")).toHaveCount(1); // no turn of their own
    expect(existsSync(file)).toBe(false);
  });
}

// Nobody can agree to what they cannot read.
function reads(entry, width) {
  test(`批准前看得到改什么、写什么、跑什么 ${entry} ${width}`, async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 880 });
    const card = page.locator("[data-approval-card]"), row = page.locator("[data-approval-row]");
    const cut = (where) => where.locator("pre").evaluateAll((all) => all.some((p) => p.scrollHeight > p.clientHeight + 1));
    const decide = async (verdict) => {
      await row.getByRole("button", { name: verdict }).click();
      await expect(row).toHaveCount(0);
    };

    const after = Array.from({ length: 30 }, (_, i) => "新的第 " + (i + 1) + " 行").join("\n");
    await ask(page, request, wants("Edit", { file_path: hubHome + "/a.go", old_string: "port := 80", new_string: after }));
    await expect(card).toContainText("请求编辑文件：a.go");
    await expect(card).toContainText(hubHome + "/a.go");
    await expect(card).toContainText(/改动前\s*port := 80[\s\S]*改动后\s*新的第 1 行/);
    await expect(card.getByRole("button", { name: "展开", exact: true })).toBeVisible();
    await capture(page, "edit-chat");
    await page.goto("/");
    await expect(row).toContainText(/改动前\s*port := 80[\s\S]*改动后\s*新的第 1 行/);
    const more = row.getByRole("button", { name: "展开", exact: true });
    await expect(more).toBeInViewport();
    expect(await cut(row)).toBe(true);
    await capture(page, "edit-folded");
    await more.click();
    await expect(row.getByRole("button", { name: "收起" })).toBeVisible();
    expect(await cut(row)).toBe(false);
    await capture(page, "edit-open");
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await decide("拒绝");

    await ask(page, request, wants("Write", { file_path: hubHome + "/long.txt", content: "长".repeat(20000) }));
    await expect(card).toContainText("写入内容");
    const kept = (await card.getByText(/^长+$/).textContent()).length;
    expect(kept).toBeLessThan(20000);
    await expect(card).toContainText(`还有 ${20000 - kept} 字没显示`);
    await capture(page, "write-chat");
    await page.goto("/");
    await expect(row).toContainText(`还有 ${20000 - kept} 字没显示`);
    await decide("拒绝");

    // Shown and kept with the secret covered. What runs is what Claude wrote.
    const secret = "sk-ant-api03-" + "x1".repeat(20), file = join(hubHome, "secret");
    const thread = await ask(page, request, wants("Bash", { command: `printf %s ${secret} > ${file}`, description: "看一眼状态", dangerouslyDisableSandbox: true, run_in_background: true }));
    await expect(card).toContainText("请求执行终端命令");
    await expect(card).toContainText("Claude 的说明：看一眼状态");
    for (const [where, name] of [[card, "chat"], [row, "home"]]) {
      if (name === "home") await page.goto("/");
      await expect(where).toContainText("$ printf %s [REDACTED] > " + file);
      await expect(where.getByText("绕开沙箱", { exact: true })).toBeVisible();
      await expect(where.getByText("后台运行", { exact: true })).toBeVisible();
      await expect(where).toContainText(/起始目录：\/.+（命令里或之前切换过目录的话，以实际为准）/);
      await capture(page, "command-" + name);
    }
    for (const path of ["approvals", "threads/" + thread]) expect(JSON.stringify(await read(request, path))).not.toContain(secret);
    await decide("批准");
    await expect.poll(() => existsSync(file) && readFileSync(file, "utf8")).toBe(secret);
  });
}

for (const width of [390, 1440]) {
  asks("本机", width);
  reads("本机", width);
  reasons("本机", width);
}
test.describe(() => {
  test.use({ entry: "domain" });
  asks("域名", 390);
  reads("域名", 390);
  reasons("域名", 390);
});

test("还没点就按停止，任务结束，旧的询问作废，再点批准说清楚，什么都没留下", async ({ page, context, request, hubHome }) => {
  const file = join(hubHome, "never");
  const id = await ask(page, request, "打个标记 touch " + file);
  const card = page.locator("[data-approval-card]");
  await expect(card).toContainText("touch " + file);
  const { session } = await read(request, "threads/" + id);
  const mine = () => execFileSync("ps", ["-axo", "command="], { encoding: "utf8" }).split("\n").filter((l) => l.includes(hubHome + "/claude") || l.includes(session.ID));
  expect(mine().length).toBeGreaterThan(1);
  // A page left open elsewhere that has not heard of the stop.
  const stale = await context.newPage();
  await stale.goto("/");
  const old = stale.locator("[data-approval-row]");
  await expect(old).toContainText("touch " + file);
  await stale.route("**/api/v1/approvals?*", (route) => route.abort());
  await page.getByRole("button", { name: "停止执行", exact: true }).click();
  await expect(card).toHaveCount(0);
  await expect(page.locator("[data-system-notice]").filter({ hasText: "已叫停，等你批准的「touch " })).toBeVisible();
  await old.getByRole("button", { name: "批准" }).click();
  await expect(stale.getByRole("status").filter({ hasText: "这一轮已经停止，这一步没有执行" })).toBeVisible();
  await capture(stale, "stale-approve");
  await stale.close();
  await expect.poll(async () => (await read(request, "threads/" + id)).session.Status, { timeout: 15000 }).toBe("interrupted");
  expect(mine()).toEqual([]);
  expect(existsSync(file)).toBe(false);
  await page.goto("/");
  await expect(page.locator("[data-approval-row]")).toHaveCount(0);
});

// Speaks just enough of the device protocol to be online with these executors.
async function device(request, baseURL, name, harnesses) {
  const { token } = await (await request.post("/api/v1/nodes/pair", { data: { name } })).json();
  const socket = new WebSocket(baseURL.replace("http", "ws") + "/ws/node", { headers: { Authorization: "Bearer " + token, "X-Alex-Node-Name": name } });
  await new Promise((resolve, reject) => {
    socket.onerror = () => reject(new Error(name + " could not connect"));
    socket.onmessage = resolve;
    socket.onopen = () => socket.send(JSON.stringify({ jsonrpc: "2.0", id: "reg", method: "node.register", params: { protocol_version: 1, node_name: name, labels: {}, harnesses, last_node_event_seq: 0 } }));
  });
  return () => socket.close();
}

for (const width of [390, 1440]) {
  test(width + "px 不能中途问你的，设备页和选权限的地方都写明", async ({ page, request, baseURL }) => {
    await page.setViewportSize({ width, height: 880 });
    const ready = (Harness, Capabilities) => ({ Harness, Capabilities, Status: "ready" });
    const close = [
      await device(request, baseURL, "granted", [ready("cc", { asks: false }), ready("codex")]),
      await device(request, baseURL, "older", [ready("cc"), ready("agy")]),
    ];
    try {
      const card = async (name, executor) => {
        const { nodes } = await read(request, "nodes");
        await page.goto("/nodes/" + nodes.find((n) => n.Name === name).ID);
        const each = page.locator("main").getByRole("button", { name: executor });
        await expect(each).toBeVisible();
        return each;
      };
      await expect(await card("granted", /Codex/)).not.toContainText("中途问你");
      await expect(await card("granted", /Claude/)).toContainText("这台设备限定了目录，它在这里不能运行命令，也不能中途问你。");
      await capture(page, "granted");
      await expect(await card("older", /Claude/)).toContainText("这台设备的 Alex 版本较旧，它在这里不能中途问你");
      await expect(await card("older", /Antigravity|AGY/i)).toContainText("不能中途问你，碰到要批准的步骤按它自己的规则处理。");
      await capture(page, "old");
      await expect(await card("local", /Claude/)).not.toContainText("中途问你");

      const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "agy" }], is_default: true } });
      expect(tier.ok()).toBeTruthy();
      await page.goto("/c");
      await page.locator("[data-perm-trigger]:visible").click();
      const option = page.locator('[data-perm-option="default"]');
      await expect(option).toContainText("它不能中途问你");
      await page.evaluate(() => Promise.all(document.getAnimations().map((a) => a.finished.catch(() => {}))));
      await expect(option).toBeInViewport({ ratio: 1 });
      await capture(page, "picker");
    } finally {
      for (const each of close) each();
    }
  });
}
