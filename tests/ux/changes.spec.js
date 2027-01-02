import { test, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";
import { changes, info, openBar } from "./home.js";
import { execFileSync } from "node:child_process";
import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";

// Does the work in the checkout itself, the way Claude does.
const claude = `#!/bin/sh
[ "$1" = -p ] || exit 0
echo '{"type":"system","subtype":"init","session_id":"s1"}'
case "$*" in *对账*) echo 口径二 > 账单.md; echo '<h1>对账</h1>' > report.html ;; esac
echo '{"type":"result","subtype":"success","result":"做完了"}'
`;
test.use({ entry: "domain", claude });

async function repository(home) {
  const repo = join(home, "ledger");
  const git = (...args) => execFileSync("git", ["-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", ...args], { encoding: "utf8" });
  await mkdir(repo);
  git("init", "-q", "-b", "main");
  await writeFile(join(repo, "账单.md"), "口径一\n");
  git("add", "-A");
  git("commit", "-qm", "base");
  return repo;
}

for (const width of [390, 1440]) {
  test(width + "px 直接改仓库的，对话页列出改了哪些文件，之后手工改的不算进来", async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 900 });
    const repo = await repository(hubHome);
    const send = async (prompt, thread_id) => (await request.post("/api/v1/chat/send", { data: { prompt, thread_id, harness: "cc", cwd: repo } })).json();
    const { thread_id } = await send("把账单对账");
    await page.goto("/c/" + thread_id);
    await expect(page.getByText("做完了").first()).toBeVisible();
    const panel = page.locator("[data-diff-tab-panel]");
    await expect((await info(page)).getByRole("group", { name: "改动" })).toContainText("+2");
    await writeFile(join(repo, "later.txt"), "by hand\n");
    await page.reload();
    await changes(page);
    await expect(panel.getByRole("button", { name: /账单\.md/ })).toBeVisible();
    await expect(panel).toContainText("和这条对话动手之前比");
    await expect(panel).not.toContainText("later.txt");
    await panel.getByRole("button", { name: /账单\.md/ }).click();
    await expect(panel.locator(".alex-diff-table")).toContainText("口径二");
    await panel.getByRole("button", { name: /report\.html/ }).click();
    await expect(panel.locator(".alex-diff-table")).toContainText("<h1>对账</h1>");
    await expect(panel.getByRole("button", { name: /应用到原目录|丢掉副本/ })).toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(1);
    await capture(page, "changes");
  });

  test(width + "px 第二台设备改的文件在网页上看得到，旧程序写明升级后可看", async ({ page, request, site }) => {
    await page.setViewportSize({ width, height: 900 });
    const changed = {
      worktree_path: "/work/ledger", repo_root: "/work/ledger", branch: "main", clipped: true,
      files: [{ path: "账单.md", added: 1, removed: 1, status: "modified" }],
      diff: "diff --git a/账单.md b/账单.md\n--- a/账单.md\n+++ b/账单.md\n@@ -1 +1 @@\n-口径一\n+口径二\n",
    };
    const work = async (name, answers) => {
      const device = await connect(site.hub, name, await pair(request, name), { answers });
      const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { prompt: "把账单对账", harness: "fake", node: name, cwd: "/work/ledger" } })).json();
      await page.goto("/c/" + thread_id);
      const turn = await device.turn();
      device.report(turn, "assistant.message", { text: "对完了" });
      device.report(turn, "session.completed", {});
      await expect(page.getByText("对完了").first()).toBeVisible();
      return { device, asked: turn.session_id };
    };

    const asked = [];
    const far = await work("studio", { "hub.turn_changes": (p) => (asked.push(p), changed) });
    await changes(page);
    const panel = page.locator("[data-diff-tab-panel]");
    await expect(panel.locator(".alex-diff-table")).toContainText("口径二");
    await expect(panel).toContainText("改动太多，这里只列出一部分。");
    await capture(page, "changes-far");
    expect(asked.length).toBeGreaterThan(0);
    expect(asked.every((p) => JSON.stringify(p) === JSON.stringify({ session_id: far.asked, of: "all" }))).toBe(true);

    const old = await work("laptop", {});
    const pane = (await info(page)).getByRole("group", { name: "改动" });
    await expect(pane).toContainText("现在看不到改动");
    await expect(pane).toContainText("这台设备的程序旧，升级后可看");
    await capture(page, "changes-old");
    old.device.leave();
    await expect(pane).toContainText("设备 laptop 不在线，等它连上再看");
    far.device.leave();
  });
}

