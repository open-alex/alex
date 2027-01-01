import { test, expect, capture, settledPanel } from "./fixture.js";
import { showAll, openNow, openTree, sample, thread, threads } from "./sidebar.js";

// 四条界面意见：左栏只给待本人处理的状态加醒目标记，对话页的右栏平时收着；结论在前、做完的分工收成一行；
// 三个分支以上用紧凑的列表，图放进详情；输入框固定在底部，只换作用。
test.use({ entry: "domain" });

const toggle = (page) => page.getByRole("button", { name: "等你和正在做", exact: true });
const tree = (page) => page.getByRole("tree", { name: "对话", exact: true });
const node = (page, key) => page.locator(`#hm-threads [data-node="${key}"]`);

async function say(page, prompt) {
  const box = page.locator("main .composer-editor [role=textbox]:visible");
  await box.fill(prompt);
  await page.getByRole("button", { name: "发送消息", exact: true }).click();
  await expect(page).toHaveURL(/\/c\/thr_/);
  await expect(box).toHaveValue("");
}

test.describe("左栏状态可扫读，只有要本人处理的才醒目", () => {
  for (const width of [1440, 390]) test(width + "px 执行、已回复和等待对象可见，普通状态不占待办数", async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await sample(page, { rows: [...threads,
      thread("queued", "校对案例", "codex", "家里", 0, "08:30", { Status: "queued" }),
      thread("wait", "汇总测试", "codex", "家里", 0, "08:32", { MissionID: "mis_wait" }),
      thread("ship", "顶部标签改成浏览器那样，选中的和下面连成一片", "codex", "家里", 0, "08:33", { MissionID: "mis_ship" }),
    ], waiting: [{ thread_id: "thr_wait", detail: "等待前置事项" }, { thread_id: "thr_ship", detail: "改好了，排队上线" }],
    conditions: [{ thread_id: "thr_wait", mission_id: "mis_wait", state: "waiting", target: "「核对发布清单」完成" },
      { thread_id: "thr_ship", mission_id: "mis_ship", state: "waiting", kind: "git", target: "「目标代码变更」进入 origin/release/preview", plain: "改好了，排队上线", short: "排队上线" }] });
    await page.goto("/");
    await openTree(page);
    await showAll(page);
    await expect(tree(page)).toBeVisible();
    // 样例里：阅读小站等本人批准，照片备份停在半路，写三封回信草稿在做，每周书单有新结果。
    await expect(node(page, "thr_read").locator("[data-s=waiting]")).toBeVisible();
    await expect(node(page, "thr_photo").locator("[data-s=failed]")).toBeVisible();
    await expect(node(page, "thr_read")).toContainText("等你");
    await expect(node(page, "thr_photo")).toContainText("没做完");
    await expect(page.locator("#hm-threads .amark[data-badge=true]"), "整棵树上带标记的只有这两条").toHaveCount(2);
    const state = (key) => node(page, key).locator("[data-thread-state]");
    await expect(state("thr_read")).toHaveText("等你批准");
    await expect(state("thr_mail3")).toHaveText("进行中");
    await expect(node(page, "thr_move")).toHaveAccessibleName(/已回复/);
    await expect(state("thr_move").locator(".hm-replied")).toBeVisible();
    await expect(state("thr_list")).toHaveText("有新结果");
    await expect(state("thr_queued")).toHaveText("排队中");
    await expect(state("thr_wait"), "行尾只写一两个词，在等什么悬停看").toHaveText("等条件");
    await expect(node(page, "thr_wait")).toHaveAttribute("title", /在等「核对发布清单」完成/);
    await expect(state("thr_ship")).toHaveText("排队上线");
    await expect(node(page, "thr_ship")).toHaveAttribute("title", /改好了，排队上线/);
    await expect(node(page, "thr_ship")).not.toContainText(/origin|目标代码变更/);
    const wide = async (row, part) => (await row.locator(part).boundingBox()).width;
    expect(await wide(node(page, "thr_ship"), ".lbl"), "标题占的比状态宽").toBeGreaterThan(1.5 * await wide(node(page, "thr_ship"), "[data-thread-state]"));
    expect((await state("thr_ship").boundingBox()).height, "状态不换行").toBeLessThan(22);
    await state("thr_mail3").scrollIntoViewIfNeeded();
    await node(page, "thr_mail3").hover();
    await expect(state("thr_mail3").locator("../..")).toHaveCSS("opacity", "1");
    await expect(state("thr_mail3")).toBeInViewport();
    await expect(node(page, "thr_mail3").locator("[data-s=running]")).toHaveCount(0);
    await expect(node(page, "thr_list").locator(".hm-newdot, .hm-new")).toHaveCount(0);
    // 读屏的名字里仍然写着各自的状态，没有因为不画出来就不说。
    await expect(node(page, "thr_mail3")).toHaveAccessibleName(/进行中/);
    await expect(node(page, "thr_list")).toHaveAccessibleName(/有新结果/);
    // 菜单上也只有一个数：等本人处理的。没看过的不再另写一个。
    const owner = width < 768 ? page.locator(".mob-bnav [data-owner-count]").first() : page.locator('.hm-nav a[href="/"] [data-owner-count]');
    await expect(owner).toHaveText("2");
    await expect(page.locator("[data-unread][role=img]")).toHaveCount(0);
    await expect(page.locator(".sb-seg [data-v=run] .num"), "在做的、排队的、等条件的都在这一类里，数和点开看到的一样").toHaveText("4");
    await expect(page.locator(".sb-seg [data-v=wait] .num")).toHaveText("2");
    await capture(page, "marks-" + width);
  });
});

