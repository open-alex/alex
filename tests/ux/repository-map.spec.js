import { test, expect, capture } from "./fixture.js";
import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { writeFile } from "node:fs/promises";
for (const width of [390, 1440]) {
  test(
    width + "px 远端归并、同名区分和多仓库关联项目",
    async ({ page, hubHome, request }) => {
      await page.setViewportSize({ width, height: 880 });
      for (const [folder, origin] of [
        ["one/ui", "git@github.com:acme/ui.git"],
        ["two/copy", "https://github.com/acme/ui"],
        ["three/ui", "https://github.com/other/ui.git"],
        ["four/local", ""],
      ]) {
        const dir = join(hubHome, folder);
        execFileSync("git", ["init", "-q", "-b", "main", dir]);
        if (origin)
          execFileSync("git", ["-C", dir, "remote", "add", "origin", origin]);
        await writeFile(join(dir, "go.mod"), "module example.invalid/demo\n");
      }
      await page.goto("/");
      if (width === 390)
        await page.getByRole("button", { name: "更多页面" }).click();
      await page.getByRole("link", { name: "项目", exact: true }).click();
      const click = (name) =>
        page.getByRole("button", { name, exact: true }).click();
      await click("查看仓库清单");
      await click("汇总所选节点");
      await expect(page.getByText(/3 个仓库 · 4 个工作目录/)).toBeVisible();
      const a = page
        .locator("article")
        .filter({ hasText: "github.com/acme/ui" });
      await expect(a).toContainText("2 个目录");
      await expect(a).toContainText("main");
      await expect(a).toContainText("Go");
      await a.getByRole("checkbox").check();
      await page
        .locator("article")
        .filter({ hasText: "github.com/other/ui" })
        .getByRole("checkbox")
        .check();
      await page.getByLabel("新项目名称", { exact: true }).fill("研发工作");
      await capture(page, "map");
      await click("关联 2 个仓库");
      await expect(page.getByText("已关联到项目，未开启托管。")).toBeVisible();
      const list = await (
        await request.get("/api/v1/projects", {
          headers: { "X-Alex-Web": "1" },
        })
      ).json();
      expect(list).toHaveLength(1);
      expect(list[0].folders).toHaveLength(3);
      await page.goto("/projects");
      await click("查看仓库清单");
      await expect(page.getByText(/3 个仓库 · 4 个工作目录/)).toBeVisible();
      await expect(
        await page
          .locator("main")
          .evaluate((m) => m.scrollWidth - m.clientWidth),
      ).toBeLessThanOrEqual(1);
    },
  );
}
test("会话仓库只读识别需逐次授权，不能直接转为项目执行目录", async ({
  page,
  hubHome,
  request,
}) => {
  const { mkdir } = await import("node:fs/promises");
  const { randomUUID } = await import("node:crypto");
  const repo = join(hubHome, "personal-checkout");
  const granted = join(hubHome, "approved");
  await mkdir(granted);
  await writeFile(
    join(hubHome, "nodes", "local", "project-roots.json"),
    JSON.stringify([granted]),
  );
  execFileSync("git", ["init", "-q", "-b", "main", repo]);
  const sessions = join(hubHome, ".claude", "projects", "sample");
  await mkdir(sessions, { recursive: true });
  const sid = randomUUID();
  await writeFile(
    join(sessions, sid + ".jsonl"),
    JSON.stringify({
      type: "user",
      entrypoint: "cli",
      sessionId: sid,
      cwd: repo,
      timestamp: new Date().toISOString(),
      message: { role: "user", content: "核对前端界面" },
    }) + "\n",
  );
  const click = (name) =>
    page.getByRole("button", { name, exact: true }).click();
  await page.goto("/settings");
  await click("生成画像");
  await click("确认并更新档案");
  await expect(page.getByText("已汇总", { exact: true })).toBeVisible();
  await page.goto("/projects");
  await click("查看仓库清单");
  await page.getByText("参考原生会话工作目录", { exact: true }).click();
  await click("汇总所选节点");
  await expect(page.getByText(/范围外会话 1/)).toBeVisible();
  await expect(
    page.getByText("personal-checkout", { exact: true }),
  ).toHaveCount(0);
  await page.getByText("本次只读识别其他会话仓库", { exact: true }).click();
  await click("汇总所选节点");
  const row = page.locator("article").filter({ hasText: "personal-checkout" });
  await expect(row).toContainText("仅发现，未授权执行");
  await expect(row.getByRole("checkbox")).toBeDisabled();
  await expect(
    page.getByRole("switch", { name: "本次只读识别其他会话仓库" }),
  ).not.toBeChecked();
  const endpoint = "/api/v1/projects/map",
    headers = { "X-Alex-Web": "1" };
  const data = await (await request.get(endpoint, { headers })).json();
  const res = await page.evaluate(
    async (data) =>
      (
        await fetch("/api/v1/projects/map", {
          method: "POST",
          headers: { "X-Alex-Web": "1", "Content-Type": "application/json" },
          body: JSON.stringify({
            Action: "link",
            Revision: data.State.Revision,
            Repos: [data.Groups[0].ID],
            Name: "不能导入",
          }),
        })
      ).status,
    data,
  );
  expect(res).toBe(409);
  expect(
    await (await request.get("/api/v1/projects", { headers })).json(),
  ).toEqual([]);
  await click("新建项目")
  const editor=page.getByRole("dialog")
  await editor.getByLabel("项目名称").fill("资料归档")
  const metadata=editor.locator("[data-project-repository]").filter({hasText:"personal-checkout"})
  await expect(metadata).toContainText("仅资料关联")
  await metadata.getByRole("checkbox").check()
  await editor.getByRole("button",{name:"保存项目"}).click()
  await expect(editor).toHaveCount(0)
  const linked=await (await request.get("/api/v1/projects",{headers})).json()
  expect(linked).toHaveLength(1)
  expect(linked[0].folders).toEqual([])
  expect(linked[0].repositories[0].metadata_only).toBe(true)
  expect(JSON.stringify(linked)).not.toContain(repo)
  await page.goto("/projects")
  await click("查看仓库清单")
  await click("汇总所选节点");
  await expect(row).toHaveCount(0);
});
