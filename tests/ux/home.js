import { openFixtureDatabase } from "./fixture-db.js";
import { join } from "node:path";
import { expect } from "./fixture.js";

// 首页是一条线：他说的每一句、每一句的结果都在上面，在做的和等他的收在输入框上面那一行。

/** 线上他说的这一句，不写就是最后一句。 */
export const mine = (page, text) =>
  (text ? page.locator("[data-mine]").filter({ has: page.locator("[data-user-message]").filter({ hasText: text }) }) : page.locator("[data-mine]")).last();
/** 线上的结果：答完的、没做完的。 */
export const answers = (page, text) => (text ? page.locator("[data-answer]").filter({ hasText: text }) : page.locator("[data-answer]")).last();
/** 紧跟在这一句下面，写着它停下了、转去了哪儿的那一行。 */
export const halted = (page, text) => mine(page, text).locator("xpath=following-sibling::*[1]").locator("[data-halted]");
/** 引用、复制、改了重发那几样露出来：桌面指过去，手机点一下气泡。 */
export async function tools(page, row) {
  if (page.viewportSize().width >= 768) return row.hover();
  if (!(await row.getAttribute("data-shown"))) await row.locator(".companion-msg-user-bubble, .companion-msg-bubble").first().click({ position: { x: 12, y: 12 } });
  await expect(row).toHaveAttribute("data-shown", "true");
}
/** 露出来以后按其中一样。别的回答刚好写完，线带着这一行走了，鼠标底下就换了一行，那几样又收起来：再指一次。 */
export const reach = (page, row, tool) => expect(async () => {
  await tools(page, row);
  await tool.click({ timeout: 1500 });
}).toPass();
/** 复制回答的按钮，写完了才有。手机上点一下气泡才露出来，数它看写没写完时不用点。 */
export const copies = (page) => page.locator('[aria-label="复制回复内容"]');
/** 这一句归到的那条对话。 */
export const place = (page, text) => mine(page, text).locator("[data-goes-to] a");

/** 等这一句排到线上。还在交出去、刚送到的，都还没有归到哪儿。 */
export async function settled(page) {
  await expect(page.locator("[data-landed], [data-sending]")).toHaveCount(0, { timeout: 15_000 });
}
/** 排着还没送到的话，连同下面写着在等什么的那张卡。不写是哪句就是全部。 */
export const waits = (page, text = "") => page.locator(".companion-vrow").filter({ has: page.locator("[data-waiting]") }).filter({ has: page.locator("[data-user-message]").filter({ hasText: text }) });

// Only tests needing a full queue set a manual capacity. The actual automatic
// limit varies with the CPU and memory of the machine running the suite.
export async function fillLocalSlots(request) {
  const slots = ["一", "二", "三", "四"];
  const configured = await request.patch("/api/v1/nodes/local", { data: { turns: slots.length } });
  expect(configured.ok()).toBeTruthy();
  const busy = [];
  for (const n of slots) {
    const sent = await request.post("/api/v1/chat/send", { data: { prompt: "占位" + n + " [FAKE:SLOW]", harness: "fake" } });
    expect(sent.ok()).toBeTruthy();
    const result = await sent.json();
    expect(result.queued).toBe(false);
    busy.push(result.thread_id);
  }
  const status = await (await request.get("/api/v1/status")).json();
  expect(status.slot_status).toMatchObject({ slot_cap: slots.length, active: slots.length, queued: 0 });
  return busy;
}
/** 线上读得到那句，就已经算送到了。要看还不知道送到没有时写什么，先让线上也读不到；返回的放开它。 */
export async function lineShut(page) {
  let open;
  const shut = new Promise((done) => (open = done));
  await page.route(/\/api\/v1\/timeline\?/, async (r) => { await shut; await r.continue().catch(() => {}); });
  return open;
}
/** 从首页进这一句的那条对话。 */
export async function enter(page, text) {
  await settled(page);
  await place(page, text).click();
}
/** 这一句进了哪条对话。 */
export async function threadOf(page, text) {
  await settled(page);
  return new URL(await place(page, text).getAttribute("href"), "http://x").pathname.split("/").pop();
}

