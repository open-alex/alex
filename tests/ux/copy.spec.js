import { test as base, expect as soon, capture } from "./fixture.js";
import { execFileSync } from "node:child_process";
import { mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { asks } from "./tools.js";
import { gitToolPath } from "./git-tool.js";
import { folders, mode, openBar, worksIn, changes, count, info } from "./home.js";

// Edits files where it was started, the way Claude does, and writes down what it was told.
const claude = `#!/bin/sh
[ "$1" = --version ] && exit 0
for said; do :; done
printf '%s\\n' "cwd:$PWD" "$*" >> "$HOME/told"
beside=$(printf '%s' "$*" | sed -n "s|.*/bin/cat '\\([^']*\\)'.*|\\1|p") # what a hook gives Claude along with the words
note=$( [ -z "$beside" ] || cat "$beside"; cat) # on a device with a grant it comes on standard input
printf '%s\\n' "$note" >> "$HOME/told"
echo '{"type":"system","subtype":"init","session_id":"s1"}'
case "$*" in *"--tools "*Edit*) ;; *"--tools "*) echo '{"type":"result","subtype":"success","result":"我这里只能看，没法动手改"}'; exit 0 ;; esac
case "$said" in *慢慢*) for i in $(seq 600); do [ -e "$HOME/go" ] && break; sleep 0.1; done ;; esac
case "$said" in *切到发布分支*) git switch -q release/test || exit 1 ;; esac
case "$said" in *版本号*) sed 's/0\\.3\\.0/0.4.0/' package.json > p.tmp && mv p.tmp package.json ;; esac
case "$said" in *说明*) echo 用法 > 说明.md ;; esac
case "$said" in *清掉列表*) rm -f list.js ;; esac
case "$said" in *不进仓库*) echo data/ > .gitignore ;; esac
case "$said" in *日志*) mkdir -p out && echo 日志 > out/log.txt ;; esac
case "$said" in *补一行*) echo 示例 >> 说明.md ;; esac
case "$said" in *撤掉记录*) rm -r out ;; esac
case "$said" in *听我的*) sed 's/0\\.4\\.0/1.0.0/' package.json > p.tmp && mv p.tmp package.json ;; esac
case "$said" in *合一下*)
  at=$(printf '%s' "$note" | sed -n 's|.*就在 \\(.*\\)/merged 里单独写一行.*|\\1|p')
  [ -e "$at/now/package.json" ] || echo package.json > "$at/merged"
  grep -q '1\\.0\\.0' "$at/now/package.json" && sed 's/0\\.4\\.0/1.0.0-0.4.0/' package.json > p.tmp && mv p.tmp package.json && echo package.json > "$at/merged" ;; esac
case "$said" in *新仓库*) mkdir nest && git init -q nest && echo n > nest/n ;; esac
case "$said" in *许多*) for i in $(seq 310); do echo $i > f$i; done ;; esac
case "$said" in *提交*) git add -A && git -c user.name=t -c user.email=t@t -c commit.gpgsign=false commit -qm 改好 ;; esac
echo '{"type":"result","subtype":"success","result":"做完了"}'
`;
const text = (version) => `{\n  "name": "todo-cli",\n  "version": "${version}",\n  "license": "MIT"\n}\n`;
const half = "// 我改到一半\n";

// The owner is in the middle of something: nothing of it is committed.
async function repository(path) {
  await mkdir(path, { recursive: true });
  const git = (...args) =>
    execFileSync("git", ["-C", path, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "-c", "core.quotepath=off", ...args], { encoding: "utf8" }).trim();
  const write = (name, value) => writeFile(join(path, name), value), read = (name) => readFile(join(path, name), "utf8");
  git("init", "-q", "-b", "main");
  await write("package.json", text("0.3.0"));
  await write("list.js", "// 列表\n");
  git("add", "-A");
  git("commit", "-qm", "base");
  await write("list.js", half);
  const copies = () => {
    try {
      return git("worktree", "list").split("\n").length;
    } catch {
      return 0; // one is just being taken away, and Git cannot tell
    }
  };
  return { path, git, write, read, copies };
}

let tools;
const test = base.extend({
  toolPath: async ({}, use) => use(tools ??= gitToolPath()),
  repo: async ({ hubHome }, use) => use(await repository(join(hubHome, "work", "todo-cli"))),
  told: async ({ hubHome }, use) =>
    use(async () => {
      const all = await readFile(join(hubHome, "told"), "utf8");
      return { all, places: all.split("\n").filter((l) => l.startsWith("cwd:")).map((l) => l.slice(4)) };
    }),
  api: async ({ request }, use) =>
    use(async (path, data) => {
      const res = await (data ? request.post("/api/v1/" + path, { data }) : request.get("/api/v1/" + path));
      expect(res.ok(), path + (res.ok() ? "" : " " + (await res.text()))).toBeTruthy();
      return res.json();
    }),
});
test.use({ initialPermission: "auto", entry: "domain", claude });
test.describe.configure({ timeout: 90_000 }); // each look at a copy starts Git some forty times
const expect = soon.configure({ timeout: 20_000 });

const button = (where, name) => where.getByRole("button", { name, exact: true });
const inCopy = (page) => page.locator("[data-copy-notice]");
const cameBack = (page) => page.locator("[data-system-notice]");
const panelOf = (page) => page.locator("[data-diff-tab-panel]");
async function applyToOriginal(page) {
  await button(inCopy(page), "应用到原目录").click();
  await expect(panelOf(page)).toContainText("不会提交、推送或上线");
  await button(panelOf(page), "确认应用").click();
  await expect(panelOf(page).getByRole("status")).toContainText(/放回去了|等它做完/);
  await page.locator("main").getByRole("tab", { name: "对话", exact: true }).click();
}
const lost = (page) => panelOf(page).getByText(/^会从你的目录里删掉这 \d+ 个：/).locator("..");
const guard = async (api, cwd) => {
  const sent = await api("chat/send", { prompt: "守候 [FAKE:APPROVAL]", cwd, tier: "workhorse" });
  await expect.poll(async () => (await api("threads/" + sent.thread_id)).session.Status).toBe("waiting_approval");
  return sent;
};
async function leaves(api, { thread_id }) {
  const { approvals } = await api("threads/" + thread_id);
  await api("approvals/" + approvals[0].ID + "/resolve", { approved: true });
  await expect.poll(async () => (await api("threads/" + thread_id)).session.Status).toBe("completed");
}
async function open(page, thread) {
  await page.goto("/c/" + thread);
  await expect(page.getByText("做完了").first()).toBeVisible();
}
const pick = async (page, path) => {
  await folders(page);
  const box = page.getByLabel("自定义 Workdir 路径");
  await box.fill(path);
  await box.press("Enter");
};
const say = async (page, words) => {
  await page.locator("main .composer-editor [role=textbox]:visible").fill(words);
  await button(page, "发送消息").click();
};
const withClaude = async (page) => {
  const tier = await page.request.put("/api/v1/tiers/workhorse", {
    headers: { "X-Alex-Web": "1", Origin: new URL((await page.goto("/c")).url()).origin }, data: { candidates: [{ harness: "cc" }], is_default: true },
  });
  expect(tier.ok()).toBeTruthy();
  await page.reload();
};
const noScroll = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(1);

for (const width of [390, 1440])
  test(width + "px 同一个目录里另一条对话没做完时再改：页面写明改在副本里，确认应用后等它做完，到时候自己放，你没提交的不动", async ({ page, api, repo, told, hubHome }) => {
    await page.setViewportSize({ width, height: 900 });
    const other = await guard(api, repo.path);
    const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0，慢慢来", harness: "cc", cwd: repo.path });
    await page.goto("/c/" + thread_id);
    await worksIn(page, "todo-cli 的副本");
    await expect(button(page, "停止执行")).toBeVisible();
    await expect(inCopy(page)).toHaveCount(0);
    await capture(page, "parallel-" + width);
    await writeFile(join(hubHome, "go"), "");
    await expect(page.getByText("做完了").first()).toBeVisible();
    await expect(inCopy(page)).toContainText("副本有未提交的改动");
    await expect(inCopy(page)).toContainText("1 个文件 · 原目录 " + repo.path);
    await worksIn(page, "todo-cli 的副本");
    await noScroll(page);
    await capture(page, "in-copy-" + width);
    expect(await repo.read("package.json")).toBe(text("0.3.0"));
    const { all, places: [cwd] } = await told();
    expect(cwd).toContain("/worktrees/");
    expect(await readFile(join(cwd, "list.js"), "utf8")).toBe(half);
    expect(all).toContain("用户选的目录是 " + repo.path + "，你的改动还没有到那里");

    // The other one's work would be mixed up with it.
    await applyToOriginal(page);
    await expect(page.getByText("还有别的对话在你的目录里没做完，也可能在等你批准。等它做完就自动放回去，不用再说一次；先不放了，说一声就行。")).toBeVisible();
    await expect(inCopy(page)).toHaveText("另一条对话结束后自动应用到原目录");
    await expect(inCopy(page).getByRole("button")).toHaveCount(0);
    await expect(inCopy(page).locator("[data-slot=card-title]"), "只是一行话，不是一块").toHaveCount(0);
    await noScroll(page);
    expect(await repo.read("package.json")).toBe(text("0.3.0"));
    await capture(page, "not-yet-" + width);
    await leaves(api, other);
    await expect(cameBack(page).last()).toContainText("放回去了 1 个文件", { timeout: 40_000 });
    await expect(inCopy(page)).toHaveCount(0);
    await worksIn(page, "todo-cli", repo.path);
    await capture(page, "back-" + width);
    expect(await repo.read("package.json")).toBe(text("0.4.0"));
    expect(repo.git("status", "--porcelain").split("\n").map((l) => l.trim())).toEqual(["M list.js", "M package.json"]);
    expect(await repo.read("list.js")).toBe(half);
    expect(repo.git("diff", "--cached", "--name-only")).toBe("");
    expect(repo.git("worktree", "list").split("\n")).toHaveLength(1);

    // From now on it works there itself, and the change is still the conversation's.
    await page.reload();
    await expect(page.getByText("做完了").first()).toBeVisible();
    await expect(inCopy(page)).toHaveCount(0);
    await expect(cameBack(page).last()).toHaveText(/^放回去了 1 个文件。你的文件原来的样子留在设备上的 \S+\/undone\/\S+ 里$/); // the answer above it says the opposite
    await say(page, "再写一份说明");
    await expect.poll(() => repo.read("说明.md").catch(() => "")).toBe("用法\n");
    expect((await told()).places).toEqual([cwd, repo.path]);
    expect((await told()).all).toContain("副本里的改动已经放回用户的目录");
    await expect(page.locator("[data-turn-answer]")).toHaveCount(2);
    await changes(page);
    for (const name of [/package\.json/, /说明\.md/]) await expect(panelOf(page).getByRole("button", { name })).toBeVisible();
  });

for (const width of [390, 1440])
  test(width + "px 你也改过同一处：放回去之前先说是哪个文件，那个不盖，别的照放，副本留着；不要了可以丢掉", async ({ page, api, repo }) => {
    await page.setViewportSize({ width, height: 900 });
    const other = await guard(api, repo.path);
    const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0，再写一份说明", harness: "cc", cwd: repo.path });
    await open(page, thread_id);
    await leaves(api, other);
    await repo.write("package.json", text("1.0.0"));
    await page.reload();
    await expect(inCopy(page)).toContainText("package.json 无法应用 · 你的目录里同一处也改过了，合不到一起");
    await capture(page, "clash-" + width);
    await button(inCopy(page), "应用到原目录").click();
    const panel = panelOf(page);
    const title = panel.getByText(`将文件改动应用到 ${repo.path}？`);
    await expect(title).toBeVisible();
    expect(await title.evaluate((el) => el.scrollWidth - el.clientWidth), "the path runs out of the box").toBeLessThanOrEqual(1);
    await expect(panel.getByText("以下文件不会应用，原文件和副本都保留").locator("..")).toContainText("package.json：你的目录里同一处也改过了，合不到一起");
    await noScroll(page);
    await capture(page, "clash-confirm-" + width);
    await button(panel, "确认应用").click();
    await expect(panel.getByRole("alert")).toContainText("放回去了 1 个文件。package.json 没有放回去：你的目录里同一处也改过了，合不到一起。没有放回去的还在副本里");
    expect(await repo.read("package.json")).toBe(text("1.0.0"));
    expect(await repo.read("说明.md")).toBe("用法\n");
    await expect(panel.getByRole("button", { name: /说明\.md/ })).toHaveCount(0);
    await expect(panel.getByRole("button", { name: /package\.json/ })).toBeVisible();

    await button(panel, "应用到原目录").click(); // there is nothing left that would fit
    await expect(panel).toContainText("目前没有可应用的文件");
    await expect(button(panel, "确认应用")).toBeDisabled();
    await capture(page, "nothing-fits-" + width);
    await button(panel, "取消").click();

    await button(panel, "丢掉副本").click();
    await button(panel, "确认丢掉").click();
    await expect(panel).toContainText(/没有丢掉：.*package\.json/);
    await button(panel, "丢掉副本").click();
    await expect(panel.getByText("这些只在副本里，会一起丢掉：").locator("..")).toContainText("还没放回的改动：package.json");
    await panel.getByLabel("同时丢弃副本独有的改动和提交").check();
    await capture(page, "discard-" + width);
    await button(panel, "确认丢掉").click();
    await expect.poll(() => repo.copies()).toBe(1);
    await page.reload();
    await expect(page.getByText("做完了").first()).toBeVisible();
    await worksIn(page, "todo-cli", repo.path);
    await expect(inCopy(page)).toHaveCount(0);
    await expect(cameBack(page).last()).toHaveText("副本丢掉了，里面没放回去的改动也一起没了");
    expect(await repo.read("package.json")).toBe(text("1.0.0"));
  });

for (const width of [390, 1440])
  test(width + "px 两边改了同一处：让这条对话合一下，你的目录在点放回去之前一直不变，放之前写明哪个会换成它处理好的版本", async ({ page, api, repo, told }) => {
    await page.setViewportSize({ width, height: 900 });
    const other = await guard(api, repo.path);
    const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0，再写一份说明", harness: "cc", cwd: repo.path });
    await open(page, thread_id);
    await leaves(api, other);
    await repo.write("package.json", text("1.0.0"));
    await page.reload();
    await expect(inCopy(page)).toContainText("package.json 无法应用 · 你的目录里同一处也改过了，合不到一起");
    const before = repo.git("status", "--porcelain");
    await say(page, "package.json 那边也有人改了同一个地方，你跟最新的合一下，然后我再放回去");
    await expect(page.locator("[data-turn-answer]")).toHaveCount(2);
    await page.reload();
    await expect(inCopy(page)).toContainText("2 个文件");
    await expect(inCopy(page)).not.toContainText("无法应用");
    expect(await repo.read("package.json")).toBe(text("1.0.0"));
    expect(repo.git("status", "--porcelain")).toBe(before);
    expect((await told()).all).toContain("现在放不回去：package.json。");

    await button(inCopy(page), "应用到原目录").click();
    const panel = panelOf(page);
    await expect(panel.getByText("你的目录里也改了同一处，会换成这条对话处理好的版本：").locator("..")).toContainText("package.json");
    await expect(panel).toContainText("你原有的文件要是被换掉或删掉，会先在设备上留一份");
    await noScroll(page);
    await capture(page, "merged-confirm-" + width);
    expect(await repo.read("package.json")).toBe(text("1.0.0"));
    await button(panel, "确认应用").click();
    await expect(panel).toContainText("放回去了 2 个文件。你的文件原来的样子留在设备上的");
    await expect(panel).toContainText("package.json 两边改过同一处，放进去的是这条对话处理好的版本");
    await capture(page, "merged-back-" + width);
    expect(await repo.read("package.json")).toBe(text("1.0.0-0.4.0"));
    expect(await repo.read("说明.md")).toBe("用法\n");
    expect(repo.git("worktree", "list").split("\n")).toHaveLength(1);
  });

test("390px 说一声放回去：它答完就到你的目录，写明放了几个，不用再去点按钮", async ({ page, api, repo }) => {
  await page.setViewportSize({ width: 390, height: 900 });
  const other = await guard(api, repo.path);
  const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path });
  await open(page, thread_id);
  await expect(inCopy(page)).toContainText("副本有未提交的改动");
  await leaves(api, other);
  await api("chat/send", { prompt: asks("放回去吧", "put_back"), harness: "fake", thread_id });
  await expect(cameBack(page).last()).toContainText("放回去了 1 个文件");
  await expect(inCopy(page)).toHaveCount(0);
  await worksIn(page, "todo-cli", repo.path);
  expect(await repo.read("package.json")).toBe(text("0.4.0"));
  expect(await repo.read("list.js")).toBe(half);
  await noScroll(page);
  await capture(page, "back-on-his-word-390");
});

