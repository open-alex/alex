import { execFileSync } from "node:child_process";
import { mkdtemp, writeFile, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { captureProof, example } from "./demo-device.js";
import { test, expect, capture, searchBox, settledPanel } from "./fixture.js";
import { letGo, models, more, runBy } from "./home.js";
import { showAll, act, arrange, openTree, seek, talk, tree, tools } from "./sidebar.js";

const button = (p, name) => p.getByRole("button", { name, exact: true });
const draft = (p) => p.locator("main textarea:visible");
const file = { name: "notes.txt", mimeType: "text/plain", buffer: Buffer.from("release 42") };
const picture = {
  name: "photo.png",
  mimeType: "image/png",
  buffer: Buffer.from(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aXXsAAAAASUVORK5CYII=",
    "base64",
  ),
};

async function chat(page, text) {
  await draft(page).fill(text);
  await button(page, "发送消息").click();
  await expect(page.getByText("ack: " + text)).toBeVisible();
}

test("会话搜索、清空、分组、按设备过滤与手机侧栏", async ({ page }) => {
  await page.goto("/c");
  await showAll(page);
  await chat(page, "周报摘要");
  await button(page, "新建对话").click();
  await chat(page, "架构评审");
  const first = talk(page, /周报摘要/), second = talk(page, /架构评审/);
  await seek(page, "周报");
  await expect(first).toBeVisible();
  await expect(second).toBeHidden();
  await button(page, "清除搜索").click();
  await expect(second).toBeVisible();
  await (await tools(page)).getByRole("button", { name: "在对话里找" }).click();
  await arrange(page, "按时间");
  await expect(tree(page).getByText("今天", { exact: true })).toBeVisible();
  await arrange(page, "按设备");
  await expect(tree(page).getByText("local", { exact: true })).toBeVisible();
  await arrange(page, "按目录");
  await expect(tree(page).getByText("未绑定目录", { exact: true })).toBeVisible();
  await first.click();
  await expect(page.getByText(/ack: 周报摘要/)).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  await openTree(page);
  await second.click();
  await expect(page.getByText(/ack: 架构评审/)).toBeVisible();
  await expect(page.getByRole("dialog", { name: "对话", exact: true })).toHaveCount(0);
});

test("切换已有会话时文字与待发送附件均不能串到另一对话", async ({ page }) => {
  await page.goto("/c");
  await showAll(page);
  await chat(page, "第一组");
  await button(page, "新建对话").click();
  await chat(page, "第二组");
  await draft(page).fill("仅发到第二组");
  await page.locator("input[type=file]").setInputFiles(file);
  await expect(button(page, "移除 notes.txt")).toBeVisible();
  await talk(page, /第一组/).click();
  await expect(page.getByText(/ack: 第一组/)).toBeVisible();
  await expect.soft(draft(page)).toHaveValue("");
  await expect(page.locator("[data-pending-attachments]")).toHaveCount(0);
  await talk(page, /第二组/).click();
  await expect(draft(page)).toHaveValue("仅发到第二组");
  await expect(button(page, "移除 notes.txt")).toBeVisible();
});

test("图片与文档移除、上传、无正文发送、预览和原文件下载", async ({ page }) => {
  await page.goto("/c");
  const attach = page.locator("input[type=file]");
  await attach.setInputFiles(file);
  await button(page, "移除 notes.txt").click();
  await expect(button(page, "发送消息")).toBeDisabled();
  await attach.setInputFiles([file, picture]);
  await button(page, "发送消息").click();
  await expect(page.locator("[data-message-attachments]").first()).toBeVisible();
  await expect(page).toHaveURL(/\/c\/.+/); // 到了它自己那条里再刷新
  await page.reload();
  await page.locator("[data-message-attachments]").getByAltText("photo.png").click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByRole("img")).toHaveJSProperty("naturalWidth", 1);
  await button(dialog, "关闭").click();
  const dl = page.waitForEvent("download");
  await page.getByLabel("下载 notes.txt").click();
  expect(await readFile(await (await dl).path(), "utf8")).toBe("release 42");
});

test("有上传失败的附件时阻止静默漏发，主动移除后允许发送", async ({ page }) => {
  await page.route("**/api/v1/assets", (r) => r.fulfill({ status: 413, body: "附件超过上限" }));
  await page.goto("/c");
  await draft(page).fill("检查附件");
  await page.locator("input[type=file]").setInputFiles(file);
  await expect(page.getByText("附件超过上限")).toBeVisible();
  await expect(button(page, "发送消息")).toBeDisabled();
  await button(page, "移除 notes.txt").click();
  await chat(page, "检查附件");
});

