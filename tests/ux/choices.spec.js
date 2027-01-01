import { checkCardWidth } from "./card-width.js";
import { test, expect, capture } from "./fixture.js";
import { count, enter, mine, openBar, panel, settled, shutBar, unfoldHere } from "./home.js";
import { choose, inGroup, nextStep, openedItem } from "./items.js";

// 拿不准的时候问他选哪个做法。「等你」、首页的线上、对话页三处都能选，选了一处，另外两处都收起，那条对话接着做。
const QUESTION = "导出功能差一半，先发哪一版？";
const WAYS = [
  { name: "等做全", result: "晚三天，一次发完" },
  { name: "先发一版", result: "今天能用，大文件要等下周" },
  { name: "不发了", result: "撤掉已经写好的入口" },
];
const asksHim = (text, question = QUESTION, options = WAYS) => `${text} [FAKE:TOOL:alex_ask_owner:${JSON.stringify({ question, options, recommended: options[1].name })}]`;
const row = (page) => page.locator("[data-next] [data-choice]");
const card = (page) => page.locator("section[data-choice]");
const over = (page) => page.locator("p[data-choice]");
const way = (box, name) => box.getByRole("button", { name: new RegExp("^" + name) });
const narrow = (page) => page.evaluate(() => document.documentElement.scrollWidth - innerWidth);
/** 框只有卡片外面那一层，暗色靠底色和页面分开；选项靠底色和卡片分开。 */
async function oneFrame(page) {
  const look = await card(page).locator("[data-slot=card]").evaluate((el) => {
    const css = (n) => getComputedStyle(n), clear = "rgba(0, 0, 0, 0)", own = css(el).backgroundColor;
    const framed = (n) => css(n).boxShadow !== "none" || (parseFloat(css(n).borderLeftWidth) > 0 && css(n).borderLeftColor !== clear);
    let ground = el.parentElement;
    while (ground.parentElement && css(ground).backgroundColor === clear) ground = ground.parentElement;
    return {
      own: framed(el) || ![clear, css(ground).backgroundColor].includes(own),
      inside: [...el.querySelectorAll("*")].filter(framed).map((n) => n.className),
      flat: [...el.querySelectorAll(".hm-way")].filter((n) => [clear, own].includes(css(n).backgroundColor)).length,
    };
  });
  expect(look).toEqual({ own: true, inside: [], flat: 0 });
}
/** 用键盘走过每个选项和「先放着」，走到哪个都有一圈看得见的线。 */
async function focusShows(page) {
  const all = card(page).getByRole("button");
  await expect(way(card(page), WAYS[0].name)).not.toHaveAttribute("aria-disabled");
  await all.first().focus();
  for (let i = 0; i < 4; i++) {
    if (i) await page.keyboard.press("Tab");
    else { await page.keyboard.press("Tab"); await page.keyboard.press("Shift+Tab"); }
    await expect(all.nth(i)).toBeFocused();
    // 圈画成外面 3px 的一圈影，不是全透明的。
    await expect.poll(() => all.nth(i).evaluate((el) => getComputedStyle(el).boxShadow.split(/,(?![^(]*\))/).some((s) => /0px 0px 0px 3px/.test(s) && !/rgba\([^)]*, 0\)/.test(s)))).toBe(true);
    if (i === 1) await capture(page, "focus");
  }
  await page.evaluate(() => document.activeElement.blur());
}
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
const waiting = async (request) => (await (await request.get("/api/v1/progress")).json()).owner;
/** 不打开页面问他一句，等到问题出来。 */
async function asked(request, text, ...rest) {
  const { thread_id } = await (await post(request, "chat/send", { prompt: asksHim(text, ...rest), harness: "fake" })).json();
  await expect.poll(async () => (await waiting(request)).some((it) => it.thread_id === thread_id && it.choice)).toBe(true);
  return thread_id;
}