// A workspace remains discoverable without making it a decision or a delivery receipt.
for (const width of [390, 1440])
  test(width + "px 从首页工作区改动查看差异，副本不算待办，确认应用才改原目录", async ({ page, api, repo }) => {
    await page.setViewportSize({ width, height: 900 });
    const other = await guard(api, repo.path);
    const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path });
    const workspace = async () => (await api("progress")).workspaces?.find((it) => it.thread_id === thread_id);
    await expect.poll(async () => (await workspace())?.detail ?? "").toContain("package.json");
    const { owner, desk } = await api("progress");
    expect(owner.map((it) => it.thread_id)).toEqual([other.thread_id]); // The actual approval stays.
    expect(desk?.filter((it) => it.state === "owner" && it.thread_id === thread_id) ?? []).toHaveLength(0);
    await api("chat/send", { prompt: "再写一份说明", harness: "cc", thread_id });
    await expect.poll(async () => (await workspace())?.detail ?? "").toContain("说明.md");
    await leaves(api, other);
    await expect.poll(async () => (await api("progress")).owner).toHaveLength(0);

    await page.goto("/");
    await openBar(page);
    const list = page.locator("[data-workspaces]");
    await expect(list.getByRole("button", { name: /^工作区改动/ })).toContainText("工作区改动");
    await expect(page.locator("[data-work-panel] [data-item]")).toHaveCount(0);
    await expect(count(page, "needs")).toHaveCount(0);
    await list.getByRole("button", { name: /^工作区改动/ }).click();
    const row = list.getByRole("listitem").filter({ has: page.locator(`a[href="/c/${thread_id}"]`) });
    await expect(row).toBeVisible();
    await expect(row).toContainText("说明.md");
    await expect(row).toContainText("package.json");
    await expect(list.getByRole("button"), "只有展开那一个，没有替他决定的按钮").toHaveCount(1);
    await noScroll(page);
    await capture(page, "workspace-index-" + width);
    await row.click();
    await expect(page).toHaveURL("/c/" + thread_id);
    await button(inCopy(page), "查看差异").click();
    const panel = panelOf(page);
    await panel.getByRole("button", { name: /package\.json/ }).click();
    await expect(panel.locator(".alex-diff-table")).toContainText("0.4.0");
    await expect(panel.getByRole("button", { name: /说明\.md/ })).toBeVisible();
    await expect(panel.getByRole("button", { name: /list\.js/ })).toHaveCount(0);
    await button(panel, "应用到原目录").click();
    await expect(panel).toContainText("只更新原目录里的文件，不合并分支，也不会提交、推送或上线");
    await noScroll(page);
    await capture(page, "workspace-review-" + width);
    expect(await repo.read("package.json")).toBe(text("0.3.0"));
    const head = repo.git("rev-parse", "HEAD");
    await button(panel, "确认应用").click();
    await expect(panel.getByRole("status")).toContainText("放回去了 2 个文件");
    await expect.poll(workspace).toBeUndefined();
    expect(repo.git("rev-parse", "HEAD")).toBe(head);
    expect(repo.git("diff", "--cached", "--name-only")).toBe("");
    expect(await repo.read("package.json")).toBe(text("0.4.0"));
    expect(await repo.read("说明.md")).toBe("用法\n");
    expect(await repo.read("list.js")).toBe(half);
  });