test("输入框展开收起、权限切回、模型覆盖、工程详情与用量入口", async ({ page, request }) => {
  await page.goto("/c");
  await button(page, "展开输入框高度").click();
  await button(page, "收起输入框高度").click();
  for (const mode of ["default", "auto", "bypass"]) {
    await page.locator("[data-perm-trigger]").click();
    await page.locator('[data-perm-option="' + mode + '"]').click();
  }
  await expect(page.locator("[data-bypass-banner]")).toBeVisible();
  await letGo(page).click();
  await expect(page.locator("[data-perm-trigger]")).toHaveText("完全放开");
  await page.locator("[data-perm-trigger]").click();
  await page.locator('[data-perm-option="auto"]').click();
  await expect(page.locator("[data-perm-trigger]")).toHaveText("自动");
  await runBy(page, { on: "local", by: "Fake" });
  const list = await models(page);
  await list.getByRole("combobox", { name: "搜索模型" }).fill("FAST");
  await expect(list.getByRole("option", { name: /^fake/ })).toHaveCount(1);
  await list.getByRole("option", { name: "fake-fast", exact: true }).click();
  await chat(page, "查看模型");
  const id = page.url().split("/").pop();
  const res = await (await request.get("/api/v1/threads/" + id)).json();
  expect(res.session.Model).toBe("fake-fast");
  await more(page, "辅助信息与工程详情");
  for (const name of ["来源", "更改", "输出内容"]) {
    const tab = page.getByRole("tab", { name });
    await tab.click();
    await expect(tab).toHaveAttribute("aria-selected", "true");
  }
  await button(page, "关闭右侧面板").click();
  await page.locator("[data-context-ring] button").first().click();
  await page.locator("[data-context-popover]").getByRole("button", { name: "查看可观测" }).click();
  await expect(page).toHaveURL("/health?view=use");
});

// Translating a 44px button can report 43.99994 CSS pixels. Check layout
// and the rendered target at Chromium's 1/64px layout precision.
function checkTouchTarget({ layout, size, hit }) {
  expect(layout).toBeGreaterThanOrEqual(44);
  expect(Math.round(size * 64)).toBeGreaterThanOrEqual(44 * 64);
  expect(hit).toBe(true);
}

// The permission control must remain readable and operable without using
// a whole second row for an empty editor or a long conversation title.
async function readingOnPhone(page, label) {
  const permission = page.locator("[data-perm-trigger]");
  // Both conversations requested Full Access. The demo CLI explicitly
  // reports auto, so its icon and colour must agree with the effective tier.
  const actual = label === "自动" ? "auto" : "full";
  await expect(permission).toHaveAttribute("data-perm", actual);
  await expect(permission).toHaveText(label);
  await expect(permission.locator("[data-ic]").first()).toHaveAttribute("data-ic", actual === "auto" ? "checks" : "bolt");
  const thread = new URL(page.url()).pathname.split("/").at(-1);
  const response = await page.request.get("/api/v1/threads/" + thread, { headers: { "X-Alex-Web": "1" } });
  expect(response.ok()).toBeTruthy();
  const { permission_mode, permission_actual } = await response.json();
  expect(permission_mode).toBe("bypass");
  if (actual === "auto") expect(permission_actual?.mode).toBe("auto");
  else expect(permission_actual).toBeNull();
  await expect(permission).toBeInViewport({ ratio: 1 });
  const geometry = await permission.evaluate((button) => {
    const box = button.getBoundingClientRect();
    return {
      layout: Math.min(button.offsetWidth, button.offsetHeight),
      size: Math.min(box.width, box.height),
      height: button.closest(".composer").getBoundingClientRect().height,
      hit: button.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2)),
    };
  });
  checkTouchTarget(geometry);
  expect(geometry.height).toBeLessThanOrEqual(60);
}

