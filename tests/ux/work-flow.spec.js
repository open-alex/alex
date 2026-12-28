import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture, settledPanel } from "./fixture.js";

const question = "分别核对交付时间和费用，再给我一个建议。";
const original = question + "时间方面，请确认仓库说的到货日期是否包括卸货和签收；费用方面，请核对运费、税费有没有遗漏。两份结论不一致时说明原因，别把暂时没有确认的事写成确定的承诺。最后请列出周三收货前还需要我确认的事项。";
const plan = { action: "parallel", parts: [
  { title: "时间核查", question: "核对仓库确认的到货时间" },
  { title: "费用核查", question: "比较含税报价与预算上限" },
] };
const answers = ["周三送达，仓库已经确认。", "含税合计 123 元。"];
const final = "建议周三收货，123 元在预算内。";

// The local Claude stand-in only requests the work. Alex creates all threads,
// delivers the independent prompts and routes their replies back to the parent.
// Both branches must reach the CLI before the test releases either of them.
const claude = `#!${process.execPath}
const args = process.argv;
if (!args.includes("-p")) { console.log("qa"); process.exit(0); }
const fs = require("node:fs");
const arg = name => args.includes(name) ? args[args.indexOf(name) + 1] : "";
const prompt = arg("--"), mode = arg("--permission-mode");
const log = (what) => fs.appendFileSync(__dirname + "/flow-calls", JSON.stringify({what,mode}) + "\\n");
const emit = body => console.log(JSON.stringify(body));
const result = text => emit({type:"result", result:text, usage:{input_tokens:3,output_tokens:2}});
const plan = ${JSON.stringify(plan)}, answers = ${JSON.stringify(answers)};
emit({type:"system",subtype:"init",session_id:arg("--resume") || "private-flow-" + process.pid,permissionMode:mode});
if (prompt.includes("核查结果（JSON）")) {
  if (!answers.every(a => prompt.includes(a)) || !prompt.includes(${JSON.stringify(original)})) throw Error("incomplete synthesis input");
  log("summary");
  result(${JSON.stringify(final)});
} else if (prompt.includes("只读核查员")) {
  const tasks = plan.parts.map(p => prompt.includes(p.question));
  if (tasks.filter(Boolean).length !== 1) throw Error("branch received unrelated work");
  const i = tasks.indexOf(true);
  log("branch-" + i);
  (function finish() {
    if (!fs.existsSync(__filename)) return;
    if (!fs.existsSync(__dirname + "/release-" + i)) return setTimeout(finish, 40);
    result(answers[i]);
  })();
} else if (prompt.includes(${JSON.stringify(question)})) {
  const alex = JSON.parse(fs.readFileSync(arg("--mcp-config"), "utf8")).mcpServers.alex;
  const input = [["initialize",{}],["tools/call",{name:"alex_owner_request",arguments:plan}]]
    .map(([method,params],i) => JSON.stringify({jsonrpc:"2.0",id:i+1,method,params})+"\\n").join("");
  const raw = require("node:child_process").execFileSync(alex.command,alex.args,{input,encoding:"utf8",env:{...process.env,...alex.env}});
  const reply = raw.trim().split("\\n").map(JSON.parse).find(m => m.id === 2);
  if (!reply?.result || reply.result.isError) throw Error("plan was not accepted");
  log("parent");
  result("我会分别核对时间和费用。");
} else {
  result("交付核查");
}`;

test.use({ entry: "domain", sealed: true });
const button = (where, name) => where.getByRole("button", { name, exact: true });
const diagram = (page) => page.getByRole("dialog", { name: "流程图", exact: true });
const part = (dialog, number) => dialog.locator(`[data-flow-part="${number}"]`);
const layout = (dialog, name) => dialog.getByRole("radiogroup", { name: "流程图布局" }).getByRole("radio", { name, exact: true });