test("首页只链接原对话，打开后核对最新冲突，不能覆盖原目录", async ({ page, api, repo }) => {
  const other = await guard(api, repo.path);
  const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path });
  await expect.poll(async () => (await api("progress")).workspaces?.map((it) => it.thread_id) ?? []).toContain(thread_id);
  await leaves(api, other);
  await repo.write("package.json", text("1.0.0"));
  await page.goto("/");
  await openBar(page);
  const list = page.locator("[data-workspaces]");
  await list.getByRole("button", { name: /^工作区改动/ }).click();
  await list.locator(`a[href="/c/${thread_id}"]`).click();
  await expect(inCopy(page)).toContainText("package.json 无法应用");
  await button(inCopy(page), "应用到原目录").click();
  await expect(button(panelOf(page), "确认应用")).toBeDisabled();
  expect(await repo.read("package.json")).toBe(text("1.0.0"));
});

test("副本提交有版本号，继续编辑后独立列出未提交的改动，不推断已上线", async ({ page, api, repo }) => {
  const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path, write_intent: true });
  await open(page, thread_id);
  await expect(inCopy(page)).toContainText("副本有未提交的改动");
  const { session } = await api("threads/" + thread_id);
  const git = (...args) => repo.git("-C", session.WorktreePath, ...args);
  git("commit", "-qm", "version", "package.json");
  const commit = git("rev-parse", "HEAD");
  await page.reload();
  await expect(inCopy(page)).toContainText("副本已提交 " + commit.slice(0, 9));
  await expect(inCopy(page)).not.toContainText("已上线");
  await writeFile(join(session.WorktreePath, "draft.txt"), "next");
  await page.reload();
  await expect(inCopy(page)).toContainText("副本有提交和未提交的改动");
  await expect(inCopy(page)).not.toContainText("已上线");
  expect(await repo.read("package.json")).toBe(text("0.3.0"));
  expect(await repo.read("list.js")).toBe(half);
});

