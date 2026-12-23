import { test, expect, capture } from "./fixture.js";

test.use({ entry: "domain" });

// 这些词只有写代码的人看得懂。要留的细节放进折叠的「高级」里，innerText 看不到折着的部分。
const INSIDE = ["控制面", "数据面", "SQLite", "Web ADE", "SSE", "熔断", "Vault", "WebSocket", "lark-cli", "Schema 2.0", "OpenID", "binary not found", "alex.db"];

for (const [path, ready] of [
  ["/nodes", "入口和设备怎么连着"],
  ["/models", "设备 × 执行器可用矩阵"],
  ["/channels", "连接消息渠道"],
  ["/telemetry", "持续备份"],
])
  test(path + " 不用懂实现也看得明白", async ({ page }) => {
    await page.goto(path);
    await expect(page.getByText(ready, { exact: true })).toBeVisible();
    if (path === "/telemetry") await expect(page.getByText(/litestream/)).toBeVisible();
    const seen = await page.locator("main").innerText();
    expect(INSIDE.filter((word) => seen.includes(word))).toEqual([]);
    await capture(page, "plain" + path.replace("/", "-"));
  });
