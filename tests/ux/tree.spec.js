import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { laptop } from "./device.js";
import { decider, useDecider } from "./decider.js";
import { test, expect, capture } from "./fixture.js";
import { showAll, frames, NOW, seek, openTree, projects, sample, still, thread, threads, tools, only, chosenIs, counts, foldAll, arrange, states } from "./sidebar.js";

// 左栏下面那棵树：项目，一件事，再是对话。数据是约定好的一批，归在哪个项目、哪件事由服务端定，这里只看怎么摆、怎么点。
const tree = (page) => page.getByRole("tree", { name: "对话" });
const node = (page, key) => page.locator(`#hm-threads [data-node="${key}"]`);
const project = (page, name) => tree(page).getByRole("treeitem", { level: 1, name: new RegExp("^" + name + "，") });
const hue = (page, name) => project(page, name).locator(".row-chev").getAttribute("data-c");
/** 现在看得见的那些行，一层一个点。 */
const seen = async (page) => {
  await still(page);
  return page.evaluate(() => [...document.querySelectorAll("#hm-threads [role=treeitem]")].filter((el) => !el.closest("[inert]")).map((el) => "·".repeat(el.ariaLevel - 1) + el.querySelector(".n, .t").textContent).join(" "));
};
const OPEN = "阅读小站 ·每周书单 ·阅读小站 家里 ·照片备份 ·搬家清单 ·阳台浇水提醒 ·菜谱整理 工作 ·周报模板 ·值班手册 账本 没归项目 ·整理收件箱 ··写三封回信草稿 ··整理收件箱 ··按要不要回分成三类";
async function start(page, how) {
  await page.clock.install({ time: new Date(NOW) });
  const kept = await sample(page, how);
  await page.goto("/");
  await showAll(page);
  await expect(project(page, "家里")).toBeVisible();
  return kept;
}

test.describe("域名入口", () => {
  test.use({ entry: "domain" });

  test("Agent 替别的对话开的那些失败了，不数进左栏的「没做完」；他进去说过话的照数", async ({ page }) => {
    const failed = (id, title, more) => thread(id, title, "codex", "家里", 0, "08:00", { Status: "failed", begun_by: "other", ...more });
    await start(page, { rows: [...threads, failed("probe", "只读核查"), failed("taken", "部署第二步", { last_owner_at: NOW })] });
    const only = (await tools(page)).getByRole("combobox", { name: "只看", exact: true });
    await only.click();
    await expect(page.getByRole("option", { name: /^没做完/ })).toHaveText(/没做完\s*1$/);
    await page.getByRole("option", { name: /^没做完/ }).click();
    await page.keyboard.press("Escape");
    await expect(node(page, "thr_taken")).toBeVisible();
    await expect(node(page, "thr_probe")).toHaveCount(0);
    await arrange(page, "不限");
    await expect(node(page, "thr_probe"), "在全部里还找得到").toBeVisible();
  });
});

