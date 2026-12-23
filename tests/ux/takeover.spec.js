import { spawnSync } from "node:child_process";
import { mkdir, readdir, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test as base, expect, capture } from "./fixture.js";

const id = "0b7a51c6-6f0e-4d7b-9d0c-1f2e3d4c5b6a";

// Keeps its records the way claude does: below its settings directory, and only
// found again from the directory the session began in.
const claude = `#!/bin/sh
[ "$1" = --version ] && { echo "2.1.0 (Claude Code)"; exit; }
records="\${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects/$(pwd | tr -c 'a-zA-Z0-9\\n' -)"
if [ "$1" = --resume ]; then
  [ -f "$records/$2.jsonl" ] || { echo "No conversation found with session ID: $2"; exit 1; }
  echo "接上了 $2"
  exit
fi
mkdir -p "$records"
id=${id}
printf '{"type":"user","cwd":"%s","sessionId":"%s"}\\n' "$(pwd)" "$id" > "$records/$id.jsonl"
printf '{"type":"system","subtype":"init","session_id":"%s"}\\n' "$id"
echo '{"type":"assistant","message":{"content":[{"type":"text","text":"写好了"}]}}'
echo '{"type":"result","result":"写好了"}'
`;

// This device may only work in one directory, so each session gets settings of its own.
const test = base.extend({
  hubHome: async ({ hubHome: home }, use) => {
    const [device, work, scratch] = ["nodes/local", "work", "scratch"].map((name) => join(home, name));
    for (const dir of [device, work, scratch]) await mkdir(dir, { recursive: true });
    await writeFile(join(device, "workspace-grant.json"), JSON.stringify({ work_root: work, scratch_root: scratch }));
    await use(home);
  },
});
test.use({ entry: "domain", claude });

async function written(page, request, hubHome) {
  expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } })).ok()).toBeTruthy();
  const sent = await request.post("/api/v1/chat/send", { data: { prompt: "写一份说明", cwd: join(hubHome, "work"), tier: "workhorse" } });
  expect(sent.ok(), await sent.text()).toBeTruthy();
  const thread = (await sent.json()).thread_id;
  await page.goto("/c/" + thread);
  await expect(page.getByText("写好了")).toBeVisible();
  return thread;
}

async function commandOnPage(page) {
  await page.getByRole("button", { name: "辅助信息与工程详情" }).click();
  const title = page.getByText("终端接管命令", { exact: true });
  await title.scrollIntoViewIfNeeded();
  return (await title.locator("..").locator("pre").first().innerText()).trim();
}

// A terminal of its own: another directory, and nothing the service was started with.
function terminal(command, hubHome) {
  const run = spawnSync("/bin/sh", ["-c", command], { cwd: "/", encoding: "utf8", env: { HOME: hubHome, PATH: hubHome + ":/usr/bin:/bin" } });
  return run.stdout + run.stderr;
}

for (const width of [390, 1440]) {
  test(width + "px 复制终端接管命令，在一个新终端里就能接上原来的对话", async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 900 });
    await written(page, request, hubHome);
    await page.getByRole("button", { name: "终端接管" }).click();
    await expect(page.getByText("已进入终端接管态")).toBeVisible();

    const command = await commandOnPage(page);
    await expect(page.getByText("会回到原来的目录接上这段对话")).toBeVisible();
    await capture(page, "command");

    expect(terminal(command, hubHome)).toContain("接上了 " + id);

    const managed = join(hubHome, "nodes", "local", "managed");
    for (const session of await readdir(managed)) await rm(join(managed, session, "state", "projects"), { recursive: true });
    expect(terminal(command, hubHome)).toContain("找不到这段对话的记录");
  });
}

test("直接在终端里运行接管命令，网页马上显示已接管，也不再往里写", async ({ page, request, hubHome }) => {
  const thread = await written(page, request, hubHome);
  const command = await commandOnPage(page);
  await expect(page.getByText("已进入终端接管态")).toBeHidden();
  expect(terminal(command, hubHome)).toContain("接上了 " + id);
  await expect(page.getByText("已进入终端接管态")).toBeVisible();
  await capture(page, "taken-over");

  const more = await request.post("/api/v1/chat/send", { data: { prompt: "再来一句", thread_id: thread, tier: "workhorse" } });
  expect(more.ok(), await more.text()).toBeFalsy();
  expect(terminal(command, hubHome)).toContain("接上了 " + id); // once more, from another window
  await page.reload();
  await expect(page.getByText(/接管态（Hub 停止继续写入）/)).toHaveCount(1);
});