/** 手机上没在写的时候输入框收成一行，点一下才摊开，权限也才看得到。 */
export async function unfold(page) {
  if (page.viewportSize().width < 768) await page.locator("main .composer-editor [role=textbox]:visible").click();
}
/** 输入框边上的一个选项。桌面上各有一个按钮，手机上收在加号里。 */
export async function option(page, name) {
  const button = page.locator(".composer .chip").filter({ visible: true }).and(page.getByRole("button", { name: new RegExp("^" + name) }));
  const more = page.getByRole("button", { name: "附件、引用和其他选项" });
  // 数个数不会等。先等输入框边上的按钮画出来，再看是哪一种。
  await expect(button.or(more).first()).toBeVisible();
  if (await button.count()) return button.click();
  await more.click();
  await page.getByRole("menuitem", { name: new RegExp("^" + name) }).click();
}
/** 谁来做、在哪台设备上、想多久。首页和点开的对话是同一套选单，选一样关一次。 */
export async function runBy(page, { on, by, effort }) {
  for (const [group, name] of [["在哪台设备上", on], ["谁来做", by]]) {
    if (!name) continue;
    await option(page, "执行器");
    await page.getByRole("group", { name: group }).getByRole("menuitemradio", { name: new RegExp("^" + name) }).click();
  }
  if (effort) {
    await (await efforts(page)).getByRole("radio", { name: new RegExp("^" + effort) }).click();
    // 选强度不收起单子，可以接着换型号。
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog", { name: "模型" })).toHaveCount(0);
  }
}
/** 思考强度的几档，和型号在同一张单子里。 */
export async function efforts(page) {
  return (await models(page)).getByRole("radiogroup", { name: "思考强度" });
}
/** 挑档位的那张单子。桌面从挑模型的单子里进去，手机上自己一行。 */
export async function tiers(page) {
  if (page.viewportSize().width < 768) await option(page, "档位");
  else await (await models(page)).getByRole("button", { name: /^档位/ }).click();
  return page.getByRole("group", { name: "档位" });
}
/** 挑模型和思考强度的那张单子。 */
export async function models(page) {
  if (page.viewportSize().width < 768) await option(page, "模型");
  else await page.locator("[data-tier-trigger]").click();
  return page.getByRole("dialog", { name: "模型" });
}
/** 挑目录的那张单子。 */
export const folders = (page) => option(page, "项目");
/** 现在在哪个目录里做。桌面写在输入框边上，指着看得到整条路径；手机点开加号看。 */
export async function worksIn(page, name, title) {
  const chip = page.locator("[data-workdir-trigger]");
  if (page.viewportSize().width >= 768) {
    await expect(chip).toHaveText(name);
    if (title) await expect(chip).toHaveAttribute("title", title);
    return;
  }
  await page.getByRole("button", { name: "附件、引用和其他选项" }).click();
  const item = page.getByRole("menuitem", { name: /^项目/ });
  await expect(item).toHaveText("项目" + name);
  if (title) {
    await item.click();
    await expect(page.locator("[data-workdir-popover]").getByRole("radio", { checked: true })).toContainText(title);
  }
  await page.keyboard.press("Escape");
}
/** 权限那一格。手机上没在写、又是自动的时候收着，点一下输入框才看得到。 */
export async function mode(page) {
  const chip = page.locator("[data-perm-trigger]:visible");
  if (!(await chip.count())) await unfold(page);
  return chip;
}

/** 现在这一句归到哪件。手机上只有他选过才写出来。 */
export const goes = (page) => page.locator("[data-auto-route-toggle], [data-chosen=dest] > span");
/** 这一句现在会归到哪件。桌面写在按钮上，手机点开加号看。 */
export async function goesTo(page, words) {
  const chip = page.locator("[data-auto-route-toggle]"), plus = page.getByRole("button", { name: "附件、引用和其他选项" });
  await expect(chip.or(plus).first()).toBeVisible();
  if (await chip.count()) return expect(chip).toHaveText(words);
  await plus.click();
  await expect(page.getByRole("menuitem", { name: /^归到哪件/ })).toContainText(words);
  await page.keyboard.press("Escape");
}
/** 没有分类器时会接着他最后说过的那条。要另起一件，先选一下，只管这一句。 */
export async function anew(page) {
  await goesTo(page, /接着《/);
  await fresh(page);
}
/** 这一句另起一件。 */
export async function fresh(page) {
  await option(page, "归到哪件");
  await page.getByRole("menuitemradio", { name: "新开一件" }).click();
  await expect(goes(page)).toHaveText("新开一件");
}

