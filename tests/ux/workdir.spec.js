import { execFileSync } from "node:child_process";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";

// Where to work is picked from the folders Alex knows, not typed from memory.
const headers = { "X-Alex-Web": "1" };
for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`选工作目录时列出最近用过和已知仓库，打字能筛，选了就用上 ${entry} ${width}`, async ({ page, request, hubHome }) => {
      await page.setViewportSize({ width, height: 844 });
      const repos = ["cloud-saas", "steve"].map((name) => join(hubHome, "code", name));
      for (const dir of repos) execFileSync("git", ["init", "-q", "-b", "main", dir]);
      const used = join(hubHome, "scratch");
      mkdirSync(used);
      await page.goto("/repositories");
      await page.getByRole("button", { name: "扫描设备", exact: true }).click();
      await page.getByRole("button", { name: "扫描并更新清单", exact: true }).click();
      await expect(page.getByText(/^2 个仓库 · /)).toBeVisible();
      const sent = await request.post("/api/v1/chat/send", { headers, data: { prompt: "先记一句", tier: "workhorse", cwd: used } });
      expect(sent.ok(), await sent.text()).toBeTruthy();

      await page.goto("/c");
      await page.locator("[data-workdir-trigger]:visible").click();
      const list = page.locator("[data-workdir-popover]");
      await expect(list.getByRole("group", { name: "最近用过" }).getByRole("button")).toHaveText([/^scratch/]);
      await expect(list.getByRole("group", { name: "已知仓库" }).getByRole("button")).toHaveText([/^cloud-saas/, /^steve/]);
      await expect(list.getByRole("button", { name: /^steve/ })).toBeInViewport({ ratio: 1 });
      await page.evaluate(() => Promise.all(document.getAnimations().map((a) => a.finished.catch(() => {}))));
      await capture(page, "picker");
      await list.getByLabel("自定义 Workdir 路径").fill("steve");
      await expect(list.getByRole("button", { name: /^cloud-saas/ })).toHaveCount(0);
      await list.getByRole("button", { name: /^steve/ }).click();
      await expect(list).toHaveCount(0);

      await page.locator("main textarea:visible").fill("看看项目");
      const said = page.waitForRequest("**/api/v1/chat/send");
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      expect((await said).postDataJSON().cwd).toBe(repos[1]);
    });
  });
}
