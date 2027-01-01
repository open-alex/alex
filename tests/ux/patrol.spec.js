import { test, expect, visit, capture, settledPanel } from "./fixture.js";
import { openedItem } from "./items.js";

test.use({ entry: "domain" });

const button = (where, name) => where.getByRole("button", { name, exact: true });
const read = async (request, path) => {
  const response = await request.get("/api/v1/" + path);
  expect(response.ok(), path).toBe(true);
  return response.json();
};

// Wait for the actual failed turn before sending the next one. The destination
// is the error receipt, not the original question or the latest message.
async function failures(request) {
  const all = [];
  for (const task of ["核对到货日期", "检查含税报价", "清点货物数量"]) {
    const sent = await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt: task + " [FAKE:503]" } });
    expect(sent.ok()).toBe(true);
    const { thread_id: thread, session_id: session } = await sent.json();
    const detail = () => read(request, "threads/" + thread);
    await expect.poll(async () => (await detail()).thread.Status).toBe("failed");
    const data = await detail();
    const errors = data.messages.filter(m => m.SessionID === session && m.SenderType === "system" &&
      m.SenderID === "fake" && m.Direction === "outbound");
    expect(errors).toHaveLength(1);
    all.push({ thread, session, message: errors[0].ID });
  }
  expect(new Set(all.map(x => x.thread)).size).toBe(3);
  return all;
}

const history = page => page.locator("[data-patrol-failures]");
const row = page => history(page).locator("[data-patrol-error]").filter({ hasText: "模型服务出错" });
async function baseline(page) {
  await expect(history(page)).toContainText("近 14 天失败");
  await expect(row(page)).toHaveCount(1);
  for (const text of ["3 次", "3 条对话"]) await expect(row(page)).toContainText(text);
}

async function openPatrol(page) {
  await page.goto("/");
  await visit(page, "运行");
  await expect(page).toHaveURL("/health");
  await baseline(page);
}

async function proof(page, name, subject) {
  await subject.scrollIntoViewIfNeeded();
  await expect(subject).toBeVisible();
  await capture(page, name);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), name).toBeLessThanOrEqual(1);
  for (const el of [page.locator("main"), subject]) {
    // Rows stand 12px outside their list on purpose, for the ground under the pointer. What must not be cut is in each row.
    expect(await el.evaluate((node) => {
      const rows = node.matches("main") ? [] : [...node.querySelectorAll(".k-row")];
      return Math.max(...(rows.length ? rows : [node]).map((part) => part.scrollWidth - part.clientWidth));
    }), name).toBeLessThanOrEqual(1);
  }
}

async function postFrom(page, action, control) {
  const reply = page.waitForResponse(r => r.request().method() === "POST" &&
    new URL(r.url()).pathname === (action === "patrol" ? "/api/v1/rsi/patrol" : "/api/v1/rsi/review"));
  await control.click();
  const response = await reply;
  expect(response.ok(), action + " " + response.status()).toBe(true);
  if (action !== "patrol") {
    const body = response.request().postDataJSON();
    expect(body.action).toBe(action);
    expect(body.id).toBeTruthy();
    expect(body.version).toBeTruthy();
  }
  return response.json();
}

async function verifyMission(request, id, original) {
  const { missions } = await read(request, "missions");
  expect(missions.map(m => m.ID)).toEqual([id]);
  const { failures } = await read(request, "rsi/proposals?review=1");
  expect(failures).toHaveLength(1);
  const group = failures[0];
  expect(group.baseline).toMatchObject({ mission_id: id, events: 3, threads: 3 });
  expect(group.checks.length).toBeGreaterThan(0);
  const info = await read(request, "missions/" + id);
  expect(info.mission.Title).toContain("模型服务出错");
  expect(info.revisions).toHaveLength(1);
  expect(info.revisions[0].Milestones).toEqual(group.checks);
  expect(info.mailbox ?? []).toEqual([]);
  expect(info.threads ?? []).toEqual([]);
  expect((await read(request, "threads")).threads.map(t => t.ID).sort()).toEqual(original.map(r => r.thread).sort());
  for (const r of original) {
    const detail = await read(request, "threads/" + r.thread);
    expect(detail.thread.MissionID).toBeFalsy();
    expect(detail.session.ID).toBe(r.session);
    expect(detail.session.Status).toBe("failed");
    expect(detail.messages.some(m => m.ID === r.message)).toBe(true);
  }
}