test("很长的原话整段留在对话里，折起后能展开看全，搜索能跳到中间那句", async ({ page, request }) => {
  // 七百行的原话单独跑也要十几秒，机器忙时超过默认的 25 秒。
  test.slow();
  await page.goto("/c");
  const lines = Array.from({ length: 700 }, (_, i) => "第 " + (i + 1) + " 条要求，按清单逐项核对后再往下做。");
  lines[350] = "中间的暗号是青石板，请记住。";
  const asked = "上面哪几条是重复的？";
  lines.push("", asked);
  const words = lines.join("\n");
  await draft(page).fill(words);
  await button(page, "发送消息").click();
  await expect(page.locator("[data-turn-answer]")).toBeVisible();
  const saved = async () => {
    const detail = await (await request.get("/api/v1/threads/" + page.url().split("/").pop())).json();
    return detail.messages.find((m) => m.SenderType === "user").Content;
  };
  expect(await saved()).toBe(words);

  const said = page.locator('[id^="reply-"]').filter({ hasText: "第 1 条要求" }).first();
  const folded = said.locator("[data-folded]");
  const open = said.getByRole("button", { name: /^展开全文，共 .+ 字$/ });
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: 844 });
    await page.reload();
    await expect(open).toBeVisible();
    expect((await folded.boundingBox()).height).toBeLessThanOrEqual(320);
    await open.scrollIntoViewIfNeeded();
    // 折起来也看得到真正问的那句，和开头隔着没露出来的一大段。
    const end = said.getByText(asked);
    await expect(end).toBeInViewport({ ratio: 1 });
    if (width === 390) await readingOnPhone(page, "完全放开");
    expect((await end.boundingBox()).height).toBeLessThan(200);
    expect((await said.innerText()).replace(/\s/g, "")).toContain(words.replace(/\s/g, ""));
    await capture(page, "long-words-folded-" + width);
    await open.click();
    await expect(folded).toHaveCount(0);
    const middle = said.getByText("中间的暗号是青石板");
    await expect(middle).toContainText("第 700 条要求");
    const less = button(said, "收起");
    await less.scrollIntoViewIfNeeded();
    await capture(page, "long-words-open-" + width);
    await less.click();
    await expect(open).toBeInViewport();

    // A refresh can repaint the folded button in the same frame as the
    // reader moves to it, before the browser delivers its scroll event.
    const latest = button(page, "滚动到最新消息");
    const pane = page.getByRole("region", { name: "对话记录" });
    await pane.hover();
    await page.mouse.wheel(0, await pane.evaluate((el) => el.scrollHeight));
    await expect(latest).toBeHidden();
    await expect.poll(() => pane.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeLessThanOrEqual(2);
    await open.evaluate((el) => {
      el.scrollIntoView({ block: "center" });
      // Re-report the current state without changing the button or layout.
      el.setAttribute("aria-expanded", el.getAttribute("aria-expanded"));
    });
    await expect(latest).toBeVisible();
    await expect(end).toBeInViewport({ ratio: 1 });
    await expect(open).toBeInViewport({ ratio: 1 });
  }

  await page.keyboard.press("Control+k");
  await searchBox(page).fill("青石板");
  await page.getByRole("option").filter({ hasNotText: "助手" }).click();
  await expect(said).toContainText("找到的这条");
  await expect(button(said, "收起")).toBeVisible();
  await expect(folded).toHaveCount(0);
});

