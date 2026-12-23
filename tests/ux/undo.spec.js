import { test as base, expect, capture } from "./fixture.js";
import { execFileSync } from "node:child_process";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";

const before = "package qa\n\n" + [1, 2, 3, 4, 5, 6, 7, 8].map((n) => `func line${n}() int { return ${n} }`).join("\n") + "\n";
const after = before.replace("return 1 ", "return 42 ");

// Edits the checkout itself, the way Claude does, and commits nothing.
const claude = `#!/bin/sh
[ "$1" = --version ] && exit 0
echo '{"type":"system","subtype":"init","session_id":"s1"}'
case "$*" in *改第一行*) sed 's/return 1 /return 42 /' calc.go > calc.tmp && mv calc.tmp calc.go; echo 说明 > 说明.md ;; esac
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
  here: async ({ site }, use) =>
    use(async (path, data, method = "POST") => {
      const res = await fetch(site.hub + "/api/v1/" + path, {
        method: data ? method : "GET", headers: { Origin: site.hub, "X-Alex-Web": "1", "Content-Type": "application/json" }, body: data && JSON.stringify(data),
      });
      expect(res.ok, path).toBeTruthy();
      return res.json();
    }),
});
test.use({ entry: "domain", claude });

const button = (p, name) => p.getByRole("button", { name, exact: true });

async function changesTab(page, thread) {
  await page.goto("/c/" + thread);
  await expect(page.getByText("改好了").first()).toBeVisible();
  await page.locator("[data-tab-diff]").click();
  const panel = page.locator("[data-diff-tab-panel]");
  await expect(panel.getByRole("button", { name: /calc\.go/ })).toBeVisible();
  return panel;
}

for (const width of [390, 1440]) {
  test(width + "px 普通仓库里撤销上轮，文件真的改回来，之后手改的一处不丢", async ({ page, here, repo }) => {
    await page.setViewportSize({ width, height: 900 });
    const { thread_id } = await here("chat/send", { prompt: "改第一行", harness: "cc", cwd: repo.path });
    const panel = await changesTab(page, thread_id);
    expect(await repo.read("calc.go")).toBe(after);
    // By hand, afterwards: the same file further down, and another file.
    await repo.write("calc.go", after.replace("return 8 ", "return 88 "));
    await repo.write("mine.txt", "one\ntwo\n");
    await button(panel, "撤销上轮").click();
    await expect(panel).toContainText("已把 2 个文件改回这一轮之前");
    await expect(panel).toContainText("calc.go");
    expect(await repo.read("calc.go")).toBe(before.replace("return 8 ", "return 88 "));
    expect(await repo.read("mine.txt")).toBe("one\ntwo\n");
    expect(repo.git("status", "--porcelain").split("\n").map((l) => l.trim())).toEqual(["M calc.go", "M mine.txt"]);
    await expect(button(panel, "撤销上轮")).toHaveCount(0);
    await capture(page, "undone-" + width);
  });
}

test("手改和这一轮改在同一处时不撤销，说清是哪个文件，一个字都不动", async ({ page, here, repo }) => {
  const { thread_id } = await here("chat/send", { prompt: "改第一行", harness: "cc", cwd: repo.path });
  const panel = await changesTab(page, thread_id);
  const mine = after.replace("return 42 ", "return 43 ");
  await repo.write("calc.go", mine);
  await button(panel, "撤销上轮").click();
  await expect(panel).toContainText("撤销失败");
  await expect(panel).toContainText("一个文件都没有动");
  await expect(panel).not.toContainText("uncommitted");
  expect(await repo.read("calc.go")).toBe(mine);
  expect(await repo.read("说明.md")).toBe("说明\n");
  await capture(page, "undo-overlap");
});

test.describe("项目绑定的仓库", () => {
  test.use({ granted: true });
  test("检查通过并提交之后撤销上轮，文件真的改回来，并说明提交还在", async ({ page, here, repo }) => {
    test.setTimeout(120_000);
    const node = (await here("nodes")).nodes[0].ID;
    const project = await here("projects", { name: "计算库", folders: [{ node_id: node, path: repo.path }] });
    await here("projects/policy", { project_id: project.id, policy: { node_id: node, repository: repo.path, check: "go-test", branch: "main", finish: "commit", default: true } }, "PUT");
    const start = repo.git("rev-parse", "HEAD");
    const { thread_id } = await here("chat/send", { prompt: "改第一行", harness: "cc", cwd: repo.path });
    await expect.poll(() => repo.git("rev-parse", "HEAD"), { timeout: 60_000 }).not.toBe(start);
    await expect.poll(() => repo.git("status", "--porcelain")).toBe("");
    const committed = repo.git("rev-parse", "HEAD");
    const panel = await changesTab(page, thread_id);
    await button(panel, "撤销上轮").click();
    await expect(panel).toContainText("已把 2 个文件改回这一轮之前");
    await capture(page, "undone-hosted");
    expect(await repo.read("calc.go")).toBe(before);
    await expect(panel).toContainText("那次提交还在");
    expect(repo.git("rev-parse", "HEAD")).toBe(committed);
  });
});
