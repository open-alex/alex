import { test, expect, visit, capture, openSearch } from "./fixture.js";
import { within } from "./home.js";

const pageURL = "/health?view=day", oldURL = "/telemetry?section=daily";
const endpoint = "/api/v1/settings/daily";
const entry = "每日反馈";
const switcher = (page) => page.getByRole("switch", { name: entry });

async function requestRecord(request, prompt, thread_id) {
  const sent = await request.post("/api/v1/chat/send", { data: { prompt, thread_id, harness: "fake" } });
  expect(sent.ok(), await sent.text()).toBeTruthy();
  const { thread_id: id } = await sent.json();
  await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("completed");
  return id;
}

for (const width of [390, 1440]) test.describe("域名 " + width, () => {
  test.use({ entry: "domain", viewport: {width, height: 880} });
  test("从运行页开启每日反馈，核对话题和搁置事项，回到原话，重启后关闭", async ({ page, request, site, hubHome }) => {
    test.setTimeout(45000);
    const root = await requestRecord(request, "核对四月流水");
    await requestRecord(request, "再核对退款", root);
    const other = await requestRecord(request, "对账单的付款记录");
    expect((await request.put("/api/v1/threads/" + other + "/topic", { data: { with: root } })).ok()).toBeTruthy();
    const goal = await request.post("/api/v1/missions", {data: { title: "整理归档目录", goal: "整理归档目录" }});
    const {mission} = await goal.json();
    within(hubHome, (db) => {
      const old = new Date(Date.now() - 17 * 86400000).toISOString();
      db.prepare("UPDATE missions SET updated_at=?,created_at=? WHERE id=?").run(old,old,mission.ID);
    });
    await page.goto("/c");
    await visit(page, "运行");
    await page.getByRole("tab", { name: entry, exact: true }).click();
    await expect(page).toHaveURL(pageURL);
    await expect(switcher(page)).toBeEnabled();
    await expect(switcher(page)).not.toBeChecked();
    await expect(page.locator("[data-daily-report]")).toHaveCount(0);
    await capture(page, "daily-off-" + width);
    await switcher(page).click();
    await expect(switcher(page)).toBeChecked();
    const report=page.locator("[data-daily-report]");
    await expect(report.locator("[data-daily-recent] [data-daily-topic]")).toHaveCount(1);
    await expect(report.locator("[data-daily-repeat]")).toContainText("3 次");
    await expect(report.getByRole("link",{name:"整理归档目录"})).toHaveAttribute("href","/missions/"+mission.ID);
    await expect(report.locator("[data-daily-repeat]")).toContainText("核对四月流水");
    expect(await page.locator("main").evaluate(el=>el.scrollWidth-el.clientWidth)).toBeLessThanOrEqual(1);
    await capture(page, "daily-on-" + width);
    await report.locator("[data-daily-repeat]").getByRole("button", { name: /^展开 / }).click();
    const links=report.locator("[data-daily-repeat] a[href*='?reply=']");
    await expect(links).toHaveCount(3);
    await capture(page, "daily-records-" + width);
    await links.first().click();
    await expect(page).toHaveURL(/\/c\/[^?]+\?reply=.+/);
    await expect(page.locator("[data-user-message]").first()).toBeVisible();
    await site.restart();
    await page.goto("/health");
    await page.getByRole("tab",{name:entry,exact:true}).click();
    await expect(page).toHaveURL(pageURL);
    await expect(switcher(page)).toBeChecked();
    await expect(report).toContainText("整理归档目录");
    await page.goto("/c");
    await (await openSearch(page)).fill(entry);
    await page.locator("[cmdk-item]").filter({hasText:entry}).click();
    await expect(page).toHaveURL(pageURL);
    await expect(switcher(page)).toBeChecked();
    await switcher(page).click();
    await expect(switcher(page)).toBeEnabled();
    await expect(switcher(page)).not.toBeChecked();
    await expect(report).toHaveCount(0);
    await page.reload();
    await expect(switcher(page)).toBeEnabled();
    await expect(switcher(page)).not.toBeChecked();
    expect(await (await request.get(endpoint)).json()).toEqual({enabled:false});
  });
});

test.describe("只读访客",()=>{
  test.use({entry:"domain"});
  test("未以本人身份访问时，设置、用量、快捷搜索和深链接均无每日反馈",async({page})=>{
    let reads=0;
    await page.route("**/api/v1/web/access",route=>route.fulfill({json:{remote:true,can_write:false}}));
    page.on("request",req=>{if(new URL(req.url()).pathname===endpoint) reads++});
    for(const path of ["/settings","/health","/telemetry",pageURL,oldURL]){
      await page.goto(path);
      await expect(page.locator("[data-remote-access]")).toContainText("远端只读");
      await expect(page.getByRole("link",{name:entry})).toHaveCount(0);
      await expect(page.getByRole("tab",{name:entry})).toHaveCount(0);
      await expect(switcher(page)).toHaveCount(0);
    }
    await (await openSearch(page)).fill(entry);
    await expect(page.locator("[cmdk-item]").filter({hasText:entry})).toHaveCount(0);
    expect(reads).toBe(0);
  });
});

test.describe("本人登录状态", () => {
  test.use({ entry: "domain" });
  test("关闭时一起清掉另一标签页的反馈，登录失效后也不再显示", async ({ page, request }) => {
    await requestRecord(request, "核对本月值班记录");
    await page.goto(oldURL); // 收藏过的旧地址还打得开
    await expect(page).toHaveURL(pageURL);
    await switcher(page).click();
    await expect(page.locator("[data-daily-report]")).toContainText("核对本月值班记录");
    const other = await page.context().newPage();
    try {
      await other.goto(pageURL);
      await expect(other.locator("[data-daily-report]")).toContainText("核对本月值班记录");
      await switcher(page).click();
      await expect(switcher(other)).not.toBeChecked();
      await expect(other.locator("[data-daily-report]")).toHaveCount(0);
      await switcher(other).click();
      await expect(other.locator("[data-daily-report]")).toContainText("核对本月值班记录");
      await other.context().clearCookies();
      await other.getByRole("button", { name: "刷新", exact: true }).click();
      await expect(other.locator("[data-remote-access]")).toContainText("登录已过期");
      await expect(other.locator("[data-daily-report]")).toHaveCount(0);
      await expect(other.getByRole("link", { name: entry,exact:true })).toHaveCount(0);
      await expect(other.getByRole("tab", { name: entry,exact:true })).toHaveCount(0);
      await expect(switcher(other)).toHaveCount(0);
    } finally {
      await other.close();
    }
  });
});