for (const theme of ["light", "dark"])
  test.describe("域名入口 " + theme, () => {
    test.use({ entry: "domain", colorScheme: theme });

    test("项目、一件事、对话三层，只有一条的不多一层；按状态筛，按设备和状态分组", async ({ page }) => {
      const kept = await start(page);
      expect((await seen(page)).split(" ").sort(), "放久了的项目收着，在做的那件自己展开").toEqual(OPEN.split(" ").sort());
      await expect(tree(page).locator("[data-topic]"), "只有一条的没有这一层").toHaveCount(1);
      await counts(page, "等你", 2);
      await counts(page, "进行中", 1, "在做的也写数");
      await expect(node(page, "thr_read")).toHaveAccessibleName(/等你/);
      await expect(node(page, "thr_photo")).toHaveAccessibleName(/没做完|失败/);
      await expect(node(page, "thr_read").locator("[data-s=waiting]"), "等他的标在小图标上").toBeVisible();
      await expect(node(page, "thr_photo").locator("[data-s=failed]"), "停在半路的标在小图标上").toBeVisible();
      // 文字说明普通状态，醒目的图标仍只给本人待处理的事。
      await expect(node(page, "thr_mail3")).toHaveClass(/is-running/);
      await expect(node(page, "thr_mail3").locator("[data-s=running]")).toBeVisible();
      await expect(node(page, "thr_mail3").locator("[data-thread-state]")).toHaveAttribute("title", /进行中/);
      await expect(node(page, "thr_list").locator(".hm-newdot")).toHaveCount(0);
      await expect(node(page, "thr_list").locator(".hm-new")).toHaveCount(0);
      await expect(node(page, "thr_list")).toHaveAccessibleName(/有新结果/);
      await expect(page.locator("#hm-threads .idtw:is([data-s=waiting], [data-s=failed])"), "整棵树上带标记的只有等你的和停在半路的").toHaveCount(2);
      await capture(page, "tree");

      await only(page, "等你");
      await expect.poll(() => seen(page)).toBe("阅读小站 ·阅读小站 家里 ·照片备份");
      await capture(page, "waiting");
      await only(page, "进行中");
      await expect.poll(() => seen(page), "一件事里只有一条合得上，就不多一层").toBe("没归项目 ·写三封回信草稿");
      await only(page, "最近");
      await expect(project(page, "账本")).toHaveAttribute("aria-expanded", "false");
      await project(page, "账本").click();
      await expect.poll(() => seen(page)).toContain("旧账本导入");
      expect(await seen(page)).toContain("照片备份");
      await only(page, "全部");
      await expect(node(page, "thr_photo")).toBeVisible();
      const usual = await seen(page);

      await arrange(page, "按状态");
      await expect.poll(() => seen(page)).toMatch(/^等你 ·阅读小站 没做完 ·照片备份 进行中 ·写三封回信草稿 有新结果 ·每周书单 已回复 /);
      await capture(page, "by-state");
      await arrange(page, "按设备");
      await expect.poll(() => seen(page)).toMatch(/^书房主机 .* 客厅小主机 ·每周书单 ·阅读小站 ·照片备份$/);
      await expect(node(page, "thr_photo"), "不按项目分的时候写着是哪个项目的").toContainText("家里");
      await capture(page, "by-device");
      await arrange(page, "按项目");
      await expect.poll(() => seen(page), "换回来和原来一样").toBe(usual);
      expect(kept.saved.slice(-3).map((one) => one.tree.by)).toEqual(["state", "device", "project"]);
      expect(await page.locator(".hm-tree-list").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
    });
  });

test("收起来的项目写着有几件等你，收放换一次打开还记得", async ({ page }) => {
  const kept = await start(page);
  await project(page, "家里").click();
  await expect.poll(() => seen(page)).not.toContain("搬家清单");
  await expect(project(page, "家里")).toContainText("等你 1");
  await node(page, "t:thr_mail").click();
  await expect.poll(() => seen(page), "一件事也能收起来").not.toContain("写三封回信草稿");
  await expect(page, "收放不会打开对话").toHaveURL(/\/$/);
  await expect(node(page, "t:thr_mail").locator("[data-thread-state]"), "收起来也看得到里面有人在做").toHaveAttribute("title", /进行中/);
  await expect(node(page, "t:thr_mail").locator("[data-s=running]")).toBeVisible();
  await capture(page, "fold");
  await page.reload();
  await showAll(page);
  await expect(project(page, "家里")).toBeVisible();
  const again = await seen(page);
  expect(again).not.toMatch(/搬家清单|写三封回信草稿/);
  expect(kept.saved.at(-1).tree.shut).toEqual({ "p:prj_02": true, "t:thr_mail": true });
  await foldAll(page, "全部收起");
  await expect.poll(() => seen(page)).not.toContain("·");
  await foldAll(page, "全部展开");
  await expect.poll(() => seen(page)).toMatch(/搬家清单.*旧账本导入/);
});

test("项目的小圆点各不相同，能换，键盘也能换，存在 Alex 那里", async ({ page }) => {
  const kept = await start(page);
  const all = await Promise.all(projects.map((p) => hue(page, p.name)));
  expect(new Set(all).size).toBe(4);
  for (const c of all) expect(["red", "orange"], "红和橙不自动给").not.toContain(c);
  expect(await hue(page, "没归项目"), "没归项目的不上色").toBeNull();
  const before = await seen(page);
  await project(page, "账本").hover();
  await still(page); // 按钮滑出来了再点
  await project(page, "账本").locator("[data-more]").click();
  await expect(page.getByRole("menuitemradio")).toHaveCount(8);
  await expect(page.getByRole("menuitemradio", { checked: true })).toHaveCount(1);
  await capture(page, "hues");
  await page.getByRole("menuitemradio", { name: "红色" }).click();
  await expect.poll(() => hue(page, "账本")).toBe("red");
  expect(await seen(page), "换颜色不会把项目展开").toBe(before);
  await project(page, "工作").click({ button: "right" });
  await page.getByRole("menuitemradio", { name: "无颜色" }).click();
  await expect.poll(() => hue(page, "工作")).toBe("none");
  await project(page, "家里").focus();
  await page.keyboard.press("Shift+F10");
  await expect(page.getByRole("menuitemradio", { checked: true })).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("Enter");
  await expect.poll(() => kept.saved.length).toBe(3);
  await expect(page.getByRole("menuitemradio")).toHaveCount(0);
  const now = await Promise.all(projects.map((p) => hue(page, p.name)));
  await page.reload();
  await showAll(page);
  await expect(project(page, "家里")).toBeVisible();
  expect(await Promise.all(projects.map((p) => hue(page, p.name)))).toEqual(now);
});

test("项目拖着排先后，松手才存，Esc 和拖到外面不算；选单里也能上移下移；刷新还是这样，没归项目一直在最后", async ({ page }) => {
  const kept = await start(page);
  const order = () => page.locator("#hm-threads .row.ws .n").allTextContents();
  const lift = async (name) => {
    await still(page);
    const at = await project(page, name).boundingBox();
    await page.mouse.move(at.x + 60, at.y + at.height / 2);
    await page.mouse.down();
    await page.mouse.move(at.x + 64, at.y + at.height / 2 + 10, { steps: 3 });
    await expect(page.locator(".hm-lifted")).toHaveText(name);
  };
  const above = async (name) => {
    const at = await project(page, name).boundingBox();
    await page.mouse.move(at.x + 70, at.y + 3, { steps: 6 });
  };
  const line = page.locator("#hm-threads [data-line-at]");
  const was = await order(), names = was.slice(0, -1), [first, second] = names, last = names.at(-1);
  expect(was.at(-1)).toBe("没归项目");
  const before = await seen(page);

  await lift(last);
  await above(first);
  await expect(line).toHaveCount(1);
  await expect.poll(() => line.evaluate((el) => el.getBoundingClientRect().top + parseFloat(getComputedStyle(el, "::before").top) - el.closest(".hm-tree-list").getBoundingClientRect().top), "那条线没有被清单的上沿裁掉").toBeGreaterThanOrEqual(0);
  await capture(page, "ordering");
  await above(second);
  await capture(page, "ordering-between");
  await page.keyboard.press("Escape");
  await expect(page.locator(".hm-lifted")).toHaveCount(0);
  await page.mouse.up();
  await lift(last);
  await above(first);
  await page.mouse.move(900, 400, { steps: 6 });
  await expect(line).toHaveCount(0);
  await page.mouse.up();
  expect(await order()).toEqual(was);
  expect(kept.saved).toEqual([]);

  await lift(last);
  // 在下一帧到来之前移到第一项上方并松手，不能落在上一帧的位置。
  await page.clock.pauseAt(new Date(Date.parse(NOW) + 60_000));
  await above(first);
  await page.mouse.up();
  await page.clock.resume();
  const dragged = [last, ...names.slice(0, -1), "没归项目"];
  await expect.poll(order).toEqual(dragged);
  expect((await seen(page)).length, "拖完不会把它收起或摊开").toBe(before.length);
  expect(kept.saved).toEqual([{ projects: dragged.slice(0, -1).map((name) => projects.find((p) => p.name === name).id) }]);
  // 拖到最后一个项目下面，也还在没归项目上面。
  await lift(last);
  await above("没归项目");
  await expect(line).toHaveAttribute("data-line-at", "after");
  await page.mouse.up();
  await expect.poll(order).toEqual(was);

  await project(page, second).click({ button: "right" });
  await page.getByRole("menuitem", { name: "上移" }).click();
  await expect.poll(order).toEqual([second, first, ...was.slice(2)]);
  await project(page, second).hover();
  await project(page, second).getByRole("button", { name: `「${second}」的更多操作` }).click();
  await expect(page.getByRole("menuitem", { name: "上移" })).toHaveAttribute("aria-disabled", "true");
  await still(page);
  await capture(page, "menu");
  await page.keyboard.press("Escape");
  await page.reload();
  await showAll(page);
  await expect.poll(order).toEqual([second, first, ...was.slice(2)]);

  // 清单比屏幕长，拖到上沿它自己往上滚。
  await page.setViewportSize({ width: 1440, height: 620 });
  const list = page.locator(".hm-tree-list"), top = () => list.evaluate((el) => el.scrollTop);
  await list.evaluate((el) => (el.scrollTop = el.scrollHeight));
  expect(await top()).toBeGreaterThan(40);
  await lift(last);
  const edge = await list.boundingBox();
  await page.mouse.move(edge.x + 80, edge.y + 6, { steps: 6 });
  await expect.poll(top).toBe(0);
  await page.mouse.up();
  await expect.poll(order).toEqual([last, second, first, ...was.slice(2).filter((name) => name !== last)]);
});

test("点一条就打开；整棵树键盘只占一站", async ({ page }) => {
  await start(page);
  await node(page, "thr_move").click();
  await expect(page).toHaveURL(/\/c\/thr_move$/);
  await expect(node(page, "thr_move")).toHaveAttribute("aria-current", "true");
  await capture(page, "current");
  await page.getByRole("navigation", { name: "页面", exact: true }).getByRole("link", { name: /^总台/ }).click();
  await page.getByRole("button", { name: "筛选和分组", exact: true }).focus();
  await page.keyboard.press("Tab");
  await expect(page.getByRole("button", { name: "新建对话", exact: true })).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(states(page).and(page.locator(":focus")), "四类一站，停在选着的那一类").toHaveText("全部");
  await page.keyboard.press("Tab");
  await expect(page.locator("#hm-threads [role=treeitem]:focus"), "Tab 一次进树").toHaveCount(1);
  await page.keyboard.press("Home");
  const first = page.locator("#hm-threads [role=treeitem]:focus");
  const key = await first.getAttribute("data-node");
  await page.keyboard.press("ArrowDown");
  await expect(first).not.toHaveAttribute("data-node", key);
  await page.keyboard.press("ArrowLeft");
  await expect(first, "← 回到项目").toHaveAttribute("data-node", key);
  await page.keyboard.press("ArrowLeft");
  await expect(first, "再按收起来，焦点不丢").toHaveAttribute("aria-expanded", "false");
  await page.keyboard.press("ArrowRight");
  await expect(first).toHaveAttribute("aria-expanded", "true");
  await page.keyboard.press("ArrowRight");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(/\/c\/thr_/);
});

for (const judges of [false, true])
  test.describe("域名入口", () => {
    test.use({ entry: "domain" });

    test(`项目上的加号总是在这个项目里另开一件，刚说过的那条不动，分类器${judges ? "开着" : "关着"}`, async ({ page, request, site, hubHome }) => {
      const service = judges && await decider({ "把阳台的灯换成感应的": ["say", "问一下明早的天气"] }); // 让它自己判断，会接到刚才那条里
      if (service) await useDecider(request, service);
      const [node] = (await (await request.get("/api/v1/nodes")).json()).nodes;
      const folder = join(hubHome, "balcony");
      await mkdir(folder, { recursive: true });
      expect((await request.post("/api/v1/projects", { headers: { "X-Alex-Web": "1" }, data: { name: "家里", folders: [{ node_id: node.ID, path: folder }] } })).ok()).toBeTruthy();
      const threads = async () => ((await (await request.get("/api/v1/threads")).json()).threads ?? []).map((th) => [th.Title, th.project?.name ?? "没归项目"]).sort();
      const said = async (title) => {
        const th = (await (await request.get("/api/v1/threads")).json()).threads.find((x) => x.Title === title);
        return (await (await request.get("/api/v1/threads/" + th.ID)).json()).messages.length;
      };
      const say = async (words) => {
        await page.locator("main .composer-editor [role=textbox]").fill(words);
        await page.locator("main").getByRole("button", { name: "发送", exact: true }).click();
      };
      const waters = ["量一下阳台", "家里"], asks = ["问一下明早的天气", "没归项目"]; // 项目里先有一条，树上才有它；最后说的是另一条
      expect((await request.post("/api/v1/chat/send", { data: { prompt: waters[0], harness: "fake", cwd: folder } })).ok()).toBeTruthy();
      await expect.poll(threads).toEqual([waters]);
      await page.goto("/");
      await page.locator("main [data-auto-route-toggle]").click();
      await page.getByRole("menuitemradio", { name: "新开一件" }).click();
      await say(asks[0]);
      await expect.poll(threads).toEqual([waters, asks].sort());
      await expect.poll(() => said("问一下明早的天气")).toBe(2);

      await page.goto("/settings");
      await showAll(page);
      await project(page, "家里").hover();
      await page.getByRole("button", { name: "在「家里」里新建对话" }).click();
      await expect(page).toHaveURL(site.url + "/c");
      await expect(page.locator("main .composer-editor [role=textbox]")).toBeFocused();
      await expect(page.locator(".composer [data-workdir-trigger]")).toContainText("家里 · balcony");
      await capture(page, "begin");

      await page.locator("main .composer-editor [role=textbox]").fill("把阳台的灯换成感应的");
      await page.keyboard.press("Enter");
      await expect(page).toHaveURL(/\/c\/thr_/);
      await expect.poll(threads).toEqual([["把阳台的灯换成感应的", "家里"], waters, asks].sort());
      expect(await said("问一下明早的天气"), "刚才那条里没有多出话来").toBe(2);
      await page.goto("/c");
      await expect(page.locator(".composer"), "只管那一句").not.toContainText("家里");
      await service?.close?.();
    });
  });

test.describe("手机", () => {
  test.use({ entry: "domain", viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test("抽屉里点项目旁的加号，抽屉收起来，项目已经选好", async ({ page, request, hubHome }) => {
    const [node] = (await (await request.get("/api/v1/nodes")).json()).nodes, folder = join(hubHome, "balcony");
    await mkdir(folder, { recursive: true });
    expect((await request.post("/api/v1/projects", { headers: { "X-Alex-Web": "1" }, data: { name: "家里", folders: [{ node_id: node.ID, path: folder }] } })).ok()).toBeTruthy();
    expect((await request.post("/api/v1/chat/send", { data: { prompt: "量一下阳台", harness: "fake", cwd: folder } })).ok()).toBeTruthy();
    await page.goto("/progress");
    await openTree(page);
    await showAll(page);
    const group = project(page, "家里"), was = await group.getAttribute("aria-expanded");
    await page.getByRole("button", { name: "在「家里」里新建对话" }).tap();
    await expect(page).toHaveURL(/\/c$/);
    await expect(page.locator(".rsheet")).toHaveCount(0);
    await expect(page.locator("[data-chosen=proj]")).toContainText("家里 · balcony");
    await page.locator("main .composer-editor [role=textbox]:visible").blur(); // 正要写的时候，底栏收着
    await openTree(page);
    await expect(group, "点的是加号，那一组不跟着收放").toHaveAttribute("aria-expanded", was);
  });
});

test("按设备分组时，行尾的项目名放不下就写省略号，不会切掉半个", async ({ page }) => {
  await page.clock.install({ time: new Date(NOW) });
  const long = { id: "prj_03", name: "阅读小站和它的旧文章" };
  await sample(page, { layout: { tree: { by: "device" } }, rows: threads.map((th) => (th.project?.id === long.id ? { ...th, project: long, Title: th.Title + "，按年份和作者重新排一遍" } : th)) });
  await page.goto("/");
  await showAll(page);
  const names = page.locator("#hm-threads .lbl .s:has(.hm-pd) .ell");
  await expect(names.first()).toBeVisible();
  await still(page);
  await capture(page, "by-device-names");
  // 名字自己收窄才会出省略号；外面那层切它，就是硬切。
  const cut = await names.evaluateAll((all) => all.filter((el) => el.getBoundingClientRect().right > el.parentElement.getBoundingClientRect().right + 0.5 || getComputedStyle(el).textOverflow !== "ellipsis").map((el) => el.textContent));
  expect(cut).toEqual([]);
  expect(await names.evaluateAll((all) => all.some((el) => el.scrollWidth > el.clientWidth)), "样例里有放不下的").toBe(true);
});

const LAYOUT = /\/api\/v1\/settings\/layout$/;
test("左栏的摆法没存成，回到原来的样子，并且说一声", async ({ page }) => {
  await start(page);
  await arrange(page, "按设备");
  await expect.poll(() => seen(page)).toMatch(/^书房主机/);
  await page.route(LAYOUT, (r) => (r.request().method() === "PUT" ? r.fulfill({ status: 500, contentType: "text/plain", body: "磁盘满了" }) : r.abort()));
  await arrange(page, "按状态");
  await expect(page.locator(".toast")).toContainText("刚才摆的没有存下来，先放回原样：磁盘满了");
  await capture(page, "not-kept");
  await expect.poll(() => seen(page), "是上次存下来的，不是默认的").toMatch(/^书房主机/);
  await expect((await tools(page)).getByRole("combobox", { name: "分组", exact: true })).toHaveText("按设备");
});

for (const down of ["没有回音", "代理回 502"])
  test("连不上的时候照样能摊开、收起、换分组，连上以后存下来 · " + down, async ({ page }) => {
    const kept = await start(page);
    let off = true;
    await page.route(LAYOUT, (r) => (!off ? r.fallback() : down === "没有回音" ? r.abort() : r.fulfill({ status: 502, contentType: "text/html", body: "<h1>Bad Gateway</h1>" })));
    const more = page.locator(".hm-nav-more"), was = await more.getAttribute("aria-expanded"), now = String(was !== "true");
    await more.click();
    await arrange(page, "按设备");
    await expect.poll(() => seen(page)).toMatch(/^书房主机/);
    await page.waitForTimeout(1500);
    await expect(more, "没有自己弹回去").toHaveAttribute("aria-expanded", now);
    expect(await seen(page)).toMatch(/^书房主机/);
    await expect(page.locator(".toast")).toHaveCount(0);
    off = false;
    await expect.poll(() => [kept.layout.tree?.by, String(kept.layout.menu?.open)], { timeout: 15_000 }).toEqual(["device", now]);
    await page.reload();
    await showAll(page);
    await expect.poll(() => seen(page)).toMatch(/^书房主机/);
    await expect(more).toHaveAttribute("aria-expanded", now);
  });

test("一个项目里很多条时先露最近几条，要紧的不藏；更早的点了再取", async ({ page }) => {
  const many = Array.from({ length: 20 }, (_, i) => thread("old" + i, "旧事 " + i, "codex", "工作", -1, "07:" + String(59 - i).padStart(2, "0"), i === 15 ? { Unread: true } : {}));
  await start(page, { rows: [...threads, ...many], total: 90 });
  const more = node(page, "p:prj_01+");
  await expect(more).toHaveText("还有 13 条");
  await expect(node(page, "thr_old15"), "没看过的不藏").toBeVisible();
  await expect(node(page, "thr_old14")).toHaveCount(0);
  await more.click();
  await expect(node(page, "thr_old14")).toBeVisible();
  await expect(more).toHaveCount(0);
  await expect(page.getByRole("button", { name: "更早的 58 条" })).toBeVisible();
});

test("批准以后等你跟着少一件，做完的跟着换位置", async ({ page }) => {
  const kept = await start(page);
  await counts(page, "等你", 2);
  const top = (id) => node(page, id).evaluate((el) => el.getBoundingClientRect().top);
  expect(await top("thr_move")).toBeGreaterThan(await top("thr_photo"));
  kept.rows = [{ ...threads.find((t) => t.ID === "thr_move"), UpdatedAt: new Date(NOW).toISOString(), Unread: true }, ...threads.filter((t) => t.ID !== "thr_move")];
  await page.route(/\/api\/v1\/progress$/, (r) => r.fulfill({ json: { summary: "", can_answer: true, waiting: [], done: [], idle: [], replied: [], conditions: [], owner: [], interrupted: [], doing: [] } }));
  await page.clock.fastForward(30_000);
  await counts(page, "等你", 0);
  await expect.poll(async () => (await top("thr_move")) < (await top("thr_photo"))).toBe(true);
});

for (const calm of [false, true])
  test(calm ? "减弱动效时收放直接到终态" : "展开一个项目，下面的慢慢让开；收起来慢慢上来", async ({ page }) => {
    await page.emulateMedia({ reducedMotion: calm ? "reduce" : "no-preference" });
    await sample(page);
    await page.goto("/");
    await showAll(page);
    await expect(project(page, "家里")).toBeVisible();
    await still(page);
    const turn = (rate) => frames(page, "#hm-threads [data-node='p:prj_01']", "y", () => project(page, "家里").click(), rate);
    // 收起来的里面过四分之一秒就撤走，放得太慢会看到它撤走的那一下。
    const rose = await turn(0.4), fell = await turn(0.2);
    expect(rose[0] - rose.at(-1), "收走了四行的地方").toBeGreaterThan(100);
    expect(fell.at(-1), "又回到原来的地方").toBe(rose[0]);
    if (calm) expect([rose.length, fell.length]).toEqual([2, 2]);
    else {
      expect(rose.length, "收起来不是一下子没了").toBeGreaterThan(2);
      expect(fell.length, "展开时中间有好几帧").toBeGreaterThan(3);
      expect(rose, "一路往上，不来回跳").toEqual([...rose].sort((a, b) => b - a));
      expect(fell, "一路往下").toEqual([...fell].sort((a, b) => a - b));
    }
  });

for (const width of [1440, 390])
  test(`域名入口 ${width}px 谁归在谁下面一眼看得出；在跑的圈一直转，减弱动效时停住`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    const rows = [...threads, thread("queue", "整理记录", "codex", "工作", 0, "08:30", { Status: "queued" })];
    await page.clock.install({ time: new Date(NOW) });
    await sample(page, { rows, layout: { tree: { by: "project", shut: { "t:thr_mail": false } } } });
    await page.goto("/");
    await openTree(page);
    await showAll(page);
    await expect(node(page, "thr_mail3")).toBeVisible();
    await still(page);
    const left = (key, what) => node(page, key).locator(what).first().evaluate((el) => el.getBoundingClientRect().left);
    const [top, talk, matter, inside] = [await left("p:prj_01", ".n"), await left("thr_week", ".lbl .t"), await left("t:thr_mail", ".lbl .t"), await left("thr_mail3", ".lbl .t")];
    expect(talk - top, "对话比它的项目往里一级").toBeGreaterThanOrEqual(12);
    expect(matter, "一件事和单条对话在同一级").toBe(talk);
    expect(inside - matter, "一件事里的对话再往里一级").toBeGreaterThanOrEqual(12);
    const mid = (key) => node(page, key).locator(".row-chev .i").evaluate((el) => { const at = el.getBoundingClientRect(); return at.left + at.width / 2; });
    const rail = await node(page, "p:prj_01").locator("xpath=..").locator(".sb-flip").first().evaluate((el) => el.getBoundingClientRect().left + parseFloat(getComputedStyle(el, "::before").left));
    expect(Math.abs(rail - await mid("p:prj_01")), "竖线从项目的箭头正下方下来").toBeLessThanOrEqual(1.5);
    const turned = () => node(page, "thr_mail3").locator(".k-mark").evaluate((el) => getComputedStyle(el).rotate + getComputedStyle(el).transform);
    const was = await turned();
    await expect.poll(turned, "在跑的圈在转").not.toBe(was);
    await expect(node(page, "thr_queue").locator(".k-mark"), "排着队的不画成圈").toHaveCount(0);
    await capture(page, "tree-levels-" + width);
    await page.emulateMedia({ reducedMotion: "reduce" });
    expect(await node(page, "thr_mail3").locator(".k-mark").evaluate((el) => el.getAnimations().length), "减弱动效时不转").toBe(0);
  });

test.describe("对话状态与项目顺序", () => {
  test.use({ entry: "domain" });
  const ids = (page) => tree(page).locator("[data-thread]").evaluateAll(rows => rows.map(row => row.dataset.thread));

  for (const width of [1440, 390]) test(width + "px 默认最近，进行中可折叠，等你数事项，搜索能找到历史", async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.clock.install({ time: new Date(NOW) });
    const rows = [...threads,
      thread("pinned", "跟踪迁移", "codex", "家里", 0, "08:20", { Status: "running", pinned_at: NOW }),
      thread("queue", "整理记录", "codex", "工作", 0, "08:30", { Status: "queued" }),
      thread("hold", "复查上线", "codex", "工作", 0, "08:35", { MissionID: "m" }),
      thread("bad", "重新核对", "codex", "工作", 0, "08:40", { Status: "failed" }),
    ];
    await sample(page, { rows, waiting: [{ thread_id: "thr_hold", detail: "等条件" }], owner: [
      { phase: "failed", thread_id: "thr_bad", detail: "执行失败" },
      { phase: "approval", thread_id: "thr_read", approval_id: "apr_2", detail: "等你批准" },
      { phase: "approval", title: "另一件事", detail: "等你批准" },
    ] });
    await page.goto("/");
    await openTree(page);
    await expect(states(page), "不打开什么就看得见这四类").toHaveText(["最近", "进行中4", "等你5", "全部"]);
    await chosenIs(page, "最近");
    await only(page, "进行中");
    await chosenIs(page, "进行中");
    await expect(node(page, "thr_hold")).toHaveAccessibleName(/等条件/);
    await expect(node(page, "thr_queue")).toHaveAccessibleName(/排队中/);
    await expect(node(page, "thr_mail3")).toHaveAccessibleName(/进行中/);
    await expect(tree(page).locator(".hm-pins [data-thread]")).toHaveAttribute("data-thread", "thr_pinned");
    const run = await ids(page);
    if (width > 768) {
      await still(page);
      const from = await node(page, "thr_queue").boundingBox();
      await page.mouse.move(from.x + 60, from.y + 12);
      await page.mouse.down();
      await page.mouse.move(from.x + 65, from.y + 26, { steps: 4 });
      await expect(page.locator('[data-drop="prj_04"]'), "筛掉的项目也能接住拖来的对话").toBeVisible();
      await page.keyboard.press("Escape");
      await page.mouse.up();
      await expect.poll(() => ids(page)).toEqual(run);
    }
    await project(page, "工作").click();
    await expect(node(page, "thr_hold")).toHaveCount(0);
    await project(page, "工作").click();
    await expect(node(page, "thr_hold")).toBeVisible();
    await foldAll(page, "全部收起");
    await expect.poll(() => ids(page)).toEqual(["thr_pinned"]);
    await foldAll(page, "全部展开");
    await expect.poll(() => ids(page)).toEqual(run);
    await seek(page, "周报模板");
    await expect(node(page, "thr_week")).toBeVisible();
    await seek(page, "");
    await chosenIs(page, "进行中");
    await only(page, "等你");
    await expect(node(page, "thr_read")).toHaveAccessibleName(/等你 2/);
    await expect(node(page, "thr_bad")).toHaveAccessibleName(/失败/);
    await expect(node(page, "thr_photo")).toHaveAccessibleName(/没做完|失败/);
    await expect(page.locator(".hm-tree-list")).toContainText("还有 1 件在「事项」里");
    await arrange(page, "已完成");
    await expect(tree(page)).toContainText("还没有做完的");
    await expect(node(page, "thr_bad")).toHaveCount(0);
    await showAll(page);
    await project(page, "账本").click();
    await expect.poll(() => ids(page)).toHaveLength(rows.length);
    if (width < 768) {
      await page.keyboard.press("Escape");
      await expect(tree(page)).toHaveCount(0);
      await openTree(page);
      await chosenIs(page, "全部");
    }
    await page.reload();
    await openTree(page);
    await chosenIs(page, "最近");
    await expect(node(page, "thr_pinned")).toBeVisible();
  });

  for (const width of [1440, 390]) test(width + "px 最近按本人发言排项目和对话，项目保留五条，平铺单独记住", async ({ page }) => {
    await page.emulateMedia({ colorScheme: "dark" });
    await page.setViewportSize({ width, height: 920 });
    await page.clock.install({ time: new Date(NOW) });
    const rows = ["对话列表优化", "设备页交互", "分享方案", "修复审批提醒", "账号权限", "批量升级", "排查慢查询"].map((title, i) =>
      thread("recent" + i, title, "codex", "工作", 0, "09:10", {
        last_owner_at: new Date(Date.parse(NOW) - (i + 1) * 60000).toISOString(),
        Status: i === 1 || i === 6 ? "running" : i === 3 ? "failed" : "completed",
      }));
    rows.push(thread("other", "家庭网关", "claude", "家里", 0, "09:12", { last_owner_at: new Date(Date.parse(NOW) - 90000).toISOString() }),
      thread("auto", "自动派发", "codex", "家里", 0, "09:11", { last_owner_at: "" }));
    const kept = await sample(page, { rows, layout: { projects: ["prj_02", "prj_01"], tree: { by: "project", shut: { "p:prj_01": true } } } });
    await page.goto("/");
    await openTree(page);
    const order = [...rows.slice(0, 5), rows[7]].map(x => x.ID);
    await chosenIs(page, "最近");
    await expect.poll(() => ids(page)).toEqual(order);
    await expect(node(page, "recent:prj_01+")).toContainText("还有 2 条");
    const runs = page.getByRole("button", { name: "查看「工作」进行中的 2 条对话" });
    await expect(runs).toBeVisible();
    await still(page);
    await capture(page, "recent-projects-" + width);
    await runs.click();
    await expect.poll(() => ids(page)).toEqual(["thr_recent1", "thr_recent6"]);
    await only(page, "最近");
    await node(page, "recent:prj_01+").click();
    await expect(node(page, "thr_recent6")).toBeVisible();
    await arrange(page, "没做完");
    await expect.poll(() => ids(page)).toEqual(["thr_recent3"]);
    await only(page, "最近");
    await arrange(page, "平铺");
    await expect.poll(() => kept.layout.tree.recent_flat).toBe(true);
    expect(kept.layout.tree.shut["p:prj_01"]).toBe(true);
    rows[6].UpdatedAt = new Date(Date.parse(NOW) + 50000).toISOString();
    rows[6].Status = "completed";
    await page.reload();
    await openTree(page);
    await expect.poll(() => ids(page)).toEqual([order[0], "thr_other", ...rows.slice(1, 7).map(x => x.ID)]);
    await showAll(page);
    await expect(project(page, "工作")).toHaveAttribute("aria-expanded", "false");
    await expect(node(page, "thr_auto")).toBeVisible();
    await node(page, "thr_auto").click();
    await expect(page).toHaveURL(/\/c\/thr_auto$/);
    if (width < 768) await expect(page.locator("#hm-threads")).toHaveCount(0);
    await openTree(page);
    await only(page, "最近");
    await expect(node(page, "thr_auto").locator("[data-thread-state]")).toHaveAttribute("title", /09:11/);
    await expect.poll(async () => (await ids(page)).at(-1)).toBe("thr_auto");
  });

  test("同一项目按更新时间排，精度到纳秒，同刻稳定，事项内外和设备会话一起排", async ({ page }) => {
    await page.clock.install({ time: new Date(NOW) });
    const topic = { id: "thr_a", title: "一周回顾", n: 2 };
    const row = (id, clock, extra) => thread(id, id, "codex", "工作", 0, clock, extra);
    const same = "2026-12-23T08:00:00.123456781";
    const rows = [row("b", "08:00", { UpdatedAt: same }), row("a", "07:00", { topic }),
      row("c", "08:00", { UpdatedAt: same }), row("z", "08:00", { UpdatedAt: same.slice(0, -1) + "2" }),
      row("d", "08:45", { topic }), row("e", "08:50"),
      row("pin2", "08:55", { pinned_at: "2026-12-23T07:11:00" }), row("pin1", "08:10", { pinned_at: "2026-12-23T07:10:00" }),
      thread("other", "另一组", "cc", "家里", 0, "07:30"), thread("none", "未分类", "cc", "", 0, "09:10")];
    const kept = await sample(page, { rows, layout: { projects: ["prj_02", "prj_01"], tree: { by: "project", shut: { "t:thr_a": false } } } });
    await page.goto("/");
    await showAll(page);
    const order = ["pin1", "pin2", "other", "e", "d", "a", "z", "b", "c", "none"].map(id => "thr_" + id);
    await expect.poll(() => ids(page)).toEqual(order);
    kept.rows = [...rows].reverse();
    await page.route("**/api/v1/device-sessions", r => r.fulfill({ json: { sessions: [
      { id: "ext", source: "codex", node_id: "nod_1", project_id: "prj_01", title: "设备记录", updated: "2026-12-23T08:46:00" },
    ] } }));
    await page.reload();
    await showAll(page);
    await expect(tree(page).locator("[data-outside]")).toHaveCount(1);
    await expect.poll(() => ids(page)).toEqual(order);
    await expect(tree(page).locator("[data-place=prj_01] .row.agent .lbl .t")).toHaveText(["e", "设备记录", "一周回顾", "d", "a", "z", "b", "c"]);
  });

  test.describe("实时回读", () => {
    test.use({ here: false });
    test("旧对话再执行后上移，结束时留在原对话，空列表能回全部", async ({ page, site, request }) => {
      const device = await laptop(request, site);
      try {
        const result = await request.post("/api/v1/projects", { data: { name: "工作", folders: [] } });
        const { id } = await result.json();
        const send = async (prompt, thread_id) => {
          const res = await request.post("/api/v1/chat/send", { data: { prompt, thread_id, harness: "fake", filed_in: thread_id ? undefined : id } });
          expect(res.ok(), await res.text()).toBe(true);
          return (await res.json()).thread_id;
        };
        const reply = async (title) => {
          const tid = await send(title);
          (await device.turn()).ends("核对完毕");
          await expect.poll(async () => (await (await request.get("/api/v1/threads/" + tid)).json()).thread.Status).toBe("completed");
          return tid;
        };
        const old = await reply("核对项目"), recent = await reply("准备周报");
        await page.goto("/");
        await chosenIs(page, "最近");
        await expect.poll(() => ids(page)).toEqual([recent, old]);
        const spoken = async () => (await (await request.get("/api/v1/threads?pinned=1")).json()).threads.find(x => x.ID === old).last_owner_at;
        const first = await spoken();
        expect(first).toBeTruthy();
        await only(page, "进行中");
        const show = page.getByRole("button", { name: "查看全部对话" });
        await expect(tree(page)).toContainText("暂无进行中的对话");
        await capture(page, "no-active");
        await show.click();
        await expect(project(page, "工作")).toBeVisible();
        await expect.poll(() => ids(page)).toEqual([recent, old]);
        expect(await send("再核对一次", old)).toBe(old);
        const turn = await device.turn();
        await expect(node(page, old)).toHaveClass(/is-running/);
        await expect.poll(() => ids(page)).toEqual([old, recent]);
        await chosenIs(page, "全部");
        const second = await spoken();
        expect(second > first).toBe(true);
        await only(page, "进行中");
        await node(page, old).click();
        await expect(page).toHaveURL("/c/" + old);
        turn.ends("第二次核对完毕");
        await expect(page.locator("main")).toContainText("第二次核对完毕");
        await counts(page, "进行中", 0);
        await expect(node(page, old)).toBeVisible();
        await chosenIs(page, "进行中");
        await expect(page).toHaveURL("/c/" + old);
        expect(await spoken()).toBe(second);
        await only(page, "最近");
        await expect(node(page, old)).toHaveAttribute("aria-current", "true");
        await expect.poll(() => ids(page)).toEqual([old, recent]);
        await project(page, "工作").click();
        await expect.poll(() => ids(page)).toEqual([old]);
        await project(page, "工作").click();
        await expect.poll(() => ids(page)).toEqual([old, recent]);
      } finally { device.leave(); }
    });
  });
});
