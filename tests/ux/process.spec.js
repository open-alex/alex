import { laptop, connect, pair } from "./device.js";
import { test, expect, capture, settledPanel } from "./fixture.js";

// 对话页的过程：说明和操作交替，挨着的命令并成一行；做完收成「已工作多久」加结论，要本人知道的收起来也看得见。
test.use({ here: false, entry: "domain" });

const pane = (page) => page.locator("[data-talk]");
const trace = (page) => page.locator("[data-trace-disclosure]").last();
const head = (page) => trace(page).locator("[data-f=proc]");
const rows = (page) => trace(page).locator("[data-turn-progress], [data-trace-group], [data-steps] > .m > [data-trace-cmd], [data-steps] > .m > :is([data-trace-tool], [data-trace-edit])");
const rail = (page) => page.locator("[data-asks-rail]");

async function desk(request, site) {
  const active = [], device = await connect(site.hub, "laptop", await pair(request, "laptop"), { active_session_ids: active });
  const begin = async (prompt, thread_id) => {
    const sent = await request.post("/api/v1/chat/send", { data: { prompt, harness: "fake", thread_id } });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    const turn = await device.turn();
    active.push(turn.session_id);
    device.report(turn, "session.started", {});
    const step = (id, target, output, { status = "ok", took = 0, kind = "command", tool = "shell" } = {}) => {
      const started_at = new Date(Date.now() - took).toISOString();
      device.report(turn, "tool.started", { id, kind, tool, target, status: "running", started_at });
      if (output !== undefined) device.report(turn, "tool.completed", { id, kind, tool, target, output_preview: output, status, duration_ms: took, started_at, completed_at: new Date().toISOString() });
    };
    return {
      thread: turn.thread_id, step,
      writes: (text) => device.report(turn, "assistant.delta", { text }),
      ends: (text) => {
        active.length = 0;
        device.report(turn, "assistant.message", { text });
        device.report(turn, "session.completed", {});
      },
    };
  };
  return { begin, leave: () => device.leave() };
}

for (const width of [1440, 390]) {
  test(`过程按说明分组，做完收成一行加结论，失败和被拦下收起来也看得见 ${width}`, async ({ page, request, site }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width, height: 900 });
    const device = await desk(request, site);
    let turn = await device.begin("画像不要写成第一人称，也不要写成第三人称");
    turn.writes("先看草稿是从哪里生成的。");
    turn.step("a1", "grep -rn portrait internal/", "internal/hub/meet.go");
    turn.step("a2", "go test ./internal/hub -run Meet", "ok", { took: 1300 });
    turn.ends("已改成只写特征和事实，不出现「我、你、他、本人」。");
    const thread = turn.thread;
    await page.goto("/c/" + thread);
    await expect(head(page)).toHaveText(/^已工作 \d+ 秒$/);
    await expect(head(page)).toHaveAttribute("aria-expanded", "false");

    turn = await device.begin("每一页记录都要读全", thread);
    turn.writes("核对分页。");
    turn.step("b1", "python3 check_pages.py", "27 页，没有缺页", { took: 33_000 });
    turn.ends("27 页全部读完，**没有缺页**。\n\n- 第一页到第九页是二月的\n- 其余是三月的");

    turn = await device.begin("再跑一遍完整检查", thread);
    turn.writes("先看桌面和手机上的效果，再跑页面用例和后端检查。");
    turn.step("c1", "git diff --stat", "4 files changed");
    turn.step("c2", "npx playwright test portrait", "18 passed (1.3m)\nEXIT=0", { took: 280_000 });
    turn.step("c3", "go test ./internal/hub -run Portrait", "FAIL: 草稿没有交上来", { status: "error", took: 12_000 });
    turn.step("c4", "web/src/draft.tsx", "没有找到要改的那一段", { status: "error", kind: "file", tool: "Edit" });
    turn.step("c5", "rm -rf ../old-data", "没有点名这个目录", { status: "blocked" });
    turn.writes("第二次「重新认识」时草稿没有交上来，在看原因。");
    turn.step("c6", "go test ./internal/hub");
    await expect(head(page), "正在做的摊开着").toHaveAttribute("aria-expanded", "true");
    await expect(head(page)).toContainText("正在工作");
    await expect(rows(page)).toHaveText([
      "先看桌面和手机上的效果，再跑页面用例和后端检查。", /已运行 3 条命令\s*1 条退出码非 0/, /draft\.tsx.*未通过/, /rm -rf \.\.\/old-data.*被拦下/,
      "第二次「重新认识」时草稿没有交上来，在看原因。", /^正在运行 go test \.\/internal\/hub/,
    ]);
    await trace(page).locator("[data-trace-group]").click();
    const kids = trace(page).locator("[data-fold=group] [data-trace-cmd]");
    await expect(kids).toHaveCount(3);
    // 刚翻到最下面就点开，滚动比点击晚一步报上来。点开的那一行还在手指底下，不跟到最下面去。
    await settledPanel(trace(page));
    const under = await kids.nth(1).evaluate((el) => {
      const pane = el.closest("[data-talk]");
      pane.scrollTop = pane.scrollHeight;
      el.click();
      return el.getBoundingClientRect().top;
    });
    await expect(trace(page).locator("[data-shell-card]")).toContainText("18 passed");
    await settledPanel(trace(page));
    // 手机上翻到底，下面那一条「正在做」同时让开，位置跟着挪它那么高。
    expect(Math.abs((await kids.nth(1).boundingBox()).y - under), "点开的那一行不动").toBeLessThan(width === 390 ? 46 : 2);
    await capture(page, "working-" + width);

    turn.step("c6", "go test ./internal/hub", "ok", { took: 6_000 });
    turn.writes("都过了。");
    await capture(page, "writing-" + width);
    // 翻在上面看着的时候做完，不收走眼前的字；回到最新一行才收。
    await page.getByRole("button", { name: "滚动到最新消息" }).click();
    await expect(page.getByText("都过了。", { exact: true })).toBeInViewport();
    turn.ends("都过了。草稿已经能交上来。");
    await expect(page.locator("[data-live-activity]")).toHaveCount(0);
    await expect(head(page)).toHaveAttribute("aria-expanded", "false");
    await expect(head(page)).toHaveText(/^已工作 \d+ (秒|分钟)· 1 次失败· 1 次被拦下$/);
    await expect(head(page), "退出码不是 0 不算失败").not.toContainText("退出码");
    await expect(trace(page).locator("[data-blocked-step]")).toContainText("没有点名这个目录");
    await expect(trace(page).locator("[data-trace-cmd]")).toHaveCount(0);
    await expect(page.locator("[data-turn-answer]").last()).toHaveText("都过了。草稿已经能交上来。");
    await capture(page, "done-" + width);

    if (width === 390) return void await expect(rail(page), "手机上不放刻度").toHaveCount(0);
    const ticks = rail(page).getByRole("button");
    await expect(ticks).toHaveCount(3);
    await expect(ticks.last()).toHaveAttribute("aria-current", "true");
    await ticks.nth(1).hover();
    const peek = page.locator("[data-ask-peek]");
    await expect(peek).toContainText("每一页记录都要读全");
    await expect(peek).toContainText("27 页全部读完，没有缺页。");
    await settledPanel(rail(page));
    await capture(page, "peek");
    // 点了就到那一问；刻度跟着换。
    const second = page.locator("[data-user-message]").filter({ hasText: "每一页记录都要读全" });
    await page.setViewportSize({ width, height: 420 });
    await ticks.first().click();
    await expect(page.locator("[data-user-message]").first()).toBeInViewport();
    await expect(ticks.first()).toHaveAttribute("aria-current", "true");
    await ticks.nth(1).click();
    await expect(second).toBeInViewport({ ratio: 1 });
    await expect(ticks.nth(1)).toHaveAttribute("aria-current", "true");
    await page.mouse.move(800, 300);
    await expect(peek).toHaveCount(0);
    device.leave();
  });
}