// Compare screen coordinates, including the transform of the SVG. Several
// connectors may share the trunk, but none may cross the inside of a card.
async function checkLayout(dialog, mode, count = 2) {
  await expect(layout(dialog, mode === "tree" ? "树状" : "并排")).toBeChecked();
  await expect(dialog.getByRole("tree", { name: count === 1 ? "参与设备" : "并行分支", exact: true })).toBeVisible();
  const map = dialog.locator(`[data-layout="${mode}"]`);
  await expect(map.locator("[data-flow-part]")).toHaveCount(count);
  await settledPanel(dialog);
  await expect.poll(() => map.evaluate((map, { mode, count }) => {
    const tree = mode === "tree";
    const graph = map.querySelector(tree ? ".ui-agt" : ".ui-agf");
    if (!graph) return "missing graph";
    const wide = graph.hasAttribute("data-wide");
    if (count === 2 && map.clientWidth >= 320 && !wide) return "unexpected stacked layout";
    const boxes = [...graph.querySelectorAll(tree ? ".ui-agt__node" : ".ui-agf__main,.ui-agf__sub")].map(n => n.getBoundingClientRect());
    const [root, ...children] = boxes;
    if (boxes.length !== count + 1 || boxes.some(b => !b.width || !b.height)) return "missing node";
    const body = map.closest(".ui-dlgc__body");
    if (!body || body.scrollWidth > body.clientWidth + 1) return "horizontal overflow";
    const summary = map.closest("[data-work-flow]").querySelector("[data-flow-summary]").getBoundingClientRect();
    if (boxes.some(b => b.bottom > summary.top + 1)) return "summary overlaps nodes";
    for (const [i, b] of boxes.entries()) {
      if (boxes.slice(i + 1).some(c => Math.min(b.right, c.right) > Math.max(b.left, c.left) + 1
        && Math.min(b.bottom, c.bottom) > Math.max(b.top, c.top) + 1)) return `overlap at node ${i}`;
    }
    if (wide && tree && count > 1 && Math.abs(children[0].top - children[1].top) > 2) return "tree children not aligned";
    if (children.some(b => wide && !tree ? b.left < root.right : b.top < root.bottom)) return "wrong direction";
    const paths = [...graph.querySelectorAll(tree ? "path.ui-agt__link" : "path.ui-agf__link")];
    // The wide tree uses an extra vertical stem between root and branches.
    if (paths.length !== count + Number(wide && tree)) return `got ${paths.length} links`;
    const touches = (p, b) => p.x >= b.left - 2 && p.x <= b.right + 2 && p.y >= b.top - 2 && p.y <= b.bottom + 2;
    const connected = new Set();
    let fromRoot = false;
    for (const path of paths) {
      const len = path.getTotalLength(), matrix = path.getScreenCTM();
      const css = getComputedStyle(path);
      if (!matrix || len < 1 || css.stroke === "none" || !path.checkVisibility({ opacityProperty: true, visibilityProperty: true })) return "invisible link";
      const at = d => path.getPointAtLength(d).matrixTransform(matrix);
      fromRoot ||= touches(at(0), root);
      const to = at(len);
      children.forEach((child, i) => { if (touches(to, child)) connected.add(i); });
      for (let d = 0; d <= len; d += 1) {
        const p = at(d);
        const crossed = boxes.findIndex(b => p.x > b.left + 2 && p.x < b.right - 2 && p.y > b.top + 2 && p.y < b.bottom - 2);
        if (crossed !== -1) return `wire crosses node ${crossed}`;
      }
    }
    return fromRoot && connected.size === count ? "ok" : "detached connector";
  }, { mode, count }), { message: `${mode} 连线应连接每个分支，节点和线不能重叠` }).toBe("ok");
}

async function switchLayout(dialog, mode, count = 2) {
  await layout(dialog, mode === "tree" ? "树状" : "并排").click();
  await checkLayout(dialog, mode, count);
}

