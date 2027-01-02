import { test, expect, capture } from "./fixture.js";
import { pair, connect } from "./device.js";
import { settled, option } from "./home.js";
import { decider, useDecider } from "./decider.js";

test.describe.configure({ mode: "parallel" });
test.use({ entry: "domain", here: false, sealed: true });
const button = (root, name) => root.getByRole("button", { name, exact: true });
const question = "跨节点的 Git 提交怎么核对？";
const extra = "对话可以按项目归类吗？";
const earlier = "我先核对当前分支。";
const later = "两个节点的提交一致。";
const before = "git status";
const after = "git log";
const pixel = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==", "base64");
const edit = { id: "change", kind: "file", tool: "file_change", target: "version.txt" };

async function onlyTitle(page, link, title, words) {
  await expect(link).toHaveText(title);
  const row = page.locator("main [data-line]").filter({ has: page.locator("a[data-moved-to]") });
  await expect(row).toHaveText(title);
  await expect(row.locator("time, [data-user-message]")).toHaveCount(0);
  await expect(page.locator("main [data-user-message]").filter({ hasText: words })).toHaveCount(0);
  expect(await link.locator(".ell").evaluate(el => getComputedStyle(el).whiteSpace)).toBe("nowrap");
}

// Use the device protocol so we can put two otherwise adjacent commands on opposite sides of a send.
async function begin(page, request, site, desk, width, { home = desk, work = true, ...program } = {}) {
  const steers = [], files = [], active = [];
  const device = await connect(site.hub, "laptop", await pair(request, "laptop"), {
    desk: true, active_session_ids: active, ...program,
    answers: { "hub.steer_turn": (v) => { steers.push(v.prompt); files.push(v.attachments); return {}; } },
  });
  const say = async (text, pinDesk = desk && home && active.length > 0) => {
    // 总台忙着时首页的话默认交给新接待；要排进正在做的这条，就指定「主会话」。
    const atHome = new URL(page.url()).pathname === "/";
    if (pinDesk && atHome) await button(page, "主会话").click();
    const box = page.locator("main .composer-editor [role=textbox]:visible");
    await box.fill(text);
    await button(page, atHome ? "发送" : "发送消息").click();
    await expect(box).toHaveValue("");
    await settled(page);
  };
  const start = async () => {
    const cmd = await device.turn();
    active.push(cmd.session_id);
    device.report(cmd, "session.started", { cli_session_ref: "native-" + cmd.session_id });
    return cmd;
  };
  const end = async (cmd, text) => {
    if (cmd.desk && cmd.ledger_block?.includes("evt_")) {
      const ids = [cmd.ledger_block, ...steers].flatMap((block) => block.match(/evt_\w+/g) ?? []);
      const items = [...new Set(ids)].map((event_id) => ({ event_id, as: "done" }));
      expect(items.length).toBeGreaterThan(0);
      const receipt = await device.call("node.mcp_proxy", {
        session_id: cmd.session_id, tool_name: "alex_desk_settle", arguments: { items },
      });
      expect(receipt).toMatchObject({ allowed: true, result: { items } });
      for (const item of receipt.result.items) expect(item.error).toBeUndefined();
    }
    active.splice(active.indexOf(cmd.session_id), 1);
    device.report(cmd, "assistant.message", { text });
    device.report(cmd, "session.completed", {});
  };
  await page.setViewportSize({ width, height: 844 });
  if (desk) {
    await page.goto("/settings?section=desk");
    const on = page.getByRole("switch", { name: "总台主会话" });
    await on.click();
    await expect(on).toBeChecked();
    await expect(on).toBeEnabled();
  }
  await page.goto(home ? "/" : "/c");
  await say(question);
  const first = await start();
  expect(!!first.desk).toBe(desk);
  const report = (type, payload) => device.report(first, type, payload);
  const tool = (id, target) => {
    const step = { id, kind: "command", tool: "shell", target };
    report("tool.started", { ...step, status: "running" });
    report("tool.completed", { ...step, status: "ok" });
  };
  report("assistant.delta", { text: earlier });
  if (!work) {
    await expect(page.locator("main [data-doing]")).toContainText(earlier);
  } else if (home && desk) {
    tool("t1", before);
    await expect(page.locator("[data-doing] [data-steps]")).toContainText(before);
    await expect(page.locator("[data-task-card]")).toHaveCount(0);
    report("tool.started", edit);
    const card = page.locator("[data-timeline] [data-task-card]");
    await expect(card).toHaveCount(1);
    await expect(card.getByRole("link")).toHaveAttribute("href", "/c/" + first.thread_id);
    await expect(card.getByRole("button", { name: "停下" })).toBeVisible();
    await expect(page.locator("[data-timeline] [data-steps]")).toHaveCount(0);
    await capture(page, "started");
    report("tool.completed", { ...edit, status: "ok" });
  } else {
    tool("t1", before);
    if (home) await expect(page.locator("[data-task-card]")).toContainText("1 步");
    else await expect(page.locator("main [data-steps]").first()).toContainText(before);
  }
  return { device, first, say, start, end, tool, report, steers, files };
}

