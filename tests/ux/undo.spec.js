import { test as base, expect, capture } from "./fixture.js";
import { changes } from "./home.js";
import { execFileSync } from "node:child_process";
import { mkdir, readFile, symlink, writeFile } from "node:fs/promises";
import { join } from "node:path";

const before = "package qa\n\n" + [1, 2, 3, 4, 5, 6, 7, 8].map((n) => `func line${n}() int { return ${n} }`).join("\n") + "\n";
const after = before.replace("return 1 ", "return 42 ");

// Edits the checkout itself, the way Claude does, and commits nothing.
const claude = `#!/bin/sh
[ "$1" = --version ] && exit 0
# Small questions: nothing is kept back from being committed, and there is no name for it.
case "$*" in *--no-session-persistence*) echo '{"type":"result","subtype":"success","result":"{\\"choice\\":\\"commit\\",\\"sure\\":0.95}"}'; exit 0 ;; esac
echo '{"type":"system","subtype":"init","session_id":"s1"}'
case "$*" in *改第一行*) sed 's/return 1 /return 42 /' calc.go > calc.tmp && mv calc.tmp calc.go; echo 说明 > 说明.md ;;
*出报告*) mkdir -p out && echo 日志 > out/log.txt; echo 报告 > 报告.md ;; esac
echo '{"type":"result","subtype":"success","result":"改好了"}'
`;

