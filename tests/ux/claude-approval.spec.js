import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { asking as claude } from "./asking.js";
import { test, expect, capture } from "./fixture.js";
import { bar, mine as said, mode, openBar, waits } from "./home.js";

test.use({ initialPermission: "auto", claude, trace: "off" });

const web = { "X-Alex-Web": "1" };
const read = async (request, path) => (await request.get("/api/v1/" + path, { headers: web })).json();

// The owner picks Claude for the job and says it on the conversation page.
async function ask(page, request, text) {
  const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } });
  expect(tier.ok()).toBeTruthy();
  await page.goto("/c");
  await page.locator("main .composer-editor [role=textbox]:visible").fill(text);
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
    await openBar(page);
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

// A refusal answers only the approval. Unrelated messages still take their own turns.
function followups(entry, width) {
  test(`等批准时补的话，点拒绝只回答审批，补的话另起一轮 ${entry} ${width}`, async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 880 });
    const file = join(hubHome, "old");
    const thread = await ask(page, request, "打个标记 touch " + file);
    const card = page.locator("[data-approval-card]");
    await expect(card).toContainText("touch " + file);
    await page.locator("main .composer-editor [role=textbox]:visible").fill("说明文件不用动，那段改回去");
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    const waiting = waits(page);
    await expect(waiting).toContainText("说明文件不用动，那段改回去");
    await expect(waiting.getByRole("status")).toHaveText("它在等你批准，请先点那张批准卡片，这句随后送到");
    await capture(page, "words-wait");
    await card.getByRole("button", { name: "拒绝" }).click();
    await expect(page.getByText("办好了")).toBeVisible();
    await expect(waiting).toHaveCount(0);
    await expect(page.locator("[data-user-message]").filter({ hasText: "说明文件不用动，那段改回去" })).toHaveCount(1);
    await capture(page, "words-next-turn");
    await expect.poll(async () => (await read(request, "threads/" + thread)).session.Status).toBe("completed");
    await expect(page.locator("[data-turn-answer]")).toHaveText([/^没有执行：本人没有同意/, "办好了"]);
    await expect(page.locator("[data-turn-answer]").first()).not.toContainText("说明文件不用动，那段改回去");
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
      await expect(row).toContainText("已" + verdict);
    };

    const after = Array.from({ length: 30 }, (_, i) => "新的第 " + (i + 1) + " 行").join("\n");
    await ask(page, request, wants("Edit", { file_path: hubHome + "/a.go", old_string: "port := 80", new_string: after }));
    await expect(card).toContainText("请求编辑文件：a.go");
    await expect(card).toContainText(hubHome + "/a.go");
    await expect(card).toContainText(/改动前\s*port := 80[\s\S]*改动后\s*新的第 1 行/);
    await expect(card.getByRole("button", { name: "展开", exact: true })).toBeVisible();
    await capture(page, "edit-chat");
    await page.goto("/");
    await openBar(page);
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
    for (const [where, name] of [[card, "chat"], [row, "home"]]) {
      if (name === "home") { await page.goto("/"); await openBar(page); }
      expect((await where.getByText(/^长+$/).textContent()).length, "一个字都没少").toBe(20000);
      await expect(where).toContainText(/还有 \d+ 行没显示/);
      await expect(where.getByRole("button", { name: "批准" })).toBeEnabled();
      await capture(page, "write-" + name);
      await where.getByRole("button", { name: "展开", exact: true }).click();
      expect(await cut(where)).toBe(false);
      await expect(where).not.toContainText("没显示");
      await expect(where.getByRole("button", { name: "批准" })).toBeEnabled();
    }
    await decide("拒绝");

    // Shown and kept with the secret covered. What runs is what Claude wrote.
    const secret = "sk-ant-api03-" + "x1".repeat(20), file = join(hubHome, "secret");
    const thread = await ask(page, request, wants("Bash", { command: `printf %s ${secret} > ${file}`, description: "看一眼状态", dangerouslyDisableSandbox: true, run_in_background: true }));
    await expect(card).toContainText("请求执行终端命令");
    await expect(card).toContainText("Claude 的说明：看一眼状态");
    for (const [where, name] of [[card, "chat"], [row, "home"]]) {
      if (name === "home") { await page.goto("/"); await openBar(page); }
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
  followups("本机", width);
}
test.describe(() => {
  test.use({ entry: "domain" });
  asks("域名", 390);
  reads("域名", 390);
  followups("域名", 390);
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
  await openBar(stale);
  const old = stale.locator("[data-approval-row]");
  await expect(old).toContainText("touch " + file);
  await stale.route(/\/api\/v1\/(approvals\?|progress)/, (route) => route.abort());
  await page.getByRole("button", { name: "停止执行", exact: true }).click();
  await expect(card).toHaveCount(0);
  await expect(page.locator("[data-system-notice]").filter({ hasText: /已叫停，等你批准的「(touch .+|一条命令（Claude 的说明：打一个标记）)」没有执行。/ })).toBeVisible();
  await old.getByRole("button", { name: "批准" }).click();
  await expect(stale.getByRole("alert").filter({ hasText: "这一轮已经停止，这一步没有执行" })).toBeVisible();
  await capture(stale, "stale-approve");
  await stale.close();
  await expect.poll(async () => (await read(request, "threads/" + id)).session.Status, { timeout: 15000 }).toBe("interrupted");
  expect(mine()).toEqual([]);
  expect(existsSync(file)).toBe(false);
  await page.goto("/");
  await expect(said(page)).toContainText("打个标记");
  await expect(bar(page), "没有在等他的").toHaveCount(0);
});

