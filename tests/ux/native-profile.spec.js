import { test, expect, capture } from "./fixture.js";
import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { randomUUID } from "node:crypto";

for (const width of [390, 1440]) {
  test(
    width + "px 跨节点画像清点、合并、复用、撤权与遗忘",
    async ({ page, hubHome }) => {
      await page.setViewportSize({ width, height: 870 });
      const cwd = join(hubHome, "example");
      const records = async (kind, age) => {
        const timestamp = new Date(Date.now() - age * 86400000).toISOString();
        const id = randomUUID();
        const dir =
          kind === "cc"
            ? join(hubHome, ".claude", "projects", "demo")
            : join(
                hubHome,
                ".codex",
                "sessions",
                ...timestamp.slice(0, 10).split("-"),
              );
        await mkdir(dir, { recursive: true });
        const text = "先说结论，验证界面改动 qaPrivate" + age;
        const lines =
          kind === "cc"
            ? [
                {
                  timestamp,
                  cwd,
                  entrypoint: "cli",
                  sessionId: id,
                  type: "user",
                  message: { role: "user", content: text },
                },
                {
                  timestamp,
                  cwd,
                  entrypoint: "cli",
                  sessionId: id,
                  type: "assistant",
                  message: { role: "assistant", content: "我喜欢数据库" },
                },
              ]
            : [
                { type: "session_meta", payload: { id, cwd, source: "cli" } },
                {
                  timestamp,
                  type: "response_item",
                  payload: {
                    type: "message",
                    role: "user",
                    content: [{ type: "input_text", text }],
                  },
                },
              ];
        await writeFile(
          join(dir, (kind === "cc" ? "" : "rollout-") + id + ".jsonl"),
          lines.map((v) => JSON.stringify(v)).join("\n") + "\n",
        );
      };
      await records("cc", 10);
      await records("codex", 2);
      await records("codex", 1);
      const click = (name) =>
        page.getByRole("button", { name, exact: true }).click();
      await page.goto("/");
      if (width === 390) await click("更多页面");
      await page.getByRole("link", { name: "设置", exact: true }).click();
      await click("清点各节点");
      await expect(page.getByText(/本机用户/).first()).toBeVisible();
      await expect(
        page.getByRole("switch", { name: "双模型独立复核" }),
      ).not.toBeChecked();
      await click("授权本机分析");
      await expect(page.getByText("已汇总", { exact: true })).toBeVisible();
      const row = page
        .locator("article")
        .filter({ hasText: "先给结论，再解释依据" });
      await expect(row).toContainText("长期偏好");
      await expect(row).toContainText("3 个独立会话");
      await row.getByText("查看来源记录").click();
      await expect(row).toContainText("Claude Code");
      await expect(row).toContainText("Codex");
      await expect(page.locator("main")).not.toContainText("qaPrivate");
      await expect(page.locator("main")).not.toContainText("数据库与存储");
      await row.getByRole("button", { name: "固定到画像" }).click();
      await expect(row).toContainText("取消固定");
      await row.getByRole("button", { name: "更正", exact: true }).click();
      await page.getByLabel("更正画像内容").fill("简短列出结论和依据");
      await click("确认更正并固定");
      await expect(row).toContainText("简短列出结论和依据");
      await capture(page, "profile-sources");
      await page.reload();
      await expect(row).toContainText("取消固定");
      await expect(row).toContainText("简短列出结论和依据");
      await page.goto("/c");
      await page.locator("main textarea").fill("查看画像进度");
      await click("发送消息");
      await expect(page.getByText(/2\/2 个来源已完成/)).toBeVisible();
      await page.goto("/settings");
      await click("增量更新");
      await expect(page.getByText(/复用 2 个/)).toBeVisible();
      await row.getByRole("button", { name: "遗忘此项" }).click();
      await expect(row).toHaveCount(0);
      await page.getByRole("button", { name: "撤销来源" }).first().click();
      await expect(page.getByRole("button", { name: "撤销来源" })).toHaveCount(
        1,
      );
      await expect(
        page.getByRole("switch", { name: "在本人网页共用档案" }),
      ).not.toBeChecked();
    },
  );
}
