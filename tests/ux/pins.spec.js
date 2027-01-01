import { useEnglish } from "./english.js";
import { DatabaseSync } from "node:sqlite";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";
import { showAll, act, arrange, frames, openTree, seek, still, tools, only } from "./sidebar.js";

// 置顶只挪位置：存在 Alex 那里，换一台设备也在；归在哪个项目、什么时候说过的话都不变。两个月、三百条对话，从域名进。
test.use({ entry: "domain", volume: true });

const pins = (page) => page.getByRole("group", { name: "置顶", exact: true });
const row = (page, i) => page.locator(`#hm-threads [data-thread="thr_volume_${i}"]`);
const pinned = (page) => pins(page).locator("[data-thread]").evaluateAll((all) => all.map((el) => el.dataset.thread.replace("thr_volume_", "")));
const total = (page) => page.locator("[data-thread-total]");
const kept = (home, i) => {
  const db = new DatabaseSync(join(home, "alex.db"), { readOnly: true });
  try {
    return db.prepare("SELECT title,status,updated_at,topic_id,mission_id,archived_at FROM threads WHERE id=?").get("thr_volume_" + i);
  } finally { db.close(); }
};

for (const theme of ["light", "dark"])
  test.describe(theme, () => {
    test.use({ colorScheme: theme });

    test("悬停出图钉，点了到最上面，再点回原处；两个月前那条换一台设备也在", async ({ page, browser, storageState, hubHome }) => {
      await page.goto("/");
      await showAll(page);
      await expect(total(page)).toHaveText("300");
      await expect(pins(page), "没有置顶的就没有这一区").toHaveCount(0);
      const was = kept(hubHome, 299), { title } = was;

      const pin = row(page, 2).getByRole("button", { name: /^置顶「/ });
      await expect(pin, "平时不占地方").toBeHidden();
      await row(page, 2).hover();
      await expect(pin).toBeVisible();
      await still(page);
      await capture(page, "hover");
      await pin.click();
      await expect.poll(() => pinned(page)).toEqual(["2"]);
      await expect(row(page, 2), "原来那一组里不再有它").toHaveCount(1);

      // 第一页取不到的那条，搜出来再置顶。
      await seek(page, title);
      await row(page, 299).hover();
      await row(page, 299).getByRole("button", { name: `置顶「${title}」` }).click();
      await expect.poll(() => pinned(page)).toEqual(["299"]);
      await seek(page, "");
      await expect.poll(() => pinned(page), "先置顶的在前").toEqual(["2", "299"]);
      await expect(total(page)).toHaveText("300");
      expect(kept(hubHome, 299), "别的都没变").toEqual(was);
      await page.mouse.move(700, 400);
      await still(page);
      await capture(page, "pinned");

      await page.reload();
      await showAll(page);
      await expect.poll(() => pinned(page)).toEqual(["2", "299"]);
      const phone = await (await browser.newContext({ baseURL: new URL(page.url()).origin, storageState, ignoreHTTPSErrors: true, colorScheme: theme, viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true })).newPage();
      await phone.goto("/");
      await openTree(phone);
      await showAll(phone);
      await expect.poll(() => pinned(phone)).toEqual(["2", "299"]);
      await still(phone);
      await capture(phone, "phone");

      // 手机上没有悬停，从那一行的选单里取消；开着的电脑自己跟上。
      await act(phone, row(phone, 299), "取消置顶");
      await expect.poll(() => pinned(phone)).toEqual(["2"]);
      await expect.poll(() => pinned(page)).toEqual(["2"]);
      await still(page); // 收走的那一条还在滑，这时悬停会落到旁边
      await row(page, 2).hover();
      await row(page, 2).getByRole("button", { name: /^取消置顶「/ }).click();
      await expect(pins(page)).toHaveCount(0);
      await expect(row(page, 2)).toBeVisible();
      expect(kept(hubHome, 299)).toEqual(was);
      await phone.context().close();
    });
  });

test("没存成就放回原处，并且说一声；键盘置顶后焦点跟着那一行走", async ({ page }) => {
  await page.goto("/");
  await showAll(page);
  await expect(row(page, 2)).toBeVisible();
  await page.route("**/threads/*/pin", (r) => r.fulfill({ status: 500, contentType: "text/plain", body: "磁盘满了" }));
  await row(page, 2).hover();
  await row(page, 2).getByRole("button", { name: /^置顶「/ }).click();
  await expect(page.locator(".toast")).toContainText("没有置顶成：磁盘满了");
  await expect(pins(page)).toHaveCount(0);
  await page.unroute("**/threads/*/pin");

  await row(page, 5).focus();
  await page.keyboard.press("Shift+F10");
  await page.getByRole("menuitem", { name: "置顶", exact: true }).press("Enter");
  await expect.poll(() => pinned(page)).toEqual(["5"]);
  await expect(row(page, 5)).toBeFocused();
  await page.keyboard.press("ArrowUp");
  await expect(row(page, 5), "上面没有别的行").toBeFocused();
});

test("置顶那一下是滑过去的，不是跳过去的", async ({ page }) => {
  await page.goto("/");
  await showAll(page);
  await expect(row(page, 5)).toBeVisible();
  await still(page);
  await row(page, 5).hover();
  await still(page);
  const went = await frames(page, "#hm-threads [data-thread='thr_volume_5']", "y", () => row(page, 5).getByRole("button", { name: /^置顶「/ }).click());
  expect(went.length, "中间有好几帧").toBeGreaterThan(3);
  expect(went, "一路往上").toEqual([...went].sort((a, b) => b - a));
});

test("按设备分组，归档再取回，置顶和筛选仍生效", async ({ page }) => {
  await page.goto("/c");
  await showAll(page);
  await act(page, row(page, 2), "置顶");
  await expect.poll(() => pinned(page)).toEqual(["2"]);
  await expect((await tools(page)).getByRole("button", { name: "在对话里找", exact: true })).toHaveCount(1);
  await arrange(page, "按设备");
  await expect.poll(() => pinned(page)).toEqual(["2"]);
  await only(page, "进行中");
  await expect(row(page, 2)).toHaveCount(0);
  await showAll(page);
  await act(page, row(page, 2), "归档");
  await expect(row(page, 2)).toHaveCount(0);
  await arrange(page, "已归档");
  await act(page, row(page, 2), "取回");
  await expect(row(page, 2)).toHaveCount(0);
  await page.getByRole("button", { name: "不再只看「已归档」" }).click();
  await expect.poll(() => pinned(page)).toEqual(["2"]);
  await page.reload();
  await showAll(page);
  await expect.poll(() => pinned(page)).toEqual(["2"]);
});

test("英文侧栏可置顶和取消", async ({ page, request }) => {
  await useEnglish(request);
  await page.goto("/");
  await page.getByRole("button", { name: "Filter and group", exact: true }).click();
  await page.getByRole("radiogroup", { name: "Filter by state" }).getByRole("radio", { name: /^All/ }).click();
  await row(page, 2).hover();
  await row(page, 2).getByRole("button", { name: /^Pin “/ }).click();
  const area = page.getByRole("group", { name: "Pinned", exact: true });
  await expect(area.locator("[data-thread]")).toHaveCount(1);
  await row(page, 2).hover();
  await capture(page, "pinned-en");
  await row(page, 2).getByRole("button", { name: /^Unpin “/ }).click();
  await expect(area).toHaveCount(0);
});