async function foldBranches(page, dialog) {
  const collapse = button(dialog, "收起分支");
  await expect(collapse).toHaveAttribute("aria-expanded", "true");
  await collapse.click();
  const expand = button(dialog, "展开分支");
  await expect(expand).toHaveAttribute("aria-expanded", "false");
  await expect(dialog.locator("[data-flow-part],path.ui-agt__link")).toHaveCount(0);
  await expect(dialog.locator("[data-flow-root]")).toBeVisible();
  await expect(dialog.locator("[data-flow-summary]")).toHaveAttribute("data-state", "waiting");
  // Slow only the compositor while sampling a real expansion, as in motion.spec.js.
  const clock = await page.context().newCDPSession(page);
  try {
    await clock.send("Animation.setPlaybackRate", { playbackRate: 0.35 });
    await expand.click();
    await page.waitForFunction(() => {
      const card = document.querySelector('.ui-agt__node[data-depth="1"]');
      const opacity = card && Number(getComputedStyle(card).opacity);
      return opacity > 0.08 && opacity < 0.95;
    }, null, { timeout: 4000 });
    await capture(page, "expanding");
  } finally {
    await clock.send("Animation.setPlaybackRate", { playbackRate: 1 });
    await clock.detach();
  }
  await expect(collapse).toHaveAttribute("aria-expanded", "true");
  await checkLayout(dialog, "tree");
}
const detail = async (request, id) => {
  const res = await request.get("/api/v1/threads/" + id);
  expect(res.ok()).toBeTruthy();
  return res.json();
};
const calls = async (home) => {
  try { return (await readFile(join(home, "flow-calls"), "utf8")).trim().split("\n").map(JSON.parse); }
  catch (error) { if (error.code === "ENOENT") return []; throw error; }
};

async function openFlow(page) {
  if (page.viewportSize().width < 768) {
    await button(page.locator("header.hm-mtop"), "更多").click();
    await page.getByRole("menuitem", { name: "流程图", exact: true }).click();
  } else {
    await button(page, "查看流程图").click();
  }
  const dialog = diagram(page);
  await settledPanel(dialog);
  await expect(dialog.locator("[data-work-flow]")).toHaveCount(1);
  expect(await dialog.locator(".ui-dlgc__body").evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
  return dialog;
}

async function jump(page, from, path) {
  await expect(from).toHaveAttribute("href", path);
  await from.click();
  await expect(diagram(page)).toHaveCount(0);
  await expect(page).toHaveURL(path);
}

async function begin(page, request, hubHome, source = question) {
  expect((await request.patch("/api/v1/nodes/local", { data: { turns: 4 } })).ok()).toBeTruthy();
  expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } })).ok()).toBeTruthy();
  await page.goto("/c");
  await expect(button(page, "查看流程图")).toHaveCount(0);
  await page.locator("main textarea:visible").fill(source);
  await button(page, "发送消息").click();
  await expect(page).toHaveURL(/\/c\/thr_/);
  const root = new URL(page.url()).pathname.split("/").at(-1);
  await expect.poll(async () => (await calls(hubHome)).map(c => c.what).sort(), { timeout: 25_000 }).toEqual(["branch-0", "branch-1", "parent"]);
  const started = await calls(hubHome);
  expect(started[0].what).toBe("parent");
  expect(started.slice(1).map(c => c.mode)).toEqual(["plan", "plan"]);
  const dialog = await openFlow(page);
  const graph = dialog.locator("[data-work-flow]");
  await expect(graph).toHaveAttribute("data-state", "running");
  const flow = (await detail(request, root)).flows[0];
  const title = source === question ? question : source.slice(0, 40) + "…";
  expect(flow).toMatchObject({ kind: "parallel", root, state: "running", title });
  expect(flow.source_id).toMatch(/^msg_/);
  expect(flow.parts.map(p => p.title)).toEqual(plan.parts.map(p => p.title));
  const ids = flow.parts.map(p => p.thread_id);
  expect(new Set([root, ...ids]).size).toBe(3);
  await expect(graph).toHaveAttribute("data-work-flow", flow.id);
  await expect(dialog.locator("[data-flow-root]")).toContainText(question);
  await expect(dialog.locator("[data-flow-root]")).toHaveAttribute("aria-current", "page");
  await expect(dialog.locator("[data-flow-part]")).toHaveCount(2);
  await expect(dialog.locator("[data-flow-summary]")).toHaveCount(1);
  await expect(dialog.locator("[data-flow-summary]")).toHaveAttribute("data-state", "waiting");
  for (const [i, id] of ids.entries()) {
    expect(id).toMatch(/^thr_/);
    await expect(part(dialog, i + 1)).toContainText(plan.parts[i].title);
    await expect(part(dialog, i + 1)).toHaveAttribute("href", "/c/" + id);
    await expect(part(dialog, i + 1)).toHaveAttribute("data-state", "running");
  }
  await expect(button(dialog, "停止分工")).toBeEnabled();
  return { root, ids, dialog, id: flow.id, sourceID: flow.source_id };
}

