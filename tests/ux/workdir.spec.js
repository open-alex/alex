import { execFileSync } from "node:child_process";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { connect, pair } from "./device.js";
import { test, expect, capture } from "./fixture.js";
import { folders, worksIn } from "./home.js";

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
      await folders(page);
      const list = page.locator("[data-workdir-popover]");
      await expect(list.getByRole("radiogroup", { name: "最近用过" }).getByRole("radio")).toHaveText([/^scratch/]);
      await expect(list.getByRole("radiogroup", { name: "已知仓库" }).getByRole("radio")).toHaveText([/^cloud-saas/, /^steve/]);
      await expect(list.getByRole("radio", { name: /^steve/ })).toBeInViewport({ ratio: 1 });
      await page.evaluate(() => Promise.all(document.getAnimations().filter((a) => a.timeline === document.timeline && a.effect.getTiming().iterations < Infinity).map((a) => a.finished.catch(() => {}))));
      await capture(page, "picker");
      await list.getByLabel("自定义 Workdir 路径").fill("steve");
      await expect(list.getByRole("radio", { name: /^cloud-saas/ })).toHaveCount(0);
      await list.getByRole("radio", { name: /^steve/ }).click();
      await expect(list).toHaveCount(0);

      await page.locator("main .composer-editor [role=textbox]:visible").fill("看看项目");
      const said = page.waitForRequest("**/api/v1/chat/send");
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      expect((await said).postDataJSON().cwd).toBe(repos[1]);
    });

    test(`两台设备上有同一个目录，选了哪台的就在哪台做，再打开只有它打着勾 ${entry} ${width}`, async ({ page, request, site, hubHome }) => {
      test.setTimeout(60000);
      await page.setViewportSize({ width, height: 844 });
      const laptop = await connect(site.hub, "laptop", await pair(request, "laptop"));
      const dir = join(hubHome, "scratch");
      mkdirSync(dir);
      for (const node of ["local", "laptop"]) {
        const sent = await request.post("/api/v1/chat/send", { headers, data: { prompt: "先记一句", harness: "fake", cwd: dir, node } });
        expect(sent.ok(), await sent.text()).toBeTruthy();
      }
      const list = page.locator("[data-workdir-popover]");
      const open = () => folders(page);
      const ticked = list.getByRole("radio", { checked: true });
      const send = async () => {
        await page.locator("main .composer-editor [role=textbox]:visible").fill("看看项目");
        const said = page.waitForRequest("**/api/v1/chat/send");
        await page.getByRole("button", { name: "发送消息", exact: true }).click();
        const { cwd, node } = (await said).postDataJSON();
        await expect(page).toHaveURL(/\/c\/thr_/);
        return { cwd, node };
      };
      for (const device of ["laptop", "local"]) {
        await page.goto("/c");
        await open();
        const there = list.getByRole("radio", { name: new RegExp("^scratch.*" + device + " · ") });
        await there.click();
        await open();
        await expect(ticked).toHaveCount(1);
        await expect(ticked).toHaveText(await there.textContent());
        await capture(page, "on-" + device);
        await page.keyboard.press("Escape");
        expect(await send()).toEqual({ cwd: dir, node: device });
      }
      // Without the directory the device it brought along goes as well.
      await page.goto("/c");
      await open();
      await list.getByRole("radio", { name: /^scratch.*laptop · / }).click();
      await open();
      await list.getByRole("radio", { name: "不绑定目录" }).click();
      expect(await send()).toEqual({ cwd: ".", node: undefined });
      laptop.leave();
    });

    test(`明确解绑后离开原仓库，刷新后仍未绑定 ${entry} ${width}`, async ({ page, request, hubHome }) => {
      await page.setViewportSize({ width, height: 844 });
      const repo = join(hubHome, "code", "sample");
      execFileSync("git", ["init", "-q", "-b", "main", repo]);
      const first = await request.post("/api/v1/chat/send", { headers, data: { prompt: "开始", harness: "fake", cwd: repo } });
      const { thread_id } = await first.json();
      await page.goto("/c/" + thread_id);
      await expect(page.locator("[data-turn-answer]")).toBeVisible();
      await worksIn(page, "sample");
      await folders(page);
      await page.locator("[data-workdir-popover]").getByRole("radio", { name: "不绑定目录" }).click();
      await expect(page.locator("[data-will-move]")).toContainText("未绑定目录");
      await page.locator("main .composer-editor [role=textbox]:visible").fill("继续记录");
      const sent = page.waitForRequest("**/api/v1/chat/send");
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      expect((await sent).postDataJSON().cwd).toBe(".");
      await expect(page.getByText("ack: 继续记录")).toBeVisible();
      await page.reload();
      await worksIn(page, "未绑定目录");
      await expect(page.locator("[data-will-move]")).toHaveCount(0);
      const { session, work_dir } = await (await request.get("/api/v1/threads/" + thread_id, { headers })).json();
      expect(session.CWD).toBe(".");
      expect(work_dir).toMatch(/^\//);
      expect(work_dir.startsWith(repo)).toBeFalsy();
      await capture(page, "unbound");
    });

    test(`没绑目录的对话写明没绑、文件放在哪，不露出一个点 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/c");
      await page.locator("main .composer-editor [role=textbox]:visible").fill("看看项目");
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      await expect(page.locator("[data-turn-answer]")).toBeVisible();
      await folders(page);
      const list = page.locator("[data-workdir-popover]");
      const path = list.getByLabel("自定义 Workdir 路径");
      await expect(path).toHaveValue("");
      const none = list.getByRole("radio", { name: "不绑定目录" });
      await expect(none).toBeChecked();
      await expect(list.getByRole("radio", { checked: true })).toHaveCount(1);
      const { work_dir: dir } = await (await page.request.get("/api/v1/threads/" + page.url().match(/thr_\w+/)[0], { headers })).json();
      expect(dir).toMatch(/^\/.+/);
      await expect(list.locator("[data-work-dir]")).toHaveText("这条对话的文件放在：" + dir);
      expect((await list.innerText()).split(/\s+/)).not.toContain(".");
      await capture(page, "usual-directory");
      // Enter on what was not changed changes nothing.
      await path.press("Enter");
      await expect(list).toHaveCount(0);
      await worksIn(page, "未绑定目录");
      await expect(page.getByText("配置已变更")).toHaveCount(0);
    });
  });
}
