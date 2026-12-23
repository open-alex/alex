import { test as base, expect as soon, capture } from "./fixture.js";
import { execFileSync } from "node:child_process";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";

// Edits files where it was started, the way Claude does, and writes down what it was told.
const claude = `#!/bin/sh
[ "$1" = --version ] && exit 0
for said; do :; done
printf '%s\\n' "cwd:$PWD" "$*" >> "$HOME/told"
beside=$(printf '%s' "$*" | sed -n "s|.*/bin/cat '\\([^']*\\)'.*|\\1|p") # what a hook gives Claude along with the words
[ -z "$beside" ] || { cat "$beside"; echo; } >> "$HOME/told"
echo '{"type":"system","subtype":"init","session_id":"s1"}'
case "$said" in *版本号*) sed 's/0\\.3\\.0/0.4.0/' package.json > p.tmp && mv p.tmp package.json ;; esac
case "$said" in *说明*) echo 用法 > 说明.md ;; esac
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
  return { path, git, write, read };
}

const test = base.extend({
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
test.use({ entry: "domain", claude });
test.describe.configure({ timeout: 90_000 }); // each look at a copy starts Git some forty times
const expect = soon.configure({ timeout: 20_000 });

const button = (where, name) => where.getByRole("button", { name, exact: true });
const inCopy = (page) => page.locator("[data-copy-notice]");
const cameBack = (page) => page.locator("[data-system-notice]");
const place = (page) => page.locator("[data-workdir-trigger]:visible");
const panelOf = (page) => page.locator("[data-diff-tab-panel]");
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
const say = async (page, words) => {
  await page.locator("main textarea:visible").fill(words);
  await button(page, "发送消息").click();
};
const noScroll = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(1);

for (const width of [390, 1440])
  test(width + "px 同一个目录里另一条对话没做完时再改：页面写明改在副本里，点放回去才到你的目录，你没提交的不动", async ({ page, api, repo, told }) => {
    await page.setViewportSize({ width, height: 900 });
    const other = await guard(api, repo.path);
    const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path });
    await open(page, thread_id);
    await expect(inCopy(page)).toContainText("改在一份副本里，还没放回你的目录");
    await expect(inCopy(page)).toContainText("1 个文件 · 你的目录 " + repo.path);
    await expect(place(page)).toHaveText("todo-cli 的副本");
    await noScroll(page);
    await capture(page, "in-copy-" + width);
    expect(await repo.read("package.json")).toBe(text("0.3.0"));
    const { all, places: [cwd] } = await told();
    expect(cwd).toContain("/worktrees/");
    expect(await readFile(join(cwd, "list.js"), "utf8")).toBe(half);
    expect(all).toContain("用户选的目录是 " + repo.path + "，你的改动还没有到那里");

    // The other one's work would be mixed up with it.
    await button(inCopy(page), "放回去").click();
    await expect(inCopy(page).getByRole("alert")).toContainText("没有放回去：你的目录里还有另一条对话没做完，也可能在等你批准");
    expect(await repo.read("package.json")).toBe(text("0.3.0"));
    await capture(page, "not-yet-" + width);
    await leaves(api, other);
    await button(inCopy(page), "放回去").click();
    await expect(cameBack(page)).toContainText("放回去了 1 个文件");
    await expect(inCopy(page)).toHaveCount(0);
    await expect(place(page)).toHaveText("…/work/todo-cli");
    await expect(place(page)).toHaveAttribute("title", "当前工作目录: " + repo.path);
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
    await expect(cameBack(page)).toHaveText("放回去了 1 个文件"); // the answer above it says the opposite
    await say(page, "再写一份说明");
    await expect.poll(() => repo.read("说明.md").catch(() => "")).toBe("用法\n");
    expect((await told()).places).toEqual([cwd, repo.path]);
    expect((await told()).all).toContain("副本里的改动已经放回用户的目录");
    await expect(page.locator("[data-turn-answer]")).toHaveCount(2);
    await page.locator("[data-tab-diff]").click();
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
    await expect(inCopy(page)).toContainText("你的目录里也改过同一处，这些放不回去：package.json");
    await capture(page, "clash-" + width);
    await button(inCopy(page), "放回去").click();
    const panel = panelOf(page);
    const title = panel.getByText(`把改动放回 ${repo.path}？`);
    await expect(title).toBeVisible();
    expect(await title.evaluate((el) => el.scrollWidth - el.clientWidth), "the path runs out of the box").toBeLessThanOrEqual(1);
    await expect(panel.getByText("这些不放，你的文件不动，副本也先留着").locator("..")).toContainText("package.json");
    await noScroll(page);
    await capture(page, "clash-confirm-" + width);
    await button(panel, "确认放回去").click();
    await expect(panel.getByRole("alert")).toContainText("放回去了 1 个文件。package.json 没有放回去，因为你的目录里也改过同一处");
    expect(await repo.read("package.json")).toBe(text("1.0.0"));
    expect(await repo.read("说明.md")).toBe("用法\n");
    await expect(panel.getByRole("button", { name: /说明\.md/ })).toHaveCount(0);
    await expect(panel.getByRole("button", { name: /package\.json/ })).toBeVisible();

    await button(panel, "放回去").click(); // there is nothing left that would fit
    await expect(panel).toContainText("现在没有能放回去的");
    await expect(button(panel, "确认放回去")).toBeDisabled();
    await capture(page, "nothing-fits-" + width);
    await button(panel, "取消").click();

    await button(panel, "丢掉副本").click();
    await button(panel, "确认丢掉").click();
    await expect(panel).toContainText(/没有丢掉：.*package\.json/);
    await button(panel, "丢掉副本").click();
    await expect(panel.getByText("这些只在副本里，会一起丢掉：").locator("..")).toContainText("没提交的改动：package.json");
    await panel.getByLabel("没放回去的改动也不要了").check();
    await capture(page, "discard-" + width);
    await button(panel, "确认丢掉").click();
    await expect.poll(() => repo.git("worktree", "list").split("\n").length).toBe(1);
    await page.reload();
    await expect(page.getByText("做完了").first()).toBeVisible();
    await expect(place(page)).toHaveText("…/work/todo-cli");
    await expect(place(page)).toHaveAttribute("title", "当前工作目录: " + repo.path);
    await expect(inCopy(page)).toHaveCount(0);
    await expect(cameBack(page).last()).toHaveText("副本丢掉了，里面没放回去的改动也一起没了");
    expect(await repo.read("package.json")).toBe(text("1.0.0"));
  });

for (const width of [390, 1440])
  test(width + "px 副本里的改动你的目录里都有了：写明没有要放回去的，旁边就能把副本丢掉", async ({ page, api, repo }) => {
    await page.setViewportSize({ width, height: 900 });
    const other = await guard(api, repo.path);
    const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path });
    await open(page, thread_id);
    await leaves(api, other);
    await repo.write("package.json", text("0.4.0"));
    await page.reload();
    await expect(inCopy(page)).toContainText("这条对话在一份副本里做，现在没有要放回去的改动");
    await expect(button(inCopy(page), "放回去")).toHaveCount(0);
    await noScroll(page);
    await capture(page, "nothing-left-" + width);
    await button(inCopy(page), "丢掉副本").click();
    await expect(panelOf(page)).toContainText("没有要放回去的改动");
    await expect(button(panelOf(page), "放回去")).toHaveCount(0);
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
    const tier = await page.request.put("/api/v1/tiers/workhorse", {
      headers: { "X-Alex-Web": "1", Origin: new URL((await page.goto("/c")).url()).origin }, data: { candidates: [{ harness: "cc" }], is_default: true },
    });
    expect(tier.ok()).toBeTruthy();
    await page.reload();
    await place(page).click();
    const path = page.getByLabel("自定义 Workdir 路径"), box = page.getByLabel("在副本里改，看过再放回这个目录");
    await box.check();
    await capture(page, "choose-copy-" + width);
    await path.fill(repo.path);
    await path.press("Enter");
    await say(page, "版本号改到 0.4.0");
    await expect(page.getByText("做完了").first()).toBeVisible();
    await expect(inCopy(page)).toContainText("改在一份副本里，还没放回你的目录");
    expect(await repo.read("package.json")).toBe(text("0.3.0"));
    expect((await told()).all).toContain("你在一份副本里");
    await button(inCopy(page), "看改动").click();
    await expect(panelOf(page)).toContainText("还没放回 " + repo.path);
    await button(panelOf(page), "放回去").click();
    await button(panelOf(page), "确认放回去").click();
    await expect(panelOf(page)).toContainText("放回去了 1 个文件");
    await expect.poll(() => repo.read("package.json")).toBe(text("0.4.0"));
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
    await page.locator("[data-tab-diff]").click();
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
  await page.locator("[data-tab-diff]").click();
  await button(panelOf(page), "撤销上轮").click();
  await button(panelOf(page), "确认撤销").click();
  await expect.poll(() => repo.read("package.json")).toBe(text("0.3.0"));
  await page.reload();
  await expect(page.getByText("做完了").first()).toBeVisible();
  expect((await api("sessions/" + (await api("threads/" + thread_id)).session.ID + "/worktree/diff")).files).toEqual([]);
  await expect(page.locator("[data-tab-diff]")).toHaveCount(0);
  await expect(cameBack(page)).toContainText("上面这次改动撤销了：package.json 已经改回那之前的样子");
});

// It takes another device program in the same directory. The device's own tests have that.
test("别的对话同时在这个目录里做事，代码改动里写明可能混着它们的", async ({ page, api, repo }) => {
  await page.route("**/worktree/diff?*", async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...(await response.json()), shared: true } });
  });
  const { thread_id } = await api("chat/send", { prompt: "版本号改到 0.4.0", harness: "cc", cwd: repo.path });
  await open(page, thread_id);
  await page.locator("[data-tab-diff]").click();
  await expect(panelOf(page)).toContainText("这期间别的对话也在这个目录里做事，下面可能混着它们改的文件。");
  await capture(page, "shared");
});

for (const width of [390, 1440])
  test(width + "px 没选目录就开始：页面写出完整目录，也叫执行器在答案里写明改了哪里", async ({ page, api, hubHome, told }) => {
    await page.setViewportSize({ width, height: 900 });
    const { thread_id } = await api("chat/send", { prompt: "写一份说明", harness: "cc" });
    await open(page, thread_id);
    const { all, places: [cwd] } = await told();
    await expect(place(page)).toHaveText("默认目录 …/" + cwd.split("/").slice(-2).join("/"));
    expect(all).toContain(`用户没有选目录，你从 ${cwd} 开始。改了哪个目录里的文件，就在答案里写出那个目录的完整路径`);
    expect(await readFile(join(cwd, "说明.md"), "utf8")).toBe("用法\n");
    expect(cwd.startsWith(hubHome)).toBe(true);
    await place(page).click(); // all of it can be read there
    const whole = page.locator("[data-workdir-popover]").getByText("默认目录 " + cwd);
    await expect(whole).toBeVisible();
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
    await expect(inCopy(page)).toContainText("1 个文件 · 你的目录 " + repo.path);
    expect(await repo.read("package.json")).toBe(text("0.3.0"));
    await button(inCopy(page), "放回去").click();
    await expect(cameBack(page)).toContainText("放回去了 1 个文件");
    await capture(page, "far-back");
    expect(await repo.read("package.json")).toBe(text("0.4.0"));
    expect(await repo.read("list.js")).toBe(half);
  });
});