// Speaks just enough of the device protocol to be online with these executors.
async function device(request, hub, name, harnesses) {
  const { token } = await (await request.post("/api/v1/nodes/pair", { data: { name } })).json();
  const socket = new WebSocket(hub.replace("http", "ws") + "/ws/node", { headers: { Authorization: "Bearer " + token, "X-Alex-Node-Name": name } });
  await new Promise((resolve, reject) => {
    socket.onerror = () => reject(new Error(name + " could not connect"));
    socket.onmessage = resolve;
    socket.onopen = () => socket.send(JSON.stringify({ jsonrpc: "2.0", id: "reg", method: "node.register", params: { protocol_version: 1, node_name: name, labels: {}, harnesses, last_node_event_seq: 0 } }));
  });
  return () => socket.close();
}

function limits(entry, width) {
  test(`不能中途问你的，设备页和选权限的地方都写明 ${entry} ${width}`, async ({ page, request, site }) => {
    await page.setViewportSize({ width, height: 880 });
    const ready = (Harness, Capabilities) => ({ Harness, Capabilities, Status: "ready" });
    const close = [
      await device(request, site.hub, "granted", [ready("cc", { asks: false, edits: "" }), ready("codex", { asks: true, edits: "/work" })]),
      await device(request, site.hub, "checkout", [ready("cc", { asks: false, edits: "/work/site" })]),
      await device(request, site.hub, "older", [ready("cc"), ready("agy")]),
      await device(request, site.hub, "full-tier", [ready("cc", { asks: false, edits: "", full_access: true }), ready("codex", { asks: true, edits: "/work", full_access: true }), ready("agy", { full_access: true })]),
      await device(request, site.hub, "opened", [ready("cc", { asks: true, edits: "", unrestricted: true }), ready("codex", { asks: true, edits: "/work" })]),
    ];
    try {
      const card = async (name, executor) => {
        const { nodes } = await read(request, "nodes");
        await page.goto("/nodes/" + nodes.find((n) => n.Name === name).ID);
        const main = page.locator("main"), id = { Codex: "codex", Claude: "cc", Antigravity: "agy" }[executor];
        await expect(main.locator(`[data-node-runner="${id}"]`)).toBeVisible();
        const limits = main.getByRole("button", { name: "在这台设备上能做到哪一步" });
        if (await limits.count()) await limits.click();
        return main.locator(`[data-runner-limits="${id}"]`);
      };
      const changes = "这台设备限定了目录，目录里的文件会直接改，不会先问。";
      await expect(await card("granted", "Codex")).toContainText(changes);
      const onlyReads = "这台设备限定了目录，Claude 在这里只能读，不能改文件、不能运行命令。";
      const oneDirectory = changes + "Claude 只改 /work/site 里的，别处只能读；不能运行命令。";
      await expect(await card("granted", "Claude")).toContainText(onlyReads);
      await capture(page, "granted");
      const free = "这台设备限定了目录，但你放开了 Claude：替你做事时，它能运行命令、联网，也能读写你的账号在这台设备上碰得到的所有文件。";
      await expect(await card("opened", "Claude")).toContainText(free);
      await expect(await card("opened", "Codex")).toContainText(changes);
      await capture(page, "opened");
      const full = "你许可了「完全放开」：选这一档时，它不受目录限制。";
      await expect(await card("full-tier", "Claude")).toContainText(onlyReads);
      await expect(await card("full-tier", "Claude")).toContainText(full);
      await expect(await card("full-tier", "Codex")).toContainText(full);
      await expect(await card("full-tier", "Antigravity")).toContainText("只能用于「完全放开」");
      await capture(page, "device-opt-in");
      await expect(await card("granted", "Codex")).not.toContainText(full);
      await expect(await card("checkout", "Claude")).toContainText(oneDirectory);
      await expect(await card("older", "Claude")).toContainText("这台设备的 Alex 版本较旧，它在这里不能中途问你");
      await expect(await card("older", "Antigravity")).toContainText("不能中途问你，碰到要批准的步骤按它自己的规则处理。");
      await capture(page, "old");
      await card("local", "Claude");
      await expect(page.locator("main")).not.toContainText("中途问你");

      const menu = page.locator("[data-perm-popover]");
      const limited = (await read(request, "nodes")).nodes.find((n) => n.Name === "full-tier").ID;
      const open = async (path, harness, only) => {
        const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness, ...(only && { allowed_node_ids: [only] }) }], is_default: true } });
        expect(tier.ok()).toBeTruthy();
        await page.goto(path);
        await (await mode(page)).click();
        await expect(menu).toBeVisible();
        await page.evaluate(() => Promise.all(document.getAnimations().filter((a) => a.timeline === document.timeline && a.effect.getTiming().iterations < Infinity).map((a) => a.finished.catch(() => {}))));
      };
      for (const [path, name] of [["/c", "chat"], ["/", "home"]]) {
        // Any of these devices may get the work, so each says what holds there.
        await open(path, "cc");
        await expect(menu).toContainText("granted：" + onlyReads);
        await expect(menu).toContainText("checkout：" + oneDirectory);
        await expect(menu).not.toContainText("local：");
        await expect(menu).not.toContainText("opened：");
        await capture(page, "picker-claude-" + name);
        await open(path, "codex");
        await expect(menu).toContainText("granted：" + changes);
        await capture(page, "picker-codex-" + name);
        await open(path, "agy");
        const option = page.locator('[data-perm-option="default"]');
        await expect(option).toContainText("它动手之前不会问你，所以选「询问」时不交给它，换别的执行器来做");
        await expect(option).toBeInViewport({ ratio: 1 });
        const restriction = "这台设备上的 Antigravity 只能用于「完全放开」。";
        await expect(menu).toContainText("full-tier：" + restriction);
        await expect(menu).not.toContainText("older：" + restriction);
        await capture(page, "picker-" + name);
        await open(path, "agy", limited);
        const automatic = menu.locator('[data-perm-option="auto"]');
        await expect(automatic).toContainText(restriction);
        await expect(automatic).not.toContainText("改文件、跑命令都会直接做");
        await expect(menu.locator('[data-perm-option="bypass"]')).toBeVisible();
        await capture(page, "picker-only-full-" + name);
      }
    } finally {
      for (const each of close) each();
    }
  });
}

limits("本机", 390);
limits("本机", 1440);
test.describe(() => {
  test.use({ entry: "domain" });
  limits("域名", 1066);
});