test.describe("对话页的右栏平时收着", () => {
  test("没动过时对话页收着，别的页照旧；开过的记在这个浏览器里", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto("/");
    await expect(toggle(page), "总台的右栏照旧开着").toHaveAttribute("aria-pressed", "true");
    await page.goto("/c");
    await expect(toggle(page), "对话页的右栏平时收着").toHaveAttribute("aria-pressed", "false");
    await expect(page.locator("aside.rb")).toHaveAttribute("inert", "");
    await capture(page, "shut");
    await openNow(page);
    await capture(page, "opened");
    await page.reload();
    await expect(toggle(page), "自己开过的，刷新后还开着").toHaveAttribute("aria-pressed", "true");
    await page.getByRole("button", { name: "关闭右侧栏" }).click();
    await expect(toggle(page)).toHaveAttribute("aria-pressed", "false");
    await page.reload();
    await expect(toggle(page), "自己收起的，刷新后还收着").toHaveAttribute("aria-pressed", "false");
    await page.goto("/");
    await expect(toggle(page), "收起是对所有页的选择").toHaveAttribute("aria-pressed", "false");
  });

  test("收着的时候，等本人处理的件数写在按钮上", async ({ page, request }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await say0(page, "检查提交 [FAKE:APPROVAL]");
    await expect(page.locator("[data-approval-card]")).toBeVisible();
    await expect(toggle(page)).toHaveAttribute("aria-pressed", "false");
    await expect(toggle(page).locator(".hm-count")).toHaveText("1");
    await expect.poll(async () => (await (await request.get("/api/v1/status")).json()).pending_approvals).toBe(1);
  });
});

async function say0(page, prompt) {
  await page.goto("/c");
  await say(page, prompt);
}

// 分工的几种样子：页面读到的对话里放上分工记录。结论就是那条回复，分支是各自的子会话。
async function withFlow(page, kind) {
  const names = ["时间核查", "费用核查", "合同条款", "供应商资质"];
  const lines = ["到货日期含卸货和签收。", "含税合计 123 元，低于预算。", "违约条款需要法务确认。", "资质齐全，有效期到明年。"];
  const [count, states, state, replied] = {
    done2: [2, ["done", "done"], "done", true],
    done3: [3, ["done", "done", "done"], "done", true],
    partial2: [2, ["failed", "done"], "partial", true],
    partial4: [4, ["done", "failed", "done", "done"], "partial", true],
    running3: [3, ["running", "done", "waiting"], "running", false],
  }[kind];
  await page.route(/\/api\/v1\/threads\/thr_[A-Za-z0-9]+(\?.*)?$/, async (route) => {
    const response = await route.fetch();
    const detail = await response.json();
    const user = detail.messages.find((m) => m.SenderType === "user"), answer = detail.messages.find((m) => m.SenderType === "assistant");
    if (!user) return route.fulfill({ response, json: detail });
    if (!replied) detail.messages = detail.messages.filter((m) => m.SenderType === "user");
    detail.flows = [{
      id: "flow_" + kind, kind: "parallel", root: detail.thread.ID, source_id: user.ID, title: "分别核对交付时间和费用", state,
      reply_id: replied ? answer?.ID : undefined, why: replied ? "建议周三收货，123 元在预算内。" : undefined, at: new Date().toISOString(),
      parts: states.slice(0, count).map((s, i) => ({
        title: names[i], state: s, thread_id: "thr_branch_" + i, source_id: "msg_src_" + i, reply_id: s === "done" ? "msg_rep_" + i : undefined,
        why: s === "failed" ? "仓库没有响应，交期待核对。" : lines[i], preview: lines[i],
      })),
    }];
    await route.fulfill({ response, json: detail });
  });
}