test("你的目录里已经删掉的文件，让这条对话处理以后再放：确认时写明会重新放一个", async ({ page, api, repo }) => {
  const other = await guard(api, repo.path);
  const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path });
  await open(page, thread_id);
  await leaves(api, other);
  await rm(join(repo.path, "package.json"));
  await page.reload();
  await expect(inCopy(page)).toContainText("package.json 无法应用 · 你那边已经没有这个文件了");
  await say(page, "跟我那边合一下，package.json 要你的");
  await expect(page.locator("[data-turn-answer]")).toHaveCount(2);
  await page.reload();
  await expect(inCopy(page)).not.toContainText("无法应用");
  await button(inCopy(page), "应用到原目录").click();
  const panel = panelOf(page);
  await expect(panel.getByText("你的目录里已经删掉了，会重新放一个：").locator("..")).toContainText("package.json");
  await expect(panel.getByText("你的目录里也改了同一处")).toHaveCount(0);
  await capture(page, "gone-and-back-1440");
  await button(panel, "确认应用").click();
  await expect(panel).toContainText("放回去了 1 个文件");
  expect(await repo.read("package.json")).toBe(text("0.4.0"));
});

test("放回去过一次、有一个没放成：让它接着改完再放一次，新改的、改回去的都到你的目录，副本才清掉", async ({ page, api, repo }) => {
  const other = await guard(api, repo.path);
  const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0，写一份说明，记下日志", harness: "cc", cwd: repo.path });
  await open(page, thread_id);
  await leaves(api, other);
  await repo.write("package.json", text("1.0.0"));
  await page.reload();
  await expect(inCopy(page)).toContainText("package.json 无法应用");
  await button(inCopy(page), "应用到原目录").click();
  const panel = panelOf(page);
  await button(panel, "确认应用").click();
  await expect(panel.getByRole("alert")).toContainText("放回去了 2 个文件。package.json 没有放回去");
  expect(await repo.read("out/log.txt")).toBe("日志\n");

  await open(page, thread_id); // away from the list of changes
  await say(page, "版本号听我的，用法补一行，撤掉记录");
  await expect(page.locator("[data-turn-answer]")).toHaveCount(2);
  await page.reload();
  await expect(inCopy(page)).toContainText("2 个文件");
  await expect(inCopy(page)).not.toContainText("无法应用"); // he has touched neither of them
  await button(inCopy(page), "应用到原目录").click();
  await expect(lost(page)).toHaveText("会从你的目录里删掉这 1 个：out/log.txt");
  await expect(panel.getByRole("button", { name: /说明\.md/ })).toBeVisible();
  await capture(page, "once-more");
  await button(panel, "确认应用").click();
  await expect(panel).toContainText("放回去了 2 个文件。其中从你的目录里删掉 1 个：out/log.txt");
  await open(page, thread_id);
  await expect(cameBack(page).last()).toContainText("放回去了 2 个文件");
  await expect(inCopy(page)).toHaveCount(0);
  expect(await repo.read("说明.md")).toBe("用法\n示例\n");
  expect(await repo.read("package.json")).toBe(text("1.0.0"));
  expect(await repo.read("out/log.txt").catch(() => "")).toBe("");
  expect(repo.git("worktree", "list").split("\n")).toHaveLength(1);
});

for (const width of [390, 1440])
  test(width + "px 在副本里只问了一句，输入框上面不写副本的事，打开时也不闪一下；接着改了文件才写", async ({ page, api, repo }) => {
    await page.setViewportSize({ width, height: 900 });
    await guard(api, repo.path);
    const { thread_id } = await api("chat/send", { prompt: "这个项目是做什么的", harness: "cc", cwd: repo.path });
    await page.addInitScript(() => {
      window.noticed = 0;
      new MutationObserver(() => { if (document.querySelector("[data-copy-notice]")) window.noticed++; }).observe(document, { childList: true, subtree: true });
    });
    await expect.poll(async () => (await api("threads/" + thread_id)).session.Status).toBe("completed");
    await open(page, thread_id);
    await worksIn(page, "todo-cli 的副本");
    await expect((await info(page)).getByRole("group", { name: "改动" })).toBeVisible();
    if (width < 768) await page.keyboard.press("Escape");
    await page.waitForTimeout(1000);
    expect(await page.evaluate(() => window.noticed), "一帧都没出现过").toBe(0);
    await noScroll(page);
    await capture(page, "asked-only-" + width);
    await say(page, "版本号改到 0.4.0");
    await expect(page.locator("[data-turn-answer]")).toHaveCount(2);
    await expect(inCopy(page)).toContainText("副本有未提交的改动");
    await expect(inCopy(page)).toContainText("1 个文件 · 原目录 " + repo.path);
    await expect(button(inCopy(page), "应用到原目录")).toBeEnabled();
    await capture(page, "then-changed-" + width);
    await say(page, "这样改有什么影响");
    await expect(page.locator("[data-turn-answer]")).toHaveCount(3);
    await expect(inCopy(page), "没放回去之前，再问一句也还写着").toContainText("副本有未提交的改动");
  });

for (const width of [390, 1440])
  test(width + "px 副本里的改动你的目录里都有了：输入框上面不再写，打开代码改动就能把副本丢掉", async ({ page, api, repo }) => {
    await page.setViewportSize({ width, height: 900 });
    const other = await guard(api, repo.path);
    const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path });
    await open(page, thread_id);
    await leaves(api, other);
    await repo.write("package.json", text("0.4.0"));
    await page.reload();
    await worksIn(page, "todo-cli 的副本"); // 还在副本里做，页脚写着
    const aside = await info(page);
    await expect(aside).toContainText("没有可应用的文件改动");
    await expect(inCopy(page)).toHaveCount(0);
    await noScroll(page);
    await capture(page, "nothing-left-" + width);
    await aside.getByRole("group", { name: "改动", exact: true }).getByRole("button", { name: /更多/ }).click();
    await page.getByRole("menuitem", { name: "丢掉副本", exact: true }).click();
    await expect(button(panelOf(page), "应用到原目录")).toHaveCount(0);
    await capture(page, "nothing-left-discard-" + width);
    await button(panelOf(page), "确认丢掉").click();
    await expect(panelOf(page)).toContainText("副本已经丢掉。你的目录没有动。");
    await page.reload();
    await expect(cameBack(page)).toHaveText("副本丢掉了");
    await expect(inCopy(page)).toHaveCount(0);
    expect(repo.git("worktree", "list").split("\n")).toHaveLength(1);
    expect(await repo.read("package.json")).toBe(text("0.4.0"));
  });

