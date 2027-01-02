import { expect, test } from "@playwright/test";
import { bar } from "./fixture.js";

// 左栏和标签的那份样例，和定稿的原型是同一批编出来的对话：四个项目、十条对话、两件等他、一件在做。
export const NOW = "2026-12-23T09:12:00";
const at = (days, clock) => {
  const [h, m] = clock.split(":").map(Number), day = new Date(NOW);
  day.setDate(day.getDate() + days);
  day.setHours(h, m, 0, 0);
  return day.toISOString();
};
export const projects = ["工作", "家里", "阅读小站", "账本"].map((name, i) => ({ id: "prj_0" + (i + 1), name, description: "", folders: [{ node_id: "nod_1", path: "/work/" + name }], mission_ids: [] }));
const mail = { id: "thr_mail", title: "整理收件箱", n: 3 };
const list = [
  ["list", "每周书单", "claude", "阅读小站", 0, "08:41", { Unread: true }], ["read", "阅读小站", "codex", "阅读小站", -1, "22:10"],
  ["photo", "照片备份", "agy", "家里", -1, "22:06"], ["move", "搬家清单", "codex", "家里", -1, "21:30"], ["water", "阳台浇水提醒", "codex", "家里", -1, "08:00"], ["cook", "菜谱整理", "claude", "家里", -2, "16:55"],
  ["hand", "值班手册", "claude", "工作", -1, "09:08"], ["week", "周报模板", "claude", "工作", -1, "09:42"], ["book", "旧账本导入", "codex", "账本", -2, "08:44"],
  ["mail", "整理收件箱", "claude", "", -1, "08:20", { topic: mail }], ["mail2", "按要不要回分成三类", "codex", "", -1, "08:10", { topic: mail }], ["mail3", "写三封回信草稿", "claude", "", 0, "09:02", { topic: mail, Status: "running" }],
];
export const thread = (id, title, harness, project, days, clock, more) => ({
  ID: "thr_" + id, ChatID: "cht_1", AgentID: "agt_1", PersonaID: "", MissionID: "", TargetNodeID: "", Title: title, Status: "completed", SlotState: "", CreatedAt: at(days - 1, clock), UpdatedAt: at(days, clock),
  latest_session: { session_id: "ses_" + id, status: "completed", harness, node_id: "nod_1", node_name: id === "read" || id === "photo" || id === "list" ? "客厅小主机" : "书房主机" },
  project: projects.filter((p) => p.name === project).map(({ id, name }) => ({ id, name }))[0], ...more,
});
export const threads = list.map((row) => thread(...row));

/** 页面读到的就是上面这一批，左栏摆成什么样存在 kept 里。threads 可以换成别的，owner 是另外还有哪些等他。 */
export async function sample(page, { layout = {}, rows = threads, total, owner = [], waiting = [], conditions = [] } = {}) {
  const kept = { layout, rows, saved: [], total };
  const say = (path, json) => page.route(path, (r) => r.fulfill({ json: typeof json === "function" ? json(r) : json }));
  await say(/\/api\/v1\/threads(\?|$)/, () => ({ threads: kept.rows, next: kept.total ? "more" : "", total: kept.total ?? kept.rows.length }));
  await say(/\/api\/v1\/projects$/, projects);
  await say(/\/api\/v1\/progress$/, { summary: "", can_answer: true, waiting, done: [], idle: [], replied: [], conditions,
    owner: [{ approval_id: "apr_1", thread_id: "thr_read", title: "阅读小站", detail: "等你批准", phase: "approval", since: at(-1, "22:10") }, ...owner],
    interrupted: [{ thread_id: "thr_photo", title: "照片备份", detail: "备用硬盘连不上", phase: "outcome_unknown", message_id: "msg_photo", since: at(-1, "22:06") }],
    doing: [{ thread_id: "thr_mail3", title: "写三封回信草稿", detail: "正在执行", phase: "running", since: at(0, "09:02") }] });
  await page.route(/\/api\/v1\/settings\/layout$/, async (r) => {
    if (r.request().method() === "PUT") {
      kept.saved.push(r.request().postDataJSON());
      Object.assign(kept.layout, kept.saved.at(-1));
    }
    await r.fulfill({ json: kept.layout });
  });
  return kept;
}

/** 动画走完再量，不然量到的是半路上。等你的那个小圆自己要闪好几秒，不等它。刚刷新、页面还没画出来时也接着等。 */
export const still = (page) => page.waitForFunction(() => document.querySelector(".look")?.getAnimations({ subtree: true }).some((a) => a.playState === "running" && a.effect.getComputedTiming().endTime < 2000) === false);
/** 做这个动作的时候，这个元素每一帧在哪儿（或者多高），到它停下来为止。连着一样的只记一次。只把动画放慢，页面自己的计时不动，机器忙的时候也看得到中间那几帧。 */
export async function frames(page, selector, what, act, rate = 0.2) {
  const clock = await page.context().newCDPSession(page);
  await clock.send("Animation.setPlaybackRate", { playbackRate: rate });
  await page.evaluate(([selector, what]) => {
    const seen = [], look = () => {
      const now = Math.round(document.querySelector(selector).getBoundingClientRect()[what] * 10) / 10;
      if (now !== seen.at(-1)) seen.push(now), (since = performance.now());
      if (seen.length < 2 || performance.now() - since < 400) requestAnimationFrame(look);
      else window.finished = seen;
    };
    let since = performance.now();
    delete window.finished;
    look();
  }, [selector, what]);
  await act();
  const seen = await (await page.waitForFunction(() => window.finished)).jsonValue();
  await clock.send("Animation.setPlaybackRate", { playbackRate: 1 });
  await clock.detach();
  await test.info().attach("frames.json", { body: JSON.stringify(seen), contentType: "application/json" });
  return seen;
}

