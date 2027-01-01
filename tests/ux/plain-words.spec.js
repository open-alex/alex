import { test, expect, capture } from "./fixture.js";

test.use({ entry: "domain" });

// 这些词只有写代码的人看得懂。要留的细节放进折叠的「高级」里，innerText 看不到折着的部分。
const INSIDE = ["控制面", "数据面", "SQLite", "Web ADE", "SSE", "熔断", "Vault", "WebSocket", "lark-cli", "Schema 2.0", "OpenID", "binary not found", "alex.db"];

for (const [path, ready] of [
  ["/nodes", "配对设备"],
  ["/settings?section=tiers", "派发档位"],
  ["/settings?section=executors", "权限和推理强度对照"],
  ["/settings?section=judge", "开启分类器"],
  ["/settings?section=feishu", "主连接"],
  ["/settings?section=groups", "在哪些群里回答"],
  ["/settings?section=notice", "私聊提醒"],
  ["/settings?section=mine", "个人飞书档案"],
  ["/profiles/new", "它是谁"],
  ["/health", "服务检查"],
  ["/health?view=use", "每天用了多少"],
])
  test(path + " 不用懂实现也看得明白", async ({ page }) => {
    await page.goto(path);
    await expect(page.getByText(ready, { exact: true })).toBeVisible();
    const seen = await page.locator("main").innerText();
    expect(INSIDE.filter((word) => seen.includes(word))).toEqual([]);
    await capture(page, "plain" + path.replace(/\W+/g, "-"));
  });
