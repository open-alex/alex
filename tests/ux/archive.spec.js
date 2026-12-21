import { test, expect, capture } from "./fixture.js";
import { readFile } from "node:fs/promises";
test.use({ archiveSource: true });
for (const width of [1440, 390]) {
  test(
    width +
      "px 对话列表移除旧版入口，历史直达仍可搜索和只读下载，旧审批不进入等你",
    async ({ page, request }) => {
      const get = async (path) =>
        (
          await request.get("/api/v1/" + path, {
            headers: { "X-Alex-Web": "1" },
          })
        ).json();
      await page.setViewportSize({ width, height: 880 });
      expect((await get("status")).version.major).toBe(3);
      const before = await get("threads");
      const activity = await get("progress");
      expect(activity.owner).toHaveLength(0);
      expect(activity.doing).toHaveLength(0);
      const archiveRequests = [];
      page.on("request", (request) => {
        if (new URL(request.url()).pathname === "/api/v1/history")
          archiveRequests.push(request.url());
      });
      await page.goto("/c");
      await expect(page).toHaveTitle("Alex");
      if (width < 1024)
        await page.getByRole("button", { name: "打开会话列表" }).click();
      else
        await expect(
          page.locator("aside").getByText("Alex", { exact: true }),
        ).toBeVisible();
      await expect(
        page.locator('input[aria-label="搜索对话"]:visible'),
      ).toBeVisible();
      await expect(page.locator("[data-archive-link]")).toHaveCount(0);
      await expect(page.getByText("旧版对话", { exact: true })).toHaveCount(0);
      expect(archiveRequests).toHaveLength(0);
      await capture(page, "conversation-list");
      await page.goto("/c/history_all");
      await expect(page.locator("[data-archive-list] a")).toHaveCount(2);
      await page.getByLabel("搜索旧版对话").fill("窄屏回归");
      await expect(page.locator("[data-archive-list] a")).toHaveCount(1);
      await page.getByRole("link", { name: /页面回归/ }).click();
      await expect(page).toHaveURL(/history_first\?reply=turn2/);
      await expect(page.locator("[data-archived-turn=turn2]")).toBeInViewport();
      await expect(page.locator("[data-history-answer] strong")).toHaveText(
        "入口已检查",
      );
      await expect(page.locator("textarea")).toHaveCount(0);
      await expect(
        page.getByRole("button", { name: /发送消息|终端接管|批准|拒绝/ }),
      ).toHaveCount(0);
      await capture(page, "archive");
      const grab = page.waitForEvent("download");
      await page.getByRole("button", { name: "核对表.txt" }).click();
      const download = await grab;
      expect(download.suggestedFilename()).toBe("核对表.txt");
      expect(await readFile(await download.path(), "utf8")).toBe(
        "old report\n",
      );
      await page.reload();
      if (width < 1024)
        await page.getByRole("link", { name: "返回旧版列表" }).click();
      await page.getByLabel("搜索旧版对话").fill("主机检查");
      await page.getByRole("link", { name: /发布记录/ }).click();
      await expect(page.getByText("核对发布单")).toBeVisible();
      await expect(page.getByText("旧审批")).toBeVisible();
      await expect(page.getByText("原任务已中断，没有重新派发")).toBeVisible();
      await capture(page, "archive-matter");
      const res = await request.post("/api/v1/history/threads/first", {
        data: { instruction: "do not execute" },
      });
      expect(res.status()).toBe(405);
      expect(await get("threads")).toEqual(before);
      expect((await get("progress")).owner).toHaveLength(0);
      expect((await get("status")).telemetry.event_count).toBe(0);
      const matches = await get("search?q=" + encodeURIComponent("窄屏回归"));
      expect(
        matches.hits.some((x) => x.ThreadID === "history_first"),
      ).toBeTruthy();
    },
  );
}