for (const width of [390, 1440]) test.describe(width + "px", () => {
  test.use({ claude, viewport: { width, height: 900 }, hasTouch: width < 768, isMobile: width < 768 });
  test("主问题分开核查，回看两个分支与同一条汇总，重启后链接不丢", async ({ page, request, hubHome, site }) => {
    test.setTimeout(90_000);
    const { root, ids, dialog, id, sourceID } = await begin(page, request, hubHome, original);
    await checkLayout(dialog, "tree");
    await capture(page, "active");
    await foldBranches(page, dialog);
    await switchLayout(dialog, "fleet");
    await capture(page, "fleet");
    await page.emulateMedia({ colorScheme: "dark" });
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await settledPanel(dialog);
    await capture(page, "fleet-dark");
    await page.emulateMedia({ colorScheme: "light" });
    await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
    await jump(page, part(dialog, 1), "/c/" + ids[0]);
    await openFlow(page);
    await expect(part(dialog, 1)).toHaveAttribute("aria-current", "page");
    await expect(button(dialog, "停止分工")).toHaveCount(0);
    await jump(page, dialog.locator("[data-flow-root]"), "/c/" + root);
    await openFlow(page);
    await writeFile(join(hubHome, "release-0"), "");
    await expect(part(dialog, 1)).toHaveAttribute("data-state", "done", { timeout: 20_000 });
    await expect(part(dialog, 2)).toHaveAttribute("data-state", "running");
    expect(await calls(hubHome)).toHaveLength(3);
    await writeFile(join(hubHome, "release-1"), "");
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-state", "done", { timeout: 25_000 });
    await expect(dialog.locator("[data-flow-summary]")).toHaveAttribute("data-state", "done");
    await expect(dialog.locator("[data-flow-summary]")).toContainText(final);
    await checkLayout(dialog, "tree");
    await expect(button(dialog, "停止分工")).toHaveCount(0);
    const finished = (await detail(request, root)).flows[0];
    expect(finished).toMatchObject({ id, root, state: "done", source_id: sourceID });
    expect(finished.reply_id).toMatch(/^msg_/);
    const result = "/c/" + root + "?reply=" + finished.reply_id;
    await expect(dialog.locator("[data-flow-summary]")).toHaveAttribute("href", result);
    for (const [i, p] of finished.parts.entries()) {
      expect(p).toMatchObject({ state: "done", thread_id: ids[i] });
      expect(p.reply_id).toMatch(/^msg_/);
      await expect(part(dialog, i + 1)).toContainText(answers[i]);
      await expect(part(dialog, i + 1)).toHaveAttribute("href", "/c/" + ids[i] + "?reply=" + p.reply_id);
    }
    await settledPanel(dialog);
    await capture(page, "finished");
    await switchLayout(dialog, "fleet");
    await expect(dialog.locator("[data-flow-summary]")).toHaveAttribute("href", result);
    await capture(page, "fleet-finished");
    await button(dialog, "关闭").click();
    await expect(diagram(page)).toHaveCount(0);
    await site.restart();
    await page.reload();
    await openFlow(page);
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-work-flow", id);
    const source = dialog.locator("[data-flow-source]");
    await expect(source).toBeVisible();
    await jump(page, source, "/c/" + root + "?reply=" + sourceID);
    const found = page.locator(`#reply-${sourceID}.is-highlighted [data-user-message]`);
    await expect(found).toContainText(original);
    await expect(found).toBeInViewport();
    await capture(page, "original");
    await openFlow(page);
    await switchLayout(dialog, "fleet");
    await jump(page, part(dialog, 2), "/c/" + ids[1] + "?reply=" + finished.parts[1].reply_id);
    await expect(page.getByRole("main")).toContainText(answers[1]);
    await openFlow(page);
    await expect(part(dialog, 2)).toHaveAttribute("aria-current", "page");
    await jump(page, dialog.locator("[data-flow-summary]"), result);
    await expect(page.getByRole("main")).toContainText(final);
    const jobs = await calls(hubHome);
    expect(jobs).toHaveLength(4);
    expect(jobs.at(-1)).toEqual({ what: "summary", mode: "plan" });
  });
});

