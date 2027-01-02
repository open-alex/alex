import { test, expect, capture, wear, wearSkin } from "./fixture.js";
import { more, info } from "./home.js";

test.use({ entry: "domain", sealed: true });

for (const width of [1440, 390]) {
  test(width + "px 从对话分享独立方案，免登录标注、回复、撤销", async ({ page, request, browser, site }) => {
    test.setTimeout(55000);
    await page.setViewportSize({ width, height: 880 });
    const narrow = width < 880;
    const openDiscussion = async p => {
      await p.locator("header").getByRole("button", { name: /评论/ }).click();
      await expect(p.locator("#discussion .panel-title")).toBeInViewport();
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
    await expect((await info(page)).getByRole("group", { name: "做出了什么" })).toBeVisible();
    const link = page.locator("[data-product]").filter({ hasText: "缓存迁移方案" }).getByRole("link", { name: "打开", exact: true });
    const [plan] = await Promise.all([page.waitForEvent("popup"), link.click()]);
    await plan.setViewportSize({ width, height: 880 });
    await expect(plan.getByRole("heading", { name: "缓存迁移方案" })).toBeVisible();
    const source = plan.locator("a.source");
    await expect(source).toContainText("原会话");
    const v1Origin = new URL(await source.getAttribute("href"), site.url);
    expect(v1Origin.pathname).toBe("/c/" + thread_id);
    expect(v1Origin.searchParams.get("reply")).toBeTruthy();
    await plan.getByText("写评论", { exact: true }).click();
    await expect(plan.getByLabel("意见")).toBeFocused();
    await expect(plan.getByText(/仅本人和当前对话的 Agent 可见/)).toBeVisible();
    await plan.getByLabel("意见").fill("先核对采样周期");
    await plan.getByText("提交评论").click();
    await expect(plan.getByText("私有评论")).toBeVisible();
    await plan.reload();
    await expect(plan.getByText("先核对采样周期")).toBeVisible();
    await plan.evaluate(() => scrollTo(0,0));
    await expect(plan.locator("article .figure img")).toBeVisible();
    await capture(plan,"owner-" + width);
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
      const program = visitor.waitForResponse(/\/review\/assets\/.*\.js$/);
      expect(await guest.cookies()).toEqual([]);
      await visitor.goto(url);
      expect((await program).headers()["cache-control"], "阅读页的程序只下一次").toContain("immutable");
      await expect(visitor.locator("article .figure img")).toBeVisible();
      await expect(visitor.getByRole("cell", { name: "0.1%" })).toBeVisible();
      expect(urls.some(s => s.includes("review_") || s.includes("/api/v1/assets"))).toBeFalsy();
      expect(await visitor.evaluate(() => !!window.bad)).toBeFalsy();
      expect((await guest.request.get(site.url + "/api/v1" + new URL(plan.url()).pathname)).status()).toBe(401);
      await expect(visitor.locator("a.source")).toHaveCount(0);
      await expect(visitor.getByText("先核对采样周期")).toHaveCount(0);
      const bounds = await visitor.evaluate(() => {
        const text = document.querySelector("article").getBoundingClientRect();
        const discussion = document.querySelector("#discussion").getBoundingClientRect();
        return { below: discussion.top >= text.bottom, aligned: Math.abs(text.left - discussion.left) < 1, width: text.width };
      });
      expect(bounds.below && bounds.aligned).toBeTruthy();
      if (!narrow) expect(bounds.width).toBeGreaterThan(900);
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
      await visitor.getByText("提交评论").click();
      await expect(visitor.getByText("未验证", { exact: true })).toBeVisible();
      await visitor.evaluate(() => scrollTo(0,0));
      await visitor.reload();
      await expect.poll(() => visitor.evaluate(() => CSS.highlights.get("notes")?.size)).toBe(1);
      expect(await visitor.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBeTruthy();
      await expect(visitor.locator("article .figure img")).toBeVisible();
      await capture(visitor, "review-" + width);
      await openDiscussion(visitor);
      await expect(visitor.locator("section .quote")).toContainText("观察延迟");
      await expect(visitor.getByText("建议补充观察时长。")).toBeInViewport({ ratio: 1 });
      await expect(visitor.getByLabel("昵称")).not.toBeVisible();
      await capture(visitor, "comments-" + width);
      await visitor.getByText("返回正文").click();
      await expect(visitor.getByRole("heading",{name:"缓存迁移方案"})).toBeInViewport();
      await openDiscussion(visitor);
      await visitor.locator("section .quote").click();
      await expect(visitor.locator("article p").first()).toBeInViewport();
      await expect(visitor.locator("section[data-active=true]")).not.toBeInViewport();
      const highlighted = visitor.locator("article p").first();
      const position = { x: 10, y: 12 };
      if (narrow) await highlighted.tap({ position });
      else await highlighted.click({ position });
      await expect(visitor.locator("section[data-active=true]")).toBeInViewport();
      await openDiscussion(plan);
      await plan.getByLabel("刷新讨论").click();
      const thread = plan.locator("section").filter({ hasText: "建议补充观察时长。" });
      await thread.getByText("回复", { exact: true }).click();
      await expect(plan.getByText(/本条回复对同一链接的访客可见/)).toBeVisible();
      await plan.getByLabel("意见").fill("已补充到下一版。");
      await plan.getByText("提交回复").click();
      await expect(plan.getByText("已补充到下一版。")).toBeVisible();
      await thread.getByText("标为解决").click();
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
      await expect(source).toBeVisible();
      const v2Origin = new URL(await source.getAttribute("href"), site.url);
      expect(v2Origin.searchParams.get("reply")).toBeTruthy();
      expect(v2Origin.searchParams.get("reply")).not.toBe(v1Origin.searchParams.get("reply"));
      await expect(plan.getByText("先核对采样周期")).toHaveCount(0);
      await plan.getByText("对比上一版").click();
      await expect(plan.locator("ins")).toHaveText(revision.content);
      await expect(plan.locator("del")).toContainText("迁移策略");
      await visitor.reload();
      await expect(visitor.locator("article")).not.toContainText(revision.content);
      await plan.getByLabel("版本", { exact: true }).selectOption("1");
      await expect(plan.locator("article")).toContainText("迁移策略");
      await expect(source).toHaveAttribute("href", v1Origin.pathname + v1Origin.search);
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
      await expect(visitor.getByText("添加评论")).toHaveCount(0);
      await expect(visitor.getByLabel("昵称")).toHaveCount(0);
      await expect(visitor.getByText("小林")).toHaveCount(0);
      await dialog.getByLabel("关闭").click();
      await source.click();
      await expect(plan).toHaveURL(v1Origin.href);
      await expect(plan.locator('[data-line="' + v1Origin.searchParams.get("reply") + '"]')).toBeVisible();
    } finally { await guest.close(); }
  });
}

test("HTML 方案使用内置排版，作者选段自评，访客只看授权版本", async ({ page, request, browser }) => {
  const title = "灰度切换决策";
  const content = [
    '<h2>放量评估</h2><p class="callout">建议维持 1% 灰度，待同步延迟恢复后重新计时。</p>',
    '<div class="grid"><div class="panel">读请求 P99<strong class="metric">6.2 ms</strong><small class="muted">低于 8 ms</small></div>',
    '<div class="panel">同步延迟<strong class="metric">1.4 s</strong><small class="muted">高于 1 s</small></div>',
    '<div class="panel">错误率<strong class="metric">0.03%</strong><small class="muted">低于 0.05%</small></div></div>',
    '<h2>处置步骤</h2><details open><summary>为什么暂缓扩量？</summary><p>数据同步落后时，读取结果可能过期。</p></details>',
    '<details><summary>恢复后如何验收？</summary><p>连续观察 30 分钟，再决定是否扩大到 5%。</p></details>',
  ].join("");
  const res = await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt: "提交灰度评估 [FAKE:TOOL:alex_plan:" + JSON.stringify({ title, format: "html", content }) + "]" } });
  const { thread_id } = await res.json();
  const products = async () => (await (await request.get("/api/v1/threads/" + thread_id)).json()).products ?? [];
  await expect.poll(async () => (await products()).length).toBe(1);
  const path = (await products())[0].url;
  await page.goto(path);
  await expect(page.locator(".plan-metric")).toHaveCount(3);
  await expect(page.getByText("数据同步落后时", { exact: false })).toBeVisible();
  await capture(page, "layout");
  await page.locator("details p").first().selectText();
  await page.getByText("标注选段").click();
  await page.getByLabel("意见").fill("核对时间窗后再修订。");
  await page.getByText("提交评论").click();
  await expect(page.locator("section .quote")).toContainText("读取结果可能过期");
  await page.reload();
  await page.locator("summary").first().click();
  await page.locator("section .quote").click();
  await expect(page.locator("details p").first()).toBeInViewport();
  await page.getByRole("button", { name: "分享", exact: true }).click();
  await page.getByText("生成链接").click();
  const link = page.getByLabel("分享链接");
  await expect(link).toHaveValue(/review_./);
  const guest = await browser.newContext({ storageState: { cookies: [], origins: [] }, ignoreHTTPSErrors: true, viewport: {width:390,height:880} });
  try {
    const visitor = await guest.newPage();
    await visitor.goto(await link.inputValue());
    await expect(visitor.locator(".plan-panel")).toHaveCount(3);
    await expect(visitor.locator("a.source")).toHaveCount(0);
    await expect(visitor.getByText("核对时间窗后再修订。")).toHaveCount(0);
    await expect(visitor.getByText("写评论")).toHaveCount(0);
    expect(await visitor.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBeTruthy();
    await capture(visitor,"layout-mobile");
  } finally { await guest.close(); }
});