async function ask(page, text = "把导出功能发出去", question) {
  await page.goto("/");
  await page.locator("main .composer-editor [role=textbox]:visible").fill(asksHim(text, question));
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
      await expect(card(page).getByText("推荐", { exact: true }), "只标他推荐的那个").toHaveCount(1);
      await expect(way(card(page), "先发一版").getByText("推荐", { exact: true })).toBeVisible();
      await expect(count(page, "needs")).toContainText("1");
      await checkCardWidth(card(page), "line");
      await oneFrame(page);
      await capture(page, "line");
      await focusShows(page);

      await openBar(page);
      await unfoldHere(page);
      await expect(row(page)).toContainText(QUESTION);
      for (const { name, result } of WAYS) await expect(row(page).getByRole("radio", { name: new RegExp("^" + name) })).toHaveAccessibleName(new RegExp(result));
      await expect(row(page).getByText("推荐", { exact: true }), "只标他推荐的那个").toHaveCount(1);
      await expect(row(page), "不是要他批准").not.toContainText("批准");
      await capture(page, "waits");
      await choose(row(page), "先发一版");
      await expect(row(page).or(panel(page).getByRole("status")).first()).toContainText(/选了「先发一版」|照「先发一版」/);
      await capture(page, "picked");
      await expect(count(page, "needs")).toHaveCount(0);
      await shutBar(page);

      await expect(card(page)).toHaveCount(0);
      await expect(over(page)).toContainText("已选择");
      await expect(mine(page, "选了「先发一版」"), "线上是他说的一句").toBeVisible();
      expect(await heard(request), "模型听到选的是哪个、会怎样").toContain("他点的是「先发一版」，后果是：今天能用，大文件要等下周");
      expect(await narrow(page)).toBeLessThanOrEqual(0);
      await page.reload();
      await expect(over(page)).toContainText("已选择");
      await expect(card(page)).toHaveCount(0);
      await capture(page, "after");
    });

    test("对话页里也能选，问的和怎么定的排在那一轮后面；直接说一句，问题自己收起", async ({ page }) => {
      await ask(page);
      await enter(page, "把导出功能发出去");
      await expect(page).toHaveURL(/\/c\/thr_/);
      await expect(card(page)).toHaveCount(1);
      await checkCardWidth(card(page), "talk");
      await oneFrame(page);
      await capture(page, "talk");
      await way(card(page), "等做全").click();
      await expect(over(page)).toContainText("已选择");
      const said = page.locator("[data-user-message]").filter({ hasText: "选了「等做全」" });
      await expect(said).toBeVisible();
      await expect.poll(async () => (await over(page).boundingBox()).y < (await said.boundingBox()).y, { message: "先是怎么定的，再是那一句" }).toBe(true);
      await expect(page.locator("[data-answer], [data-line]").filter({ hasText: "他点的是「等做全」，后果是：晚三天，一次发完" }).last()).toBeVisible();

      await page.locator("main .composer-editor [role=textbox]:visible").fill(asksHim("再看看别的", "要不要连导入一起做？"));
      await page.keyboard.press(width < 768 ? "ControlOrMeta+Enter" : "Enter");
      await expect(card(page)).toContainText("要不要连导入一起做？");
      await page.locator("main .composer-editor [role=textbox]:visible").fill("导入先不做，把文档补上");
      await page.keyboard.press(width < 768 ? "ControlOrMeta+Enter" : "Enter");
      await expect(card(page)).toHaveCount(0);
      await expect(over(page).last()).toContainText("你在对话里答了");
      await expect(over(page)).toHaveCount(2);
      await capture(page, "typed");
      expect(await narrow(page)).toBeLessThanOrEqual(0);
    });
  });