test("失败记录定位原回执，两页同时保存只有一个事项，不派发也不改原对话归属", async ({ page, request, site }) => {
  test.setTimeout(60_000);
  const original = await failures(request);
  const last = original.at(-1);
  await openPatrol(page);
  await proof(page, "failures-wide", history(page));
  const { failures: groups } = await read(request, "rsi/proposals?review=1");
  expect(groups).toHaveLength(1);
  expect(groups[0]).toMatchObject({ events: 3, threads: 3, thread_id: last.thread, message_id: last.message });
  expect(groups[0].baseline).toBeFalsy();
  const where = "/c/" + last.thread + "?reply=" + last.message;
  const link = row(page).getByRole("link", { name: "看最近一次" });
  await expect(link).toHaveAttribute("href", where);
  await link.click();
  await expect(page).toHaveURL(where);
  const error = page.locator("#reply-" + last.message);
  await expect(error).toHaveClass(/is-highlighted/);
  await expect(error).toBeInViewport();
  await proof(page, "error-receipt", page.locator("[data-talk]"));
  await page.goBack();
  await baseline(page);

  const other = await page.context().newPage();
  const dialog = tab => tab.getByRole("dialog", { name: "存成事项" });
  const release = Promise.withResolvers();
  let id;
  try {
    await other.setViewportSize({ width: 390, height: 844 });
    await other.goto("/health");
    await baseline(other);
    await proof(other, "failures-phone", history(other));
    for (const tab of [page, other]) {
      await button(row(tab), "存成事项").click();
      for (const text of ["当前基线", "3 次", "3 条对话", "验收条件"]) await expect(dialog(tab)).toContainText(text);
      for (const text of groups[0].checks) await expect(dialog(tab)).toContainText(text);
      await settledPanel(dialog(tab));
      await expect(button(dialog(tab), "存成事项")).toBeInViewport({ ratio: 1 });
      await proof(tab, tab === page ? "save-wide" : "save-phone", dialog(tab));
    }
    expect((await read(request, "missions")).missions ?? []).toEqual([]);
    // Keep both stale copies of the dialog until both requests are in flight.
    // Neither request is fulfilled here: they race in the real Hub.
    const writes = [];
    for (const tab of [page, other]) {
      await tab.route("**/api/v1/rsi/review", async route => {
        const { action, id, version } = route.request().postDataJSON();
        writes.push({ action, id, version });
        if (writes.length === 2) release.resolve();
        await release.promise;
        await route.continue();
      });
    }
    const results = await Promise.all([page, other].map(tab => postFrom(tab, "record", button(dialog(tab), "存成事项"))));
    expect(writes).toHaveLength(2);
    expect(writes[0]).toEqual(writes[1]);
    id = results[0].mission_id;
    expect(id).toBeTruthy();
    expect(results[1].mission_id).toBe(id);
    for (const tab of [page, other]) {
      await expect(dialog(tab)).toHaveCount(0);
      await expect(tab).toHaveURL("/health");
      await expect(row(tab).getByRole("link", { name: "看事项" })).toHaveAttribute("href", "/missions/" + id);
    }
  } finally {
    release.resolve();
    await other.close();
  }
  await verifyMission(request, id, original);
  await page.reload();
  await baseline(page);
  await row(page).getByRole("link", { name: "看事项" }).click();
  await expect(page).toHaveURL("/missions/" + id);
  await expect(openedItem(page)).toContainText("模型服务出错");
  await proof(page, "diagnosis-mission", page.locator("main"));
  await site.restart();
  await page.reload();
  await expect(openedItem(page)).toContainText("模型服务出错");
  await verifyMission(request, id, original);
  await page.goto("/health");
  await baseline(page);
  await expect(row(page).getByRole("link", { name: "看事项" })).toHaveAttribute("href", "/missions/" + id);
  // A changing population should never turn the original count into a
  // claim of improvement or make the saved investigation unreachable.
  for (const item of original) {
    const result = await request.patch("/api/v1/threads/" + item.thread, { data: { archived: true } });
    expect(result.ok()).toBeTruthy();
  }
  await page.reload();
  const tracked = page.locator("[data-patrol-tracked]");
  await tracked.getByRole("button", { name: /^其他已保存的排查/ }).click();
  await expect(history(page)).toHaveCount(0);
  await expect(tracked).toContainText("近 14 天可见记录 · 0 次 · 0 条对话");
  await expect(tracked).toContainText("保存时 · 3 次 · 3 条对话");
  await expect(tracked.getByRole("link")).toHaveAttribute("href", "/missions/" + id);
  await expect(tracked).not.toContainText("已改善");
  await expect(tracked).not.toContainText(/进行中|正在做/);
  await expect(tracked.locator(".k-val")).toHaveText(/已保存|待开始/);
  await proof(page, "investigation", tracked);
});