const inline = (page) => page.locator("main [data-inline-flow]");
const fold = (page) => inline(page).locator(".wf-switch");

test.describe("结论在前，做完的分工收成一行", () => {
  for (const width of [1440, 390]) test(width + "px 全做完：回复在上，分工一行，点开才有图；两个分支用图", async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await withFlow(page, "done2");
    await say0(page, "核对交期和报价");
    await expect(page.getByText("ack: 核对交期和报价")).toBeVisible();
    await expect(inline(page)).toHaveCount(1);
    await expect(fold(page), "全做完了，默认收成一行").toHaveAttribute("aria-expanded", "false");
    await expect(fold(page)).toContainText("2/2");
    await expect(inline(page).locator("[data-flow-part], [data-flow-summary]")).toHaveCount(0);
    await expect(inline(page).locator("xpath=preceding-sibling::*[1]"), "回复排在这一行前面").toContainText("ack: 核对交期和报价");
    await capture(page, "folded-" + width);
    await fold(page).click();
    await expect(fold(page)).toHaveAttribute("aria-expanded", "true");
    await expect(inline(page).locator("[data-flow-list]"), "两个分支仍然画图").toHaveCount(0);
    await expect(inline(page).locator("a[data-flow-part]")).toHaveCount(2);
    await expect(inline(page).locator('[data-layout="tree"]')).toBeVisible();
    await capture(page, "tree-" + width);
    await fold(page).click();
    await expect(fold(page)).toHaveAttribute("aria-expanded", "false");
  });

  test("有一支没做完时分工摊开，要本人看一眼", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await withFlow(page, "partial2");
    await say0(page, "核对交期和报价");
    await expect(fold(page)).toHaveAttribute("aria-expanded", "true");
    await expect(fold(page)).toContainText("1/2");
    await expect(inline(page).locator("a[data-flow-part][data-state=failed]")).toHaveCount(1);
    await expect(inline(page).locator("xpath=preceding-sibling::*[1]")).toContainText("ack: 核对交期和报价");
  });
});

