import { spawnSync } from "node:child_process";
import { mkdir, readdir, readFile, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test as base, expect, capture, settledPanel } from "./fixture.js";
import { fillLocalSlots, more, toTerminal, waits, info } from "./home.js";

const id = "0b7a51c6-6f0e-4d7b-9d0c-1f2e3d4c5b6a";

// Keeps its records the way claude does: below its settings directory, and only
// found again from the directory the session began in. A terminal and Alex that
// go on with the same one add to the same file.
const claude = `#!/bin/sh
[ "$1" = --version ] && { echo "2.1.0 (Claude Code)"; exit; }
records="\${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects/$(pwd | tr -c 'a-zA-Z0-9\\n' -)"
if [ "$1" = --resume ]; then
  [ -f "$records/$2.jsonl" ] || { echo "No conversation found with session ID: $2"; exit 1; }
  echo "接上了 $2"
  printf '{"type":"user","message":{"content":"在终端里说的"}}\\n' >> "$records/$2.jsonl"
  exit
fi
mkdir -p "$records"
id=${id}
for arg; do
  [ "$before" = --resume ] && grep -q 在终端里说的 "$records/$arg.jsonl" && knows=1
  before=$arg
done
if [ "$knows" ]; then
  printf '{"type":"system","subtype":"init","session_id":"%s"}\\n' "$id"
  echo '{"type":"assistant","message":{"content":[{"type":"text","text":"终端里那句我看到了"}]}}'
  echo '{"type":"result","result":"终端里那句我看到了"}'
  exit
fi
printf '{"type":"user","cwd":"%s","sessionId":"%s"}\\n' "$(pwd)" "$id" > "$records/$id.jsonl"
printf '{"type":"system","subtype":"init","session_id":"%s"}\\n' "$id"
case "$*" in *写很久*)
  # Told to stop, it writes on until the file "let-go" exists, as a program that saves its work does.
  trap 'stop=1' INT TERM
  until [ "$stop" ] && [ -f let-go ] || [ ! -f "$0" ]; do echo . >> writes; sleep 0.1; done
  exit 130
esac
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
test.use({ initialPermission: "auto", entry: "domain", claude });

async function begun(page, request, hubHome, prompt) {
  expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } })).ok()).toBeTruthy();
  const sent = await request.post("/api/v1/chat/send", { data: { prompt, cwd: join(hubHome, "work"), tier: "workhorse" } });
  expect(sent.ok(), await sent.text()).toBeTruthy();
  const thread = (await sent.json()).thread_id;
  await page.goto("/c/" + thread);
  return thread;
}

async function written(page, request, hubHome) {
  const thread = await begun(page, request, hubHome, "写一份说明");
  await expect(page.getByText("写好了")).toBeVisible();
  return thread;
}

async function commandOnPage(page) {
  const side = await info(page), part = side.getByRole("button", { name: /^终端接管命令/ });
  if ((await part.getAttribute("aria-expanded")) !== "true") await part.click();
  const command = side.locator("pre").first();
  await command.scrollIntoViewIfNeeded();
  return (await command.innerText()).trim();
}

// A terminal of its own: another directory, and nothing the service was started with.
function terminal(command, hubHome) {
  const run = spawnSync("/bin/sh", ["-c", command], { cwd: "/", encoding: "utf8", env: { HOME: hubHome, PATH: hubHome + ":/usr/bin:/bin" } });
  return run.stdout + run.stderr;
}

for (const width of [390, 1440]) {
  test(width + "px 复制终端接管命令，在一个新终端里就能接上原来的对话", async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
    await written(page, request, hubHome);
    await more(page, "终端接管");
    const ask = page.getByRole("dialog", { name: "在终端里继续" });
    await expect(ask).toContainText("node resume");
    // 这台设备限定了目录，不给网页终端，写明为什么。
    await expect(ask).toContainText("限定了工作目录，没有开放网页终端");
    await expect(ask.getByRole("button", { name: "在这里接管" })).toBeDisabled();
    await settledPanel(ask);
    await capture(page, "ask-idle");
    await ask.getByRole("button", { name: "复制命令" }).click();
    await expect(ask).toBeHidden();
    // 只拿了命令，对话没有停。
    await expect(page.locator("[data-in-terminal]")).toHaveCount(0);
    await expect(page.locator("main .composer-editor [role=textbox]:visible")).toBeEnabled();

    const command = await commandOnPage(page);
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(command);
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
  const card = page.locator("[data-in-terminal]");
  await expect(card).toBeHidden();
  expect(terminal(command, hubHome)).toContain("接上了 " + id);
  await expect(card).toBeVisible();
  await capture(page, "taken-over");

  const more = await request.post("/api/v1/chat/send", { data: { prompt: "再来一句", thread_id: thread, tier: "workhorse" } });
  expect(more.ok()).toBeFalsy();
  expect(await more.text()).toContain("交还给 Alex");
  expect(terminal(command, hubHome)).toContain("接上了 " + id); // once more, from another window
  await page.reload();
  await expect(page.getByText("这条对话转到终端里继续了，Alex 不再往里写。")).toHaveCount(1);
  await expect(page.locator("body")).not.toContainText(/detached_external|接管态/);
});

for (const width of [390, 1440]) {
  test(width + "px 在终端里说过几句以后交还给 Alex，回到网页接着说，它还知道终端里的话", async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 900 });
    const thread = await written(page, request, hubHome);
    const session = async () => (await (await request.get("/api/v1/threads/" + thread)).json()).session.ID;
    const before = await session();
    expect(terminal(await commandOnPage(page), hubHome)).toContain("接上了 " + id);
    await page.reload();

    const card = page.locator("[data-in-terminal]");
    await expect(card).toContainText("终端里说的不会显示在这里");
    await expect(card).toBeInViewport({ ratio: 1 });
    const draft = page.locator("main .composer-editor [role=textbox]:visible");
    await expect(draft).toBeDisabled();
    await capture(page, "in-terminal");
    await card.getByRole("button", { name: "交还给 Alex" }).click();
    await expect(card).toBeHidden();
    await expect(page.getByText("这条对话交还给 Alex 了")).toBeVisible();

    await draft.fill("刚才在终端里说了什么");
    await draft.press("Enter");
    await expect(page.getByText("终端里那句我看到了")).toBeVisible();
    expect(await session()).toBe(before);
    await capture(page, "handed-back");
  });
}

for (const width of [390, 1440]) {
  test(width + "px 正在写的时候点终端接管，先把这一轮停下，停好了才给出命令", async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 900 });
    await begun(page, request, hubHome, "写很久");
    const writes = async () => (await readFile(join(hubHome, "work", "writes"), "utf8").catch(() => "")).length;
    await expect.poll(writes).toBeGreaterThan(0);
    await more(page, "终端接管");
    const ask = page.getByRole("dialog", { name: "在终端里继续" });
    await settledPanel(ask);
    await capture(page, "ask-busy");
    await ask.getByRole("button", { name: "关闭" }).click();
    await expect(ask).toBeHidden();
    const sofar = await writes();
    await expect.poll(writes).toBeGreaterThan(sofar + 3); // 取消了，它接着写
    await toTerminal(page);

    const card = page.locator("[data-in-terminal]");
    await expect(card.getByRole("status")).toHaveText("正在停止。停下以后，这里给出终端命令。");
    await expect(card).not.toContainText("node resume");
    await capture(page, "stopping");
    const side = await info(page);
    await side.getByRole("button", { name: /^终端接管命令/ }).click();
    await expect(page.getByText("停下以后，这里给出终端命令。")).toHaveCount(2);
    await expect(page.locator("pre").filter({ hasText: "node resume" })).toHaveCount(0);
    await writeFile(join(hubHome, "work", "let-go"), "");

    await expect(page.getByText("这一轮已停下。这条对话转到终端里继续了，Alex 不再往里写。")).toBeAttached();
    await expect(card.getByRole("status")).toHaveCount(0);
    await expect(card).toContainText("node resume");
    const before = await writes();
    expect(terminal((await card.locator("pre").filter({ hasText: "node resume" }).innerText()).trim(), hubHome)).toContain("接上了 " + id);
    expect(await writes()).toBe(before);
    await page.reload();
    await expect(card).toContainText("node resume");
    await capture(page, "stopped");
  });
}

base("还没轮到的那句话在终端接管时留着，交还给 Alex 后接着处理", async ({ page, request }) => {
  const busy = await fillLocalSlots(request);
  const sent = await request.post("/api/v1/chat/send", { data: { prompt: "排在后面的事", harness: "fake" } });
  expect(sent.ok()).toBeTruthy();
  const queued = await sent.json();
  expect(queued).toMatchObject({ queued: true, queue_pos: 1 });
  await page.goto("/c/" + queued.thread_id);
  await toTerminal(page);

  const words = waits(page, "排在后面的事");
  await expect(words.getByRole("status")).toHaveText("对话转到终端里了，交还给 Alex 后就发");
  await capture(page, "kept");
  for (const thread of busy) await request.post("/api/v1/threads/" + thread + "/interrupt", { data: {} });
  await expect.poll(async () => (await (await request.get("/api/v1/status")).json()).slot_status.active).toBe(0);
  await expect(words).toBeVisible();

  await page.locator("[data-in-terminal]").getByRole("button", { name: "交还给 Alex" }).click();
  await expect(page.getByText("ack: 排在后面的事")).toBeVisible();
  await expect(words).toHaveCount(0);
  await expect(page.locator("[data-user-message]")).toHaveCount(1);
});
