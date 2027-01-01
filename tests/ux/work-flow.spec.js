import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture, pickFrom, settledPanel } from "./fixture.js";
import { flow } from "./home.js";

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
const finish = (id, text) => {
  if (!fs.existsSync(__filename)) return;
  if (id === 0 && fs.existsSync(__dirname + "/fail-0"))
    return emit({type:"result",is_error:true,api_error_status:500,terminal_reason:"api_error",result:"API Error: 500 upstream"});
  if (!fs.existsSync(__dirname + "/release-" + id)) return setTimeout(() => finish(id, text), 40);
  result(text);
};
const plan = ${JSON.stringify(plan)}, answers = ${JSON.stringify(answers)};
emit({type:"system",subtype:"init",session_id:arg("--resume") || "private-flow-" + process.pid,permissionMode:mode});
if (prompt.includes("核查结果（JSON）")) {
  if (!answers.every(a => prompt.includes(a)) || !prompt.includes(${JSON.stringify(original)})) throw Error("incomplete synthesis input");
  log("summary");
  finish("summary", ${JSON.stringify(final)});
} else if (prompt.includes("只读核查员")) {
  const tasks = plan.parts.map(p => prompt.includes(p.question));
  if (tasks.filter(Boolean).length !== 1) throw Error("branch received unrelated work");
  const i = tasks.indexOf(true);
  const tool = "read-" + i;
  emit({type:"assistant",message:{id:"inspect-"+i,content:[{type:"tool_use",id:tool,name:"Read",
    input:{file_path:i === 0 ? "签收单.md" : "含税报价单.md"}}]},parent_tool_use_id:null});
  emit({type:"user",message:{role:"user",content:[{type:"tool_result",tool_use_id:tool,
    content:i === 0 ? "仓库可签收" : "含运费与税费"}]},parent_tool_use_id:null});
  log("branch-" + i);
  finish(i, answers[i]);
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
// Measure on screen after the panel has settled. All branches must reach the
// same result, including stacked cards and the shortcut when collapsed.
async function checkLayout(dialog, count = 2) {
  const map = dialog.locator(".wf-map");
  await expect(map).toHaveAttribute("data-layout", "tree");
  await expect(dialog.getByRole("radiogroup", { name: "流程图布局" })).toHaveCount(0);
  await expect(dialog.locator(".ui-agf,[data-layout=fleet]")).toHaveCount(0);
  const graph = map.getByRole("tree", { name: count === 1 ? "参与设备" : "并行分支", exact: true });
  await expect(graph).toBeVisible();
  await expect(graph.locator("[data-flow-part]")).toHaveCount(count);
  await expect(graph.locator(".ui-agt__node [data-flow-root]")).toHaveCount(1);
  await expect(dialog.locator("[data-flow-summary]")).toHaveCount(1);
  await expect(graph.locator(".ui-agt__result [data-flow-summary]")).toBeVisible();
  await settledPanel(dialog);
  await expect.poll(() => graph.evaluate((tree, count) => {
    if (!tree.matches(".ui-agt__tree")) return "missing tree";
    const wide = tree.closest(".ui-agt").hasAttribute("data-wide");
    const map = tree.closest(".wf-map"), body = tree.closest("[data-slot=dialog-content] > .overflow-y-auto, .companion-stream-scroll");
    if (count === 2 && map.clientWidth >= 320 && !wide) return "unexpected stacked layout";
    if (!body || body.scrollWidth > body.clientWidth + 1) return "horizontal overflow";
    const nodes = [...tree.querySelectorAll(".ui-agt__node")];
    const results = tree.querySelectorAll(".ui-agt__result");
    if (nodes.length !== count + 1 || results.length !== 1 || results[0].closest(".ui-agt__node")) return "missing or duplicated card";
    const boxes = [...nodes, results[0]].map(n => n.getBoundingClientRect());
    const root = boxes[0], children = boxes.slice(1, -1), summary = boxes.at(-1);
    if (boxes.some(b => !b.width || !b.height)) return "empty card";
    if (boxes.slice(0, -1).some(b => b.bottom > summary.top)) return "summary not below branches";
    for (const [i, b] of boxes.entries()) {
      if (boxes.slice(i + 1).some(c => Math.min(b.right, c.right) > Math.max(b.left, c.left) + 1
        && Math.min(b.bottom, c.bottom) > Math.max(b.top, c.top) + 1)) return `overlap at card ${i}`;
    }
    if (wide && children.some(b => Math.abs(b.top - children[0].top) > 2)) return "tree children not aligned";
    if (children.some(b => b.top < root.bottom)) return "wrong direction";
    const links = [...tree.querySelectorAll("path.ui-agt__link")];
    const joins = [...tree.querySelectorAll("path.ui-agt__join")];
    // Wide trees have a shared vertical stem above the branch drops.
    if (links.length !== count + Number(wide && count > 0)) return `got ${links.length} links`;
    if (joins.length !== Math.max(1, count)) return `got ${joins.length} joins`;
    if (matchMedia("(prefers-reduced-motion: reduce)").matches &&
        [...nodes, ...links, ...joins].some(el => getComputedStyle(el).animationName !== "none")) return "motion still enabled";
    const edge = (p, b) => p.x >= b.left - 2 && p.x <= b.right + 2 && p.y >= b.top - 2 && p.y <= b.bottom + 2
      && Math.min(Math.abs(p.x - b.left), Math.abs(p.x - b.right), Math.abs(p.y - b.top), Math.abs(p.y - b.bottom)) <= 2;
    const incoming = new Set(), outgoing = new Set();
    let fromRoot = false;
    for (const path of [...links, ...joins]) {
      const len = path.getTotalLength(), matrix = path.getScreenCTM();
      const css = getComputedStyle(path);
      if (!matrix || len < 1 || css.stroke === "none" || !parseFloat(css.strokeWidth) || !Number(css.strokeOpacity)
        || !path.checkVisibility({ opacityProperty: true, visibilityProperty: true })) return "invisible connector";
      const at = d => path.getPointAtLength(d).matrixTransform(matrix);
      const start = at(0), end = at(len);
      if (path.matches(".ui-agt__join")) {
        const i = (count ? children : [root]).findIndex(b => edge(start, b));
        if (i < 0 || !edge(end, summary) || Math.abs(end.y - summary.top) > 2) return "detached join";
        outgoing.add(i);
      } else {
        fromRoot ||= edge(start, root) && Math.abs(start.y - root.bottom) <= 2;
        const i = children.findIndex(b => edge(end, b));
        if (i >= 0) incoming.add(i);
      }
      for (let d = 0; d <= len; d += 1) {
        const p = at(d);
        const crossed = boxes.findIndex(b => p.x > b.left + 2 && p.x < b.right - 2 && p.y > b.top + 2 && p.y < b.bottom - 2);
        if (crossed !== -1) return `wire crosses card ${crossed}`;
      }
    }
    return (!count || fromRoot) && incoming.size === count && outgoing.size === joins.length ? "ok" : "incomplete wiring";
  }, count), { message: "每个分支都要从主问题连到同一条汇总，连线不能横穿卡片" }).toBe("ok");
}

// Keep Chromium's compositor clock. WebKit exposes the actual CSS animations
// through the Web Animations API, including nodes added after the click.
async function duringMotion(page, rate, act) {
  if (page.context().browser().browserType().name() !== "webkit") {
    const clock = await page.context().newCDPSession(page);
    try {
      await clock.send("Animation.setPlaybackRate", { playbackRate: rate });
      await act();
    } finally {
      await clock.send("Animation.setPlaybackRate", { playbackRate: 1 });
      await clock.detach();
    }
    return;
  }
  const runner = await page.evaluateHandle(rate => {
    const speeds = new Map();
    let frame;
    function sample() {
      const tree = document.querySelector("[data-slot=dialog-content] .ui-agt");
      for (const animation of tree?.getAnimations({ subtree: true }) ?? []) {
        if (speeds.has(animation) || animation.playState !== "running" ||
            !Number.isFinite(animation.effect?.getComputedTiming().endTime)) continue;
        speeds.set(animation, animation.playbackRate);
        animation.updatePlaybackRate(rate);
      }
      frame = requestAnimationFrame(sample);
    }
    sample();
    return () => {
      cancelAnimationFrame(frame);
      for (const [animation, speed] of speeds) {
        if (animation.playState === "running") animation.updatePlaybackRate(speed);
      }
    };
  }, rate);
  try {
    await act();
  } finally {
    await runner.evaluate(restore => restore());
    await runner.dispose();
  }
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
  await checkLayout(dialog, 0);
  await capture(page, "collapsed");
  await duringMotion(page, 0.35, async () => {
    await expand.click();
    await page.waitForFunction(() => {
      const card = document.querySelector('[data-slot=dialog-content] .ui-agt__node[data-depth="1"]');
      const opacity = card && Number(getComputedStyle(card).opacity);
      return opacity > 0.08 && opacity < 0.95;
    }, null, { timeout: 4000 });
    await capture(page, "expanding");
  });
  await expect(collapse).toHaveAttribute("aria-expanded", "true");
  await checkLayout(dialog);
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
  await flow(page);
  const dialog = diagram(page);
  await settledPanel(dialog);
  await expect(dialog.locator("[data-work-flow]")).toHaveCount(1);
  expect(await dialog.locator("> .overflow-y-auto").evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
  return dialog;
}

async function jump(page, from, path) {
  await expect(from).toHaveAttribute("href", path);
  await from.click();
  await expect(diagram(page)).toHaveCount(0);
  await expect(page).toHaveURL(path);
}

const files = ["签收单.md", "含税报价单.md"];
async function inspectTool(page, i) {
  const steps = page.locator("main [data-trace-disclosure]");
  await expect(steps).toHaveCount(1);
  const reveal = steps.locator("button[aria-expanded]").first();
  if (await reveal.getAttribute("aria-expanded") === "false") await reveal.click();
  await expect(reveal).toHaveAttribute("aria-expanded", "true");
  const tool = steps.locator("[data-trace-status]").filter({ hasText: files[i] });
  await expect(tool).toBeVisible();
  await expect(steps).not.toContainText(files[1-i]);
  return { steps, tool };
}

async function begin(page, request, hubHome, source = question) {
  expect((await request.patch("/api/v1/nodes/local", { data: { turns: 4 } })).ok()).toBeTruthy();
  expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } })).ok()).toBeTruthy();
  await page.goto("/c");
  await expect(button(page, "查看流程图")).toHaveCount(0);
  await page.locator("main .composer-editor [role=textbox]:visible").fill(source);
  await button(page, "发送消息").click();
  await expect(page).toHaveURL(/\/c\/thr_/);
  const root = new URL(page.url()).pathname.split("/").at(-1);
  await expect.poll(async () => (await calls(hubHome)).map(c => c.what).sort(), { timeout: 25_000 }).toEqual(["branch-0", "branch-1", "parent"]);
  const started = await calls(hubHome);
  expect(started[0].what).toBe("parent");
  expect(started.slice(1).map(c => c.mode)).toEqual(["plan", "plan"]);
  const inline = page.locator("main [data-inline-flow]");
  await expect(inline).toHaveCount(1);
  await expect(inline.locator("a[data-flow-part]")).toHaveCount(2);
  await expect(inline.locator("[data-flow-summary]")).toHaveAttribute("data-state", "waiting");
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
    await expect(part(inline, i + 1)).toHaveAttribute("href", "/c/" + id);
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
    await checkLayout(dialog);
    await capture(page, "active");
    await foldBranches(page, dialog);
    await page.emulateMedia({ colorScheme: "dark" });
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await checkLayout(dialog);
    await capture(page, "active-dark");
    await page.emulateMedia({ colorScheme: "light" });
    await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
    await jump(page, part(dialog, 1), "/c/" + ids[0]);
    const origin = page.locator("main [data-flow-origin]");
    await expect(origin).toHaveAttribute("data-flow-origin", id);
    await expect(origin).toContainText(plan.parts[0].title);
    await expect(origin.locator("[data-flow-source]")).toHaveAttribute("href", "/c/" + root + "?reply=" + sourceID);
    await expect(origin.locator("[data-return-summary]")).toHaveCount(0);
    await openFlow(page);
    await expect(part(dialog, 1)).toHaveAttribute("aria-current", "page");
    await expect(button(dialog, "停止分工")).toHaveCount(0);
    await jump(page, dialog.locator("[data-flow-root]"), "/c/" + root);
    await openFlow(page);
    await writeFile(join(hubHome, "release-0"), "");
    await expect(part(dialog, 1)).toHaveAttribute("data-state", "done", { timeout: 20_000 });
    await expect(part(dialog, 2)).toHaveAttribute("data-state", "running");
    const summary = dialog.locator("[data-flow-summary]");
    await expect(summary).toHaveAttribute("data-state", "waiting");
    await expect(summary).not.toHaveAttribute("href", /./);
    await expect(part(dialog, 1)).toContainText(answers[0]);
    await checkLayout(dialog);
    await capture(page, "one-ready");
    expect(await calls(hubHome)).toHaveLength(3);
    await writeFile(join(hubHome, "release-1"), "");

    // Hold the final CLI response until the graph and its receipt agree.
    await expect.poll(async () => (await calls(hubHome)).at(-1), { timeout: 25_000 }).toEqual({ what: "summary", mode: "plan" });
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-state", "merging", { timeout: 20_000 });
    await expect(summary).toHaveAttribute("data-state", "merging");
    await expect(summary).toContainText("汇总中");
    await expect(summary).not.toContainText(final);
    await expect(summary).not.toHaveAttribute("href", /./);
    const merging = (await detail(request, root)).flows[0];
    expect(merging).toMatchObject({ id, root, state: "merging", source_id: sourceID });
    expect(merging.reply_id).toBeFalsy();
    for (const [i, p] of merging.parts.entries()) {
      expect(p).toMatchObject({ thread_id: ids[i], state: "done", preview: answers[i] });
      expect(p.reply_id).toMatch(/^msg_/);
      await expect(part(dialog, i + 1)).toHaveAttribute("href", "/c/" + ids[i] + "?reply=" + p.reply_id);
    }
    await checkLayout(dialog);
    await capture(page, "merging");
    await writeFile(join(hubHome, "release-summary"), "");
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-state", "done", { timeout: 25_000 });
    await expect(dialog.locator("[data-flow-summary]")).toHaveAttribute("data-state", "done");
    await expect(dialog.locator("[data-flow-summary]")).toContainText(final);
    await checkLayout(dialog);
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
    await page.emulateMedia({ colorScheme: "dark" });
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await checkLayout(dialog);
    await expect(summary).toHaveAttribute("href", result);
    await capture(page, "finished-dark");
    await button(dialog, "关闭").click();
    await expect(diagram(page)).toHaveCount(0);
    await site.restart();
    await page.reload();
    const inline = page.locator(`main [data-inline-flow="${id}"]`);
    await expect(inline).toBeVisible();
    // 全做完了：结论排在前面，分工收成一行，点开才看到图。
    const fold = inline.locator(".wf-switch");
    await expect(fold).toHaveAttribute("aria-expanded", "false");
    await expect(inline.locator("[data-flow-summary]")).toHaveCount(0);
    await expect(inline.locator("xpath=preceding-sibling::*[1]"), "结论在这一行前面").toContainText(final);
    await expect(page.locator("main").getByText(final, { exact: true })).toHaveCount(1);
    await fold.click();
    await expect(fold).toHaveAttribute("aria-expanded", "true");
    await expect(inline.locator("[data-flow-summary]")).toHaveAttribute("href", result);
    await checkLayout(inline);
    await expect(page.locator("main [data-system-notice]").filter({ hasText: "正在汇总" })).toHaveCount(0);
    await capture(page, "inline-branches");
    // Keep the original draft and follow each real thread, not a local copy of the preview.
    const composer = page.locator("main .composer-editor [role=textbox]:visible");
    await composer.fill("待核对发票抬头");
    for (const [i, branch] of finished.parts.entries()) {
      const link = part(inline, i + 1);
      await expect(link).toContainText("查看子会话");
      await jump(page, link, "/c/" + ids[i] + "?reply=" + branch.reply_id);
      await expect(origin).toHaveAttribute("data-flow-origin", id);
      await expect(origin).toContainText(plan.parts[i].title);
      await expect(button(origin, "子会话详情").getByText("子会话详情", { exact: true })).toBeVisible();
      await expect(page.locator("main [data-flow-label]")).toHaveText("子任务回复");
      await expect(page.locator("main .hm-banner")).toHaveCount(0);
      const info = await detail(request, ids[i]);
      const message = info.messages.find(m => m.ID === branch.reply_id);
      expect(message.SessionID).toBeTruthy();
      expect(message.SessionID).toBe(info.session.ID);
      expect(branch.session_id).toBe(message.SessionID);
      expect(branch.harness).toBe(info.session.Harness);
      expect(branch.node_id).toBe(info.session.NodeID);
      await expect(page.locator(`#reply-${branch.reply_id} [data-turn-answer]`)).toHaveText(answers[i]);
      await expect(page.locator("main [data-inline-flow]")).toHaveCount(0);
      await expect(page.getByText(answers[1-i], { exact: true })).toHaveCount(0);
      const { steps, tool } = await inspectTool(page, i);
      await button(origin, "子会话详情").click();
      const sessionInfo = origin.locator("[data-flow-session]");
      await expect(sessionInfo.locator("code")).toHaveText(message.SessionID);
      await expect(sessionInfo).toContainText("Claude Code");
      await expect(sessionInfo).not.toContainText("private-flow-");
      const sibling = finished.parts[1-i];
      await expect(sessionInfo.getByRole("link")).toHaveAttribute("href", "/c/" + sibling.thread_id + "?reply=" + sibling.reply_id);
      await expect(origin.locator("[data-return-summary]")).toBeInViewport();
      await settledPanel(steps);
      await expect(tool).toBeInViewport();
      await capture(page, "child-" + i);
      if (i === 1) {
        await jump(page, sessionInfo.getByRole("link"), "/c/" + sibling.thread_id + "?reply=" + sibling.reply_id);
        await expect(origin).toContainText(plan.parts[0].title);
        await expect(page.locator(`#reply-${sibling.reply_id} [data-turn-answer]`)).toHaveText(answers[0]);
      }
      await jump(page, origin.locator("[data-return-summary]"), result);
      await expect(page.locator(`#reply-${finished.reply_id}.is-highlighted [data-turn-answer]`)).toHaveText(final);
      await expect(page.locator("main [data-flow-label]")).toHaveText("汇总回复");
      await expect(page.locator("main .hm-banner")).toHaveCount(0);
      await expect(composer).toHaveValue("待核对发票抬头");
    }
    await checkLayout(inline);
    await capture(page, "back-to-summary");
    const disclosure = inline.locator(".wf-switch");
    await disclosure.click();
    await expect(inline.locator("[data-flow-part]")).toHaveCount(0);
    await expect(page.locator("main").getByText(final, { exact: true })).toHaveCount(1);
    await disclosure.click();
    await checkLayout(inline);
    await openFlow(page);
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-work-flow", id);
    const source = dialog.locator("[data-flow-source]");
    await expect(source).toBeVisible();
    await jump(page, source, "/c/" + root + "?reply=" + sourceID);
    const found = page.locator(`#reply-${sourceID}.is-highlighted [data-user-message]`);
    await expect(found).toContainText(original);
    await expect(found).toBeInViewport();
    await expect(page.locator("main [data-flow-label]")).toHaveText("原问题");
    await capture(page, "original");
    await openFlow(page);
    await checkLayout(dialog);
    await jump(page, part(dialog, 2), "/c/" + ids[1] + "?reply=" + finished.parts[1].reply_id);
    await expect(page.getByRole("main")).toContainText(answers[1]);
    await openFlow(page);
    await expect(part(dialog, 2)).toHaveAttribute("aria-current", "page");
    await jump(page, dialog.locator("[data-flow-summary]"), result);
    await expect(page.getByRole("main")).toContainText(final);
    const jobs = await calls(hubHome);
    expect(jobs).toHaveLength(4);
    expect(jobs.at(-1)).toEqual({ what: "summary", mode: "plan" });

    // The history link stays on the exact run, even if the same question
    // was asked again and that later run can still be stopped.
    await page.route("**/api/v1/threads/" + root + "?reply=*", async route => {
      const response = await route.fetch();
      const body = await response.json();
      const later = { ...finished, id: "later", state: "running", source_id: "later-question", reply_id: undefined, preview: "" };
      await route.fulfill({ response, json: { ...body, flows: [later, ...body.flows] } });
    });
    await page.reload();
    await openFlow(page);
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-work-flow", id);
    await expect(button(dialog, "停止分工")).toHaveCount(0);
    await dialog.getByRole("combobox", { name: "分工记录" }).click();
    await page.getByRole("option").first().click(); // 新的在前
    await expect(button(dialog, "停止分工")).toBeVisible();
    await button(dialog, "关闭").click();
    await openFlow(page);
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-work-flow", id);
    // Simulate a subsequent executor session. The identity on the source
    // receipt, not the newest session, describes the historical work.
    await page.route("**/api/v1/threads/" + ids[0] + "?reply=*", async route => {
      const response = await route.fetch();
      const body = await response.json();
      await route.fulfill({ response, json: { ...body,
        session: { ...body.session, ID: "different-session", Model: "later-model", Harness: "codex" },
      } });
    });
    await jump(page, part(dialog, 1), "/c/" + ids[0] + "?reply=" + finished.parts[0].reply_id);
    if (width === 390) await page.setViewportSize({ width: 320, height: 800 });
    await button(origin, "子会话详情").click();
    const historical = origin.locator("[data-flow-session]");
    await expect(historical.locator("code")).toHaveText(finished.parts[0].session_id);
    await expect(historical).toContainText("Claude Code");
    await expect(historical).toContainText("已完成");
    await expect(historical).not.toContainText(/later-model|different-session/);
    await expect(origin.locator("[data-return-summary]")).toBeInViewport();
    if (width === 390) {
      const header = page.locator("header.hm-mtop");
      await expect(header).toContainText("Claude Code");
      await expect(header).not.toContainText("Codex");
      await expect.poll(() => historical.locator("code").evaluate(el => el.getClientRects().length)).toBe(1);
      await expect.poll(() => origin.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    } else {
      await page.getByTitle("这条对话的更多操作").click();
      await expect(page.getByRole("menuitem", { name: /^改名/ })).toBeVisible();
      await expect(page.getByRole("menuitem", { name: /^终端接管/ })).toHaveCount(0);
      await page.keyboard.press("Escape");
    }
    await capture(page, "historical-branch");
    await jump(page, origin.locator("[data-return-summary]"), result);
    await expect(composer).toHaveValue("待核对发票抬头");
  });
});