test.describe("三个分支以上用列表，图放进详情", () => {
  for (const width of [1440, 390]) test(width + "px 三个分支一行一个，每行去各自的子会话；流程图在详情里", async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await withFlow(page, "done3");
    await say0(page, "核对交期和报价");
    await expect(fold(page)).toHaveAttribute("aria-expanded", "false");
    await fold(page).click();
    const list = inline(page).locator("[data-flow-list]");
    await expect(list).toBeVisible();
    await expect(inline(page).locator(".ui-agt"), "列表里不画图").toHaveCount(0);
    const rows = list.locator("a[data-flow-part]");
    await expect(rows).toHaveCount(3);
    for (const [i, title] of ["时间核查", "费用核查", "合同条款"].entries()) {
      await expect(rows.nth(i)).toContainText(title);
      await expect(rows.nth(i)).toContainText("已完成");
      await expect(rows.nth(i)).toHaveAttribute("href", `/c/thr_branch_${i}?reply=msg_rep_${i}`);
    }
    expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth), "不横向撑出去").toBeLessThanOrEqual(1);
    await capture(page, "list-" + width);
    await list.getByRole("button", { name: "查看流程图", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "流程图", exact: true });
    await settledPanel(dialog);
    await expect(dialog.locator('[data-flow-part]')).toHaveCount(3);
    await expect(dialog.locator('[data-layout="tree"]')).toBeVisible();
    await expect(dialog.locator("[data-work-flow]")).toHaveAttribute("data-work-flow", "flow_done3");
    await capture(page, "graph-" + width);
    await dialog.getByRole("button", { name: "关闭", exact: true }).click();
    await expect(dialog).toHaveCount(0);
    await expect(rows).toHaveCount(3);
  });

  test("四个分支里一支失败：摊开的列表把它标出来，回复仍在上面", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await withFlow(page, "partial4");
    await say0(page, "核对交期和报价");
    await expect(fold(page)).toHaveAttribute("aria-expanded", "true");
    const rows = inline(page).locator("[data-flow-list] a[data-flow-part]");
    await expect(rows).toHaveCount(4);
    await expect(rows.nth(1)).toHaveAttribute("data-state", "failed");
    await expect(rows.nth(1)).toContainText("失败");
    await expect(rows.nth(1)).toContainText("仓库没有响应");
    await expect(inline(page).locator("xpath=preceding-sibling::*[1]")).toContainText("ack: 核对交期和报价");
  });

  test("还在做的：列表跟在他的问题后面，没有回复也没有汇总", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await withFlow(page, "running3");
    await say0(page, "核对交期和报价");
    await expect(fold(page)).toHaveAttribute("aria-expanded", "true");
    await expect(fold(page)).toContainText("1/3");
    await expect(inline(page).locator("[data-flow-list] a[data-flow-part]")).toHaveCount(3);
    await expect(inline(page).locator("[data-flow-part][data-state=running]")).toHaveCount(1);
    await expect(inline(page).locator("xpath=preceding-sibling::*[1]")).toContainText("核对交期和报价");
    await expect(page.getByText("ack: 核对交期和报价")).toHaveCount(0);
  });
});

test.describe("输入框固定在底部，只换作用", () => {
  for (const width of [1440, 390]) test(width + "px 在做、等批准时都是同一个框，贴着窗口底部，不随内容滚动", async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/c");
    const typing = page.locator("main .composer-editor [role=textbox]:visible, main input[type=text]:visible, main input:not([type]):visible");
    const dock = page.locator(".companion-composer-dock");
    // 离窗口底边多远。只看这个：手机上输入框上面还会临时多出提示，高矮会变。
    const gap = async () => {
      const box = await dock.boundingBox();
      return Math.round(844 - (box.y + box.height));
    };
    const pinned = async (why) => {
      await expect(typing, why + "：整页只有这一个能打字的框").toHaveCount(1);
      const first = await gap();
      expect(first, why + "：贴着窗口底部").toBeLessThan(width < 768 ? 150 : 60);
      await page.mouse.move(width / 2, 300);
      await page.mouse.wheel(0, 600);
      await page.waitForTimeout(150);
      expect(await gap(), why + "：滚动内容它不动").toBe(first);
    };
    const hint = async () => typing.first().getAttribute("aria-placeholder");
    // 什么都没说时是新对话，输入框居中是另一回事；这里只要整页就这一个框。
    await expect(typing).toHaveCount(1);
    const blank = await hint();
    expect(blank).toMatch(/描述任务/);

    // 先让对话长到要滚动，再看它在不在原处。
    for (const n of ["一", "二", "三"]) {
      await say(page, "第" + n + "条 " + "这是一段比较长的说明。".repeat(40));
      await expect(page.getByText("ack: 第" + n + "条")).toBeVisible();
    }
    await pinned("答完等着");
    const idle = await hint();
    expect(idle).toMatch(/接着说《/);
    expect(idle).not.toBe(blank);

    await say(page, "整理值班手册 [FAKE:SLOW]");
    await expect(page.getByRole("button", { name: "停止执行", exact: true })).toBeVisible();
    await pinned("在做");
    const doing = await hint();
    expect(doing).toMatch(/接着说，/);
    expect(doing).not.toBe(idle);
    await capture(page, "doing-" + width);
    await page.getByRole("button", { name: "停止执行", exact: true }).click();

    await page.goto("/c");
    await say(page, "检查提交 [FAKE:APPROVAL]");
    await expect(page.locator("[data-approval-card]")).toBeVisible();
    await pinned("等批准");
    const waiting = await hint();
    expect(waiting).toMatch(/等你批准/);
    expect(waiting).not.toBe(doing);
    await capture(page, "approval-" + width);
  });
});