for (const width of [390, 1440])
  test(width + "px 勾上「在副本里改」，目录里没有别人也不直接改", async ({ page, repo, told }) => {
    await page.setViewportSize({ width, height: 900 });
    await withClaude(page);
    await folders(page);
    const path = page.getByLabel("自定义 Workdir 路径"), box = page.getByRole("checkbox", { name: "在副本里改，原目录保持不变" });
    await box.check();
    await capture(page, "choose-copy-" + width);
    await path.fill(repo.path);
    await path.press("Enter");
    await say(page, "版本号改到 0.4.0");
    await expect(page.getByText("做完了").first()).toBeVisible();
    await expect(inCopy(page)).toContainText("副本有未提交的改动");
    expect(await repo.read("package.json")).toBe(text("0.3.0"));
    expect((await told()).all).toContain("你在一份副本里");
    await button(inCopy(page), "查看差异").click();
    await expect(panelOf(page)).toContainText("原目录 " + repo.path);
    await button(panelOf(page), "应用到原目录").click();
    await button(panelOf(page), "确认应用").click();
    await expect(panelOf(page)).toContainText("放回去了 1 个文件");
    await expect.poll(() => repo.read("package.json")).toBe(text("0.4.0"));

    // That was for one sentence. The next one is about the directory itself, also
    // when it was ticked in a conversation that was there already.
    const answers = page.locator("[data-turn-answer]");
    await page.locator("main").getByRole("tab", { name: "对话", exact: true }).click();
    await say(page, "再写一份说明");
    await expect.poll(() => repo.read("说明.md").catch(() => "")).toBe("用法\n");
    await expect(answers).toHaveCount(2);
    expect((await told()).places.at(-1)).toBe(repo.path);
    await expect(inCopy(page)).toHaveCount(0);
    await folders(page);
    await box.check();
    await page.keyboard.press("Escape");
    await say(page, "清掉列表");
    await expect(inCopy(page)).toContainText("副本有未提交的改动");
    await expect(answers).toHaveCount(3);
    expect(await repo.read("list.js")).toBe(half);
    await button(inCopy(page), "应用到原目录").click();
    await button(panelOf(page), "确认应用").click();
    await expect(panelOf(page)).toContainText("放回去了 1 个文件");
    await expect.poll(() => repo.read("list.js").catch(() => "")).toBe("");
    await page.locator("main").getByRole("tab", { name: "对话", exact: true }).click();
    await say(page, "跑出日志");
    await expect(answers).toHaveCount(4);
    expect((await told()).places.at(-1)).toBe(repo.path);
    await expect(inCopy(page)).toHaveCount(0);
  });

test("第一轮还没做完，只在目录标明副本；改了几百个文件也说对有几个", async ({ page, api, hubHome, repo }) => {
  // Making the copy takes a while. The page has asked for the changes before there was one, and hears so only after that.
  await writeFile(join(hubHome, "git"), '#!/bin/sh\ncase " $* " in *" worktree add "*) sleep 1 ;; esac\nPATH=${PATH#*:}; export PATH\nexec git "$@"\n', { mode: 0o755 });
  await page.route("**/worktree/diff*", async (route) => {
    const [{ ID }] = (await api("threads")).threads;
    await expect.poll(async () => (await api("threads/" + ID)).session.WorktreePath).not.toBe("");
    await page.waitForTimeout(500);
    await route.fulfill({ json: { isolated: false, files: [], diff: "" } });
  }, { times: 1 });
  await withClaude(page);
  await folders(page);
  await page.getByRole("checkbox", { name: "在副本里改，原目录保持不变" }).check();
  await page.keyboard.press("Escape");
  await pick(page, repo.path);
  const late = page.waitForResponse(/worktree\/diff/);
  await say(page, "版本号改到 0.4.0，再建许多文件，慢慢来");
  await (await late).finished();
  await page.waitForTimeout(300);
  await worksIn(page, "todo-cli 的副本");
  await expect(inCopy(page)).toHaveCount(0);
  await expect(button(page, "停止执行")).toBeVisible();
  await capture(page, "copy-while-working");
  // What it knows of the copy at the end is from the beginning.
  await page.route("**/worktree/diff*", async (route) => {
    await page.waitForTimeout(1500);
    await route.continue();
  }, { times: 1 });
  await writeFile(join(hubHome, "go"), "");
  await expect(button(page, "停止执行")).toHaveCount(0);
  await expect(inCopy(page).getByText("丢掉副本")).toHaveCount(0);
  await expect(page.getByText("做完了").first()).toBeVisible();
  await expect(inCopy(page)).toContainText("副本有未提交的改动");
  await expect(inCopy(page)).toContainText("311 个文件"); // more than the page lists
  await applyToOriginal(page);
  await expect(cameBack(page)).toContainText("放回去了 311 个文件");
});

for (const width of [390, 1440])
  test(width + "px 放回去会删掉你的文件：先列出来再确认，清单变了重新确认，结果写明删了什么、原来的留在哪", async ({ page, api, repo }) => {
    await page.setViewportSize({ width, height: 900 });
    const { thread_id } = await api("chat/send", { prompt: "清掉列表", harness: "cc", cwd: repo.path, write_intent: true });
    await open(page, thread_id);
    await expect(inCopy(page)).toContainText("副本有未提交的改动");
    await button(inCopy(page), "应用到原目录").click(); // a press here puts nothing back yet
    const panel = panelOf(page);
    await expect(lost(page)).toHaveText("会从你的目录里删掉这 1 个：list.js");
    await expect(panel).toContainText("你原有的文件要是被换掉或删掉，会先在设备上留一份");
    await expect(panel).not.toContainText("可以撤销");
    await noScroll(page);
    await capture(page, "removes-" + width);
    await button(panel, "取消").click();
    expect(await repo.read("list.js")).toBe(half);

    await button(panel, "应用到原目录").click();
    await expect(lost(page)).toContainText("list.js");
    const { session } = await api("threads/" + thread_id);
    await rm(join(session.WorktreePath, "package.json"));
    await button(panel, "确认应用").click();
    await expect(panel.getByRole("alert")).toContainText(/未能应用到原目录。.*会从你的目录里删掉 .*package\.json.*再确认/);
    expect(await repo.read("list.js")).toBe(half);
    expect(await repo.read("package.json")).toBe(text("0.3.0"));

    await button(panel, "应用到原目录").click();
    await expect(lost(page)).toHaveText("会从你的目录里删掉这 2 个：list.jspackage.json");
    await button(panel, "确认应用").click();
    await expect(panel).toContainText("放回去了 2 个文件。其中从你的目录里删掉 2 个：list.js、package.json。你的文件原来的样子留在设备上的 ");
    await capture(page, "removed-" + width);
    await expect.poll(() => repo.git("status", "--porcelain").split("\n").map((l) => l.trim())).toEqual(["D list.js", "D package.json"]);
    const [, aside] = (await panel.innerText()).match(/留在设备上的 (\S+) 里/);
    expect(await readFile(join(aside, "list.js"), "utf8")).toBe(half);
  });