for (const width of [1440, 390]) test.describe("定向停止", () => {
  const phone = width === 390;
  test.use({ claude, viewport: { width, height: 900 }, hasTouch: phone, isMobile: phone });
  test(phone ? "手机一支失败后停止其余分工，从原问题回看各自的工具记录" : "从主对话停止当前分工，回读终态后不再汇总", async ({ page, request, hubHome }) => {
    test.setTimeout(phone ? 90_000 : 60_000);
    const { root, id, dialog, ids, sourceID } = await begin(page, request, hubHome);
    // A CLI can print its marker just before the device journals the tool.
    // Stop only once both actual tool results reached the Hub.
    for (const [i, thread] of ids.entries()) {
      await expect.poll(async () => (await detail(request, thread)).tool_runs?.some(
        step => step.status === "ok" && step.target?.includes(files[i]))).toBe(true);
    }
    if (phone) {
      await writeFile(join(hubHome, "fail-0"), "");
      await expect(part(dialog, 1)).toHaveAttribute("data-state", "failed", { timeout: 20_000 });
      await expect(part(dialog, 2)).toHaveAttribute("data-state", "running");
    }
    const sent = page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === "/api/v1/threads/" + root + "/interrupt");
    await button(dialog, "停止分工").click();
    const response = await sent;
    expect(new URL(response.url()).searchParams.get("flow")).toBe(id);
    expect(response.ok()).toBeTruthy();
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-state", "stopped", { timeout: 20_000 });
    await expect(button(dialog, "停止分工")).toHaveCount(0);
    await page.reload();
    // 停掉的没有什么可做了，分工收成一行，要看再点开。
    const inline = page.locator(`main [data-inline-flow="${id}"]`);
    await expect(inline.locator(".wf-switch")).toHaveAttribute("aria-expanded", "false");
    await inline.locator(".wf-switch").click();
    await expect(inline.locator("[data-flow-summary]")).toBeVisible();
    await openFlow(page);
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-state", "stopped");
    await expect(dialog.locator("[data-flow-summary]")).toHaveAttribute("data-state", "stopped");
    await checkLayout(dialog);
    await capture(page, "stopped");
    const stopped = (await detail(request, root)).flows[0];
    expect(stopped).toMatchObject({ id, root, source_id: sourceID, state: "stopped" });
    expect(stopped.parts).toHaveLength(2);
    expect(stopped.reply_id).toBeFalsy();
    const targets = stopped.parts.map(p => "/c/" + p.thread_id + "?reply=" + p.source_id);
    for (const scope of [dialog, inline]) {
      await expect(scope.locator("[data-flow-summary]")).not.toHaveAttribute("href", /./);
      for (const [i, p] of stopped.parts.entries()) {
        expect(p).toMatchObject({ thread_id: ids[i], state: phone && i === 0 ? "failed" : "stopped" });
        expect(p.source_id).toMatch(/^msg_/);
        expect(p.reply_id).toBeFalsy();
        await expect(part(scope, i + 1)).toHaveAttribute("href", targets[i]);
      }
    }
    await button(dialog, "关闭").click();
    await expect(dialog).toHaveCount(0);
    const composer = page.locator("main .composer-editor [role=textbox]:visible");
    const draft = "等拿到凭据再核实";
    await composer.fill(draft);
    await composer.blur();
    const origin = page.locator(`main [data-flow-origin="${id}"]`);
    const visit = async (link, i) => {
      const p = stopped.parts[i];
      await jump(page, link, targets[i]);
      const content = await detail(request, ids[i]);
      expect(content.messages.find(m => m.ID === p.source_id)).toMatchObject({
        ThreadID: ids[i], SenderType: "system", SenderID: "hub-control", Content: plan.parts[i].question,
      });
      expect(content.session.ID).toBe(p.session_id);
      expect(content.tool_runs).toContainEqual(expect.objectContaining({ session_id: p.session_id, target: expect.stringContaining(files[i]) }));
      const source = page.locator(`#reply-${p.source_id}.is-highlighted`);
      await expect(source.locator("[data-flow-label]")).toHaveText("子任务");
      await expect(source).toContainText(plan.parts[i].question);
      await expect(source).toBeInViewport();
      await expect(origin).toContainText(p.state === "failed" ? "失败" : "已停止");
      await expect(origin.locator("[data-return-summary]")).toHaveCount(0);
      await inspectTool(page, i);
      const info = button(origin, "子会话详情");
      if (await info.getAttribute("aria-expanded") === "false") await info.click();
      await expect(origin.locator("[data-flow-session] code")).toHaveText(p.session_id);
      await expect(origin.locator("[data-flow-session]")).toContainText("Claude Code");
      const sibling = origin.locator("[data-flow-session]").getByRole("link");
      await expect(sibling).toHaveAttribute("href", targets[1-i]);
      return sibling;
    };
    const back = async () => {
      await jump(page, origin.locator("[data-flow-source]"), "/c/" + root + "?reply=" + sourceID);
      await expect(page.locator(`#reply-${sourceID}.is-highlighted [data-user-message]`)).toContainText(question);
      await expect(composer).toHaveValue(draft);
      await expect(page.locator("main")).not.toContainText(final);
    };
    await openFlow(page);
    const sibling = await visit(part(dialog, 1), 0);
    await capture(page, "no-reply-source");
    await visit(sibling, 1);
    await back();
    await visit(part(inline, 2), 1);
    await back();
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
  await page.locator("main .composer-editor [role=textbox]:visible").fill("整理资料");
  await button(page, "发送消息").click();
  await expect(page.getByText("ack: 整理资料")).toBeVisible();
  await page.goto("/settings?section=profile");
  await page.getByLabel("我的称呼").fill("小林");
  await button(page, "保存设置").click();
  await expect(page.getByRole("status")).toContainText("已保存");
  await button(page, "重新认识一下").click();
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
  await checkLayout(dialog, 1);
  await expect(button(dialog, "停止分工")).toHaveCount(0);
  await capture(page, "meeting");
  await button(dialog, "关闭").click();
  await expect(dialog).toHaveCount(0);
  await page.setViewportSize({ width: 390, height: 900 });
  await openFlow(page);
  await checkLayout(dialog, 1);
  await capture(page, "meeting-390");
  await jump(page, part(dialog, 1), "/c/" + flow.parts[0].thread_id);
  await openFlow(page);
  await jump(page, dialog.locator("[data-flow-root]"), "/c/" + root);
  await page.setViewportSize({ width: 1440, height: 900 });
  await button(page, "不保存").click();
  await expect(page.getByRole("region", { name: "画像回顾" })).toContainText("未采用");
  await page.reload();
  await openFlow(page);
  await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-state", "skipped");
  await expect(page.locator("main [data-inline-flow], main [data-flow-origin]")).toHaveCount(0);
  await expect(dialog.locator("[data-flow-summary]")).toContainText("未采用");
  await expect(dialog).not.toContainText("改数据库之前先问我");
  await expect(part(dialog, 1)).toHaveAttribute("href", "/c/" + flow.parts[0].thread_id);
  await checkLayout(dialog, 1);
  await capture(page, "meeting-history");
});

// Exercise the rendering of several existing records without scheduling more
// model calls. The real dispatch and restart are covered above.
test("回看多次分工，四个分支和不完整的回复在窄屏也能区分", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce", colorScheme: "dark" });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/c");
  await page.locator("main .composer-editor [role=textbox]:visible").fill("梳理周三的交付事项");
  await button(page, "发送消息").click();
  await expect(page.getByText("ack: 梳理周三的交付事项")).toBeVisible();
  const root = new URL(page.url()).pathname.split("/").at(-1);
  const parts = [
    { title: "到货日期与仓库签收时间核对", state: "done", preview: "周三到货，下午四点前可以签收。" },
    { title: "预算与含税报价", state: "done", detail: "这条核查问题不能代替已撤回的回复" },
    { title: "运输费用", state: "failed", why: "没有收到可核对的回复", source_id: "msg_without_thread" },
    { title: "发票抬头", state: "stopped" },
  ];
  const flows = [4, 3].map(n => ({
    id: "flow-" + n, kind: "parallel", root, title: "交付核查 " + n, state: "partial", parts: parts.slice(0, n),
  }));
  await page.route("**/api/v1/threads/" + root + "?*", async route => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), flows } });
  });
  await page.reload();
  const dialog = await openFlow(page);
  for (const width of [1440, 390, 320]) {
    const theme = width === 390 ? "light" : "dark";
    await page.emulateMedia({ reducedMotion: "reduce", colorScheme: theme });
    await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
    await page.setViewportSize({ width, height: width === 1440 ? 900 : width === 390 ? 780 : 700 });
    for (const count of [4, 3]) {
      await pickFrom(page, "分工记录", "交付核查 " + count, dialog);
      await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-work-flow", "flow-" + count);
      await checkLayout(dialog, count);
      if (width === 1440) await expect(dialog.locator(".ui-agt")).toHaveAttribute("data-wide", "");
      if (count === 3) await expect(dialog).not.toContainText(parts[3].title);
      else await expect(part(dialog, 4)).toHaveAttribute("data-state", "stopped");
      await expect(dialog).not.toContainText(parts[1].detail);
      await expect(part(dialog, 2)).not.toHaveAttribute("href", /./);
      await expect(part(dialog, 3)).toContainText(parts[2].why);
      await expect(dialog.locator("a[data-flow-part]")).toHaveCount(0);
      const summary = dialog.locator("[data-flow-summary]");
      await expect(summary).toHaveAttribute("data-state", "partial");
      await expect(summary).toContainText("部分完成");
      await capture(page, `partial-${count}-${width}`);
      if (width < 768) {
        await summary.scrollIntoViewIfNeeded();
        await capture(page, `partial-${count}-${width}-summary`);
      }
    }
  }

  // Open the window back up with motion enabled. The stacked cards must
  // never fly across each other or the result as they return to one row.
  await page.emulateMedia({ reducedMotion: "no-preference", colorScheme: "dark" });
  // Changing the motion preference starts fresh sheet and card animations.
  // Changing CDP playback speed while their start time is still pending can
  // move it seconds into the future. Slow only the resize under test.
  await checkLayout(dialog, 3);
  await duringMotion(page, 0.25, async () => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await expect(dialog.locator(".ui-agt")).toHaveAttribute("data-wide", "");
    const overlap = await dialog.locator(".ui-agt__tree").evaluate(async tree => {
      for (let frame = 0; frame < 12; frame++) {
        await new Promise(resolve => requestAnimationFrame(resolve));
        const boxes = [...tree.querySelectorAll(".ui-agt__node,.ui-agt__result")].map(n => n.getBoundingClientRect());
        if (boxes.length !== 5) return "missing card";
        for (const [i, a] of boxes.entries()) {
          if (boxes.slice(i + 1).some(b => Math.min(a.right, b.right) - Math.max(a.left, b.left) > 1 &&
              Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top) > 1)) return { frame, card: i };
        }
      }
      return null;
    });
    expect(overlap, "窗口变宽时，分支不能挡住别的分支和汇总").toBeNull();
  });
  await checkLayout(dialog, 3);
});