test.describe("本机入口", () => {
  for (const [where, box] of [["线上", card], ["「等你」", row]])
    test(`在${where}先放着就收起，不送任何话`, async ({ page, request }) => {
      await ask(page);
      await openBar(page);
      await way(box(page), "先放着").click();
      await expect(over(page)).toContainText("你先放着了");
      await expect(row(page)).toHaveCount(0);
      await expect(count(page, "needs")).toHaveCount(0);
      const { rows } = await (await request.get("/api/v1/timeline?limit=20")).json();
      expect(rows.filter((r) => r.kind === "said")).toHaveLength(1);
    });

  test("卡滑进来停稳了，刚能按就按下去，这一下要算数", async ({ page, request }) => {
    await page.goto("/");
    await asked(request, "把导出功能发出去");
    const last = way(card(page), "先放着");
    await expect(last).not.toHaveAttribute("aria-disabled");
    // 刚到的答复连同卡片是滑进来的。先停在滑的第一步，等它量过位置，再放它滑完，一能按就按。
    // 滑完要是没人再量，按下去才发现位置变了，就会错当成清单刚变过。
    await page.addStyleTag({ content: "@keyframes slides-in { from { transform: translateY(4px) } }" });
    await card(page).evaluate(async (el) => {
      const msg = el.closest(".companion-msg");
      msg.style.animation = "slides-in 180ms paused";
      await new Promise((then) => requestAnimationFrame(() => requestAnimationFrame(then)));
      msg.closest(".companion-stream-scroll").dispatchEvent(new Event("scroll"));
    });
    await expect(last).toHaveAttribute("aria-disabled", "true");
    await last.evaluate((button) => {
      new MutationObserver((_, seen) => {
        if (button.hasAttribute("aria-disabled")) return;
        seen.disconnect();
        button.click();
      }).observe(button, { attributes: true });
      button.closest(".companion-msg").style.animationPlayState = "running";
    });
    await expect(over(page)).toContainText("你先放着了");
  });

  test("一条对话里换了问题，只剩后一个能选", async ({ page, request }) => {
    const thread_id = await asked(request, "把导出功能发出去");
    await post(request, "chat/send", { thread_id, prompt: asksHim("再看看别的", "要不要连导入一起做？"), harness: "fake" });
    await expect.poll(async () => (await waiting(request)).map((it) => it.choice?.question)).toEqual(["要不要连导入一起做？"]);
    await page.goto("/c/" + thread_id);
    await expect(card(page)).toHaveCount(1);
    await expect(card(page)).toContainText("要不要连导入一起做？");
    await expect(over(page)).toHaveCount(1);
    await expect(over(page)).toContainText(QUESTION);
  });

  test("正要按的时候线带着卡走了，这一下不算，不会替他选了旁边那个", async ({ page, request }) => {
    const thread_id = await asked(request, "把导出功能发出去");
    await page.goto("/");
    const it = way(card(page), "先发一版");
    await expect(it).not.toHaveAttribute("aria-disabled");
    await settled(page);
    // 卡片一挪动，就在那一帧里在原来的位置按下去：那里现在是别的按钮，或者什么都不是。再按一下别的做法。
    const at = await it.boundingBox();
    await post(request, "chat/send", { prompt: "顺便看看天气 [FAKE:SAY:晴，二十度]", harness: "fake" });
    await page.waitForFunction(({ x, y, middle }) => {
      const ways = document.querySelectorAll("section[data-choice] button.hm-way");
      if (Math.abs(ways[1].getBoundingClientRect().top - y) <= 20) return false;
      document.elementFromPoint(x + 60, middle)?.closest("button")?.click();
      ways[2].click();
      return true;
    }, { x: at.x, y: at.y, middle: at.y + at.height / 2 }, { polling: "raf" });
    const early = card(page).locator("[data-early]");
    await expect(early).toHaveText("清单刚变过，这一下没算，请再按一次");
    expect((await waiting(request)).filter((o) => o.choice).map((o) => o.thread_id), "还没选").toEqual([thread_id]);
    await expect(it).not.toHaveAttribute("aria-disabled");
    // 提示自己不能把卡再推一下，不然读完提示正要按，又不算了。
    const spots = () => card(page).evaluate((el) => [el, ...el.querySelectorAll("button")].map((x) => x.getBoundingClientRect()).map((at) => [at.x, at.width, at.height].map(Math.round)));
    const told = await spots();
    const words = await card(page).getByRole("button", { name: "先放着" }).evaluate((el) => { const r = document.createRange(); r.selectNodeContents(el); return Math.round(r.getBoundingClientRect().x); });
    expect(words, "「先放着」的字和上面几个左边对齐").toBe(told[1][0]);
    await expect(early).toHaveCount(0);
    expect(await spots(), "提示不占地方").toEqual(told);
    await expect(it).not.toHaveAttribute("aria-disabled");
    await it.click();
    await expect(over(page)).toContainText("已选择");
  });

  test("事项里问的，那件事的页上就能选", async ({ page, request }) => {
    const { mission } = await (await post(request, "missions", { title: "做完导出", goal: "做完导出" })).json();
    await post(request, `missions/${mission.ID}/instruct`, { request_id: "r1", instruction: asksHim("推进导出") });
    await expect.poll(async () => (await waiting(request)).some((it) => it.choice)).toBe(true);
    await page.goto("/missions/" + mission.ID);
    const it = page.locator("[data-progress-card][data-choice]");
    await expect(it).toContainText(QUESTION);
    await expect(openedItem(page)).toHaveAttribute("data-state", "you");
    await expect(nextStep(page).getByRole("button", { name: "等条件再开始" })).toHaveCount(0);
    await choose(it, "等做全");
    await expect(page.getByRole("status").filter({ hasText: "照「等做全」接着做" }).first()).toBeVisible();
    await expect.poll(async () => (await waiting(request)).some((it) => it.choice)).toBe(false);
  });

  test("在别处先选了，这里再点说清已经选的是哪个，不会送两遍", async ({ page, request }) => {
    await ask(page);
    const { owner } = await (await request.get("/api/v1/progress")).json();
    const choice = owner.find((it) => it.choice).choice;
    // 这一页还没读到别处的结果时点下去。
    await page.route(/\/api\/v1\/(timeline|progress|events)/, (r) => r.abort());
    expect((await post(request, `choices/${choice.id}/pick`, { option: 0 })).ok()).toBe(true);
    // 写着连不上的那一条会把卡往下推，刚挪动过的那一下不算，再按一次。
    await expect(async () => {
      await way(card(page), "先发一版").click();
      await expect(page.getByRole("alert").filter({ hasText: "已经选过了：选了「等做全」" })).toBeVisible({ timeout: 1000 });
    }).toPass();
    await page.unroute(/\/api\/v1\/(timeline|progress|events)/);
    await page.reload();
    await expect(over(page)).toContainText("已选择");
    await expect(page.locator("[data-mine]").filter({ hasText: "选了「" })).toHaveCount(1);
  });

  test("事项页也列着，能选；放了一夜、Alex 重启过，问题还在", async ({ page, site, request }) => {
    await ask(page);
    await site.restart();
    await page.goto("/progress?show=owner");
    const it = page.locator("[data-progress-card][data-choice]");
    await expect(it).toContainText(QUESTION);
    await expect(it).toContainText("今天能用，大文件要等下周");
    await capture(page, "progress");
    await choose(it, "不发了");
    await expect(page.getByText("照「不发了」接着做").first()).toBeVisible();
    await expect(it.getByRole("radio")).toHaveCount(0, { timeout: 10_000 });
    await page.goto("/");
    await expect(mine(page, "选了「不发了」")).toBeVisible();
    expect(await heard(request)).toContain("他点的是「不发了」，后果是：撤掉已经写好的入口");
  });
});