test("总台查分支时原地回答，开始改文件即离座，下一条接待新问题", async ({ page, request, site }) => {
  const { device, first, say, start, end, steers } = await begin(page, request, site, true, 1440);
  try {
    await page.reload();
    await expect(page.locator("[data-task-card]")).toContainText("2 步");
    await say(extra, false);
    const next = await start();
    expect(next.desk).toBe(true);
    expect(next.thread_id).not.toBe(first.thread_id);
    expect(next.user_prompt).toContain(extra);
    expect(next.ledger_block).toContain(first.thread_id);
    await expect(page.locator("main [data-waiting]")).toHaveCount(0);
    const reply = "可以按项目归类。";
    await end(next, reply);
    await expect(page.locator("main")).toContainText(reply);
    await end(first, later);
    await expect(page.locator("main")).toContainText(later);
    await page.reload();
    await expect(page.locator("main [data-user-message]")).toHaveText([question, extra]);
    await expect(page.locator("main")).toContainText(reply);
    const result = page.locator("[data-matter]");
    await expect(result).toHaveCount(1);
    await expect(result).toContainText(later);
    await result.locator("[data-f=cell]").click();
    await expect(result.locator("[data-f=thread]")).toHaveAttribute("href", new RegExp(first.thread_id));
    await expect(page.locator("[data-timeline] [data-task-card], [data-timeline] [data-steps]")).toHaveCount(0);
    expect(steers).toEqual([]);
    await capture(page, "rotation");
    await result.locator("[data-f=proc]").click();
    await expect(page).toHaveURL(new RegExp("/c/" + first.thread_id + "[?]reply="));
    await expect(page.locator("[data-steps]").first()).toContainText(before);
  } finally { device.leave(); }
});

// Check visible words, their order, and their multiplicity in the feed, excluding sidebar copies.
async function inOrder(page, words) {
  await expect.poll(() => page.locator("main [data-user-message], main [data-steps], main [data-turn-answer]").evaluateAll((rows, words) => {
    const text = rows.filter(r => !r.parentElement.closest("[data-steps]")).map(r => r.innerText).join("\n");
    return text.match(new RegExp(words.join("|"), "g")) ?? [];
  }, words)).toEqual(words);
}