example("一整段没有换行的长话，折起来也露出开头和结尾", async ({ page, prepare }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/c");
  const words = [
    "昨天部署以后首页打开很慢。第一次进去，导航栏和头像几乎马上就能看到，下面三块内容却是空的，要等好几秒才会一起出来。刷新以后又很快，切到订单页再回来也很快。我想让你先帮我理一理排查顺序，先别改配置。",
    "昨天傍晚发的版本改了两件事。一是把原先分别请求的推荐列表和库存信息合并到首页接口里，二是把店铺配置的缓存时间从一小时改成十分钟。发布时没有清理缓存，也没手工预热。",
    "我先拿自己的账号试了几次。办公室电脑用的是有线网络，第一次打开等了六秒多。刷新大概四百毫秒，再刷几次也差不多。把标签页关掉马上再开，还是很快。过了午休再打开，又碰到了一次。",
    "手机用的是移动网络。我退出账号重新登录以后，第一次进首页等了差不多七秒。就在这时候，同事也用他的账号打开同一家店铺，他那里只等了一秒。换到另一家店铺，他也要等好几秒。",
    "为了确认是不是手机的问题，我让同事把第二家店铺的链接发给我。他刚看完的那一页，在我这里反而很快。我们又反过来试了一遍，我先打开一家之前都没去过的店铺，然后让他进去，他那边也比我快。",
    "浏览器里我看了一下请求时间。首页的图片体积没什么变化，脚本和样式也都很快。慢的那一次，主要时间都花在等首页接口返回第一个字节，等它返回以后，图片很快就出来了。那次没有看到明显的前端报错。",
    "服务端日志里我看到同一家店铺有两次超时，前后隔了大约三秒。最后请求还是成功了，页面没有弹错误。对照同一家店铺第二次访问的日志，那两条超时都没有出现。现在还不知道超时的是哪个下游。",
    "我们也看了数据库监控。那个时间段没有明显的慢查询，连接数离上限还很远。缓存服务的整体命中率在发布前后都差不多，但图上是所有业务的汇总，单看这条曲线，应该分不清首页和订单页。",
    "有个细节我不确定有没有关系。老店铺的首页通常比新开店铺快，但是昨天晚上也有一家老店铺卡了六秒多。我没有记下那家店铺之前最后一次访问的时间，所以暂时没法判断它是不是刚好超过了十分钟。",
    "我今天能拿到首页接口的请求记录，也能请同事查某个时间段的库存服务日志。线上不能为了排查清理缓存，也别对外发消息。要是需要做对照，先说清楚用哪个测试环境，分别记什么数据，怎样才算复现。",
    "如果是合并接口以后某一步重试了两次，我想先知道为什么第二次访问没触发。要是确实和缓存有关，也想确认到底是店铺配置，还是推荐列表或库存那边的缓存。最好给一个不用改代码就能先做的检查。",
    "另外，店铺有两类。一类只有一间仓库，另一类要把几个仓库的库存合在一起。慢请求里两类都有。我还没有核对这些请求有没有走到同一台服务上，也不清楚第二次访问是不是恰好换了一台。",
    "我把昨天那组请求的时间记在值班表里了，前后间隔不到一分钟。我们可以把同一家店铺的两次请求放在一起看。要不要也请同事找一组没有超时的请求，再比较一下它们在配置服务和库存服务上分别花了多久？",
    "这次只排查原因，不用先改缓存时间，也不要重启任何服务。如果下游重试和缓存都有关系，请把它们各自起的作用说清楚。日志里那两次超时都隔了大约三秒，是不是缓存没热起来？",
  ].join("");
  const reply = [
    "昨天部署后，**同一家店铺第二次打开就变快**，这条线索比整体命中率更有用。但六秒的等待也可能来自下游重试，光看耗时还不能确定原因。",
    "### 先对照同一家店铺的两次请求",
    "找出那次六秒的慢请求和紧跟着的快请求。按请求编号，把首页、店铺配置、推荐和库存的记录排在一起，先看哪一步多出了那两段三秒。",
    "### 怎样判断",
    "如果慢请求先读缓存未命中，随后查询配置并写入，而快请求直接命中，就能把差异定位到这份缓存。再对比写入和超时的先后顺序，确认慢的是首次读取，还是首次读取触发的下游重试。",
    "如果两次都命中缓存，只有慢请求多调了两次库存服务，就应该先查库存接口的重试记录。",
    "### 顺手核对两件事",
    "先看前后两次请求落在哪台服务上。如果不同机器都能复用第二次查询结果，就优先查共享缓存。要是只有同一台机器再次访问才快，再检查进程内缓存。两次请求需要采用相同的店铺、账号和接口参数，这样差异才容易解释。",
    "再找同一时段的正常请求作对照。请同事提供库存接口的开始、结束和重试时间，保留请求编号就够了，不需要订单明细。按时间顺序把两次超时标出来，看看它们是先后发生，还是同时开始。这会影响总耗时的判断。",
    "### 在测试环境复核",
    "选择一间测试店铺，连续访问两次，再等十分钟后访问第三次。记录每次的缓存命中状态、下游请求次数和首字节时间。先做这组对照，线上缓存保持原样。",
  ].join("\n\n");
  expect(words).not.toContain("\n");
  expect(words.length).toBeGreaterThan(1200);
  const title = "首页首次打开很慢";
  await prepare({ prompt: words, reply, title });
  await draft(page).fill(words);
  await button(page, "发送消息").click();
  const said = page.locator("[data-user-message]").first();
  const open = said.getByRole("button", { name: /^展开全文，共 .+ 字$/ });
  const answer = page.locator("[data-turn-answer]");
  await expect(answer).toContainText("昨天部署后，");
  await expect(answer).toContainText("线上缓存保持原样。"); // 收到完整回答，页面会跟到它的末尾
  await expect(draft(page)).toHaveAttribute("placeholder", `接着说《${title}》`);
  // Hovering the off-screen question scrolls it into view before the wheel
  // event can arrive. Start inside the visible pane, as a reader would.
  const latest = button(page, "滚动到最新消息");
  await page.getByRole("region", { name: "对话记录" }).hover();
  await expect(latest).toBeHidden();
  await page.mouse.wheel(0, -40);
  // mouse.wheel returns before scrolling finishes. Wait for the page to
  // acknowledge manual reading before moving to the original question.
  await expect(latest).toBeVisible();
  await page.mouse.wheel(0, -2000);
  await expect(open).toBeInViewport({ ratio: 1 });
  expect((await said.boundingBox()).height).toBeLessThan(520);
  await expect(said.getByText("昨天部署以后首页打开很慢")).toBeVisible();
  await expect(said.getByText(/是不是缓存没热起来？$/)).toBeInViewport({ ratio: 1 });
  await expect(said).toBeInViewport({ ratio: 1 });
  await readingOnPhone(page, "自动");
  await expect(page.locator("[data-perm-note]")).toContainText("现在按「自动」执行");
  await expect(page.locator("[data-perm-note]")).toBeInViewport({ ratio: 1 });
  // The floating day label fades over the first line after a manual scroll.
  const day = page.locator(".hm-date");
  await expect(day).toHaveAttribute("data-on", "false");
  await expect(day).toHaveCSS("opacity", "0");
  await settledPanel(latest);
  const dock = await latest.evaluate(button => {
    const rect = button.getBoundingClientRect();
    const scroll = button.closest(".companion-stream-wrap").querySelector(".companion-stream-scroll");
    return {
      overlap: scroll.getBoundingClientRect().bottom - rect.top,
      layout: Math.min(button.offsetWidth, button.offsetHeight),
      size: Math.min(rect.width, rect.height),
      hit: button.contains(document.elementFromPoint(rect.x + rect.width/2, rect.y + rect.height/2)),
    };
  });
  expect(dock.overlap, "回到最新不遮住正在读的文字").toBeLessThanOrEqual(1);
  checkTouchTarget(dock);
  await captureProof(page, "one-paragraph-folded");
  await open.click();
  await expect(said.getByText(words, { exact: true })).toBeVisible();
  await latest.click();
  await expect(latest).toBeHidden();
  await expect(answer.getByText(/线上缓存保持原样。$/)).toBeInViewport({ ratio: 1 });
});

