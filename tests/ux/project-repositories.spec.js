import { test, expect, capture } from "./fixture.js";
import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { writeFile, stat } from "node:fs/promises";

for (const width of [390, 1440])
  test(
    width + "px 新建项目多选仓库、核对推断、重命名和解除关联",
    async ({ page, hubHome, request }) => {
      await page.setViewportSize({ width, height: 900 });
      for (const [name, pkg, dep] of [
        ["atlas-ui", "ui", "shared-kit"],
        ["atlas-copy", "ui", "shared-kit"],
        ["shared", "shared-kit", ""],
        ["other", "different", ""],
      ]) {
        const dir = join(hubHome, name);
        execFileSync("git", ["init", "-q", "-b", "main", dir]);
        execFileSync("git", [
          "-C",
          dir,
          "remote",
          "add",
          "origin",
          "https://example.invalid/team/" +
            (name === "atlas-copy" ? "atlas-ui" : name) +
            ".git",
        ]);
        await writeFile(
          join(dir, "package.json"),
          JSON.stringify({
            name: pkg,
            dependencies: dep ? { [dep]: "*" } : {},
            scripts: { build: "not-shared" },
          }),
        );
      }
      await page.goto("/");
      if (width === 390)
        await page.getByRole("button", { name: "更多页面" }).click();
      await page.getByRole("link", { name: "项目", exact: true }).click();
      const click = (n) =>
        page.getByRole("button", { name: n, exact: true }).click();
      const projects = async () =>
        await (
          await request.get("/api/v1/projects", {
            headers: { "X-Alex-Web": "1" },
          })
        ).json();
      await click("新建项目");
      const dialog = page.getByRole("dialog");
      await dialog.getByLabel("项目名称").fill("Atlas");
      await dialog.getByLabel("项目说明").fill("交付新的客户端");
      await click("扫描设备");
      await click("扫描并更新清单");
      await expect(dialog.getByRole("checkbox")).toHaveCount(3);
      await click("识别相关仓库");
      await expect(dialog).toContainText("package.json");
      await expect(dialog).toContainText("npm:shared-kit");
      await expect(dialog.getByRole("checkbox").first()).not.toBeChecked();
      expect(await projects()).toHaveLength(0);
      await click("选中建议仓库");
      await expect(dialog.locator("input[type=checkbox]:checked")).toHaveCount(
        2,
      );
      await dialog.getByLabel("仓库别名 atlas-ui").fill("前端");
      await dialog
        .locator("[data-project-repository]")
        .filter({ hasText: "atlas-ui" })
        .first()
        .getByRole("radio")
        .check();
      await capture(page, "multi-project");
      await page.route("**/api/v1/chat/send", (route) =>
        route.fulfill({ json: { thread_id: "demo-thread" } }),
      );
      await click("让 Agent 归纳");
      await dialog.getByLabel("归纳执行器").selectOption("cc");
      // 头一次没等到回音，再按还是同一句，不会做两遍。
      await page.route("**/api/v1/chat/send", (route) => route.abort(), { times: 1 });
      const unheard = page.waitForRequest("**/api/v1/chat/send");
      await click("确认发起分析");
      const { external_msg_id } = (await unheard).postDataJSON();
      expect(external_msg_id).toMatch(/^web_/);
      await expect(dialog).toContainText("没有连上 Alex");
      const sent = page.waitForRequest("**/api/v1/chat/send");
      await click("确认发起分析");
      const requestBody = (await sent).postDataJSON();
      expect(requestBody.external_msg_id).toBe(external_msg_id);
      expect(requestBody.permission_mode).toBe("plan");
      expect(requestBody.harness).toBe("cc");
      expect(requestBody.project_recognition.automatic).toBe(true);
      expect(requestBody.project_recognition.repository_ids).toHaveLength(2);
      expect(requestBody.prompt).not.toContain(hubHome);
      await expect(
        dialog.getByRole("link", { name: /查看归纳会话/ }),
      ).toHaveAttribute("href", "/c/demo-thread");
      expect(await projects()).toHaveLength(0);
      await click("保存项目");
      await expect(dialog).toHaveCount(0);
      await page.reload();
      await expect(page.getByText("关联仓库 · 2")).toBeVisible();
      const [p] = await projects();
      expect(p.description).toBe("交付新的客户端");
      expect(p.folders).toHaveLength(3);
      expect(p.repositories).toHaveLength(2);
      expect(p.repositories.find((r) => r.primary).alias).toBe("前端");
      await capture(page, "repo-links");
      await click("编辑项目");
      await dialog
        .locator("[data-project-repository]")
        .filter({ hasText: "team/shared" })
        .getByRole("checkbox")
        .uncheck();
      await click("保存项目");
      await expect(dialog).toHaveCount(0);
      await expect(page.getByText("关联仓库 · 1")).toBeVisible();
      expect((await projects())[0].folders).toHaveLength(2);
      expect(
        (await stat(join(hubHome, "shared", ".git"))).isDirectory(),
      ).toBeTruthy();
    },
  );
test("Agent 草稿需本人确认，远端变化不落半个项目", async ({
  page,
  hubHome,
  request,
}) => {
  const dirs = ["client", "payment"].map((folder) => join(hubHome, folder));
  for (const dir of dirs) execFileSync("git", ["init", "-q", dir]);
  await page.goto("/projects");
  const button = (n) => page.getByRole("button", { name: n, exact: true });
  await page.getByRole("link",{name:"管理仓库"}).click();
  await button("扫描设备").click();
  await button("扫描并更新清单").click();
  await expect(page.getByText(/2 个仓库 · 2 个工作目录/)).toBeVisible();
  const opts = { headers: { "X-Alex-Web": "1" } };
  const inv = await (await request.get("/api/v1/projects/map", opts)).json();
  const ids = inv.Groups.map((g) => g.ID);
  const draft = {
    name: "联调",
    description: "客户端与支付服务",
    project_id: "",
    primary_id: ids[0],
    repository_ids: ids,
    reasons: { [ids[0]]: "客户端入口", [ids[1]]: "支付依赖" },
    revision: inv.State.Revision,
  };
  await page.route("**/api/v1/projects/draft?*", (r) =>
    r.fulfill({ json: draft }),
  );
  await page.goto("/projects?draft=synthetic-review");
  await expect(page.getByRole("dialog")).toContainText("支付依赖");
  await expect(
    page.locator("[data-project-repository] input[type=checkbox]:checked"),
  ).toHaveCount(2);
  const projects = async () =>
    await (await request.get("/api/v1/projects", opts)).json();
  expect(await projects()).toEqual([]);
  await capture(page, "proposal");
  execFileSync("git", [
    "-C",
    dirs[1],
    "remote",
    "add",
    "origin",
    "https://example.invalid/new/repository",
  ]);
  await button("保存项目").click();
  await expect(page.getByRole("alert")).toContainText("不再一致");
  expect(await projects()).toEqual([]);
  execFileSync("git", ["-C", dirs[1], "remote", "remove", "origin"]);
  await button("保存项目").click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  const [p] = await projects();
  expect(p.repositories.find((r) => r.id === ids[1]).reason).toBe("支付依赖");
  expect(p.repositories.find((r) => r.primary).id).toBe(ids[0]);
});