for (const [width, draft] of [[390, false], [1440, false], [1440, true]]) for (const desk of [true, false]) {
  const scenario = draft ? "同一段文字跨新消息分开显示" : "插入新问题后，之前的进展和工具保留在原处";
  test((desk ? "总台" : "对话") + width + "px " + scenario, async ({ page, request, site }) => {
    const { device, first, say, start, end, tool, report, steers } = await begin(page, request, site, desk, width);
    try {
      if (desk) {
        await page.locator("[data-task-card] a").click();
        await expect(page).toHaveURL("/c/" + first.thread_id);
      }
      const left = draft ? ["当前分支是 release。"] : [];
      const right = draft ? ["现在核对提交。"] : [];
      if (draft) {
        report("assistant.delta", { text: left[0] });
        await inOrder(page, [question, earlier, before, ...left]);
      }
      await say(extra);
      const waiting = page.locator("main [data-waiting]");
      await expect(waiting).toContainText("等它做完就发");
      for (const name of ["插话", "另开对话", "撤回"]) await expect(button(waiting, name)).toBeVisible();
      await inOrder(page, [question, earlier, before, ...left, extra]);
      // Reconnect the event stream after the next tool has run offscreen.
      await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pagehide", { persisted: true })));
      if (draft) report("assistant.delta", { text: right[0] });
      tool("t2", after);
      report("assistant.delta", { text: later });
      const reconnect = page.waitForResponse("**/api/v1/events");
      await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true })));
      expect((await reconnect).ok()).toBe(true);
      const sequence = [question, earlier, before, ...left, extra, ...right, after, later];
      await inOrder(page, sequence);
      await expect(page.locator("main [data-in-reply-to]").last()).toContainText(question);
      await capture(page, "after");
      const toggle = page.locator("main [data-trace-disclosure] [data-f=proc]").first();
      await toggle.click();
      await expect(toggle).toHaveAttribute("aria-expanded", "false");
      await expect(page.locator("main [data-user-message]")).toHaveText([question, extra]);
      await expect(waiting).toHaveCount(1);
      await toggle.click();
      await expect(toggle).toHaveAttribute("aria-expanded", "true");
      await inOrder(page, sequence);
      await page.reload();
      await inOrder(page, sequence);
      await expect(waiting).toHaveCount(1);
      expect(steers).toEqual([]);
      await end(first, later);
      const next = await start();
      expect(next.thread_id).toBe(first.thread_id);
      expect(next.user_prompt).toContain(extra);
      const reply = "可以手动归类。";
      await end(next, reply);
      await expect(waiting).toHaveCount(0);
      await expect(page.locator("main")).toContainText(reply);
      await page.reload();
      await expect(page.locator("main")).toContainText(reply);
      const closed = page.locator('main [data-trace-disclosure] [data-f=proc][aria-expanded=false]');
      for (const toggle of (await closed.all()).reverse()) await toggle.click();
      await inOrder(page, [...sequence, reply]);
      expect(steers).toEqual([]);
      await expect(page.locator("main [data-in-reply-to]").last()).toContainText(extra);
      await capture(page, "completed");

      // Arrival and delivery order differ. A one-row cursor must not miss the queued
      // question, or show either response twice, even when crossing that boundary.
      const pages = [], seen = new Set();
      let cursor = "";
      do {
        expect(seen.has(cursor)).toBe(false);
        seen.add(cursor);
        const res = await request.get("/api/v1/timeline?limit=1&before=" + cursor);
        expect(res.ok()).toBe(true);
        const data = await res.json();
        pages.unshift(...data.rows);
        cursor = data.before;
      } while (cursor);
      expect(pages.filter((row) => row.kind === "said" || row.kind === "answer").map((row) => row.text))
        .toEqual(desk ? [question, later] : [question, extra, later, reply]);
    } finally { device.leave(); }
  });
}

for (const takes of [true, false]) {
  test(takes ? "带截图的话也能插进正在做的这一轮，图留在原处" : "设备太旧时，带截图的话插不进去会说明原因，仍按顺序发出", async ({ page, request, site }) => {
    const { device, first, say, start, end, steers, files } = await begin(page, request, site, false, takes ? 1440 : 390, { steer_files: takes });
    try {
      await page.locator("main input[type=file]").setInputFiles({ name: "截图.png", mimeType: "image/png", buffer: pixel });
      await expect(button(page, "移除 截图.png")).toBeVisible();
      await say(extra);
      const waiting = page.locator("main [data-waiting]");
      await button(waiting, "插话").click();
      if (takes) {
        await expect(waiting).toHaveCount(0);
        expect(steers).toEqual([expect.stringContaining(extra)]);
        expect(files).toEqual([[expect.objectContaining({ name: "截图.png", content_type: "image/png" })]]);
      } else {
        await expect(page.getByRole("alert").filter({ hasText: "带附件的话插不进去，更新后再试。这句仍会按原顺序发" })).toBeVisible();
        await expect(waiting).toHaveCount(1);
        expect(steers).toEqual([]);
        await capture(page, "picture-refused");
        await end(first, later);
        const next = await start();
        expect(next.user_prompt).toContain(extra);
        expect(next.attachments).toEqual([expect.objectContaining({ name: "截图.png" })]);
      }
      await page.reload();
      await expect(page.locator("main [data-user-message]").filter({ hasText: extra })).toHaveCount(1);
      await expect(page.locator("main [data-message-attachments]").getByAltText("截图.png")).toBeVisible();
      if (takes) await capture(page, "picture-heard");
    } finally { device.leave(); }
  });
}