// The lowest contrast of the words on the page against what is painted behind them, and whose it is.
const faintest = (page) => page.evaluate(() => {
  const pen = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
  const light = ([r, g, b]) => [r, g, b].map((v) => v / 255).map((v) => v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4)
    .reduce((sum, v, i) => sum + v * [.2126, .7152, .0722][i], 0);
  const paint = (colors) => {
    pen.clearRect(0, 0, 1, 1);
    for (const color of colors) { pen.fillStyle = color; pen.fillRect(0, 0, 1, 1); }
    return light(pen.getImageData(0, 0, 1, 1).data);
  };
  let least = { contrast: 21 };
  const words = document.createTreeWalker(document.querySelector("#root"), NodeFilter.SHOW_TEXT);
  while (words.nextNode()) {
    const el = words.currentNode.parentElement;
    if (!words.currentNode.data.trim() || !el.checkVisibility({ visibilityProperty: true }) || el.closest(":disabled, option")) continue;
    const behind = [];
    for (let e = el; e; e = e.parentElement) behind.unshift(getComputedStyle(e).backgroundColor);
    const ground = paint(behind), ink = paint([...behind, getComputedStyle(el).color]);
    const contrast = (Math.max(ground, ink) + .05) / (Math.min(ground, ink) + .05);
    if (contrast < least.contrast) least = { contrast, text: words.currentNode.data.trim().slice(0, 30), on: el.className || el.tagName };
  }
  return least;
});

