import { test, expect, capture } from "./fixture.js";

// 一处画不出来，只坏那一处：说清楚、能刷新、能看到出错详情，别的地方照常用。
test.use({ entry: "domain" });

/** 那一份数据里夹了一条空的。自己开一页：坏的时候浏览器会记一条错，那正是要的。 */
async function withHole(page, path, hole) {
  const other = await page.context().newPage();
  const errors = [];
  other.on("pageerror", (e) => errors.push(e.message));
  await other.route((url) => url.pathname === path, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: hole(await response.json()) });
  });
  return { other, errors };
}

for (const width of [1440, 390]) {
  test(`总台画不出来时写清楚，别的页照常能去 ${width}`, async ({ page }) => {
    await page.goto("/");
    const { other, errors } = await withHole(page, "/api/v1/timeline", (was) => ({ ...was, rows: [null] }));
    await other.setViewportSize({ width, height: 900 });
    await other.goto("/");
    const said = other.getByRole("main").getByRole("alert").filter({ hasText: "这一页出错了，没显示出来" });
    await expect(said).toBeVisible();
    await capture(other, `broken-home-${width}`);
    expect(errors.length, "浏览器里也要留下这条错").toBeGreaterThan(0);
    await said.getByRole("button", { name: "出错详情" }).click();
    await expect(said.getByText(/TypeError/).first()).toBeVisible();

    await other.getByRole("button", { name: /^事项/ }).or(other.getByRole("link", { name: /^事项/ })).first().click();
    await expect(other).toHaveURL(/\/missions/);
    await expect(said).toHaveCount(0);
    await expect(other.getByRole("heading", { name: "事项", exact: true })).toBeAttached();

    await other.unroute(() => true);
    await other.unrouteAll();
    await other.goto("/");
    await expect(other.locator("main .composer-editor [role=textbox]:visible")).toBeVisible();
    await expect(said).toHaveCount(0);
  });
}

test("左栏画不出来时，正看着的页还在", async ({ page }) => {
  await page.goto("/");
  const { other } = await withHole(page, "/api/v1/threads", (was) => Array.isArray(was) ? [null] : { ...was, threads: [null] });
  await other.goto("/settings");
  await expect(other.getByRole("alert").filter({ hasText: "左侧栏出错了，没显示出来" })).toBeVisible();
  await expect(other.getByRole("main").getByRole("heading", { name: "设置", exact: true })).toBeAttached();
  await expect(other.getByRole("main").getByRole("alert")).toHaveCount(0);
  await capture(other, "broken-left");
  await other.unrouteAll();
  await other.getByRole("button", { name: "刷新", exact: true }).click();
  await expect(other.getByRole("button", { name: "回到总台" })).toBeVisible();
});
