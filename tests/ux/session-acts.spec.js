// 一条对话自己能做的：顶上只放归档、更多和资料，别的在「更多」里，和左栏那一行点开的是同一张。
import { test, captureTopicPage as capture } from "./topic-device.js";
import { expect, settledPanel } from "./fixture.js";
import { openTree, showAll, tree } from "./sidebar.js";

test.use({ here: false });
const names = (page) => page.getByRole("menu").last().locator(".mi b").allTextContents();
const row = (page, id) => tree(page).locator(`[data-thread="${id}"]`);
const away = async (request, id) => (await (await request.get("/api/v1/threads/" + id)).json()).archived ?? false;

for (const [entry, width] of [["local", 1440], ["domain", 1440], ["domain", 390]])
  test.describe(`${entry} ${width}`, () => {
    test.use({ entry, viewport: { width, height: 880 }, hasTouch: width < 768, isMobile: width < 768 });
    const phone = width < 768;

    test("在对话里就能归档，撤得回；归档了的写明白，当场取回", async ({ page, request, desk }) => {
      const title = "核对发票抬头", id = await desk.send(title, "三张都对，抬头没有写错的。");
      await page.goto("/c/" + id);
      const answer = page.locator("main").getByText("三张都对，抬头没有写错的。").first(), top = page.getByTitle("这条对话的更多操作"), toast = page.locator(".toast");
      await expect(answer).toBeVisible();
      const put = async (name) => {
        if (!phone) return page.getByRole("button", { name, exact: true }).first().click();
        await top.click();
        await page.getByRole("menuitem", { name, exact: true }).click();
      };
      await put("归档");
      await expect(page, "归档了就离开它").not.toHaveURL(new RegExp(id));
      await expect(toast).toContainText(`归档了《${title}》`);
      expect(await away(request, id)).toBe(true);
      await toast.getByRole("button", { name: "撤回" }).click();
      await expect(page, "撤回就回到它这里").toHaveURL(new RegExp(id));
      await expect(answer).toBeVisible();
      await expect.poll(() => away(request, id)).toBe(false);

      await put("归档");
      await expect(page).not.toHaveURL(new RegExp(id));
      await page.goto("/c/" + id);
      const note = page.locator("[data-archived]");
      await expect(note).toContainText("这条对话归档了");
      await capture(page, "archived");
      await note.getByRole("button", { name: "取回" }).click();
      await expect(note).toHaveCount(0);
      await expect.poll(() => away(request, id)).toBe(false);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);

      await put("归档");
      await expect(page).not.toHaveURL(new RegExp(id));
      await page.goto("/c/" + id);
      await expect(note).toBeVisible();
      await page.locator("main .composer-editor [role=textbox]:visible").fill("再核对一遍税号");
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      await expect(note, "接着说就回来了").toHaveCount(0);
      expect(await away(request, id)).toBe(false);
    });

    test("顶上只有几样，更多里和左栏点开的先后一样", async ({ page, desk }) => {
      const id = await desk.send("核对发票抬头", "三张都对。");
      await page.goto("/c/" + id);
      await expect(page.locator("main").getByText("三张都对。").first()).toBeVisible();
      if (!phone) {
        const bar = page.locator(".topbar");
        await expect(bar.locator(".hm-talk-tools button")).toHaveCount(3);
        await expect(bar.getByRole("button", { name: "终端", exact: true })).toBeVisible();
        await expect(bar.getByRole("button", { name: "资料", exact: true })).toBeVisible();
      }
      await page.getByTitle("这条对话的更多操作").click();
      await expect(page.getByRole("menuitem", { name: /^改名/ })).toBeVisible();
      if (phone) await expect(page.getByRole("menuitem", { name: "归档", exact: true }), "不用往下翻就看得到").toBeInViewport({ ratio: 1 });
      const here = await names(page);
      await capture(page, "menu");
      expect(here.slice(0, 4)).toEqual(["改名…", "置顶", "归到项目…", "归到哪件事…"]);
      expect(here.length, here.join()).toBeLessThanOrEqual(10);
      await page.getByRole("menuitem", { name: "置顶", exact: true }).click();
      await page.getByTitle("这条对话的更多操作").click();
      await expect(page.getByRole("menuitem", { name: "取消置顶", exact: true }), "顶上也知道它置顶了").toBeVisible();
      await page.keyboard.press("Escape");
      await openTree(page);
      await showAll(page);
      await settledPanel(tree(page));
      if (!phone) await row(page, id).hover();
      await row(page, id).locator("[data-ask]").click();
      const there = await names(page), both = (all, other) => all.map((it) => it.replace("取消置顶", "置顶")).filter((it) => other.map((x) => x.replace("取消置顶", "置顶")).includes(it));
      expect(both(there, here)).toEqual(both(here, there));
      expect(there).toContain("归档");
    });
  });

test("还在做的归不了，写明为什么，人留在原地", async ({ page, desk }) => {
  const id = await desk.send("核对发票抬头", "三张都对。");
  await page.route("**/api/v1/threads/" + id, (r) => (r.request().method() === "PATCH" ? r.fulfill({ status: 409, contentType: "text/plain", body: "这条对话还在做，做完或停下后再归档" }) : r.fallback()));
  await page.goto("/c/" + id);
  await page.getByRole("button", { name: "归档", exact: true }).first().click();
  await expect(page.locator(".toast")).toContainText("这条对话还在做，做完或停下后再归档");
  await expect(page).toHaveURL(new RegExp(id));
});
