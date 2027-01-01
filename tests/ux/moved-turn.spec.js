import { execFileSync } from "node:child_process";
import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";
import { mine } from "./home.js";

// 有量的那个库里有三台在线的设备，仓库只在书房台式机上。第一台发现做不了，自己换过去接着做。
test.use({ volume: true });

for (const [entry, width, desk] of [["domain", 1440, true], ["local", 390, false]])
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry });

    test(`换了设备接着做，首页那句话下面看得到在那台做到哪了 ${entry} ${width}`, async ({ page, request, hubHome }) => {
      test.setTimeout(90_000);
      await page.setViewportSize({ width, height: 860 });
      const own = join(hubHome, "devices", "nod_study");
      execFileSync("git", ["init", "-q", "-b", "main", join(own, "todo-cli")]);
      await writeFile(join(own, "nodes", "nod_study", "project-roots.json"), JSON.stringify([own]));
      const scan = await request.post("/api/v1/projects/map", { data: { Action: "scan", Revision: 0, Nodes: ["nod_study"] } });
      expect((await scan.json()).Groups?.map((g) => g.Name), await scan.text()).toEqual(["todo-cli"]);
      if (desk) expect((await request.put("/api/v1/desk", { data: { on: true } })).ok()).toBeTruthy();

      await page.goto("/");
      const words = "todo-cli 补归项目";
      const box = page.locator("main .composer-editor [role=textbox]:visible").first();
      await box.fill(words + ' [FAKE:TOOL:alex_go_to_repository:{"name":"todo-cli"}] [FAKE:SLOW]');
      await box.press("Enter");

      const thread = async () => {
        const { rows } = await (await request.get("/api/v1/timeline")).json();
        const row = rows.findLast((r) => r.kind === "said" && r.text.includes(words));
        return row && { row, detail: await (await request.get("/api/v1/threads/" + row.thread.id)).json() };
      };
      // 已经换到那台，而且那台还在做。
      await expect.poll(async () => {
        const now = await thread();
        return now && [now.detail.session?.NodeID, now.detail.thread.Status];
      }, { timeout: 30_000 }).toEqual(["nod_study", "running"]);
      const { row } = await thread();
      expect(row.state).toBe("running");
      const doing = page.locator(`[data-doing="${row.turn}"]`);
      await expect(mine(page, words)).toHaveAttribute("data-state", "running");
      await expect(doing).toBeVisible();
      await expect(doing.getByRole("button", { name: /^停下/ })).toBeVisible();
      if (desk) await expect(doing).toContainText("书房台式机");
      await capture(page, "moved-doing-" + entry);

      if (desk) { // 刷新以后也一样，不会退回成「做完了」。替身一轮只有十秒，两种看法各看一样。
        await page.reload();
        await expect(doing).toBeVisible();
      } else { // 对话页里这也只是一问，不写成在回更早的哪一句。
        await page.goto("/c/" + row.thread.id);
        await expect(page.locator("[data-live-activity]")).toBeVisible();
        await expect(page.locator("[data-live-activity] [data-in-reply-to]")).toHaveCount(0);
        await capture(page, "moved-talk-" + entry);
        await page.goto("/");
      }

      await expect(mine(page, words)).toHaveAttribute("data-state", "done", { timeout: 40_000 });
      await expect(doing).toHaveCount(0);
      await expect(page.locator(`[data-answer][data-part="${row.turn}"]`)).toHaveCount(1);
      await capture(page, "moved-done-" + entry);
    });
  });
