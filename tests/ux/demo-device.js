import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test, capture, expect } from "./fixture.js";

// Inspect the complete page, including titles and the conversation behind a
// drawer. Preserve the unmodified screenshot even when the assertion fails.
export async function captureProof(page, name) {
  await capture(page, name);
  expect(await page.locator("body").innerText()).not.toMatch(/\bfake\b|\bcwd=|\back:|\b(?:thr|ses|mis|mbx|cmd|msg)_[a-z0-9]{16,}|\/private\/var\/folders\//i);
}

// Exercise the normal local device, CLI adapter and MCP shim. The test plan
// lives only in its temporary HOME, separate from the user's actual request.
const standIn = `#!${process.execPath}
const fs = require("node:fs");
const args = process.argv;
const emit = (record) => console.log(JSON.stringify(record));
if (!args.includes("-p")) { console.log("offline"); process.exit(0); }
const plan = JSON.parse(fs.readFileSync(__dirname + "/example.json", "utf8"));
if (args.includes("--no-session-persistence")) {
  emit({ type: "result", result: JSON.stringify({ title: plan.title }) });
  process.exit(0);
}
if (!args.at(-1).includes(plan.prompt)) throw Error("the complete request did not reach the executor");
emit({ type: "system", subtype: "init", session_id: "example", permissionMode: "auto" });
if (plan.goal) {
  const peer = JSON.parse(fs.readFileSync(args[args.indexOf("--mcp-config") + 1], "utf8")).mcpServers.alex;
  const params = { name: "alex_owner_request", arguments: { action: "goal", goal: plan.goal, milestones: plan.milestones } };
  const input = [["initialize", {}], ["tools/call", params]]
    .map(([method, params], i) => JSON.stringify({ jsonrpc: "2.0", id: i + 1, method, params }) + "\\n").join("");
  require("node:child_process").execFileSync(peer.command, peer.args, { input, env: { ...process.env, ...peer.env } });
  // Keep the real process alive until the owner stops it.
  setTimeout(() => process.exit(1), 75000);
} else {
  emit({ type: "result", result: plan.reply });
}
`;

export const example = test.extend({
  claude: standIn,
  sealed: true,
  prepare: async ({ request, hubHome }, use) => {
    const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } });
    expect(tier.ok(), await tier.text()).toBeTruthy();
    await use((plan) => writeFile(join(hubHome, "example.json"), JSON.stringify(plan)));
  },
});