test.describe("定向停止", () => {
  test.use({ claude, viewport: { width: 1440, height: 900 } });
  test("从主对话停止当前分工，回读终态后不再汇总", async ({ page, request, hubHome }) => {
    test.setTimeout(60_000);
    const { root, id, dialog } = await begin(page, request, hubHome);
    const sent = page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === "/api/v1/threads/" + root + "/interrupt");
    await button(dialog, "停止分工").click();
    const response = await sent;
    expect(new URL(response.url()).searchParams.get("flow")).toBe(id);
    expect(response.ok()).toBeTruthy();
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-state", "stopped", { timeout: 20_000 });
    await expect(button(dialog, "停止分工")).toHaveCount(0);
    await page.reload();
    await openFlow(page);
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-state", "stopped");
    expect((await detail(request, root)).flows[0].reply_id).toBeFalsy();
    expect(await calls(hubHome)).toHaveLength(3);
  });
});

test("重新认识只在同意后读取历史，流程图能返回访谈主对话", async ({ page, request, hubHome }) => {
  test.setTimeout(70_000);
  const home = join(hubHome, ".claude", "projects", "sample");
  await mkdir(home, { recursive: true });
  const past = { type: "user", uuid: "sample-1", sessionId: "sample", cwd: join(hubHome, "sample"),
    timestamp: new Date(Date.now() - 86400000).toISOString(), entrypoint: "cli", promptSource: "typed",
    origin: { kind: "human" }, message: { role: "user", content: "改数据库之前先问我" } };
  await writeFile(join(home, "sample.jsonl"), JSON.stringify(past) + "\n");
  await page.goto("/c");
  await page.locator("main textarea:visible").fill("整理资料");
  await button(page, "发送消息").click();
  await expect(page.getByText("ack: 整理资料")).toBeVisible();
  await page.goto("/settings");
  await page.getByLabel("我的称呼").fill("小林");
  await button(page, "保存设置").click();
  await expect(page.getByRole("status")).toContainText("已保存");
  await button(page.getByRole("region", { name: "重新认识一下" }), "开始").click();
  await expect(page.getByText(/^我们重新认识一下/)).toBeVisible();
  const root = new URL(page.url()).pathname.split("/").at(-1);
  await button(page, "看看以前的对话").click();
  await expect(button(page, "可以看")).toBeVisible();
  expect((await detail(request, root)).flows ?? []).toEqual([]);
  await button(page, "可以看").click();
  await expect(page.getByRole("region", { name: "互相认识", exact: true })).toHaveAttribute("data-meet", "draft", { timeout: 40_000 });
  const { flows } = await detail(request, root);
  const flow = flows.find(item => item.kind === "meet");
  expect(flow).toMatchObject({ root, state: "draft" });
  expect(flow.parts).toHaveLength(1);
  expect(flow.parts[0]).toMatchObject({ state: "done", title: "local" });
  await openFlow(page);
  const dialog = diagram(page);
  await checkLayout(dialog, "tree", 1);
  await expect(button(dialog, "停止分工")).toHaveCount(0);
  await capture(page, "meeting");
  await switchLayout(dialog, "fleet", 1);
  await capture(page, "meeting-fleet");
  await button(dialog, "关闭").click();
  await expect(dialog).toHaveCount(0);
  await page.setViewportSize({ width: 390, height: 900 });
  await openFlow(page);
  await switchLayout(dialog, "tree", 1);
  await capture(page, "meeting-390");
  await switchLayout(dialog, "fleet", 1);
  await capture(page, "meeting-fleet-390");
  await jump(page, part(dialog, 1), "/c/" + flow.parts[0].thread_id);
  await openFlow(page);
  await jump(page, dialog.locator("[data-flow-root]"), "/c/" + root);
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "不保存").click();
  await expect(page.getByRole("region", { name: "画像回顾" })).toContainText("未采用");
  await page.reload();
  await openFlow(page);
  await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-state", "skipped");
  await expect(dialog.locator("[data-flow-summary]")).toContainText("未采用");
  await expect(dialog).not.toContainText("改数据库之前先问我");
  await expect(part(dialog, 1)).toHaveAttribute("href", "/c/" + flow.parts[0].thread_id);
  await capture(page, "meeting-history");
});

