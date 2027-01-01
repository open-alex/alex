import { test, expect, capture, settledPanel } from "./fixture.js";
import { more } from "./home.js";
import { part } from "./items.js";

// The Hub creates and settles both actual tasks. Only the CLI is synthetic.
const claude = `#!${process.execPath}
const prompt = process.argv.at(-1);
if (!process.argv.includes("-p")) { console.log("qa"); process.exit(0); }
const plan = process.argv.includes("plan");
const retry = prompt.includes("修正版本再复验");
const reply = plan ? prompt.includes("新版通过")
  ? { action: "ready", summary: "版本复验完成" }
  : { action: "work", task: prompt.includes("版本落后") ? "修正版本再复验" : "检查版本", check: "版本与发布记录一致" }
  : retry ? { action: "passed", summary: "已修正版本", evidence: "新版通过" }
          : { action: "failed", summary: "版本和记录不一致", evidence: "版本落后 [旧版](./log.md)" };
const emit = value => console.log(JSON.stringify(value));
emit({type:"system",subtype:"init",session_id:"native-qa-"+process.pid});
if (!plan) {
  const tool = retry ? "read-new" : "read-old";
  emit({type:"assistant",message:{id:"inspect-" + tool,content:[{type:"tool_use",id:tool,name:"Read",input:{file_path:retry?"新版.md":"旧版.md"}}]}});
  emit({type:"user",message:{role:"user",content:[{type:"tool_result",tool_use_id:tool,content:"版本已读"}]}});
}
emit({type:"assistant",message:{content:[{type:"text",text:JSON.stringify(reply)}]}});
emit({type:"result",is_error:false,result:JSON.stringify(reply),usage:{input_tokens:10,output_tokens:2}});
`;

test.use({ entry: "domain", claude, sealed: true });
test("从对话和任务详情回看两次真实执行，原会话、工具和草稿不串", async ({ page, request, hubHome, site }) => {
  test.setTimeout(65000);
  const post = async (route, data) => {
    const response = await request.post("/api/v1/" + route, { data });
    expect(response.ok(), await response.text()).toBeTruthy();
    return response.json();
  };
  const { mission } = await post("missions", { title: "版本核对", goal: "核实要发布的版本" });
  const route = "missions/" + mission.ID;
  await post(route + "/advance", { revision: 1, request_id: "test-run", harness: "cc", node: "local", cwd: hubHome, steps: 2 });
  const read = async () => (await request.get("/api/v1/" + route)).json();
  await expect.poll(async () => (await read()).mailbox.at(-1)?.advance?.state, { timeout: 30000 }).toBe("ready");
  await site.restart();
  const { tasks, mailbox, task_sessions: sessions } = await read();
  expect(tasks.map(t => t.Status)).toEqual(["failed", "done"]);
  const works = mailbox.filter(it => it.advance?.phase === "work");
  expect(works).toHaveLength(2);
  const from = "/c/" + mailbox.at(-1).thread_id;
  const draft = "先跟交付同学确认版本";
  const compose = page.locator("main textarea:visible").first();
  for (const [i, width] of [1440, 390].entries()) {
    const work = works[i], task = tasks[i];
    expect(work.advance.task_id).toBe(task.ID);
    expect(sessions[task.ID]).toMatchObject({
      thread_id: work.thread_id, session_id: work.session_id, reply_id: work.reply_message_id, harness: "cc",
    });
    const to = "/c/" + work.thread_id + "?reply=" + work.reply_message_id;
    const open = async row => {
      await expect(row).toContainText(task.Title);
      await expect(row).toContainText(i ? "已完成" : "没做完");
      const details = row.locator("[data-task-session]");
      await details.locator("summary").click();
      await expect(details.locator("code")).toHaveText(work.session_id);
      await expect(details).toContainText("Claude Code");
      await expect(details).not.toContainText("native-qa-");
      await expect.poll(() => details.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      const link = row.getByRole("link", { name: "查看原回复", exact: true });
      await expect(link).toHaveAttribute("href", to);
      return link;
    };
    await page.setViewportSize({ width, height: 900 });
    await page.goto(from);
    await compose.fill(draft);
    await compose.blur();
    await more(page, "任务详情");
    const panel = page.locator("[data-work-panel]");
    await expect(panel.locator("[data-subtask]")).toHaveCount(2);
    await expect(panel.locator("[data-task-outcome]")).toContainText("版本复验完成");
    await expect(panel.getByText("版本复验完成", { exact: true })).toHaveCount(1);
    const link = await open(panel.locator("[data-subtask]").nth(i));
    await link.scrollIntoViewIfNeeded();
    await settledPanel(panel, { parentDialog: true });
    await capture(page, "task-detail-" + width);
    await link.click();
    await expect(page).toHaveURL(to);
    await expect(page.locator('.rsheet[aria-label="现在"]')).toHaveCount(0);
    const target = page.locator("#reply-" + work.reply_message_id + ".is-highlighted");
    const details = target.locator("[data-task-session]");
    await expect(details).toHaveAttribute("data-task-session", task.ID);
    await details.locator("summary").click();
    await expect(details.locator("code")).toHaveText(work.session_id);
    const steps = target.locator("[data-trace-disclosure]");
    const button = steps.locator("button[aria-expanded]").first();
    if ((await button.getAttribute("aria-expanded")) === "false") await button.click();
    await expect(steps.locator("[data-trace-status]").filter({hasText: i ? "新版.md" : "旧版.md"})).toBeVisible();
    await settledPanel(steps);
    await expect(steps).not.toContainText(i ? "旧版.md" : "新版.md");
    await expect(target.locator("[data-turn-answer]")).toContainText(i ? "新版通过" : "版本落后");
    await expect(target.locator("[data-turn-answer]")).not.toContainText('"action"');
    if (i === 0) {
      await expect(target.locator("[data-turn-answer]")).toContainText("[旧版](./log.md)");
      await expect(target.locator("[data-turn-answer] a")).toHaveCount(0);
    }
    await expect(details).toContainText("local");
    const raw = target.locator(".ax-run-raw");
    await expect(raw.locator("pre")).toBeHidden();
    await expect(details).toBeInViewport();
    await capture(page, "in-chat-" + width);
    await raw.locator("summary").click();
    await expect(raw.locator("pre")).toHaveText(work.result);
    await page.goBack();
    await expect(page).toHaveURL(from);
    await expect(compose).toHaveValue(draft);
    await page.goto("/" + route);
    const run = await part(page, "进展");
    await expect(run.locator("[data-subtask]")).toHaveCount(2);
    const session = run.locator("[data-subtask]").nth(i).locator("[data-task-session]");
    await expect(session).toContainText(work.session_id);
    await expect(session).toContainText("Claude Code");
  }
  await page.route("**/api/v1/" + route, async route => {
    const resp = await route.fetch();
    const data = await resp.json();
    delete data.task_sessions;
    await route.fulfill({ response: resp, json: data });
  });
  await page.reload();
  await expect((await part(page, "进展")).locator("[data-subtask]")).toHaveCount(2);
  await expect(page.locator("[data-subtask] a, [data-task-session]")).toHaveCount(0);
});