test("对话把数据目录写进 .gitignore：确认应用后，你没提交的数据还在", async ({ page, api, repo }) => {
  await mkdir(join(repo.path, "data"));
  await repo.write("data/账单.csv", "我记的\n");
  const { thread_id } = await api("chat/send", { prompt: "数据不进仓库", harness: "cc", cwd: repo.path, write_intent: true });
  await open(page, thread_id);
  await expect(inCopy(page)).toContainText("1 个文件 · 原目录 " + repo.path);
  await applyToOriginal(page);
  await expect(cameBack(page)).toHaveText("放回去了 1 个文件");
  expect(await repo.read(".gitignore")).toBe("data/\n");
  expect(await repo.read("data/账单.csv")).toBe("我记的\n");
});

test("副本里有被忽略的文件：确认应用前也先列出来，看过才放", async ({ page, api, repo }) => {
  await repo.write(".git/info/exclude", "out/\n");
  const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0，跑出日志", harness: "cc", cwd: repo.path, write_intent: true });
  await open(page, thread_id);
  await expect(inCopy(page)).toContainText("1 个文件");
  await button(inCopy(page), "应用到原目录").click();
  const going = panelOf(page).getByText("Git 忽略的这些不在改动里，会跟着副本一起删掉：").locator("..");
  await expect(going).toContainText("out/");
  expect(await repo.read("package.json")).toBe(text("0.3.0"));
  await button(panelOf(page), "确认应用").click();
  await expect(panelOf(page)).toContainText("放回去了 1 个文件");
  expect(await repo.read("package.json")).toBe(text("0.4.0"));
});

for (const width of [390, 1440])
  test(width + "px 中间只读问一句、换个目录再回来：没放回的副本一直列着，接着在里面改", async ({ page, api, hubHome, repo, told }) => {
    await page.setViewportSize({ width, height: 900 });
    const aside = await repository(join(hubHome, "work", "notes"));
    const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path, write_intent: true });
    await open(page, thread_id);
    await expect(inCopy(page)).toContainText("副本有未提交的改动");
    const copy = (await told()).places.at(-1);
    const answers = page.locator("[data-turn-answer]");

    await api("chat/send", { thread_id, prompt: "现在到哪了", permission_mode: "plan" });
    await expect(answers).toHaveCount(2);
    await expect(inCopy(page)).toContainText("副本有未提交的改动");
    expect((await told()).places.at(-1)).toBe(copy);
    await (await mode(page)).click();
    await page.locator('[data-perm-option="default"]').click();
    await say(page, "再写一份说明");
    await expect(answers).toHaveCount(3);
    await expect(inCopy(page)).toContainText("2 个文件");
    expect((await told()).places.at(-1)).toBe(copy);
    expect(await repo.read("说明.md").catch(() => "")).toBe("");

    await pick(page, aside.path);
    await say(page, "这边清掉列表");
    await expect(answers).toHaveCount(4);
    expect((await told()).places.at(-1)).toBe(aside.path);
    const before = page.locator('[data-copy-notice="before"]');
    await expect(before).toContainText("副本有未提交的改动");
    await expect(before).toContainText("2 个文件 · 设备 local · 原目录 " + repo.path);
    await noScroll(page);
    await capture(page, "copy-before-" + width);
    await button(before, "查看差异").click();
    await expect(panelOf(page)).toContainText("原目录 " + repo.path);
    await expect(panelOf(page).getByRole("button", { name: /说明\.md/ })).toBeVisible();
    await expect(panelOf(page).getByRole("button", { name: /list\.js/ })).toHaveCount(0); // that was over there
    await capture(page, "copy-before-changes-" + width);
    await page.locator("main").getByRole("tab", { name: "对话", exact: true }).click();

    await pick(page, repo.path);
    await say(page, "这里也清掉列表");
    await expect(answers).toHaveCount(5);
    expect((await told()).places.at(-1)).toBe(copy);
    expect(await repo.read("list.js")).toBe(half);
    await expect(page.locator('[data-copy-notice="now"]')).toContainText("3 个文件 · 原目录 " + repo.path);
    await expect(before).toHaveCount(0);

    // From elsewhere it can be put back as well.
    await pick(page, aside.path);
    await say(page, "接着写一份说明");
    await expect(answers).toHaveCount(6);
    await button(before, "应用到原目录").click();
    await expect(lost(page)).toContainText("list.js");
    await button(panelOf(page), "确认应用").click();
    await expect(panelOf(page)).toContainText("放回去了 3 个文件");
    expect(await repo.read("package.json")).toBe(text("0.4.0"));
    expect(await repo.read("说明.md")).toBe("用法\n");
    await page.locator("main").getByRole("tab", { name: "对话", exact: true }).click();
    await expect(inCopy(page)).toHaveCount(0);
  });

test("目录不是 Git 仓库还勾了「在副本里改」：不发出去，写明为什么，什么都没改；取消勾选就能直接改", async ({ page, hubHome, told }) => {
  const plain = join(hubHome, "work", "plain");
  await mkdir(plain, { recursive: true });
  await writeFile(join(plain, "package.json"), text("0.3.0"));
  await withClaude(page);
  await folders(page);
  const box = page.getByRole("checkbox", { name: "在副本里改，原目录保持不变" });
  await box.check();
  await page.getByLabel("自定义 Workdir 路径").fill(plain);
  await page.getByLabel("自定义 Workdir 路径").press("Enter");
  await say(page, "版本号改到 0.4.0");
  await expect(page.getByText(plain + " 不是 Git 仓库，没法另开一份副本，所以没有发出去。取消「在副本里改」再发，会直接改这个目录里的文件")).toBeVisible();
  await noScroll(page);
  await capture(page, "no-copy-here");
  expect(await readFile(join(plain, "package.json"), "utf8")).toBe(text("0.3.0"));
  await expect(told()).rejects.toThrow("ENOENT"); // nothing was started
  await expect(page.locator("main .composer-editor [role=textbox]:visible")).toHaveValue("版本号改到 0.4.0"); // still there to send

  await folders(page);
  await box.uncheck();
  await page.keyboard.press("Escape");
  await button(page, "发送消息").click();
  await expect(page.getByText("做完了").first()).toBeVisible();
  expect((await told()).places).toEqual([plain]);
  expect(await readFile(join(plain, "package.json"), "utf8")).toBe(text("0.4.0"));
});

