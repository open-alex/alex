import { test, expect, capture } from "./fixture.js";
import { more } from "./home.js";

test.use({ entry: "domain", sealed: true });

for (const width of [1440, 390]) {
  test(width + "px 从对话分享独立方案，免登录标注、回复、撤销", async ({ page, request, browser, site }) => {
    test.setTimeout(55000);
    await page.setViewportSize({ width, height: 880 });
    const narrow = width < 880;
    const discussion = p => p.locator("header").getByRole("button", { name: /讨论/ });
    const openDiscussion = async p => {
      if (await discussion(p).getAttribute("aria-expanded") === "false") await discussion(p).click();
    };
    const content = [
      "## 迁移策略", "先在小流量集群验证，观察延迟和错误率，再决定是否扩量。",
      "迁移期间保持旧集群可读。代理按用户分桶，确保同一用户始终走同一条读路径。每次放量前，先核对两侧的采样结果。",
      "## 请求路径", "```mermaid\nflowchart LR\n A(客户端) --> B(路由代理)\n B -->|基线| C(原集群)\n B -->|灰度| D(新集群)\n```",
      "## 放量条件", "| 观测指标 | 阈值 | 超限处理 |\n| --- | --- | --- |\n| 请求错误率 | 0.1% | 暂停扩量 |\n| P99 延迟 | 8 ms | 回切读流量 |\n| 数据一致率 | 99.99% | 核对差异 |",
      "## 分批切换", "1. 将首批流量控制在 1%，保留其余请求作为基线。\n2. 依次扩大到 5%、20%、50%，每个阶段独立记录指标。\n3. 全量切换后保留原集群，直至完成回滚演练。",
      "### 监控窗口", "在低峰期和业务高峰期分别核对延迟分布。以下示例仅检查上一轮采样结果。",
      "```ts\nconst ready = samples.every(row => row.p99 < 8 && row.errors < 0.001);\n```",
      "## 回滚与验收", "> 切回原集群前，先确认增量同步已经追平。",
      "回放本轮的切换记录，将异常键、处置时间和复核结果合并归档。完成全量校验后，再由值班人员确认回收旧集群。",
      "![](/api/v1/assets/private)", "<script>window.bad = true</script>",
    ].join("\n\n");
    const send = await request.post("/api/v1/chat/send", { data: {
      harness: "fake", prompt: "提交方案 [FAKE:TOOL:alex_plan:" + JSON.stringify({ title: "缓存迁移方案", content }) + "]",
    } });
    const { thread_id } = await send.json();
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + thread_id)).json()).products?.length).toBe(1);
    await page.goto("/c/" + thread_id);
    await more(page, "辅助信息与工程详情");
    await page.getByRole("tab", { name: /输出内容/ }).click();
    const link = page.locator("[data-product]").filter({ hasText: "缓存迁移方案" }).getByRole("link", { name: "打开", exact: true });
    const [plan] = await Promise.all([page.waitForEvent("popup"), link.click()]);
    await plan.setViewportSize({ width, height: 880 });
    await expect(plan.getByRole("heading", { name: "缓存迁移方案" })).toBeVisible();
    await plan.getByRole("button", { name: "分享", exact: true }).click();
    const dialog = plan.getByRole("dialog");
    await expect(dialog.getByText(/免登录阅读/)).toBeVisible();
    await dialog.getByLabel("链接权限").selectOption("true");
    await expect(dialog.getByText(/免登录标注/)).toBeVisible();
    await expect(dialog.getByText("生成链接")).toBeInViewport({ ratio: 1 });
    expect(await plan.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBeTruthy();
    await capture(plan, "share-" + width);
    await dialog.getByText("生成链接").click();
    await expect(dialog.getByLabel("分享链接")).toHaveValue(/\/review\/#review_/);
    const url = await dialog.getByLabel("分享链接").inputValue();
    await dialog.getByLabel("关闭").click();

    const guest = await browser.newContext({ storageState: { cookies: [], origins: [] }, ignoreHTTPSErrors: true, hasTouch: narrow, isMobile: narrow, viewport: { width, height: 880 } });
    try {
      const visitor = await guest.newPage();
      const urls = [];
      visitor.on("request", r => urls.push(r.url()));
      expect(await guest.cookies()).toEqual([]);
      await visitor.goto(url);
      await expect(visitor.locator("article .figure img")).toBeVisible();
      await expect(visitor.getByRole("cell", { name: "0.1%" })).toBeVisible();
      expect(urls.some(s => s.includes("review_") || s.includes("/api/v1/assets"))).toBeFalsy();
      expect(await visitor.evaluate(() => !!window.bad)).toBeFalsy();
      expect((await guest.request.get(site.url + "/api/v1" + new URL(plan.url()).pathname)).status()).toBe(401);
      await expect(visitor.getByText("回到对话")).toHaveCount(0);
      const zoom = visitor.getByRole("button", { name: "放大图表" });
      if (narrow) await zoom.tap();
      else await zoom.click();
      await expect(visitor.locator(".zoom img")).toBeVisible();
      await visitor.locator(".zoom").getByLabel("关闭").click();
      const nav = visitor.getByRole("navigation");
      if (narrow) await nav.getByRole("button", { name: "目录" }).click();
      await nav.getByRole("button", { name: "分批切换" }).click();
      await expect(visitor.getByRole("heading", { name: "分批切换" })).toBeInViewport();
      if (!narrow) await expect(nav.getByRole("button", { name: "分批切换" })).toHaveAttribute("aria-current", "location");
      await visitor.evaluate(() => scrollTo(0, 0));
      await visitor.locator("article p").first().selectText();
      await visitor.getByText("标注选段").click();
      await expect(visitor.getByLabel("昵称")).toBeFocused();
      await visitor.getByLabel("昵称").fill("小林");
      await visitor.getByLabel("意见").fill("建议补充观察时长。");
      await visitor.getByText("提交意见").click();
      await expect(visitor.getByText("未验证", { exact: true })).toBeVisible();
      await visitor.reload();
      await expect.poll(() => visitor.evaluate(() => CSS.highlights.get("notes")?.size)).toBe(1);
      expect(await visitor.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBeTruthy();
      await expect(visitor.locator("article .figure img")).toBeVisible();
      await capture(visitor, "review-" + width);
      if (narrow) await openDiscussion(visitor);
      await expect(visitor.locator("section .quote")).toContainText("观察延迟");
      await expect(visitor.getByText("建议补充观察时长。")).toBeInViewport({ ratio: 1 });
      await expect(visitor.getByLabel("昵称")).not.toBeVisible();
      if (narrow) await capture(visitor, "comments-" + width);
      await visitor.locator("section .quote").click();
      await expect(visitor.locator("article p").first()).toBeInViewport();
      if (narrow) await expect(visitor.locator(".sheet")).not.toBeVisible();
      else await visitor.getByLabel("收起讨论").click();
      await expect(visitor.locator("section[data-active=true]")).not.toBeVisible();
      const highlighted = visitor.locator("article p").first();
      const position = { x: 10, y: 12 };
      if (narrow) await highlighted.tap({ position });
      else await highlighted.click({ position });
      await expect(visitor.locator("section[data-active=true]")).toBeVisible();
      await openDiscussion(plan);
      await plan.getByLabel("刷新讨论").click();
      await plan.getByText("回复", { exact: true }).click();
      await plan.getByLabel("意见").fill("已补充到下一版。");
      await plan.getByText("提交回复").click();
      await expect(plan.getByText("已补充到下一版。")).toBeVisible();
      await plan.getByText("标为解决").click();
      await expect(plan.getByText("重新打开")).toBeVisible();
      await visitor.reload();
      await openDiscussion(visitor);
      await expect(visitor.getByText("已补充到下一版。")).toBeVisible();
      await expect(visitor.getByText(/已解决/)).toBeVisible();
      const id = new URL(plan.url()).pathname.split("/").at(-1);
      const revision = { id, version: 1, content: "第二版仅本人可见" };
      const updated = await request.post("/api/v1/chat/send", { data: { thread_id, harness: "fake", prompt: "修订 [FAKE:TOOL:alex_plan:" + JSON.stringify(revision) + "]" } });
      expect(updated.ok()).toBeTruthy();
      await expect.poll(async () => (await (await request.get("/api/v1/plans/" + id)).json()).latest).toBe(2);
      await plan.reload();
      await plan.getByText("对比上一版").click();
      await expect(plan.locator("ins")).toHaveText(revision.content);
      await expect(plan.locator("del")).toContainText("迁移策略");
      await visitor.reload();
      await expect(visitor.locator("article")).not.toContainText(revision.content);
      await plan.getByLabel("版本", { exact: true }).selectOption("1");
      await expect(plan.locator("article")).toContainText("迁移策略");
      await plan.getByRole("button", { name: "分享", exact: true }).click();
      await dialog.getByText("撤销链接").click();
      await expect(dialog.getByText("撤销链接")).toHaveCount(0);
      await visitor.reload();
      await expect(visitor.getByText(/已撤销或已过期/)).toBeVisible();
      await dialog.getByLabel("链接权限").selectOption("false");
      await dialog.getByText("生成链接").click();
      await expect(dialog.getByLabel("分享链接")).toHaveValue(/review_./);
      await visitor.goto(await dialog.getByLabel("分享链接").inputValue());
      await expect(visitor.getByText(/只读/)).toBeVisible();
      await openDiscussion(visitor);
      await expect(visitor.getByText("添加意见")).toHaveCount(0);
      await expect(visitor.getByLabel("昵称")).toHaveCount(0);
      await expect(visitor.getByText("小林")).toHaveCount(0);
    } finally { await guest.close(); }
  });
}
