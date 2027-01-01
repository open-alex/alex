import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdir, readFile, realpath, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { test, expect, capture } from "./fixture.js";

test.use({ entry: "domain" });

const run = (dir, ...args) => execFileSync("git", ["-c", "core.hooksPath=/dev/null", "-c", "user.name=QA", "-c", "user.email=qa@local", "-C", dir, ...args], { encoding: "utf8" }).trim();

// 两台都是真的设备程序，仓库没有远端：代码过去、提交回来都只能靠 Alex。
test("代码只在一台设备上：勾选另一台，它备好代码接活，提交送回来", async ({ page, request, hubHome, site }) => {
  test.setTimeout(120_000);
  const repo = join(await realpath(hubHome), "ledger");
  await mkdir(repo);
  run(repo, "init", "-q", "-b", "main");
  await writeFile(join(repo, "a.txt"), "one\n");
  run(repo, "add", ".");
  run(repo, "commit", "-qm", "one");
  await writeFile(join(repo, "mine.txt"), "还没提交\n");

  const { token, node } = await (await request.post("/api/v1/nodes/pair", { data: { name: "studio" } })).json();
  const home = join(await realpath(hubHome), "studio"), dir = join(home, "nodes", node.ID);
  await mkdir(dir, { recursive: true });
  for (const [name, text] of Object.entries({ token, node_id: node.ID, node_name: "studio", hub_url: site.hub })) await writeFile(join(dir, name), text, { mode: 0o600 });
  const device = spawn(resolve(process.env.UX_BIN), ["node", "up", "--node-id", node.ID, "--harnesses", "fake"],
    { cwd: home, env: { PATH: process.env.PATH, HOME: home, ALEX_HOME: home, TMPDIR: tmpdir() } });
  try {
    await expect.poll(async () => (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name === "studio")?.Status).toBe("online");
    const local = (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name !== "studio");
    await page.goto("/projects");
    const made = await page.evaluate(async (folder) => {
      const res = await fetch("/api/v1/projects", { method: "POST", headers: { "Content-Type": "application/json", "X-Alex-Web": "1" }, body: JSON.stringify({ name: "记账", description: "", folders: [folder] }) });
      return res.ok ? res.json() : Promise.reject(new Error(await res.text()));
    }, { node_id: local.ID, path: repo });
    await page.goto("/projects/" + made.id + "?tab=place");
    await expect(page.getByText("哪些设备能接")).toBeVisible();
    await page.getByRole("button", { name: "调整", exact: true }).click();
    await expect(page.getByText(/私有仓库又有写权限/)).toBeVisible();
    await page.getByRole("checkbox", { name: "studio" }).check();
    await page.getByRole("button", { name: "保存", exact: true }).click();
    await expect(page.getByText("代码备好了")).toBeVisible({ timeout: 30_000 });
    await page.reload();
    await expect(page.locator('main [data-spare="studio"]')).toContainText("能接");
    await expect(page.getByText("代码备好了")).toBeVisible();
    await capture(page, "project-spares");
    await page.setViewportSize({ width: 390, height: 844 });
    expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);

    const say = (body) => page.evaluate(async (body) => {
      const res = await fetch("/api/v1/chat/send", { method: "POST", headers: { "Content-Type": "application/json", "X-Alex-Web": "1" }, body: JSON.stringify({ harness: "fake", ...body }) });
      return res.ok ? res.json() : Promise.reject(new Error(await res.text()));
    }, body);
    const first = await say({ prompt: "改一下", project_id: made.id, node: "studio" });
    await page.goto("/c/" + first.thread_id);
    await expect(page.getByText("ack: 改一下")).toBeVisible();
    const session = async () => (await (await request.get("/api/v1/threads/" + first.thread_id)).json()).session;
    const work = (await session()).CWD;
    expect(work).toContain(join(dir, "repos"));
    expect(await readFile(join(work, "a.txt"), "utf8")).toBe("one\n");

    // 替执行器改完并提交，下一轮结束时送回来。
    await writeFile(join(work, "a.txt"), "two\n");
    run(work, "commit", "-qam", "two");
    await writeFile(join(work, "left.txt"), "没提交的\n");
    await say({ prompt: "接着做", thread_id: first.thread_id });
    await expect(page.getByText(/1 个提交送回了/)).toBeVisible({ timeout: 20_000 });
    await expect(page.getByText(/还有 1 个文件没有提交，只在 studio 上/)).toBeVisible();
    expect((await session()).CWD).toBe(work);
    const branch = run(work, "rev-parse", "--abbrev-ref", "HEAD");
    const sha = run(work, "rev-parse", "HEAD").slice(0, 9);
    await expect(page.getByText(`ledger · ${branch} · ${sha}`, { exact: false })).toContainText("没有登记共享远端");
    // The first turn only opened the directory. Only the second changed HEAD.
    await expect(page.getByText(/ledger · alex\//)).toHaveCount(1);
    expect(run(repo, "show", branch + ":a.txt")).toBe("two");
    // 他自己的目录原样没动。
    expect(run(repo, "status", "--porcelain")).toBe("?? mine.txt");
    expect(await readFile(join(repo, "a.txt"), "utf8")).toBe("one\n");
    await capture(page, "project-spares-returned");
  } finally {
    if (device.exitCode === null && device.signalCode === null) {
      const gone = once(device, "exit");
      device.kill("SIGTERM");
      await gone;
    }
  }
});