async function commitOnBranch(page, api, repo) {
  repo.git("switch", "-qc", "release/test");
  await repo.write("earlier.txt", "already on release\n");
  repo.git("add", "earlier.txt");
  repo.git("commit", "-qm", "earlier");
  repo.git("switch", "-q", "main");
  const { thread_id } = await api("chat/send", { prompt: "切到发布分支，改版本号并提交", harness: "cc", cwd: repo.path, write_intent: true });
  await open(page, thread_id);
  expect(repo.git("show", "release/test:package.json")).toBe(text("0.4.0").trim());
  await expect(inCopy(page)).toContainText("改动已提交到分支 release/test");
}

test("副本切到发布分支后提交，只提示提交所在分支，丢掉副本保留提交", async ({ page, api, repo }) => {
  const before = repo.git("status", "--porcelain");
  await commitOnBranch(page, api, repo);
  const notice = inCopy(page), panel = panelOf(page);
  await expect(notice).not.toContainText(/个文件|还没放回/);
  await expect(button(notice, "应用到原目录")).toHaveCount(0);
  await expect(button(notice, "丢掉副本")).toBeVisible();
  await capture(page, "copy-on-branch");
  await button(notice, "查看差异").click();
  await expect(panel).toContainText("release/test");
  await expect(panel).not.toContainText("earlier.txt");
  await expect(button(panel, "应用到原目录")).toHaveCount(0);
  await button(panel, "丢掉副本").click();
  await expect(panel).toContainText("提交仍保留在分支 release/test 上");
  await expect(panel.getByLabel("同时丢弃副本独有的改动和提交")).toHaveCount(0);
  await capture(page, "discard-branch-copy");
  await button(panel, "确认丢掉").click();
  await expect.poll(repo.copies).toBe(1);
  await expect(notice).toHaveCount(0);
  expect(repo.git("show", "release/test:package.json")).toBe(text("0.4.0").trim());
  expect(repo.git("status", "--porcelain")).toBe(before);
  expect(await repo.read("package.json")).toBe(text("0.3.0"));
});

test("副本切到发布分支后又改了文件，手机上只放回未提交的那一个", async ({ page, api, repo, told }) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await commitOnBranch(page, api, repo);
  await noScroll(page);
  await writeFile(join((await told()).places[0], "loose.txt"), "loose\n");
  await page.reload();
  await expect(inCopy(page)).toContainText("1 个文件");
  await applyToOriginal(page);
  await expect(cameBack(page).last()).toContainText("放回去了 1 个文件");
  await expect.poll(repo.copies).toBe(1);
  expect(await repo.read("loose.txt")).toBe("loose\n");
  expect(await repo.read("package.json")).toBe(text("0.3.0"));
  expect(repo.git("status", "--porcelain")).toBe("M list.js\n?? loose.txt");
  expect(repo.git("show", "release/test:package.json")).toBe(text("0.4.0").trim());
});

test("它在副本里提交了，你也改过同一处：别的照放，你的提交记录里不多一条", async ({ page, api, repo }) => {
  const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0，写一份说明，然后提交", harness: "cc", cwd: repo.path, write_intent: true });
  await open(page, thread_id);
  await repo.write("package.json", text("1.0.0"));
  await page.reload();
  await button(inCopy(page), "应用到原目录").click();
  const panel = panelOf(page);
  await expect(panel).toContainText("副本里有 1 个提交，只带回内容，不带提交记录。");
  await expect(panel).toContainText("不会提交、推送或上线");
  await expect(panel.getByText("以下文件不会应用，原文件和副本都保留").locator("..")).toContainText("package.json：你的目录里同一处也改过了，合不到一起");
  await capture(page, "commits");
  await button(panel, "确认应用").click();
  await expect(panel.getByRole("alert")).toContainText("放回去了 1 个文件。package.json 没有放回去");
  expect(await repo.read("说明.md")).toBe("用法\n");
  expect(await repo.read("package.json")).toBe(text("1.0.0"));
  expect(await repo.read("list.js")).toBe(half);
  expect(repo.git("log", "--format=%s", "main")).toBe("base");
  expect(repo.git("status", "--porcelain").split("\n").map((l) => l.trim())).toEqual(["M list.js", "M package.json", "?? 说明.md"]);

  // He has settled that one himself. Only the commit is left, and it does not come along.
  await repo.write("package.json", text("0.4.0"));
  await page.reload();
  await expect(inCopy(page)).toContainText("文件都在你的目录里了，副本里还有 1 个提交");
  await capture(page, "only-the-commit");
  await expect(button(inCopy(page), "应用到原目录")).toHaveCount(0);
  await button(inCopy(page), "查看差异").click();
  await expect(button(panel, "应用到原目录")).toHaveCount(0);
  await button(panel, "丢掉副本").click();
  await expect(panel).toContainText("1 个提交还没有合并");
  await expect(panel.getByLabel("同时丢弃副本独有的改动和提交")).not.toBeChecked();
  await capture(page, "only-the-commit-confirm");
  await button(panel, "取消").click();
  expect(repo.git("log", "--format=%s", "main")).toBe("base");
  expect(repo.git("worktree", "list").split("\n")).toHaveLength(2);
});

for (const width of [390, 1440])
  test(width + "px 设备那会儿忙，没读到副本的改动：说清文件没动，点一下就再读，读到了就照常", async ({ page, api, repo }) => {
    await page.setViewportSize({ width, height: 900 });
    await guard(api, repo.path);
    const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path });
    await expect.poll(async () => (await api("threads/" + thread_id)).session.Status).toBe("completed");
    let busy = true;
    await page.route("**/worktree/diff?of=all", (r) => (busy ? r.fulfill({ status: 502, contentType: "text/plain", body: "设备 local 忙不过来，没有答上来。文件没有动" }) : r.fallback()));
    await open(page, thread_id);
    await expect(inCopy(page)).toContainText("暂时无法核对副本");
    await expect(inCopy(page)).toContainText("文件没有动");
    await expect(button(inCopy(page), "应用到原目录"), "没看清的不能放").toHaveCount(0);
    await noScroll(page);
    await capture(page, "copy-not-read-" + width);
    busy = false;
    await button(inCopy(page), "再读一次").click();
    await expect(inCopy(page)).toContainText("副本有未提交的改动");
    await expect(button(inCopy(page), "应用到原目录")).toBeEnabled();
    await expect(button(inCopy(page), "再读一次")).toHaveCount(0);
  });

