import { test, expect, capture } from "./fixture.js";
import { count, enter, mine, openBar, settled } from "./home.js";

// 拿不准的时候问他选哪个做法。「等你」、首页的线上、对话页三处都能选，选了一处，另外两处都收起，那条对话接着做。
const QUESTION = "导出功能差一半，先发哪一版？";
const WAYS = [
  { name: "等做全", result: "晚三天，一次发完" },
  { name: "先发一版", result: "今天能用，大文件要等下周" },
  { name: "不发了", result: "撤掉已经写好的入口" },
];
const asksHim = (text, question = QUESTION) => `${text} [FAKE:TOOL:alex_ask_owner:${JSON.stringify({ question, options: WAYS, recommended: "先发一版" })}]`;
const row = (page) => page.locator("[data-owner-card] [data-choice]");
const card = (page) => page.locator("section[data-choice]");
const over = (page) => page.locator("p[data-choice]");
const way = (box, name) => box.getByRole("button", { name: new RegExp("^" + name) });
const narrow = (page) => page.evaluate(() => document.documentElement.scrollWidth - innerWidth);
/** 替身把听到的原样说出来，线上只露结论，全文另取。 */
async function heard(request) {
  let text = "";
  await expect.poll(async () => {
    const last = (await (await request.get("/api/v1/timeline?limit=20")).json()).rows.filter((r) => r.kind === "answer").at(-1);
    return (text = (await (await request.get(`/api/v1/timeline/${encodeURIComponent(last.id)}`)).json()).text);
  }).toContain("他点的是");
  return text;
}
const post = (request, path, data) => request.post("/api/v1/" + path, { data });

async function ask(page, text = "把导出功能发出去", question) {
  await page.goto("/");
  await page.locator("main textarea:visible").fill(asksHim(text, question));
  await page.keyboard.press(page.viewportSize().width < 768 ? "ControlOrMeta+Enter" : "Enter");
  await settled(page);
  await expect(card(page)).toBeVisible();
  // 手机上还在写字的时候，「等你」那一条和底栏都收着。
  await page.evaluate(() => document.activeElement.blur());
}

for (const [width, theme] of [[1440, "light"], [1066, "dark"], [390, "light"], [390, "dark"]])
  test.describe(`域名入口 ${width} ${theme}`, () => {
    test.use({ entry: "domain", viewport: { width, height: 900 }, colorScheme: theme, hasTouch: width < 768, isMobile: width < 768 });

    test("问他的在线上和「等你」里都写全，选一个就接着做，两处都收起，刷新后还写着怎么定的", async ({ page, request }) => {
      await ask(page);
      await expect(card(page)).toContainText(QUESTION);
      for (const { name, result } of WAYS) await expect(way(card(page), name)).toContainText(result);
      await expect(card(page).locator(".hm-tag"), "只标他推荐的那个").toHaveCount(1);
      await expect(way(card(page), "先发一版").locator(".hm-tag")).toHaveText("推荐");
      await expect(count(page, "owner")).toContainText("1");
      await capture(page, "line");

      await openBar(page);
      await expect(row(page)).toContainText(QUESTION);
      await expect(row(page), "不是要他批准").not.toContainText("批准");
      await capture(page, "waits");
      await way(row(page), "先发一版").click();
      await expect(row(page).or(page.locator("[data-owner-card] [role=status]")).first()).toContainText(/选了「先发一版」|照「先发一版」/);
      await capture(page, "picked");
      await expect(count(page, "owner")).toHaveCount(0);
      if (width < 768) await page.keyboard.press("Escape");

      await expect(card(page)).toHaveCount(0);
      await expect(over(page)).toContainText("选了「先发一版」");
      await expect(mine(page, "选了「先发一版」"), "线上是他说的一句").toBeVisible();
      expect(await heard(request), "模型听到选的是哪个、会怎样").toContain("他点的是「先发一版」，后果是：今天能用，大文件要等下周");
      expect(await narrow(page)).toBeLessThanOrEqual(0);
      await page.reload();
      await expect(over(page)).toContainText("选了「先发一版」");
      await expect(card(page)).toHaveCount(0);
      await capture(page, "after");
    });

    test("对话页里也能选，问的和怎么定的排在那一轮后面；直接说一句，问题自己收起", async ({ page }) => {
      await ask(page);
      await enter(page, "把导出功能发出去");
      await expect(page).toHaveURL(/\/c\/thr_/);
      await expect(card(page)).toHaveCount(1);
      await capture(page, "talk");
      await way(card(page), "等做全").click();
      await expect(over(page)).toContainText("选了「等做全」");
      const said = page.locator("[data-user-message]").filter({ hasText: "选了「等做全」" });
      await expect(said).toBeVisible();
      await expect.poll(async () => (await over(page).boundingBox()).y < (await said.boundingBox()).y, { message: "先是怎么定的，再是那一句" }).toBe(true);
      await expect(page.locator("[data-answer], [data-line]").filter({ hasText: "他点的是「等做全」，后果是：晚三天，一次发完" }).last()).toBeVisible();

      await page.locator("main textarea:visible").fill(asksHim("再看看别的", "要不要连导入一起做？"));
      await page.keyboard.press(width < 768 ? "ControlOrMeta+Enter" : "Enter");
      await expect(card(page)).toContainText("要不要连导入一起做？");
      await page.locator("main textarea:visible").fill("导入先不做，把文档补上");
      await page.keyboard.press(width < 768 ? "ControlOrMeta+Enter" : "Enter");
      await expect(card(page)).toHaveCount(0);
      await expect(over(page).last()).toContainText("你在对话里答了");
      await expect(over(page)).toHaveCount(2);
      await capture(page, "typed");
      expect(await narrow(page)).toBeLessThanOrEqual(0);
    });
  });

