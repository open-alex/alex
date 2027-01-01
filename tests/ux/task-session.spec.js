import { test, expect, capture, settledPanel } from "./fixture.js";
import { info } from "./home.js";
import { openedItem, part } from "./items.js";

// The Hub dispatches and settles both instructions. Only the CLI is synthetic.
const claude = `#!${process.execPath}
const prompt = process.argv.at(-1);
if (!process.argv.includes("-p")) { console.log("qa"); process.exit(0); }
const again = prompt.includes("修正版本再复验");
const text = again ? "新版通过，已修正版本" : "版本和记录不一致，旧版落后";
const emit = value => console.log(JSON.stringify(value));
emit({type:"system",subtype:"init",session_id:"native-qa-"+process.pid});
const tool = again ? "read-new" : "read-old";
emit({type:"assistant",message:{id:"inspect-" + tool,content:[{type:"tool_use",id:tool,name:"Read",input:{file_path:again?"新版.md":"旧版.md"}}]}});
emit({type:"user",message:{role:"user",content:[{type:"tool_result",tool_use_id:tool,content:"版本已读"}]}});
emit({type:"assistant",message:{content:[{type:"text",text}]}});
emit({type:"result",is_error:false,result:text,usage:{input_tokens:10,output_tokens:2}});
`;

test.use({ entry: "domain", claude, sealed: true });
test("从对话和事项页回看两次真实执行，回复、工具和草稿不串", async ({ page, request, hubHome, site }) => {
  test.setTimeout(65000);
  const post = async (route, data) => {
    const response = await request.post("/api/v1/" + route, { data });
    expect(response.ok(), await response.text()).toBeTruthy();
    return response.json();
  };
  const { mission } = await post("missions", { title: "版本核对", goal: "核实要发布的版本" });
  const route = "missions/" + mission.ID;
  const read = async () => (await request.get("/api/v1/" + route)).json();
  const asked = ["检查版本", "修正版本再复验"];
  for (const [i, instruction] of asked.entries()) {
    await post(route + "/instruct", { instruction, harness: "cc", node: "local", cwd: hubHome });
    await expect.poll(async () => (await read()).mailbox[i]?.status, { timeout: 30000 }).toBe("done");
  }
  await site.restart();
  const { mailbox: works } = await read();
  expect(works.map((it) => it.instruction)).toEqual(asked);
  const from = "/c/" + works.at(-1).thread_id;
  const draft = "先跟交付同学确认版本";
  const compose = page.locator("main .composer-editor [role=textbox]:visible").first();
  for (const [i, width] of [1440, 390].entries()) {
    const work = works[i];
    const to = "/c/" + work.thread_id + "?reply=" + work.reply_message_id;
    await page.setViewportSize({ width, height: 900 });
    await page.goto(from);
    await compose.fill(draft);
    await compose.blur();
    await (await info(page)).locator(`a[href="/${route}"]`).first().click();
    await expect(page).toHaveURL(new RegExp("/" + route));
    const row = (await part(page, "进展")).locator(`[data-mail="${work.id}"]`);
    await expect(row).toContainText(asked[i]);
    await row.getByRole("button", { name: "执行详情" }).click();
    await expect(row.locator("[data-execution-result]")).toHaveText(work.result);
    expect(await openedItem(page).evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    const link = row.getByRole("link", { name: "定位回复", exact: true });
    await expect(link).toHaveAttribute("href", to);
    await link.scrollIntoViewIfNeeded();
    await settledPanel(openedItem(page));
    await capture(page, "item-" + width);
    await link.click();
    await expect(page).toHaveURL(to);
    const target = page.locator("#reply-" + work.reply_message_id + ".is-highlighted");
    const steps = target.locator("[data-trace-disclosure]");
    const button = steps.locator("button[aria-expanded]").first();
    if ((await button.getAttribute("aria-expanded")) === "false") await button.click();
    await expect(steps.locator("[data-trace-status]").filter({hasText: i ? "新版.md" : "旧版.md"})).toBeVisible();
    await settledPanel(steps);
    await expect(steps).not.toContainText(i ? "旧版.md" : "新版.md");
    await expect(target.locator("[data-turn-answer]")).toHaveText(work.result);
    await capture(page, "in-chat-" + width);
    await page.goto(from);
    await expect(compose).toHaveValue(draft);
  }
});