// Exercise the rendering of several existing records without scheduling more
// model calls. The real dispatch and restart are covered above.
test("回看多次分工，四个分支和不完整的回复在窄屏也能区分", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce", colorScheme: "dark" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/c");
  await page.locator("main textarea:visible").fill("梳理周三的交付事项");
  await button(page, "发送消息").click();
  await expect(page.getByText("ack: 梳理周三的交付事项")).toBeVisible();
  const root = new URL(page.url()).pathname.split("/").at(-1);
  const parts = [
    { title: "到货日期与仓库签收时间核对", state: "done", preview: "周三到货，下午四点前可以签收。" },
    { title: "预算与含税报价", state: "done", detail: "这条核查问题不能代替已撤回的回复" },
    { title: "运输费用", state: "failed", why: "没有收到可核对的回复" },
    { title: "发票抬头", state: "stopped" },
  ];
  const flows = [4, 3].map(n => ({
    id: "flow-" + n, kind: "parallel", root, title: "交付核查 " + n, state: "partial", parts: parts.slice(0, n),
  }));
  await page.route("**/api/v1/threads/" + root, async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), flows } });
  });
  await page.reload();
  const dialog = await openFlow(page);
  const records = dialog.getByRole("combobox", { name: "分工记录" });
  await checkLayout(dialog, "tree", 4);
  await expect(dialog.locator(".ui-agt")).toHaveAttribute("data-wide", "");
  await expect(dialog).not.toContainText(parts[1].detail);
  await expect(part(dialog, 2)).not.toHaveAttribute("href", /./);
  await expect(part(dialog, 3)).toContainText(parts[2].why);
  await expect(dialog.locator("[data-flow-summary]")).toContainText("部分完成");
  await capture(page, "four-branches");
  await records.selectOption("flow-3");
  await checkLayout(dialog, "tree", 3);
  await expect(dialog.locator(".ui-agt")).toHaveAttribute("data-wide", "");
  await expect(dialog).not.toContainText(parts[3].title);
  await switchLayout(dialog, "fleet", 3);
  await records.selectOption("flow-4");
  await checkLayout(dialog, "fleet", 4);
  await page.setViewportSize({ width: 390, height: 780 });
  await checkLayout(dialog, "fleet", 4);
  await capture(page, "four-narrow");
  await switchLayout(dialog, "tree", 4);
  await page.setViewportSize({ width: 320, height: 700 });
  await checkLayout(dialog, "tree", 4);
  await switchLayout(dialog, "fleet", 4);
});