test("方案跟着皮肤走：换预设、换明暗当场变，刷新后还在，访客按自己的系统明暗", async ({ page, request, browser, context }) => {
  test.setTimeout(60000);
  await page.emulateMedia({ colorScheme: "light" });
  const content = ["## 迁移策略", "先在小流量集群验证，`p99` 达标再扩量，见 [说明](https://example.com/a)。", "> 先确认增量同步已经追平。",
    "```mermaid\nflowchart LR\n A(客户端) --> B(路由代理)\n```", "| 指标 | 阈值 |\n| --- | --- |\n| 错误率 | 0.1% |",
    "```ts\n// 上一轮\nconst ready = rows.every(row => row.p99 < 8 && row.name === \"a\");\n```"].join("\n\n");
  const res = await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt: "提交方案 [FAKE:TOOL:alex_plan:" + JSON.stringify({ title: "换肤方案", content }) + "]" } });
  const { thread_id } = await res.json();
  const products = async () => (await (await request.get("/api/v1/threads/" + thread_id)).json()).products ?? [];
  await expect.poll(async () => (await products()).length).toBe(1);

  const ground = (p) => p.evaluate(() => getComputedStyle(document.documentElement).backgroundColor);
  const figure = page.locator("article .figure img");
  await page.goto((await products())[0].url);
  await page.getByText("写评论", { exact: true }).click();
  await page.getByLabel("意见").fill("核对采样周期");
  await page.getByText("提交评论").click();
  await expect(page.getByText("私有评论")).toBeVisible();
  await expect(figure).toBeVisible();
  expect(await ground(page)).toBe("rgb(255, 255, 255)");
  const first = await figure.getAttribute("src");

  // The plan stays open while he chooses in another tab.
  const settings = await context.newPage();
  await settings.emulateMedia({ colorScheme: "light" });
  await settings.goto("/settings?section=appearance");
  const readable = async (name) => {
    const least = await faintest(page);
    expect.soft(least.contrast, name + "：" + JSON.stringify(least)).toBeGreaterThanOrEqual(4.45);
    await page.evaluate(() => scrollTo(0, 0));
    await capture(page, "skin-" + name);
  };
  await readable("graphite-light");
  await wearSkin(settings, "light", "catppuccin");
  await expect.poll(() => ground(page)).toBe("rgb(239, 241, 245)");
  await readable("catppuccin-light");
  await wear(settings, "深色");
  await expect.poll(() => ground(page)).toBe("rgb(26, 26, 27)");
  await expect.poll(() => figure.getAttribute("src"), "图跟着重画").not.toBe(first);
  await readable("graphite-dark");
  for (const [id, color] of [["dracula", "rgb(40, 42, 54)"], ["alex", "rgb(24, 25, 30)"]]) {
    await wearSkin(settings, "dark", id);
    await expect.poll(() => ground(page)).toBe(color);
    await readable(id + "-dark");
  }
  await page.reload();
  await expect(figure).toBeVisible();
  expect(await ground(page)).toBe("rgb(24, 25, 30)");
  await page.getByRole("button", { name: "分享", exact: true }).click();
  await page.getByText("生成链接").click();
  const link = page.getByLabel("分享链接");
  await expect(link).toHaveValue(/review_./);
  await capture(page, "skin-share-dark");

  const guest = await browser.newContext({ storageState: { cookies: [], origins: [] }, ignoreHTTPSErrors: true, colorScheme: "dark" });
  try {
    const visitor = await guest.newPage();
    await visitor.goto(await link.inputValue());
    await expect(visitor.locator("article .figure img")).toBeVisible();
    expect(await ground(visitor), "不带出本人选的皮肤").toBe("rgb(26, 26, 27)");
    await visitor.emulateMedia({ colorScheme: "light" });
    await expect.poll(() => ground(visitor)).toBe("rgb(255, 255, 255)");
  } finally { await guest.close(); }
});
