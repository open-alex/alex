import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { openFixtureDatabase } from "./fixture-db.js";
import { test, expect, capture } from "./fixture.js";
import { part } from "./items.js";

// A wait set by a sentence of his, which ends long before the ones that come after it.
const original = "等依赖升级那条做完，再核对更新说明。";
const action = "核对更新说明并起草公告";
const claude = `#!${process.execPath}
const args = process.argv;
if (!args.includes("-p")) { console.log("qa"); process.exit(0); }
const fs = require("node:fs");
const alex = JSON.parse(fs.readFileSync(args[args.indexOf("--mcp-config")+1],"utf8")).mcpServers.alex;
const request = {action:"wait", until:"conversation", thread_id:fs.readFileSync(__dirname+"/dependency","utf8"), then:${JSON.stringify(action)}};
console.log(JSON.stringify({type:"system",subtype:"init",session_id:"wait-test",permissionMode:"auto"}));
const input = [["initialize",{}],["tools/call",{name:"alex_owner_request",arguments:request}]].map(([method,params],i)=>JSON.stringify({jsonrpc:"2.0",id:i+1,method,params})+"\\n").join("");
require("node:child_process").execFileSync(alex.command,alex.args,{input,env:{...process.env,...alex.env}});
console.log(JSON.stringify({type:"result",result:"好的。",usage:{input_tokens:5,output_tokens:2}}));`;
const LATER = 55;

test.use({ entry: "domain", claude, sealed: true });
test("结束了的等待不再随进度下发，早先的回执、事项和历史照样看得到", async ({ page, request, hubHome }) => {
  const headers = { "X-Alex-Web": "1" };
  const post = async (path, data) => {
    const res = await request.post("/api/v1/" + path, { headers, data });
    expect(res.ok(), await res.text()).toBeTruthy();
    return res.json();
  };
  const progress = async () => (await request.get("/api/v1/progress", { headers })).json();
  const first = (await post("chat/send", { prompt: "依赖升级 [FAKE:APPROVAL]", harness: "fake" })).thread_id;
  await writeFile(join(hubHome, "dependency"), first);
  expect((await request.put("/api/v1/tiers/workhorse", { headers, data: { candidates: [{ harness: "cc" }], is_default: true } })).ok()).toBeTruthy();
  await page.goto("/c");
  await page.locator("main .composer-editor [role=textbox]:visible").fill(original);
  await page.getByRole("button", { name: "发送消息", exact: true }).click();
  const receipt = page.locator("[data-owner-receipt]").filter({ hasText: action });
  await expect(receipt.locator("[data-wait-original]")).toContainText(original);
  const conversation = page.url();
  const wait = (await progress()).conditions.find((it) => it.after_thread_id === first);
  const row = (await progress()).waiting.find((it) => it.mission_id === wait.mission_id);
  await post(`missions/${wait.mission_id}/cancel-wait`, { generation: row.generation });
  await expect.poll(async () => (await progress()).ended_waits).toBe(1);

  // As many again as a few days bring, each for something else.
  const other = (await post("missions", { title: "每天看一眼", goal: "每天看一眼" })).mission.ID;
  const db = openFixtureDatabase(join(hubHome, "alex.db"));
  const later = db.prepare(`INSERT INTO triggers(id,agent_id,mission_id,name,kind,schedule_expr,prompt,target_node,enabled,next_run_at,last_error,last_run_at)
    SELECT 'trg_7'||printf('%025d',?), agent_id, ?, name, kind, '{"kind":"time","at":"2027-01-01T00:00:00Z"}', '再看一眼', target_node, 0, next_run_at, '', last_run_at FROM triggers WHERE id=?`);
  for (let i = 0; i < LATER; i++) later.run(i, other, wait.id);
  db.close();
  const now = await progress();
  expect(now.ended_waits).toBe(LATER + 1);
  expect(now.conditions).toEqual([]);

  await page.goto(conversation);
  await expect(receipt.locator("[data-wait-original]"), "回执下面还有本人原话").toContainText(original);
  await page.goto("/");
  await expect(receipt.locator("[data-wait-original]"), "总台上也有").toContainText(original);
  await page.goto("/missions/" + wait.mission_id);
  const run = await part(page, "进展");
  await run.getByText("早先等过的").click();
  await expect(run.locator("[data-wait-context=cancelled]").first()).toContainText(action);
  await capture(page, "mission");

  await page.goto("/automations?view=waits");
  const history = page.locator("[data-mission-waits]");
  await history.getByRole("radio", { name: `已结束 ${LATER + 1}` }).click();
  await expect(history.locator("[data-wait-context=cancelled]")).toHaveCount(50);
  await history.getByRole("button", { name: `更早的 ${LATER - 49} 条` }).click();
  await expect(history.locator("[data-wait-context=cancelled]")).toHaveCount(LATER + 1);
  await expect(history).toContainText(action);
  await expect(history.getByRole("button", { name: "更早的" })).toHaveCount(0);
  await capture(page, "history");
});