/** 对话的清单只有一份：桌面是左栏里那棵树，手机从底栏的「对话」拉出来。 */
export const tree = (page) => page.getByRole("tree", { name: "对话", exact: true });
/** 清单里的一条，照它念出来的名字找。 */
export const talk = (page, name) => tree(page).getByRole("treeitem", { name });
/** 清单里的一组：g 是分组的记号，比如 "s:wait"。 */
export const inGroup = (page, g) => page.locator("#hm-threads .sb-ws-group").filter({ has: page.locator(`[data-node="${g}"]`) });
export async function openTree(page) {
  if (page.viewportSize().width >= 768) return;
  await expect(page.locator(".mob-bnav")).toBeVisible(); // 刚变窄的那一下，左栏还没有收走
  if (await tree(page).isVisible()) return;
  await bar(page).getByRole("button", { name: /对话$/ }).click(); // 有没看过的，名字前面带着几条
  await still(page);
}
/** 怎么分组、只看哪些、在哪儿找，都在「筛选和分组」这一张里。开着就不再点。 */
export async function tools(page) {
  const pane = page.getByRole("dialog", { name: "筛选和分组", exact: true });
  await expect(page.locator("[data-slot=popover-content][data-state=closed], [data-slot=select-content]"), "上一次的收完了；选项开着的时候这一张读不到").toHaveCount(0);
  if (!(await pane.isVisible())) await page.getByRole("button", { name: "筛选和分组", exact: true }).click();
  await expect(pane).toBeVisible();
  return pane;
}
const shut = async (page) => {
  const pane = page.getByRole("dialog", { name: "筛选和分组", exact: true });
  await expect(page.locator("[data-slot=select-content]")).toHaveCount(0);
  // 正在收的时候再按 Esc，关掉的是外面那张抽屉。
  if (await pane.and(page.locator("[data-state=open]")).count()) await page.keyboard.press("Escape");
  await expect(pane).toHaveCount(0);
};
/** 最近、进行中、等你、全部：一直在清单上面，不用先打开什么。 */
export const states = (page) => page.getByRole("radiogroup", { name: "按状态筛选" }).getByRole("radio");
const shown = (page, name) => states(page).and(page.getByRole("radio", { name: new RegExp("^" + name) }));
/** 只看这一类。 */
export async function only(page, name) {
  await shut(page); // 「筛选和分组」还开着就挡在这四类前面
  const one = shown(page, name);
  if ((await one.getAttribute("aria-checked")) !== "true") await one.click();
}
/** 现在看的是这一类。 */
export async function chosenIs(page, name) {
  await expect(shown(page, name)).toHaveAttribute("aria-checked", "true");
}
/** 这一类后面写着几条。 */
export async function counts(page, name, n, why) {
  await expect(shown(page, name), why).toHaveText(name + n);
}
/** 全部收起、全部展开。 */
export async function foldAll(page, name) {
  await (await tools(page)).getByRole("button", { name, exact: true }).click();
  await shut(page);
}
/** 在清单里找。 */
export async function seek(page, words) {
  const field = page.getByLabel("搜索对话");
  if (!(await field.isVisible())) await (await tools(page)).getByRole("button", { name: "在对话里找", exact: true }).click();
  await expect(page.locator("[data-slot=popover-content]"), "那一张收完了，下一个 Esc 才轮到这里").toHaveCount(0);
  await field.fill(words);
}
/** 怎么分组、只看哪台设备、看群里的还是归档的、只看没看过的，各有一格。 */
const whose = (name) => (/^按|^平铺$/.test(name) ? "分组" : /^(我的对话|群里的|已归档)$/.test(name) ? "来源" : /^(不限|未读|没做完|已完成)$/.test(name) ? "只看" : "设备");
export async function arrange(page, name) {
  const field = (await tools(page)).getByRole("combobox", { name: whose(name), exact: true });
  await field.click();
  await page.getByRole("option", { name: new RegExp("^" + name) }).click();
  await shut(page);
}
/** 「只看」里没看过的那一项，后面写着 n 条。 */
export async function unread(page, n) {
  await (await tools(page)).getByRole("combobox", { name: "只看", exact: true }).click();
  await expect(page.getByRole("option", { name: /^未读/ })).toHaveText(new RegExp("未读\\s*" + n));
  await page.keyboard.press("Escape");
  await shut(page);
}
/** 这一条自己的选单：桌面指过去才有那个按钮，手机一直在。 */
export async function act(page, row, name) {
  // 清单还在展开时，这一行会从鼠标底下挪走，按钮就收起来了。和人一样，跟过去再点。
  // 机器慢时那一下其实点开了，只是没等到：选单盖在上面，再点就点不着了。这一行要是正好换新，选单又会收走。
  const item = page.getByRole("menuitem", { name });
  await expect(async () => {
    if (!(await item.isVisible())) {
      if (page.viewportSize().width >= 768) await row.hover({ timeout: 2000 });
      await row.locator("[data-ask]").click({ timeout: 1000 });
    }
    await item.click({ timeout: 5000 });
  }).toPass();
}

/** 需要操作历史对话的用例，和本人一样先看「全部」。 */
export const showAll = (page) => only(page, "全部");