test.describe("本机入口", () => {
  test("先放着就收起，不送任何话；一条对话里换了问题，只剩后一个能选", async ({ page, request }) => {
    await ask(page);
    await way(card(page), "先放着").click();
    await expect(over(page)).toContainText("你先放着了");
    await expect(count(page, "owner")).toHaveCount(0);
    const { rows } = await (await request.get("/api/v1/timeline?limit=20")).json();
    expect(rows.filter((r) => r.kind === "said")).toHaveLength(1);
  });

  test("在别处先选了，这里再点说清已经选的是哪个，不会送两遍", async ({ page, request }) => {
    await ask(page);
    const { owner } = await (await request.get("/api/v1/progress")).json();
    const choice = owner.find((it) => it.choice).choice;
    // 这一页还没读到别处的结果时点下去。
    await page.route(/\/api\/v1\/(timeline|progress|events)/, (r) => r.abort());
    expect((await post(request, `choices/${choice.id}/pick`, { option: 0 })).ok()).toBe(true);
    await way(card(page), "先发一版").click();
    await expect(page.getByRole("alert").filter({ hasText: "已经选过了：选了「等做全」" })).toBeVisible();
    await page.unroute(/\/api\/v1\/(timeline|progress|events)/);
    await page.reload();
    await expect(over(page)).toContainText("选了「等做全」");
    await expect(page.locator("[data-mine]").filter({ hasText: "选了「" })).toHaveCount(1);
  });

  test("进度页也列着，能选；放了一夜、Alex 重启过，问题还在", async ({ page, site, request }) => {
    await ask(page);
    await site.restart();
    await page.goto("/progress?show=owner");
    const it = page.locator("[data-progress-card][data-choice]");
    await expect(it).toContainText(QUESTION);
    await expect(it).toContainText("今天能用，大文件要等下周");
    await capture(page, "progress");
    await it.getByRole("button", { name: "不发了" }).click();
    await expect(page.getByRole("status").filter({ hasText: "照「不发了」接着做" })).toBeVisible();
    await expect(it).toHaveCount(0, { timeout: 10_000 });
    await page.goto("/");
    await expect(over(page)).toContainText("选了「不发了」");
    expect(await heard(request)).toContain("他点的是「不发了」，后果是：撤掉已经写好的入口");
  });
});