for (const desk of [true, false]) {
  test((desk ? "总台" : "对话") + " 排队中只把手动选择的那句插话，另一句可以撤回", async ({ page, request, site }) => {
    const { device, first, say, end, steers, report } = await begin(page, request, site, desk, desk ? 1440 : 390, { work: !desk });
    try {
      const correction = "先说两个节点的分支名";
      await say(extra);
      await say(correction);
      const queue = page.locator("main [data-waiting]");
      await expect(queue).toHaveCount(2);
      expect(steers).toEqual([]);
      await expect(button(queue.last(), "停下当前这轮，接着做这句")).toHaveCount(0);
      await button(queue.last(), "插话").click();
      await expect(queue).toHaveCount(1);
      expect(steers).toEqual([expect.stringContaining(correction)]);
      expect(steers[0]).not.toContain(extra);
      await button(queue, "撤回").click();
      await expect(queue).toHaveCount(0);
      await expect(page.locator("main .composer-editor [role=textbox]:visible")).toHaveValue(extra);
      if (desk) {
        report("tool.started", edit);
        report("tool.completed", { ...edit, status: "ok" });
        await expect(page.locator("[data-timeline] [data-task-card]")).toHaveCount(1);
        await expect(page.locator("[data-timeline] [data-run-part]")).toHaveCount(0);
      }
      await end(first, "两个节点都在 release 分支。");
      await expect(page.locator("main")).toContainText("两个节点都在 release 分支。");
      await page.reload();
      await expect(page.locator("main [data-user-message]")).toHaveText([question, correction]);
      await expect(queue).toHaveCount(0);
      if (desk) {
        await expect(page.locator("[data-matter]")).toHaveCount(1);
        await expect(page.locator("[data-timeline] [data-run-part], [data-timeline] [data-steps]")).toHaveCount(0);
      }
      expect(steers).toHaveLength(1);
      await capture(page, "manual");
    } finally { device.leave(); }
  });

  test((desk ? "总台" : "对话") + " 只有高置信且资源独立时自动另开，链接刷新后可打开", async ({ page, request, site }) => {
    const { device, first, say, start, end, steers } = await begin(page, request, site, desk, desk ? 390 : 1440, { work: !desk });
    const service = await decider();
    try {
      const separate = "用一句话解释什么是闰年";
      const related = "顺便查当前分支";
      const unsure = "还有一个问题";
      const asked = [];
      service.followup = (name, { new_message }) => {
        asked.push([new_message, name]);
        if (name === "followup_relation") return ["independent", new_message === unsure ? 0.51 : 0.99];
        return [new_message === related ? "unknown" : "text_only", 0.99];
      };
      await useDecider(request, service);
      for (const text of [related, unsure, separate]) await say(text);
      const link = page.locator("main a[data-moved-to]");
      await expect(link).toBeVisible();
      const other = await start();
      expect(other.user_prompt).toContain(separate);
      expect(other.user_prompt).not.toContain(question);
      expect(other.permission_mode).toBe("plan");
      expect(other.thread_id).not.toBe(first.thread_id);
      expect(other.desk).toBeFalsy();
      await expect(link).toHaveAttribute("href", "/c/" + other.thread_id);
      const title = "公历闰年的判断方法与世纪年份的例外规则";
      const named = await request.patch("/api/v1/threads/" + other.thread_id, { data: { title } });
      expect(named.ok(), await named.text()).toBeTruthy();
      await end(other, "闰年有三百六十六天。");
      expect(asked).toContainEqual([related, "followup_resources"]);
      expect(asked).toContainEqual([unsure, "followup_relation"]);
      expect(asked).toContainEqual([separate, "followup_resources"]);
      await page.reload();
      await expect(page.locator("main [data-waiting]")).toHaveCount(2);
      await expect(link).toHaveAttribute("href", "/c/" + other.thread_id);
      await expect(link).toHaveAttribute("title", /0\.99.*0\.99/);
      await onlyTitle(page, link, title, separate);
      if (!desk) await expect(page.locator("main")).not.toContainText("闰年有三百六十六天。");
      await capture(page, "auto");
      await link.click();
      await expect(page).toHaveURL("/c/" + other.thread_id);
      await expect(page.locator("main [data-user-message]")).toHaveText([separate]);
      await expect(page.locator("main")).toContainText("闰年有三百六十六天。");
      await end(first, later);
      for (const text of [related, unsure]) {
        const next = await start();
        expect(next.thread_id).toBe(first.thread_id);
        expect(next.user_prompt).toContain(text);
        await end(next, "收到。");
      }
      expect(steers).toEqual([]);
    } finally { service.close(); device.leave(); }
  });
}


test("未启用总台的首页也把同一对话的工具按消息分开", async ({ page, request, site }) => {
  const { device, say, report, tool, steers } = await begin(page, request, site, false, 1440, { home: true });
  try {
    await say(extra);
    await expect(page.locator("main [data-waiting]")).toHaveCount(1);
    tool("t2", after);
    report("assistant.delta", { text: later });
    const order = [question, earlier, before, extra, after, later];
    await inOrder(page, order);
    await page.reload();
    await inOrder(page, order);
    expect(steers).toEqual([]);
    await capture(page, "ordinary-home");
  } finally { device.leave(); }
});

