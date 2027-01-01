import { execFileSync } from "node:child_process";
import { mkdtemp, realpath, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test as base, expect, capture } from "./fixture.js";
import { info } from "./home.js";

const headers = { "X-Alex-Web": "1" };
const run = (at, ...args) => execFileSync("git", ["-C", at, "-c", "user.name=a", "-c", "user.email=a@example.org", ...args]).toString().trim();
// 一个真的仓库，旁边放着它的远端。不放在 Alex 自己的数据目录里，那里的文件设备不交出来。
const test = base.extend({
  town: async ({}, use) => {
    const at = await realpath(await mkdtemp(join(tmpdir(), "alex-ux-hand-in-"))), repo = join(at, "shop"), remote = join(at, "remote.git");
    execFileSync("git", ["init", "-q", "-b", "main", repo]);
    execFileSync("git", ["init", "-q", "--bare", "-b", "main", remote]);
    await writeFile(join(repo, "a.css"), "1\n");
    run(repo, "add", ".");
    run(repo, "commit", "-qm", "begin");
    run(repo, "remote", "add", "origin", remote);
    run(repo, "push", "-q", "origin", "main");
    await use({ at, repo, git: (...args) => run(repo, ...args) });
    await rm(at, { recursive: true, force: true });
  },
  roots: async ({ town }, use) => use([town.at]),
});
test.use({ entry: "domain" });

for (const width of [1440, 390]) {
  test(width + "px 在项目设置里选做完怎么交，刷新和重启后还在，只有上线要写办法", async ({ page, request, site, town }) => {
    await page.setViewportSize({ width, height: 900 });
    const [{ ID: node_id }] = (await (await request.get("/api/v1/nodes", { headers })).json()).nodes;
    const { id } = await (await request.post("/api/v1/projects", { headers, data: { name: "小店", folders: [{ node_id, path: town.repo }] } })).json();
    const kept = async () => (await (await request.get("/api/v1/projects", { headers })).json()).find((p) => p.id === id).hand_in;
    await page.goto("/projects/" + id + "?tab=set");
    const choice = page.getByRole("radiogroup", { name: "做完怎么交" }), pick = (name) => choice.getByRole("radio", { name, exact: true }), save = page.getByRole("button", { name: "保存", exact: true });
    await expect(pick("只提交"), "没选过就是只提交").toBeChecked();
    await expect(save).toHaveCount(0);

    await pick("推分支开 PR").click();
    await expect(page.getByText("不推主分支，也不合并")).toBeVisible();
    await page.getByRole("button", { name: "不改了" }).click();
    await expect(pick("只提交")).toBeChecked();
    await pick("推分支开 PR").click();
    await save.click();
    await expect.poll(kept).toEqual({ to: "pr" });
    await expect(save).toHaveCount(0);
    await capture(page, "pr-" + width);

    await site.restart();
    await page.reload();
    await expect(pick("推分支开 PR")).toBeChecked();
    await pick("上线").click();
    await expect(save, "没写办法不能存").toBeDisabled();
    await page.getByLabel("怎么上线").fill("运行 make deploy，再打开首页确认");
    await expect(pick("上线")).toBeChecked();
    await expect(pick("推分支开 PR")).not.toBeChecked();
    const shade = (name) => pick(name).evaluate((el) => getComputedStyle(el).backgroundColor);
    await expect.poll(async () => (await shade("推分支开 PR")) === (await shade("只提交")) && (await shade("上线")) !== (await shade("只提交")), "亮着的是选中的那个").toBe(true);
    await capture(page, "release-" + width);
    await save.click();
    await expect.poll(kept).toEqual({ to: "release", how: "运行 make deploy，再打开首页确认" });
    await page.reload();
    await expect(page.getByLabel("怎么上线")).toHaveValue("运行 make deploy，再打开首页确认");
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);

    await pick("只提交").click();
    await save.click();
    await expect.poll(kept).toBeUndefined();
  });
}

test("只在本机的提交写明没有推送，推上去再记就不写了，开了 PR 写已开 PR", async ({ page, request, town }) => {
  await writeFile(join(town.repo, "a.css"), "1\n2\n");
  town.git("commit", "-qam", "align");
  const commit = town.git("rev-parse", "HEAD");
  const record = (more, thread_id) => request.post("/api/v1/chat/send", { data: { harness: "fake", cwd: town.repo, thread_id, prompt: `对齐按钮 [FAKE:TOOL:alex_product:${JSON.stringify({ result: { title: "按钮对齐", summary: "对齐了" }, products: [{ kind: "code", title: "按钮对齐", note: "不再错开", commit: commit.slice(0, 9), ...more }] })}]` } }).then((r) => r.json());
  const { thread_id } = await record({});
  await page.goto("/c/" + thread_id);
  await info(page);
  const row = page.locator("[data-product=code]");
  await expect(row).toContainText("已提交，没有推送");
  await capture(page, "unpushed");

  town.git("push", "-q", "origin", "main:align");
  await record({}, thread_id);
  await expect(row).not.toContainText("没有推送");
  await expect(row).toContainText("已提交");
  await record({ url: "https://git.example.org/shop/pull/7" }, thread_id);
  await expect(row).toContainText("已开 PR");
  await expect(row.getByRole("link", { name: "打开" })).toHaveAttribute("href", "https://git.example.org/shop/pull/7");
});