test.describe("手机上写得长一点", () => {
  test.use({ entry: "domain", viewport: { width: 390, height: 900 }, hasTouch: true, isMobile: true });

  test("事项页选项上的名字写得全，收起后的那一行不伸出屏幕", async ({ page, request }) => {
    const question = "依赖升级会动到登录和支付两个地方，要今天一起升，还是先升登录，支付等到下周？";
    const name = "先发能用的一半";
    // 后果从很短到换行，名字都不能被挤掉。
    for (const result of ["今天能用", "今天能用，大文件要等到下周三", "今天能用，大文件要等到下周三才能导", "今天能用，大文件要等到下周三才能导，说明里写清楚"])
      await asked(request, result, question, [{ name, result }, WAYS[0]]);
    await page.goto("/progress?show=owner");
    await expect(inGroup(page, "you")).toHaveCount(4);
    const ids = await inGroup(page, "you").evaluateAll((all) => all.map((el) => el.dataset.item));
    const it = page.locator("[data-progress-card][data-choice]"), way = it.locator("[data-slot=questionnaire-choice]").filter({ hasText: name });
    for (const id of ids) {
      await page.goto("/missions/" + id);
      await expect(way).toHaveCount(1);
      expect((await way.boundingBox()).height, "够大").toBeGreaterThanOrEqual(40);
      expect(await way.evaluate((el) => [...el.querySelectorAll("*")].every((x) => x.scrollWidth <= x.clientWidth + 1 || getComputedStyle(x).display === "inline")), "名字没被剪掉").toBe(true);
    }
    await capture(page, "names");
    await choose(it, name);
    await page.goto("/missions");
    await expect(inGroup(page, "you")).toHaveCount(3, { timeout: 10_000 });
    await page.goto("/");
    await expect(over(page)).toContainText("已选择");
    await expect(mine(page, "选了「" + name + "」")).toBeVisible();
    await capture(page, "over");
    for (const part of [over(page), over(page).locator("b")]) {
      const at = await part.boundingBox();
      expect(at.x + at.width, "在屏幕里").toBeLessThanOrEqual(390);
    }
    const mark = await over(page).locator("svg").boundingBox(), text = await over(page).locator(".ell").boundingBox();
    expect(mark.y + mark.height / 2, "标记和问题在同一行").toBeGreaterThan(text.y);
    expect(await narrow(page)).toBeLessThanOrEqual(0);
  });
});

test.describe("选择回执", () => {
  test.use({ entry: "domain" });
  test("收起的问题只保留纯文字，选项只在本人的气泡里写一次", async ({ page }) => {
    await ask(page, "核对导出", "先发 [导出](https://example.invalid) 的 `CSV` 版吗？");
    const pick = way(card(page), "先发一版");
    await expect(pick).not.toHaveAttribute("aria-disabled");
    await pick.click();
    await expect(page.locator("[data-user-message]").filter({ hasText: "选了「先发一版」" })).toHaveCount(1);
    await expect(over(page).locator(".ell")).toHaveText("先发 导出 的 CSV 版吗？", { timeout: 2000 });
    await expect(over(page)).not.toContainText("选了「");
  });
});
