import { test, expect, capture } from "./fixture.js";
import { measure } from "./geometry.js";
import { execFileSync } from "node:child_process";
import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";

// Every page made from components/kit, with what its addresses open. A page joins the list with the change that moves it to the kit.
const PAGES = ["/automations", "/automations?view=waits", "/automations?view=waits&state=ended",
  "/nodes", "/nodes/:local", "/nodes/:local/sessions/codex/one", "/nodes?view=repo", "/nodes?view=repo&by=device", "/nodes?view=repo&by=project",
  "/health", "/health?view=use", "/health?view=day",
  ...["profile", "scope", "appearance", "language", "menu", "identity", "instructions", "desk", "permission", "skills", "market", "mcp", "hooks", "login", "backup", "migration"].map((part) => "/settings?section=" + part)];

test.use({ entry: "domain", volume: true });
test("每一页正文居中，标题、行、按钮落在左右两条线上，窄到手机宽到 2560 都一样", async ({ page, request, hubHome }) => {
  test.setTimeout(300_000);
  for (const data of [
    { name: "晨报", kind: "cron", schedule_expr: "0 9 * * 1-5", prompt: "看一遍昨晚的告警，写成三句话", tier: "workhorse", enabled: true },
    { name: "交周报", kind: "once", schedule_expr: "2037-01-02 20:00", prompt: "提醒我交周报", enabled: false },
  ]) expect((await request.post("/api/v1/triggers", { data })).ok()).toBeTruthy();
  // A device with two repositories on it, one of them in a project, and a session from another tool.
  const local = (await (await request.get("/api/v1/nodes")).json()).nodes[0].ID, headers = { "X-Alex-Web": "1" };
  for (const name of ["ledger", "notes"]) execFileSync("git", ["init", "-q", "-b", "main", join(hubHome, name)]);
  const told = join(hubHome, ".codex", "sessions", "2026", "12", "20");
  await mkdir(told, { recursive: true });
  await writeFile(join(told, "rollout-one.jsonl"), [
    { type: "session_meta", timestamp: "2026-12-20T12:00:00Z", payload: { id: "one", cwd: "/work", originator: "codex-tui", source: "cli" } },
    { type: "response_item", timestamp: "2026-12-20T12:00:00Z", payload: { type: "message", role: "user", id: "u", content: [{ type: "input_text", text: "核对上个月的账" }] } },
    { type: "response_item", timestamp: "2026-12-20T12:01:00Z", payload: { type: "message", role: "assistant", id: "a", content: [{ type: "output_text", text: "对过了，差一笔。" }] } },
  ].map((line) => JSON.stringify(line)).join("\n") + "\n");
  for (const [to, data] of [
    ["projects/map", { Action: "scan", Nodes: [local] }],
    ["projects", { name: "记账", description: "", mission_ids: [], folders: [{ node_id: local, path: join(hubHome, "ledger") }] }],
    [`nodes/${local}/sessions`, {}],
  ]) expect((await request.post("/api/v1/" + to, { headers, data })).ok(), to).toBeTruthy();
  const off = [];
  for (const path of PAGES.map((path) => path.replace(":local", local))) {
    await page.goto(path);
    await expect(page.locator(".k-page"), path).toBeVisible();
    await expect(page.getByText(/加载中|Loading/), path).toHaveCount(0);
    for (const width of [1280, 1440, 1920, 2560, 390]) {
      await page.setViewportSize({ width, height: 900 });
      await page.evaluate(() => Promise.all(document.getAnimations().filter((a) => a.timeline === document.timeline).map((a) => a.finished.catch(() => {}))));
      for (const what of await page.evaluate(measure)) off.push(`${path} ${width}px ${what}`);
    }
    await capture(page, path.replace(/\W+/g, "-"));
  }
  expect(off).toEqual([]);
  // And it does see one: pushed 6px aside, the page is off.
  await page.goto("/automations");
  await expect(page.locator(".k-column").first()).toBeVisible();
  await page.addStyleTag({ content: ".k-column { translate: 6px 0 }" });
  expect(await page.evaluate(measure)).not.toEqual([]);
});