const gitIn = (repo) => (...args) =>
  execFileSync("git", ["-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "-c", "core.quotepath=off", ...args], { encoding: "utf8" }).trim();

const test = base.extend({
  // The device may check and commit the repository. It reads that when it starts.
  granted: [false, { option: true }],
  hubHome: async ({ hubHome, granted }, use) => {
    const work = join(hubHome, "work"), repo = join(work, "ledger"), scratch = join(hubHome, "scratch"), device = join(hubHome, "nodes", "local");
    for (const dir of [repo, scratch, device]) await mkdir(dir, { recursive: true });
    const git = gitIn(repo);
    git("init", "-q", "-b", "main");
    await writeFile(join(repo, "go.mod"), "module qa\n\ngo 1.23\n");
    await writeFile(join(repo, "calc.go"), before);
    await writeFile(join(repo, "mine.txt"), "one\n");
    await writeFile(join(repo, ".gitignore"), "out/\n");
    git("add", "-A");
    git("commit", "-qm", "base");
    if (granted)
      await writeFile(join(device, "workspace-grant.json"),
        JSON.stringify({ work_root: work, scratch_root: scratch, checkout: repo, verification: "go-test", target_branch: "main" }));
    await use(hubHome);
  },
  repo: async ({ hubHome }, use) => {
    const path = join(hubHome, "work", "ledger");
    await use({ path, git: gitIn(path), read: (name) => readFile(join(path, name), "utf8"), write: (name, text) => writeFile(join(path, name), text) });
  },
  // Says it on this very machine: only that enters checking and committing today.
  onMachine: async ({ site }, use) =>
    use(async (path, data, method = "POST") => {
      const res = await fetch(site.hub + "/api/v1/" + path, {
        method: data ? method : "GET", headers: { Origin: site.hub, "X-Alex-Web": "1", "Content-Type": "application/json" }, body: data && JSON.stringify(data),
      });
      expect(res.ok, path).toBeTruthy();
      return res.json();
    }),
});
test.use({ initialPermission: "auto", entry: "domain", claude });

// A path is long and has no spaces. All of it is to be read.
const fits = async (box) => expect(await box.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
const button = (p, name) => p.getByRole("button", { name, exact: true });

async function changesTab(page, thread) {
  await page.goto("/c/" + thread);
  await expect(page.getByText("改好了").first()).toBeVisible();
  await changes(page);
  const panel = page.locator("[data-diff-tab-panel]");
  await expect(panel.getByRole("button", { name: /calc\.go/ })).toBeVisible();
  return panel;
}

// Somebody else holds the checkout, so that the next one gets a directory of its own.
const guard = async (onMachine, repo) => {
  test.slow(); // each look at a copy starts Git some forty times
  const sent = await onMachine("chat/send", { prompt: "守候 [FAKE:APPROVAL]", cwd: repo.path, tier: "workhorse" });
  await expect.poll(async () => (await onMachine("threads/" + sent.thread_id)).session.Status).toBe("waiting_approval");
  return sent;
};
async function leaves(onMachine, { thread_id }) {
  const { approvals } = await onMachine("threads/" + thread_id);
  await onMachine("approvals/" + approvals[0].ID + "/resolve", { approved: true });
  await expect.poll(async () => (await onMachine("threads/" + thread_id)).session.Status).toBe("completed");
}

const ownDir = (repo) => repo.git("worktree", "list", "--porcelain").split("\n").filter((l) => l.startsWith("worktree "))[1].slice(9);
const changed = (repo) => repo.git("status", "--porcelain").split("\n").map((l) => l.trim());

for (const width of [390, 1066, 1440]) {
  test(width + "px 普通仓库里撤销上轮，先列出要改回和要删掉的，确认后真的改回来，别的文件不碰", async ({ page, onMachine, repo }) => {
    await page.setViewportSize({ width, height: 900 });
    const { thread_id } = await onMachine("chat/send", { prompt: "改第一行", harness: "cc", cwd: repo.path });
    const panel = await changesTab(page, thread_id);
    expect(await repo.read("calc.go")).toBe(after);
    await repo.write("mine.txt", "one\ntwo\n"); // by hand, afterwards
    await button(panel, "撤销上轮").click();
    await expect(panel).toContainText("改回这一轮之前的 1 个文件：calc.go");
    await expect(panel).toContainText("这一轮新加、会删掉的 1 个文件：说明.md");
    await expect(panel).toContainText("这一轮进行时你自己改的文件也算在内，请核对");
    await expect(panel).toContainText(/删掉和改掉的 2 个文件不会真的删除，现在的样子会留在设备上的 \S+\/ledger\/\.git\/alex\/undone 里/);
    await fits(panel.getByText("不会真的删除"));
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(1);
    await capture(page, "undo-plan-" + width);
    await button(panel, "取消").click();
    await expect(button(panel, "确认撤销")).toHaveCount(0);
    expect(changed(repo)).toEqual(["M calc.go", "M mine.txt", "?? 说明.md"]);
    await button(panel, "撤销上轮").click();
    await button(panel, "确认撤销").click();
    await expect(panel).toContainText("已把 2 个文件改回这一轮之前");
    await expect(panel).toContainText("calc.go");
    expect(await repo.read("calc.go")).toBe(before);
    expect(await repo.read("mine.txt")).toBe("one\ntwo\n");
    expect(changed(repo)).toEqual(["M mine.txt"]);
    await expect(button(panel, "撤销上轮")).toHaveCount(0);
    const says = await panel.getByText("没有真的删除").textContent();
    const [, place, size] = says.match(/删掉和改掉的 2 个文件没有真的删除，撤销前的样子留在设备上的 (\S+\/undone\/[\d-]+)（(\d+ B)）/);
    expect(size).toBe(Buffer.byteLength(after + "说明\n") + " B");
    expect(await readFile(join(place, "calc.go"), "utf8")).toBe(after);
    expect(await readFile(join(place, "说明.md"), "utf8")).toBe("说明\n");
    await fits(panel.getByText("没有真的删除"));
    await capture(page, "undone-" + width);
  });
}

// As a device leaves it that lost power while it moved files.
test("上次撤销停在一半：再做一轮时在对话里说清原来的内容在哪，照着能拿回来，不拦着这一轮", async ({ page, onMachine, repo }) => {
  const aside = join(repo.git("rev-parse", "--path-format=absolute", "--git-common-dir"), "alex", "undone", "20260102-030405-6");
  await mkdir(aside, { recursive: true });
  await writeFile(join(aside, "mine.txt"), "撤销前的样子\n");
  await symlink(repo.path, aside + ".under-way");
  const { thread_id } = await onMachine("chat/send", { prompt: "改第一行", harness: "cc", cwd: repo.path });
  await page.goto("/c/" + thread_id);
  await expect(page.getByText("改好了").first()).toBeVisible();
  const line = page.getByText("设备程序停在了一半");
  await expect(line).toHaveText(`上次在 ${repo.path} 里撤销或放回时，设备程序停在了一半，有的文件已经换掉。它们原来的内容在 ${aside} 里，按原来的路径放着，要拿回来就从那里复制`);
  for (const width of [1440, 1066, 390]) {
    await page.setViewportSize({ width, height: 900 });
    await line.scrollIntoViewIfNeeded();
    await fits(line);
    await capture(page, "undo-half-way-" + width);
  }
  expect(await repo.read("calc.go")).toBe(after);
  expect(await readFile(join(aside, "mine.txt"), "utf8")).toBe("撤销前的样子\n");

  // Said once, and nothing is in the way.
  await page.setViewportSize({ width: 1440, height: 900 });
  await onMachine("chat/send", { thread_id, prompt: "出报告", harness: "cc" });
  await expect.poll(() => repo.read("报告.md").catch(() => "")).toBe("报告\n");
  await page.reload();
  await expect(page.locator("[data-turn-answer]")).toHaveCount(2);
  await expect(line).toHaveCount(1);
  const panel = await changesTab(page, thread_id);
  await button(panel, "撤销上轮").click();
  await expect(panel).toContainText("这一轮新加、会删掉的 1 个文件：报告.md");
});

for (const [when, where] of [["点撤销之前", "return 8 "], ["看过清单之后", "return 42 "]])
  test(when + "又手改过这一轮的文件，不撤销，说清是哪个文件，一个字都不动", async ({ page, onMachine, repo }) => {
    const { thread_id } = await onMachine("chat/send", { prompt: "改第一行", harness: "cc", cwd: repo.path });
    const panel = await changesTab(page, thread_id);
    const mine = after.replace(where, "return 43 ");
    if (when === "点撤销之前") await repo.write("calc.go", mine);
    await button(panel, "撤销上轮").click();
    if (when === "看过清单之后") {
      await expect(button(panel, "确认撤销")).toBeVisible();
      await repo.write("calc.go", mine);
      await button(panel, "确认撤销").click();
    }
    await expect(panel).toContainText("撤销失败：calc.go 在这一轮之后又改过。一个文件都没有动");
    await expect(button(panel, "确认撤销")).toHaveCount(0);
    expect(await repo.read("calc.go")).toBe(mine);
    expect(await repo.read("说明.md")).toBe("说明\n");
    await capture(page, "undo-refused");
  });

test("仓库正合并到一半时做的一轮，不给撤销，写明原因", async ({ page, onMachine, repo }) => {
  repo.git("checkout", "-qb", "side");
  repo.git("commit", "-q", "--allow-empty", "-m", "side");
  repo.git("checkout", "-q", "main");
  repo.git("merge", "-q", "--no-ff", "--no-commit", "side");
  const { thread_id } = await onMachine("chat/send", { prompt: "改第一行", harness: "cc", cwd: repo.path });
  const panel = await changesTab(page, thread_id);
  await expect(panel).toContainText("这一轮开始或结束时，仓库正合并到一半，不能自动撤销");
  await expect(button(panel, "撤销上轮")).toHaveCount(0);
  await capture(page, "undo-not-offered");
});

for (const width of [390, 1066])
  test(width + "px 改在副本里：只撤最后一轮；放回去之前列出会一起删掉的被忽略文件", async ({ page, onMachine, repo }) => {
    await page.setViewportSize({ width, height: 900 });
    const other = await guard(onMachine, repo);
    const { thread_id } = await onMachine("chat/send", { prompt: "改第一行", harness: "cc", cwd: repo.path });
    await changesTab(page, thread_id);
    await onMachine("chat/send", { thread_id, prompt: "出报告", harness: "cc" });
    const own = ownDir(repo);
    await expect.poll(() => readFile(join(own, "报告.md"), "utf8").catch(() => "")).toBe("报告\n");
    await page.reload();
    await expect(page.locator("[data-turn-answer]")).toHaveCount(2);
    const panel = await changesTab(page, thread_id);
    await expect(panel.getByRole("button", { name: /报告\.md/ })).toBeVisible();
    await button(panel, "撤销上轮").click();
    await expect(panel).toContainText("只撤最后一轮。副本里更早几轮的改动不动。");
    await expect(panel).toContainText("这一轮新加、会删掉的 1 个文件：报告.md");
    await expect(panel).not.toContainText("改回这一轮之前的");
    await capture(page, "undo-plan-own-" + width);
    await button(panel, "确认撤销").click();
    await expect(panel).toContainText("已把 1 个文件改回这一轮之前：报告.md");
    expect(await readFile(join(own, "calc.go"), "utf8")).toBe(after);

    await button(panel, "应用到原目录").click();
    const going = panel.getByText("Git 忽略的这些不在改动里，会跟着副本一起删掉：").locator("..");
    await expect(going).toContainText("out/");
    await panel.getByLabel("应用后保留副本").check();
    await expect(going).toHaveCount(0);
    await panel.getByLabel("应用后保留副本").uncheck();
    await capture(page, "merge-ignored-" + width);
    await button(panel, "取消").click();
    await leaves(onMachine, other);
    await button(panel, "应用到原目录").click();
    await expect(going).toContainText("out/");
    // One more since the list was shown: that was not agreed to.
    await writeFile(join(own, "out.log"), "new\n");
    await writeFile(join(repo.path, ".git", "info", "exclude"), "out.log\n");
    await button(panel, "确认应用").click();
    await expect(panel).toContainText(/未能应用到原目录。.*out\.log/);
    expect(await repo.read("calc.go")).toBe(before);
    await button(panel, "应用到原目录").click();
    await expect(going).toContainText("out.log");
    await button(panel, "确认应用").click();
    await expect.poll(() => repo.read("calc.go")).toBe(after);
    await expect.poll(() => {
      try {
        return repo.git("worktree", "list", "--porcelain").split("worktree ").length;
      } catch {
        return 0; // one is just being taken away, and Git cannot tell
      }
    }).toBe(2);
  });

test("看过清单之后，要一起删掉的目录里又多了文件，名字没变也要重新确认", async ({ page, onMachine, repo }) => {
  const other = await guard(onMachine, repo);
  const { thread_id } = await onMachine("chat/send", { prompt: "改第一行", harness: "cc", cwd: repo.path });
  await changesTab(page, thread_id);
  const out = join(ownDir(repo), "out");
  await mkdir(out);
  await writeFile(join(out, "log.txt"), "日志\n");
  const panel = await changesTab(page, thread_id);
  const merge = button(panel, "应用到原目录");
  const going = panel.getByText("Git 忽略的这些不在改动里，会跟着副本一起删掉：").locator("..");
  await leaves(onMachine, other);
  await merge.click();
  await expect(going).toContainText("out/");
  await writeFile(join(out, "report.html"), "刚写好\n");
  await button(panel, "确认应用").click();
  await expect(panel).toContainText(/未能应用到原目录。.*out\/.*重新看过/);
  expect(await repo.read("calc.go")).toBe(before);
  expect(await readFile(join(out, "report.html"), "utf8")).toBe("刚写好\n");
  await capture(page, "merge-asks-again");
  await merge.click();
  await expect(going).toContainText("out/");
  await button(panel, "确认应用").click();
  await expect.poll(() => repo.read("calc.go")).toBe(after);
});

test("仓库用了自定义的过滤器：目录有人用着时不另开副本，说清原因；轮到它时照常做，撤不了也说清原因", async ({ page, onMachine, repo }) => {
  repo.git("config", "filter.strip.clean", "sed /^out:/d");
  await repo.write(".gitattributes", "*.ipynb filter=strip\n");
  await repo.write("a.ipynb", "code\n");
  repo.git("add", "-A");
  repo.git("commit", "-qm", "notebook");
  const why = "这个仓库存取文件时会改写内容（Git LFS 或别的过滤器），";
  const other = await guard(onMachine, repo);
  const { thread_id } = await onMachine("chat/send", { prompt: "改第一行", harness: "cc", cwd: repo.path });
  await page.goto("/c/" + thread_id);
  const said = page.getByText(why + "副本里的改动会放不回来，所以没有另开副本").first();
  for (const width of [1440, 1066, 390]) {
    await page.setViewportSize({ width, height: 900 });
    await expect(said).toBeVisible();
    await fits(said);
    await capture(page, "no-copy-filter-" + width);
  }
  expect(repo.git("worktree", "list", "--porcelain").match(/^worktree /gm)).toHaveLength(1);
  expect(changed(repo)).toEqual([""]);

  await leaves(onMachine, other);
  await page.setViewportSize({ width: 1440, height: 900 });
  await onMachine("chat/send", { thread_id, prompt: "改第一行", harness: "cc" });
  const panel = await changesTab(page, thread_id);
  await expect(panel).toContainText(why + "撤不了，请自己用 git");
  await expect(button(panel, "撤销上轮")).toHaveCount(0);
  await capture(page, "undo-not-offered-filter");
  expect(await repo.read("calc.go")).toBe(after);
});

test.describe("项目绑定的仓库", () => {
  test.use({ granted: true });
  test("检查通过并提交之后撤销上轮，文件真的改回来，并说明提交还在", async ({ page, onMachine, repo }) => {
    test.setTimeout(120_000);
    const node = (await onMachine("nodes")).nodes[0].ID;
    const project = await onMachine("projects", { name: "计算库", folders: [{ node_id: node, path: repo.path }] });
    await onMachine("projects/policy", { project_id: project.id, policy: { node_id: node, repository: repo.path, check: "go-test", branch: "main", finish: "commit", default: true } }, "PUT");
    // Small questions follow the default model, which is the built-in one here. Whether he wants to see it first is for Claude to tell.
    await onMachine("tiers/fast", { candidates: [{ harness: "cc" }] }, "PUT");
    const start = repo.git("rev-parse", "HEAD");
    const { thread_id } = await onMachine("chat/send", { prompt: "改第一行", harness: "cc", cwd: repo.path });
    await expect.poll(() => repo.git("rev-parse", "HEAD"), { timeout: 60_000 }).not.toBe(start);
    await expect.poll(() => repo.git("status", "--porcelain")).toBe("");
    const committed = repo.git("rev-parse", "HEAD");
    const panel = await changesTab(page, thread_id);
    await button(panel, "撤销上轮").click();
    await button(panel, "确认撤销").click();
    await expect(panel).toContainText("已把 2 个文件改回这一轮之前");
    await capture(page, "undone-hosted");
    expect(await repo.read("calc.go")).toBe(before);
    await expect(panel).toContainText("那次提交还在");
    expect(repo.git("rev-parse", "HEAD")).toBe(committed);
    await page.locator("main").getByRole("tab", { name: "对话", exact: true }).click();
    const card = page.getByRole("region", { name: "这件事等你决定" });
    await expect(card).toContainText("撤销改回来的 calc.go、说明.md 还没有检查和提交。", { timeout: 30_000 });
    await expect(card.getByText("没提交的文件 · 2")).toBeVisible();
    await capture(page, "undone-to-commit");
    await button(card, "检查并提交").click();
    await expect.poll(() => repo.git("rev-parse", "HEAD"), { timeout: 60_000 }).not.toBe(committed);
    expect(repo.git("diff", "--stat", start, "HEAD")).toBe("");
  });
});

test.describe("同一台设备上的另一仓库", () => {
  test.use({ granted: true, sealed: true, entry: "domain" });
  test("从已选对话看完全放开这一轮的改动，不开放撤销，设备收回许可后不再显示", async ({ page, request, repo, site, hubHome }) => {
    test.setTimeout(60_000);
    const other = join(hubHome, "another");
    await mkdir(other);
    const git = gitIn(other);
    git("init", "-q", "-b", "main");
    await writeFile(join(other, "calc.go"), before);
    git("add", ".");
    git("commit", "-qm", "start");
    const file = join(hubHome, "nodes", "local", "workspace-grant.json");
    const grant = JSON.parse(await readFile(file, "utf8"));
    await writeFile(file, JSON.stringify({ ...grant, full_access: true }));
    await site.restart();
    const sent = await request.post("/api/v1/chat/send", {
      data: { prompt: "改第一行", harness: "cc", cwd: other, permission_mode: "bypass" },
    });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    const { thread_id, session_id } = await sent.json();
    const panel = await changesTab(page, thread_id);
    await expect(panel).toContainText("这个仓库只允许查看改动，不能从这里撤销");
    await expect(button(panel, "撤销上轮")).toHaveCount(0);
    expect(await readFile(join(other, "calc.go"), "utf8")).toBe(after);
    expect(await repo.read("calc.go")).toBe(before);
    await capture(page, "another-repo");
    await writeFile(file, JSON.stringify(grant));
    await site.restart();
    const denied = page.waitForResponse((r) => r.url().includes("/sessions/" + session_id + "/worktree/diff"), { timeout: 12_000 });
    await page.goto("/c/" + thread_id);
    await expect(page.getByText("改好了").first()).toBeVisible();
    const result = await denied;
    expect(result.status()).toBe(409);
    expect(await result.text()).toContain("超出该设备允许的目录范围");
    await expect(page.locator("[data-tab-diff]")).toHaveCount(0);
    await expect(panel).toHaveCount(0);
    await capture(page, "revoked");
  });
});