test.describe("独立仓库查询", () => {
  test.use({ initialPermission: "default" });
  for (const desk of [true, false]) {
    test((desk ? "总台" : "对话") + "核实不同仓库后只读另开，原处可回读和跳转", async ({ page, request, site }) => {
      const service = await decider();
      const active = [];
      const device = await connect(site.hub, "laptop", await pair(request, "laptop"), {
        desk: true, active_session_ids: active, workdir_probe: true, project_dirs: true,
        answers: {
          "hub.project_dir": ({ path, inspect_only }) => inspect_only && ["/work/a", "/work/b"].includes(path) && ({
            path, vcs: "git", git_root: path, roots: ["/work"],
            identity: { Path: path, Main: path, Remote: "example.invalid" + path, DiscoveryOnly: false },
          }),
          "hub.workdir_info": ({ dir }) => ({ dir, git_root: dir, exists: true, repository: dir + "/.git" }),
        },
      });
      try {
        const { ID: node_id } = (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name === "laptop");
        const project = async (name, path) => {
          const response = await request.post("/api/v1/projects", { data: { name, folders: [{ node_id, path }] } });
          expect(response.ok(), await response.text()).toBe(true);
          return (await response.json()).id;
        };
        await project("甲仓", "/work/a");
        const target = await project("乙仓", "/work/b");
        await page.setViewportSize({ width: desk ? 390 : 1440, height: 844 });
        if (desk) {
          await page.goto("/settings?section=desk");
          const toggle = page.getByRole("switch", { name: "总台主会话" });
          await toggle.click();
          await expect(toggle).toBeChecked();
          await expect(toggle).toBeEnabled();
        }
        await page.goto(desk ? "/" : "/c");
        const send = async (text, path) => {
          if (desk && active.length) await button(page, "主会话").click();
          const input = page.locator("main .composer-editor [role=textbox]:visible");
          await input.fill(text);
          await option(page, "项目");
          const field = page.getByLabel("自定义 Workdir 路径");
          await field.fill(path);
          await field.press("Enter");
          const sent = page.waitForRequest(/\/api\/v1\/(chat|intake)\/send$/);
          await button(page, desk ? "发送" : "发送消息").click();
          expect((await sent).postDataJSON().cwd).toBe(path);
          await expect(input).toHaveValue("");
        };
        const read = async () => {
          const cmd = await device.turn();
          active.push(cmd.session_id);
          device.report(cmd, "session.started", { cli_session_ref: "cli-" + cmd.session_id });
          return cmd;
        };
        await send("核对甲仓的版本记录", "/work/a");
        const first = await read();
        expect(!!first.desk).toBe(desk);
        if (!desk) expect(first.cwd).toBe("/work/a");
        device.report(first, "assistant.delta", { text: "正在核对甲仓的标签。" });
        await expect(page.locator("main")).toContainText("正在核对甲仓的标签。");
        service.followup = name => [name === "followup_relation" ? "independent" : "repository_read", 0.99];
        await useDecider(request, service);
        const words = "只读乙仓的 README，列出支持的文件格式";
        await send(words, "/work/b");
        const link = page.locator("main [data-moved-to]");
        await expect(link).toBeVisible();
        const child = await read();
        expect(child.thread_id).not.toBe(first.thread_id);
        expect(child).toMatchObject({ cwd: "/work/b", scope_roots: ["/work/b"], permission_mode: "plan", user_prompt: words });
        expect(child.desk).toBeFalsy();
        const decision = await link.getAttribute("title");
        expect(decision).toContain(target);
        expect(decision).toContain("单仓只读查询 0.99");
        const answer = "乙仓支持 CSV 和 JSON。";
        device.report(child, "assistant.message", { text: answer });
        device.report(child, "session.completed", {});
        await page.reload();
        await expect(link).toHaveAttribute("href", "/c/" + child.thread_id);
        const threads = (await (await request.get("/api/v1/threads")).json()).threads;
        const targetThread = threads.find(t => t.ID === child.thread_id);
        await onlyTitle(page, link, targetThread.Title, words);
        if (!desk) await expect(page.locator("main")).not.toContainText(answer);
        await capture(page, "repository-link");
        await link.click();
        await expect(page).toHaveURL("/c/" + child.thread_id);
        await expect(page.locator("main [data-user-message]")).toHaveText([words]);
        await expect(page.locator("main")).toContainText(answer);
        expect(targetThread.project.name).toBe("乙仓");
        await capture(page, "repository-child");
        console.log("repository-check", JSON.stringify({ desk, node_id, project: target, cwd: child.cwd, scopes: child.scope_roots, permission: child.permission_mode, link: "/c/" + child.thread_id, decision }));
      } finally { service.close(); device.leave(); }
    });
  }
});