for (const width of [390, 1440])
  test(width + "px 代码改动默认列整条对话的，也能只看这一轮；全撤回来就没有改动", async ({ page, api, repo }) => {
    await page.setViewportSize({ width, height: 900 });
    const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path });
    await open(page, thread_id);
    await expect(page.locator("[data-copy-notice]")).toHaveCount(0);
    await say(page, "再写一份说明");
    await expect(page.locator("[data-turn-answer]")).toHaveCount(2);
    await expect.poll(async () => (await api("threads/" + thread_id)).session.Status).toBe("completed");
    await page.reload();
    await changes(page);
    const panel = panelOf(page);
    const file = (name) => panel.getByRole("button", { name });
    await expect(file(/package\.json/)).toBeVisible();
    await expect(file(/说明\.md/)).toBeVisible();
    await expect(panel).toContainText("和这条对话动手之前比");
    await expect(panel).not.toContainText("list.js"); // the owner's own
    await noScroll(page);
    await capture(page, "whole-" + width);
    await panel.getByText("只看这一轮").click();
    await expect(file(/package\.json/)).toHaveCount(0);
    await expect(file(/说明\.md/)).toBeVisible();
    await expect(panel).toContainText("和这一轮之前比");
    await capture(page, "turn-" + width);

    await button(panel, "撤销上轮").click();
    await button(panel, "确认撤销").click();
    await expect(panel).toContainText("已把 1 个文件改回这一轮之前：说明.md");
    await panel.getByText("整条对话").click();
    await expect(file(/package\.json/)).toBeVisible();
    await expect(file(/说明\.md/)).toHaveCount(0);
  });

test("一轮改完又撤干净，代码改动里什么都没有", async ({ page, api, repo }) => {
  const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path });
  await open(page, thread_id);
  await changes(page);
  await button(panelOf(page), "撤销上轮").click();
  await button(panelOf(page), "确认撤销").click();
  await expect.poll(() => repo.read("package.json")).toBe(text("0.3.0"));
  await page.reload();
  await expect(page.getByText("做完了").first()).toBeVisible();
  expect((await api("sessions/" + (await api("threads/" + thread_id)).session.ID + "/worktree/diff")).files).toEqual([]);
  await expect(page.locator("[data-tab-diff]")).toHaveCount(0);
  await expect(cameBack(page)).toContainText("上面这次改动撤销了：package.json 已经改回那之前的样子");
});

test("它只在副本里建了另一个仓库：写明还没放回、为什么放不回去，丢掉前列出来", async ({ page, api, repo }) => {
  const { thread_id } = await api("chat/send", { prompt: "建一个新仓库", harness: "cc", cwd: repo.path, write_intent: true });
  await open(page, thread_id);
  await expect(inCopy(page)).toContainText("副本有改动");
  await expect(inCopy(page)).toContainText("nest/ 无法应用 · 它属于目录里的另一个仓库，要在那个仓库里提交并推送");
  await button(inCopy(page), "应用到原目录").click();
  await expect(panelOf(page)).toContainText("目前没有可应用的文件");
  await expect(button(panelOf(page), "确认应用")).toBeDisabled();
  await button(panelOf(page), "取消").click();
  await button(panelOf(page), "丢掉副本").click();
  await button(panelOf(page), "确认丢掉").click();
  await expect(panelOf(page)).toContainText(/没有丢掉：.*nest\//);
  await capture(page, "another-repository");
});

// It takes another device program in the same directory. The device's own tests have that.
test("别的对话同时在这个目录里做事，代码改动里写明可能混着它们的", async ({ page, api, repo }) => {
  await page.route("**/worktree/diff?*", async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...(await response.json()), shared: true } });
  });
  const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path });
  await open(page, thread_id);
  await changes(page);
  await expect(panelOf(page)).toContainText("这期间别的对话也在这个目录里做事，下面可能混着它们改的文件。");
  await capture(page, "shared");
  // 打开面板会再读一次改动，等正在改写的响应交回页面再关闭上下文。
  await page.unrouteAll({ behavior: "wait" });
});

for (const width of [390, 1440])
  test(width + "px 没选目录就开始：页面写出完整目录，也叫执行器写文件在哪时用完整路径", async ({ page, api, hubHome, told }) => {
    await page.setViewportSize({ width, height: 900 });
    const { thread_id } = await api("chat/send", { prompt: "写一份说明", harness: "cc" });
    await open(page, thread_id);
    const { all, places: [cwd] } = await told();
    await worksIn(page, "未绑定目录");
    expect(all).toContain(`用户没有指定目录。当前目录 ${cwd} 只归这条对话用，做出来的文件放在这里。告诉用户文件在哪时写完整路径。`);
    expect(await readFile(join(cwd, "说明.md"), "utf8")).toBe("用法\n");
    expect(cwd.startsWith(hubHome)).toBe(true);
    await folders(page); // all of it can be read there
    const whole = page.locator("[data-workdir-popover] [data-work-dir]");
    await expect(whole).toHaveText("这条对话的文件放在：" + cwd);
    expect(await whole.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    await noScroll(page);
    await capture(page, "started-in-" + width);
  });

// The Hub and this device are two programs, and only the device knows the copy.
test.describe("另一台设备", () => {
  test.use({ volume: true, claude: undefined });
  test("副本在另一台设备上：同样写明，放回去由那台设备做", async ({ page, api, hubHome }) => {
    const repo = await repository(join(hubHome, "devices", "nod_study", "todo-cli"));
    const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "fake", node: "书房台式机", cwd: repo.path, write_intent: true });
    let session;
    await expect.poll(async () => (session = (await api("threads/" + thread_id)).session).Status).toBe("completed");
    expect(session.WorktreePath).toContain("/devices/nod_study/");
    await writeFile(join(session.WorktreePath, "package.json"), text("0.4.0"));
    await page.goto("/c/" + thread_id);
    await expect(inCopy(page)).toContainText("1 个文件 · 原目录 " + repo.path);
    expect(await repo.read("package.json")).toBe(text("0.3.0"));
    await applyToOriginal(page);
    await expect(cameBack(page)).toContainText("放回去了 1 个文件");
    await capture(page, "far-back");
    expect(await repo.read("package.json")).toBe(text("0.4.0"));
    expect(await repo.read("list.js")).toBe(half);
  });
});

// Such a device lets Claude change one repository and nothing else. The copy is somewhere else.
test.describe("限定了目录的设备", () => {
  const granted = test.extend({
    grant: async ({ hubHome, repo }, use) => {
      const scratch = join(hubHome, "scratch"), device = join(hubHome, "nodes", "local");
      for (const dir of [scratch, device]) await mkdir(dir, { recursive: true });
      await writeFile(join(device, "workspace-grant.json"),
        JSON.stringify({ work_root: join(hubHome, "work"), scratch_root: scratch, checkout: repo.path, verification: "go-test", target_branch: "main" }));
      await use();
    },
    // The device reads what it may do when it starts, so that comes first.
    site: async ({ grant, site }, use) => {
      void grant;
      await use(site);
    },
  });
  granted("同一个仓库里另一条没做完，这条由 Claude 做：它照样能改，改在副本里，放回去才到你的目录", async ({ page, api, repo }) => {
    const other = await guard(api, repo.path);
    const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path });
    await open(page, thread_id);
    await expect(page.getByText("我这里只能看")).toHaveCount(0);
    await expect(inCopy(page)).toContainText("副本有未提交的改动");
    expect(await repo.read("package.json")).toBe(text("0.3.0"));
    await capture(page, "claude-in-copy");
    await leaves(api, other);
    await applyToOriginal(page);
    await expect(cameBack(page)).toContainText("放回去了 1 个文件");
    expect(await repo.read("package.json")).toBe(text("0.4.0"));
  });
});