/** 选「完全放开」，在同一张单子里先写清楚，再点这一下才放开。点开的对话里管整条，别处只管一句。 */
export const letGo = (page) => page.getByRole("menuitem", { name: "这条对话完全放开", exact: true });

/** 直接改这一个用例自己的库：把时间往前挪、放进以前的话。 */
export const within = (home, work) => {
  const db = openFixtureDatabase(join(home, "alex.db"));
  try {
    return work(db);
  } finally { db.close(); }
};
/** 他以前说过这么多句，每句都有回答，长短不一。先后按写进去的次序，得先说过一句。 */
// 默认记成更早说过的；after 记在已经说过的后面。时间线按时间排，时间要和次序对得上。
export const talked = (home, many, { after = false } = {}) => within(home, (db) => {
  const one = db.prepare("SELECT * FROM messages WHERE sender_type='user' ORDER BY rowid LIMIT 1").get();
  const gap = after ? 1000 : 600_000, from = after ? Date.now() : Date.now() - many * gap;
  const names = Object.keys(one);
  const add = db.prepare(`INSERT INTO messages(${names}) VALUES(${names.map(() => "?")})`);
  db.exec("BEGIN");
  for (let i = 1; i <= many; i++)
    for (const mineToo of [true, false])
      add.run(...Object.values({ ...one, id: `msg_old_${i}_${mineToo ? "a" : "b"}`, external_msg_id: "", sender_type: mineToo ? "user" : "assistant", sender_id: mineToo ? "web" : "fake",
        direction: mineToo ? "inbound" : "outbound", content: mineToo ? `问第 ${i} 件事` : `第 ${i} 件的结果。` + "核对过了，和写的一致。".repeat(i % 7), created_at: new Date(from + i * gap).toISOString() }));
  db.exec("COMMIT");
});

/** 对这条对话能做的，收在「更多」里。 */
export async function more(page, name) {
  await page.getByTitle("这条对话的更多操作").first().click();
  await page.getByRole("menuitem", { name }).click();
}
/** 对话旁边的资料：桌面是右栏，没开就打开；手机从下面拉上来。 */
export async function info(page) {
  if (page.viewportSize().width < 768) {
    const sheet = page.getByRole("dialog", { name: "资料", exact: true });
    if (!(await sheet.isVisible())) await page.locator("main").getByRole("button", { name: "资料", exact: true }).click();
    await expect(sheet).toBeVisible();
    return sheet;
  }
  const side = page.locator('.rb[aria-label="资料"]'), turn = page.locator("[data-act=toggle-right]");
  await expect(turn).toBeVisible();
  if ((await turn.getAttribute("aria-pressed")) !== "true") await turn.click();
  await expect(side.getByRole("group").first()).toBeVisible();
  return side;
}
/** 谁接手了哪一部分的流程图，从资料里打开。手机上资料自己收起来。 */
export async function flow(page) {
  const side = await info(page), open = side.getByRole("button", { name: "查看流程图", exact: true });
  if (!(await open.isVisible())) await side.getByRole("button", { name: /^分工/ }).click();
  await open.click();
}
/** 看这条对话改了什么：已经开着就切过去，没开就从资料里点「看全部」。 */
export async function changes(page) {
  const tab = page.locator("[data-tab-diff]");
  if (await tab.count()) await tab.click();
  else await (await info(page)).getByRole("button", { name: "看全部", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "资料", exact: true }), "手机上资料收好了才算").toHaveCount(0);
  await expect(page.locator("[data-diff-tab-panel]")).toBeVisible();
}

/** 转到终端要先答一句。空闲、命令自己会告诉 Hub 的那种不停对话，只给命令，不走这里。 */
export async function toTerminal(page) {
  await more(page, "终端接管");
  await page.getByRole("dialog", { name: "在终端里继续" }).getByRole("button", { name: "转到自己的终端" }).click();
  await expect(page.locator("[data-in-terminal]")).toBeVisible();
}