test("对话按 720 像素阅读栏排版，正文、过程和命令输出各自保留字号和行距", async ({ page, request, site }) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  const device = await desk(request, site);
  const turn = await device.begin("跑一遍完整检查");
  turn.writes("先看改动。");
  for (const [id, target, took] of [["d1", "git diff --stat", 0], ["d2", "npm test", 15_000], ["d3", "go vet ./...", 0]]) turn.step(id, target, "ok", { took });
  turn.step("d4", "meet.go", "…", { kind: "file", tool: "Read" });
  turn.ends("都过了。\n\n第二段。\n\n- 第一项\n- 第二项\n\n最后一段。");
  await page.goto("/c/" + turn.thread);
  await head(page).click();
  const group = trace(page).locator("[data-trace-group]");
  await group.click();
  const kids = trace(page).locator("[data-fold=group] [data-trace-cmd]");
  await expect(kids.nth(1)).toHaveText(/^已在 15s 内运行 npm test/);
  await settledPanel(trace(page));
  const middle = (what) => what.evaluate((el) => { const r = el.getBoundingClientRect(); return r.top + r.height / 2; });
  const apart = async (a, b) => (await middle(b)) - (await middle(a));
  const near = (got, want, what) => expect.soft(Math.abs(got - want), `${what}：${got.toFixed(2)}，应为 ${want}`).toBeLessThanOrEqual(1);
  const answer = page.locator("[data-turn-answer]"), p = answer.locator("p"), li = answer.locator("li"), look = trace(page).locator("[data-steps] > .m > [data-trace-tool]");
  near((await page.locator("[data-talk] > div").boundingBox()).width, 720, "正文栏宽");
  await expect(page.locator("main .composer")).toHaveCSS("border-radius", "16px");
  await expect(page.locator("main .composer .send")).toHaveCSS("border-radius", "9px");
  await expect(trace(page).locator("[data-steps]")).toHaveCSS("border-left-width", "1px");
  expect.soft(await p.first().evaluate((el) => [getComputedStyle(el).fontSize, getComputedStyle(el).lineHeight])).toEqual(["15px", "25.05px"]);
  expect.soft(await group.evaluate((el) => [getComputedStyle(el).fontSize, getComputedStyle(el).lineHeight])).toEqual(["14px", "21px"]);
  near(await apart(p.nth(0), p.nth(1)), 40.05, "段到段");
  near(await apart(li.nth(0), li.nth(1)), 25.05, "列表项之间");
  near(await apart(li.nth(1), p.nth(2)), 32.55, "列表到下一段");
  near(await apart(trace(page).locator("[data-turn-progress] p"), group), 38, "说明到操作");
  near(await apart(group, kids.nth(0)), 33, "并成的一行到里面第一条");
  near(await apart(kids.nth(0), kids.nth(1)), 33, "里面两条之间");
  near(await apart(kids.nth(2), look), 37, "一组到下一行");
  await kids.nth(1).click();
  await settledPanel(trace(page));
  const card = trace(page).locator("[data-shell-card]"), row = await kids.nth(1).boundingBox(), at = await card.boundingBox();
  near(at.y - row.y - row.height, 12, "操作行到卡片");
  expect.soft(await card.locator("pre").evaluate((el) => [getComputedStyle(el).fontSize, getComputedStyle(el).lineHeight])).toEqual(["13px", "19.5px"]);
  await capture(page, "measured");
  device.leave();
});