test("终端接管后禁止继续发消息，强制新会话后恢复", async ({ page, request }) => {
  await page.goto("/c");
  await chat(page, "交给终端");
  const id = page.url().split("/").pop();
  const session = async () => (await (await request.get("/api/v1/threads/" + id)).json()).session.ID;
  const before = await session();
  await button(page, "终端接管").click();
  const ask = page.getByRole("dialog", { name: "在终端里继续" });
  await ask.getByRole("button", { name: "关闭" }).click();
  await expect(ask).toBeHidden();
  await expect(draft(page)).toBeEnabled();
  await button(page, "终端接管").click();
  await ask.getByRole("button", { name: "转到自己的终端" }).click();
  await expect(draft(page)).toBeDisabled();
  await expect(page.getByText("这条对话转到终端里继续了")).toBeVisible();
  await expect(draft(page)).toHaveAttribute("placeholder", "先点「交还给 Alex」，再在这里说");
  await button(page, "强制开启新会话").click();
  await chat(page, "恢复网页操作");
  expect(await session()).not.toBe(before);
  await expect(page.locator("[data-system-notice]").last()).toHaveText("已换新会话，原因是你选了重新开始。之前的内容没有带过去。");
});

test("已失效的对话链接不允许往未知会话派发", async ({ page }) => {
  await page.goto("/c/unknown");
  await expect(page.getByText(/对话加载失败|找不到对话/)).toBeVisible();
  await expect(draft(page)).toBeDisabled();
  await button(page, "新建对话").click();
  await expect(draft(page)).toBeEnabled();
});