// Compare stable work identities. Relative ages, labels and counters can
// change while the owner is reading the page.
async function work(request) {
  const progress = await read(request, "progress");
  const lanes = ["owner", "doing", "waiting", "idle", "interrupted", "done", "replied"];
  const state = Object.fromEntries(lanes.map(k => [k, (progress[k] ?? []).map(
    i => [i.thread_id, i.mission_id, i.message_id, i.phase, i.approval_id].join("/"),
  ).sort()]));
  const approvals = (await read(request, "approvals")).approvals ?? [];
  return { state, approvals: approvals.map(a => [a.ID, a.Status].join("/")).sort() };
}

test("收起巡检提醒后复查、刷新和重启都不再提示，可恢复且不改失败次数、进度和审批", async ({ page, request, site }) => {
  test.setTimeout(45_000);
  await failures(request);
  await openPatrol(page);
  const before = await work(request);
  expect(before.state.owner).toHaveLength(3);
  const finding = page.locator('[data-finding="error_spike"]');
  const quiet = page.locator("[data-patrol-quiet]");
  const kept = quiet.locator('[data-quiet-finding="error_spike"]');
  const fold = quiet.getByRole("button", { name: /^已收起/ });
  const unfold = async () => { if (await fold.getAttribute("aria-expanded") !== "true") await fold.click(); };
  const patrol = () => postFrom(page, "patrol", button(page, "立即巡检"));
  const stillQuiet = async () => {
    await baseline(page);
    await expect(fold).toContainText("已收起");
    await unfold();
    await expect(kept).toHaveCount(1);
    await expect(finding).toHaveCount(0);
    expect(await work(request)).toEqual(before);
  };
  await patrol();
  await expect(finding).toContainText("有任务没做完");
  await proof(page, "attention-wide", finding);
  await postFrom(page, "acknowledge", button(finding, "知道了"));
  await stillQuiet();
  await patrol();
  await stillQuiet();
  await page.reload();
  await stillQuiet();
  await site.restart();
  await page.setViewportSize({ width: 390, height: 844 });
  await page.reload();
  await stillQuiet();
  await expect(kept).toContainText("有任务没做完");
  await proof(page, "quiet-phone", kept);
  await postFrom(page, "restore", button(kept, "恢复提醒"));
  await expect(finding).toContainText("有任务没做完");
  await expect(kept).toHaveCount(0);
  await baseline(page);
  await proof(page, "restored-phone", finding);
  expect(await work(request)).toEqual(before);
  expect((await read(request, "missions")).missions ?? []).toEqual([]);
});