/** 要他处理几件（needs：只数真要他动手的，没做完的另写，有结果的不催）、在做几件（doing）。桌面写在右边那一栏的头上和「在做」那一组上，手机是输入框上面那一条。一件都没有就都不写。 */
export const bar = (page) => page.locator("[data-work-bar], [data-needs], .rb [data-item-group=doing]");
export const count = (page, name) => page.locator({ needs: "[data-needs], [data-work-bar] [data-bar=needs]", doing: ".rb [data-item-group=doing] [data-count], [data-work-bar] [data-bar=doing]" }[name]);
export const tally = (words, n) => new RegExp(`^(${words} )?${n}$`);
/** 右边那一栏，手机上是从下面拉上来的那张。 */
export const panel = (page) => page.locator("[data-work-panel]");
/** 里面的一行，写着它是哪种状态（data-state）。 */
export const here = (page, text) => panel(page).locator("[role=listitem]").filter({ has: page.locator("[data-item]") }).filter(text ? { hasText: text } : {});
/** 里面的一组：you 等你、stuck 没做完、review 有结果、doing 在做、held 没上线的。 */
export const inPanel = (page, state) => panel(page).locator(`[data-item-group=${state}]`);
/** 有结果的先收着，只写几件。点开才列。 */
export async function openMade(page) {
  const head = inPanel(page, "review").getByRole("button", { name: /^有结果/ });
  if (await head.getAttribute("aria-expanded") !== "true") await head.click();
  await expect(inPanel(page, "review").locator("[data-item]").first()).toBeVisible();
  return inPanel(page, "review");
}
/** 点开一行，就地看要他做什么。已经开着就不动。 */
export async function unfoldHere(page, text) {
  const made = inPanel(page, "review").locator("[data-count]");
  await expect(here(page, text).first().or(made).first()).toBeVisible();
  if (!(await here(page, text).count())) await openMade(page);
  const row = here(page, text).first(), turn = row.locator("[data-item] button[aria-expanded]").first();
  await expect(turn).toBeVisible();
  if (await turn.getAttribute("aria-expanded") !== "true") await turn.click();
  await expect(row.locator("[data-next]")).toBeVisible();
  return row;
}
/** 看得到要他处理的和在做的：桌面是右边那一栏，手机点那一条，从下面拉上来。什么都没有时手机没有那一条，点顶上那个按钮。 */
export async function openBar(page) {
  const top = page.locator(".hm-mtop").getByRole("button", { name: "要你处理", exact: true });
  await expect(async () => {
    if (!(await panel(page).isVisible()) || (await page.locator(".rb[inert]").count())) {
      const turn = page.locator("[data-act=toggle-right], [data-work-bar]");
      await ((await turn.count()) ? turn : top).click({ timeout: 2000 });
    }
    await expect(panel(page)).toBeInViewport({ timeout: 1000 });
  }).toPass();
  return panel(page);
}
/** 没有要他处理的，也没有在做的：桌面上写着，手机上没有那一条。 */
export async function nothing(page) {
  await expect(page.locator("main .composer-editor [role=textbox]:visible")).toBeVisible();
  if (page.viewportSize().width < 768) return expect(page.locator("[data-work-bar]")).toHaveCount(0);
  await expect((await openBar(page)).locator("[data-nothing]")).toBeVisible();
}
/** 手机上从下面拉上来的那张，和关上它。桌面的一直开着，不用关。 */
export const sheet = (page) => page.getByRole("dialog").filter({ has: panel(page) });
export async function shutBar(page) {
  if (page.viewportSize().width >= 768) return;
  await sheet(page).getByRole("button", { name: "关闭", exact: true }).click();
  await expect(sheet(page)).toHaveCount(0);
}
/** 换成另一组接口数据时，一件事最少要写的几样。desk 是总台理好的清单，一条就是一件事。 */
export const matter = (id, state, title, more) => ({ id, state, title, thread_id: "thr_" + id, since: new Date().toISOString(), ...more });
/** 右栏里没有东西比它宽。 */
export const fits = async (page) => {
  expect(await panel(page).evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
};
/** 手指点不准的：这里能按、又矮于 40px 的。一行整行都能按，量那一行。 */
export const tooSmall = (root) => root.locator("a:visible, button:visible, summary:visible").evaluateAll((all) =>
  all.map((el) => [el.textContent || el.getAttribute("aria-label"), Math.round((el.classList.contains("k-row-hit") ? el.closest(".k-row") : el).getBoundingClientRect().height)]).filter(([, tall]) => tall < 40));