test("首次详情仍在返回时任务完成，无需刷新就能看到唯一回复", async ({ page, request }) => {
  const started = await request.post("/api/v1/chat/send", {
    data: { prompt: "并行任务 [FAKE:APPROVAL]", harness: "fake" },
  });
  expect(started.ok()).toBeTruthy();
  const { thread_id } = await started.json();
  const path = "/api/v1/threads/" + thread_id;
  await expect.poll(async () => {
    const detail = await request.get(path);
    return (await detail.json()).session.Status;
  }).toBe("waiting_approval");
  await Promise.all([page.waitForResponse("**/api/v1/events"), page.goto("/c")]);
  await showAll(page);

  // Keep the real pre-completion snapshot in flight while the event stream
  // reports the answer. A refresh that reuses this GET will never see it.
  let held;
  await page.route("**" + path + "?*", (route) => { held = route; }, { times: 1 });
  await talk(page, /并行任务/).click();
  await expect.poll(() => Boolean(held)).toBe(true);
  const before = await held.fetch();
  const { approvals } = await before.json();
  const answer = page.locator("[data-turn-answer]").filter({ hasText: "ack: 并行任务" });
  try {
    expect(approvals).toHaveLength(1);
    const resolved = await request.post("/api/v1/approvals/" + approvals[0].ID + "/resolve", {
      data: { approved: true },
    });
    expect(resolved.ok()).toBeTruthy();
    await expect(answer).toBeVisible();
  } finally {
    await held.fulfill({ response: before });
  }
  const late = await held.request().response();
  if (late) {
    await late.finished();
  } else {
    // The client can abort the stale HTTP request before it has a response.
    expect(held.request().failure()?.errorText).toMatch(/abort|cancel/i);
  }
  await expect(answer).toHaveCount(1);
  await expect(page.locator("[data-approval-card]")).toHaveCount(0);
});

for (const action of ["应用到原目录", "丢掉"]) {
  test("同目录并行任务隔离，查看 Diff 并" + action, async ({ page, request }) => {
    test.slow(); // each look at a copy starts Git some forty times
    const repo = await mkdtemp(join(tmpdir(), "ux-git-"));
    const git = (...args) =>
      execFileSync(
        "git",
        [
          "-C",
          repo,
          "-c",
          "user.name=QA",
          "-c",
          "user.email=qa@example.invalid",
          "-c",
          "commit.gpgsign=false",
          ...args,
        ],
        { encoding: "utf8" },
      );
    try {
      git("init", "-q", "-b", "main");
      await writeFile(join(repo, "task.txt"), "original\n");
      git("add", "task.txt");
      git("commit", "-qm", "base");
      const started = await request.post("/api/v1/chat/send", {
        data: { prompt: "守候 [FAKE:APPROVAL]", cwd: repo, tier: "workhorse" },
      });
      expect(started.ok()).toBeTruthy();
      const guard = await started.json();
      await page.goto("/c");
      await page.locator("[data-workdir-trigger]").click();
      await page.getByRole("checkbox", { name: /在副本里改/ }).check();
      const path = page.getByLabel("自定义 Workdir 路径");
      await path.fill(repo);
      await path.press("Enter");
      await draft(page).fill("并行任务");
      const sent = page.waitForResponse("**/api/v1/chat/send");
      await button(page, "发送消息").click();
      const response = await sent;
      expect(response.ok(), await response.text()).toBeTruthy();
      const parallel = await response.json();
      expect(parallel.thread_id).not.toBe(guard.thread_id);
      expect(parallel.worktree_mode).toBe("auto");
      await expect(page).toHaveURL("/c/" + parallel.thread_id);
      await expect(page.getByText("ack: 并行任务")).toBeVisible();
      await expect(page.locator("[data-turn-answer]")).toHaveCount(1);
      await expect(page.locator("[data-tab-diff]")).toBeVisible();
      const worktree = git("worktree", "list", "--porcelain")
        .split("\n")
        .filter((line) => line.startsWith("worktree "))[1]
        .slice(9);
      expect(worktree).toContain("/nodes/local/worktrees/");
      await writeFile(join(worktree, "task.txt"), "after-review\n");
      if (action === "应用到原目录") git("-C", worktree, "commit", "-qam", "reviewed");
      await page.reload();
      await page.locator("[data-tab-diff]").click();
      await expect(page.locator("[data-diff-tab-panel]")).toContainText("after-review");
      await capture(page, "review-changes");
      // A search result in this very conversation brings the talk back to the front.
      await page.keyboard.press("Control+k");
      await searchBox(page).fill("并行任务");
      await page.getByRole("option").filter({ hasNotText: "助手" }).click();
      await expect(page.locator('[id^="reply-"]').filter({ hasText: "找到的这条" })).toBeInViewport();
      await page.locator("[data-tab-diff]").click();
      await button(page, "关闭代码改动标签").click();
      await button(page, "打开代码改动标签").click();
      if (action === "应用到原目录") {
        await button(page, "应用到原目录").click();
        await button(page, "确认应用").click();
        await expect(page.getByText("还有别的对话在你的目录里没做完").last()).toBeVisible();
        expect(await readFile(join(repo, "task.txt"), "utf8")).toBe("original\n");
        const path = "/api/v1/threads/" + guard.thread_id;
        const { approvals } = await (await request.get(path)).json();
        await request.post("/api/v1/approvals/" + approvals[0].ID + "/resolve", { data: { approved: true } });
        await expect.poll(async () => (await (await request.get(path)).json()).session.Status).toBe("completed");
        await expect.poll(() => readFile(join(repo, "task.txt"), "utf8"), { timeout: 40_000 }).toBe("after-review\n");
      } else {
        await button(page, "丢掉副本").click();
        const force = page.getByLabel(/同时丢弃副本独有的改动和提交/);
        await force.check();
        await button(page, "取消").click();
        await button(page, "丢掉副本").click();
        await expect.soft(force).not.toBeChecked({ timeout: 600 });
        await force.uncheck();
        await button(page, "确认丢掉").click();
        await expect(page.getByText(/没有丢掉/)).toBeVisible();
        await button(page, "丢掉副本").click();
        await expect(page.getByText("这些只在副本里，会一起丢掉：").locator("..")).toContainText("还没放回的改动：task.txt");
        await capture(page, "clean-by-force");
        await page.getByLabel(/同时丢弃副本独有的改动和提交/).check();
        await button(page, "确认丢掉").click();
        // Git can remove .git/worktrees between list's directory lookup
        // and open. Wait for the Hub receipt before checking the real refs.
        await expect(button(page, "丢掉副本")).toHaveCount(0, { timeout: 20_000 });
        expect(git("worktree", "list", "--porcelain")).not.toContain(worktree);
        expect(await readFile(join(repo, "task.txt"), "utf8")).toBe("original\n");
      }
      await expect(button(page, "丢掉副本")).toHaveCount(0, { timeout: 20_000 });
      await expect(button(page, "应用到原目录")).toHaveCount(0);
    } finally {
      await rm(repo, { recursive: true, force: true });
    }
  });
}