test("只能查看的副本里还没有改动时，做到一半也不占一条提示", async ({ page, request, site }) => {
  const empty = { isolated: true, read_only: true, undo_note: "页面上放不回你的目录，要交付就到这条对话里说一声", worktree_path: "/copies/idle", repo_root: "/work/ledger", files: [], diff: "" };
  const device = await connect(site.hub, "idle-studio", await pair(request, "idle-studio"), {
    answers: { "hub.turn_changes": () => empty },
  });
  try {
    const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { prompt: "看看账单", harness: "fake", node: "idle-studio", cwd: empty.repo_root } })).json();
    const turn = await device.turn();
    device.report(turn, "session.started", { worktree_path: empty.worktree_path });
    const asked = page.waitForResponse((r) => r.url().includes("/worktree/diff"));
    await page.goto("/c/" + thread_id);
    await (await asked).finished();
    await expect(page.getByRole("button", { name: "停止执行" }).first()).toBeVisible();
    await expect(page.locator("[data-copy-notice]")).toHaveCount(0);
    device.report(turn, "session.completed", {});
  } finally {
    device.leave();
  }
});

test("正做着的副本和原目录撞上了，运行中不打扰他，做完还撞着才说", async ({ page, request, site }) => {
  const why = "你的目录里同一处也改过了，合不到一起";
  const diff = { isolated: true, worktree_path: "/copies/words", repo_root: "/work/words", copy_state: "modified", files: [], diff: "", clash: ["en.po"], why: { "en.po": why } };
  const device = await connect(site.hub, "words-studio", await pair(request, "words-studio"), { answers: { "hub.turn_changes": () => diff } });
  try {
    const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { prompt: "补翻译", harness: "fake", node: "words-studio", cwd: diff.repo_root } })).json();
    const turn = await device.turn();
    device.report(turn, "session.started", { worktree_path: diff.worktree_path });
    const asked = page.waitForResponse((r) => r.url().includes("/worktree/diff"));
    await page.goto("/c/" + thread_id);
    expect((await (await asked).json()).clash).toEqual(["en.po"]);
    await expect(page.getByRole("button", { name: "停止执行" }).first()).toBeVisible();
    await page.waitForTimeout(500);
    await expect(page.locator("[data-copy-notice]")).toHaveCount(0);
    device.report(turn, "assistant.message", { text: "补好了" });
    device.report(turn, "session.completed", {});
    await expect(page.locator("[data-copy-notice]")).toContainText("en.po 无法应用 · " + why);
  } finally {
    device.leave();
  }
});

test("设备只允许查看副本时，对话和首页都不提供放回操作", async ({ page, request, site }) => {
  const note = "页面上放不回你的目录，要交付就到这条对话里说一声";
  const copy = {
    isolated: true, read_only: true, undo_note: note,
    worktree_path: "/copies/ledger", repo_root: "/work/ledger",
    files: [{ path: "bill.txt", added: 1, removed: 0, status: "added" }],
    diff: "diff --git a/bill.txt b/bill.txt\n--- /dev/null\n+++ b/bill.txt\n@@ -0,0 +1 @@\n+对账完成\n",
  };
  const device = await connect(site.hub, "studio", await pair(request, "studio"), {
    answers: { "hub.turn_changes": () => copy },
  });
  try {
    const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { prompt: "对账", harness: "fake", node: "studio", cwd: copy.repo_root } })).json();
    const turn = await device.turn();
    device.report(turn, "session.started", { worktree_path: copy.worktree_path });
    device.report(turn, "assistant.message", { text: "对完了" });
    device.report(turn, "session.completed", {});
    await page.goto("/c/" + thread_id);
    const notice = page.locator("[data-copy-notice]");
    const writes = page.getByRole("button", { name: /应用到原目录|丢掉副本|撤销上轮/ });
    await expect(notice).toContainText(note);
    await expect(writes).toHaveCount(0);
    await notice.getByRole("button", { name: "查看差异" }).click();
    const panel = page.locator("[data-diff-tab-panel]");
    await expect(panel).toContainText(note);
    await expect(panel.locator(".alex-diff-table")).toContainText("对账完成");
    await expect(writes).toHaveCount(0);
    await capture(page, "read-only-copy");
    await page.goto("/");
    await openBar(page);
    const list = page.locator("[data-workspaces]");
    await list.getByRole("button", { name: /^工作区改动/ }).click();
    const row = list.getByRole("listitem").filter({ has: page.locator(`a[href="/c/${thread_id}"]`) });
    await expect(row).toContainText("bill.txt");
    await expect(row).toContainText("只读");
    await expect(page.locator("[data-work-panel] [data-item]").filter({ hasText: "bill.txt" })).toHaveCount(0);
    await expect(writes).toHaveCount(0);
  } finally {
    device.leave();
  }
});
