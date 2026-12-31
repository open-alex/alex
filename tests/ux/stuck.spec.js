import { inspectDevice, openDevice } from "./node-list.js";
import { test, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";

// Installed, and hangs as soon as it is started.
test.use({ entry: "domain", claude: "#!/bin/sh\nexec sleep 300\n" });

for (const width of [390, 1440]) {
  test(width + "px 执行器启动没反应时设备页写明，不派任务过去，恢复后自动变回可用", async ({ page, request, site }) => {
    await page.setViewportSize({ width, height: 900 });
    const studio = await connect(site.hub, "studio", await pair(request, "studio"), { harnesses: [{ Harness: "cc", Status: "ready" }] });
    const open = async (name) => {
      await page.goto("/nodes");
      await openDevice(page, name);
      await expect(page).toHaveURL(/\/nodes\/nod_/);
    };
    const claude = page.locator("main").getByRole("button").filter({ hasText: "Claude" });

    await page.goto("/nodes");
    await expect(page.locator('[data-node-row="local"]').getByLabel("需要关注")).toBeVisible();
    await expect(await inspectDevice(page, "local")).toContainText("启动没反应");
    await capture(page, "stuck-list");
    await open("local");
    await expect(claude).toContainText("启动没反应");
    await expect(claude).toContainText("装了，但启动后没有反应，先不派任务给它。在这台设备上修好后，一分钟左右自动变回可用。");
    await capture(page, "stuck");

    await open("studio");
    await expect(claude).toContainText("就绪");
    studio.tell("node.harnesses", { harnesses: [{ Harness: "cc", Status: "stuck" }] });
    await expect(claude).toContainText("启动没反应");

    await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }, { harness: "fake" }], is_default: true } });
    const sent = await (await request.post("/api/v1/chat/send", { data: { prompt: "看一下日志" } })).json();
    expect(sent.harness).toBe("fake");
    await page.goto("/c/" + sent.thread_id);
    await expect(page.locator("main").getByText("看一下日志").locator("visible=true").first()).toBeVisible();

    await open("studio");
    await expect(claude).toContainText("启动没反应");
    studio.tell("node.harnesses", { harnesses: [{ Harness: "cc", Status: "ready" }] });
    await expect(claude).toContainText("就绪");
    studio.leave();
  });
}