test("回复、对话编号复制与对话操作新建，剪贴板只写测试页内存", async ({ page }) => {
  await page.addInitScript(() =>
    Object.defineProperty(navigator, "clipboard", {
      value: {
        async writeText(text) {
          window.lastCopied = text;
        },
      },
    }),
  );
  await page.goto("/c");
  await showAll(page);
  await chat(page, "整理计划");
  await page.locator("[data-turn-answer]").hover();
  await button(page, "复制回复内容").click();
  expect(await page.evaluate(() => window.lastCopied)).toContain("ack: 整理计划");
  const row = talk(page, /整理计划/);
  // Once the turn is over the row changes its place in the list, and its menu closes.
  const id = page.url().split("/").pop();
  await expect.poll(async () => (await (await page.request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("completed");
  await expect(row).toHaveAccessibleName(/^(?!.*进行中)/);
  await act(page, row, "复制对话 ID");
  expect(await page.evaluate(() => window.lastCopied)).toBe(page.url().split("/").pop());
  await button(page, "新建对话").click();
  await expect(page).toHaveURL("/c");
});

test("这一轮什么都没改时没有撤销可点，本人之后自己提交的不动", async ({ page, request, hubHome }) => {
  const repo = await mkdtemp(join(hubHome, "ux-snapshot-"));
  const git = (...args) =>
    execFileSync("git", [
      "-C",
      repo,
      "-c",
      "user.name=QA",
      "-c",
      "user.email=qa@example.invalid",
      "-c",
      "commit.gpgsign=false",
      ...args,
    ]);
  try {
    git("init", "-q", "-b", "main");
    const file = join(repo, "test.txt");
    await writeFile(file, "before");
    git("add", "test.txt");
    git("commit", "-qm", "before");
    const res = await request.post("/api/v1/chat/send", {
      data: { prompt: "整理快照", cwd: repo, tier: "workhorse" },
    });
    const { thread_id, session_id } = await res.json();
    await page.goto("/c/" + thread_id);
    await expect(page.getByText(/ack: 整理快照/)).toBeVisible();
    expect(git("rev-parse", "refs/alex/turns/" + session_id + "/1^{tree}").toString()).toBe(
      git("rev-parse", "HEAD^{tree}").toString(),
    );
    await writeFile(file, "after");
    git("commit", "-qam", "after");
    const seen = await request.get(`/api/v1/sessions/${session_id}/worktree/diff`);
    expect(await seen.json()).toMatchObject({ files: [], can_undo: false });
    await page.reload();
    await more(page, "辅助信息与工程详情");
    await page.getByRole("tab", { name: /输出内容/ }).click();
    await expect(page.getByText("直接改在你的目录里")).toBeVisible();
    await expect(button(page, "撤销上轮")).toHaveCount(0);
    expect(await readFile(file, "utf8")).toBe("after");
  } finally {
    await rm(repo, { recursive: true, force: true });
  }
});

async function busyCheckout(page, request, hubHome) {
  test.slow();
  const repo = join(hubHome, "ledger");
  const git = (...args) => execFileSync("git", ["-C", repo, "-c", "user.name=QA", "-c", "user.email=qa@example.invalid", ...args]);
  execFileSync("git", ["init", "-q", "-b", "main", repo]);
  await writeFile(join(repo, "data.txt"), "base\n");
  git("add", ".");
  git("commit", "-qm", "base");
  const send = async (prompt) => {
    const response = await request.post("/api/v1/chat/send", { data: { prompt, cwd: repo, tier: "workhorse" } });
    expect(response.ok(), await response.text()).toBeTruthy();
    return (await response.json()).thread_id;
  };
  const id = await send("汇总本月账单");
  await page.goto("/c/" + id);
  await expect(page.getByText("ack: 汇总本月账单")).toBeVisible();
  const guard = await send("核对收据 [FAKE:APPROVAL]");
  return { repo, id, guard };
}

test("只有未跟踪的新文件时自动转副本并保留原型", async ({ page, request, hubHome }) => {
  const { repo, id } = await busyCheckout(page, request, hubHome);
  await writeFile(join(repo, "prototype.txt"), "sketch\n");
  await draft(page).fill("加上运费");
  const sent = page.waitForResponse("**/api/v1/chat/send");
  await button(page, "发送消息").click();
  expect(await (await sent).json()).toMatchObject({ thread_id: id, worktree_mode: "auto", queued: false });
  await expect(page.getByText(/目录正被「核对收据.*副本带上了当时未跟踪的新文件.*应用到原目录/).first()).toBeVisible();
  await expect(page.getByText("ack: 加上运费")).toBeVisible();
  await expect(page.locator("[data-directory-wait]")).toHaveCount(0);
  const detail = await (await request.get("/api/v1/threads/" + id)).json();
  expect(detail.copies).toHaveLength(1);
  expect(await readFile(join(detail.copies[0].worktree_path, "prototype.txt"), "utf8")).toBe("sketch\n");
  await capture(page, "untracked-copy");
});

test("目录排队能找到占用的对话，转副本不带走草稿", async ({ page, request, hubHome }) => {
  const { repo, id, guard } = await busyCheckout(page, request, hubHome);
  await writeFile(join(repo, "data.txt"), "draft\n");
  await draft(page).fill("加上运费");
  await button(page, "发送消息").click();
  const wait = page.locator("[data-directory-wait]");
  await expect(wait).toContainText("原目录未提交的改动不会带过去");
  await expect(wait).toContainText(/已等 \d+ 秒/);
  const link = wait.getByRole("link");
  await expect(link).toHaveAttribute("href", "/c/" + guard);
  await expect(link).toContainText("核对收据");
  await expect(wait).not.toContainText("已等 0 秒");
  await capture(page, "directory-wait");
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(button(page, "不等了，去副本做")).toBeInViewport();
  await capture(page, "directory-wait-mobile");
  await link.click();
  await expect(page).toHaveURL("/c/" + guard);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/c/" + id);
  await button(page, "不等了，去副本做").click();
  await expect(page.getByText("ack: 加上运费")).toBeVisible();
  await expect(wait).toHaveCount(0);
  const detail = await (await request.get("/api/v1/threads/" + id)).json();
  expect(detail.messages.filter(m => m.Content === "加上运费")).toHaveLength(1);
  expect(detail.copies).toHaveLength(1);
  expect(await readFile(join(detail.copies[0].worktree_path, "data.txt"), "utf8")).toBe("base\n");
  expect(await readFile(join(repo, "data.txt"), "utf8")).toBe("draft\n");
  await expect(page.getByText(/这轮在副本里做.*应用到原目录/).first()).toBeVisible();
  await capture(page, "directory-copy");
});
