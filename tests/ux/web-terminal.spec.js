import { test, expect as patient, capture } from "./fixture.js";
import { more } from "./home.js";

const id = "0b7a51c6-6f0e-4d7b-9d0c-1f2e3d4c5b6b";

// Keeps one record, as claude does. With --resume and nothing else it is the program in a
// terminal, which stays until it is told to leave.
const claude = `#!/bin/sh
[ "$1" = --version ] && { echo "2.1.0 (Claude Code)"; exit; }
records="\${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects/$(pwd | tr -c 'a-zA-Z0-9\\n' -)"
id=${id}
if [ "$1" = --resume ] && [ $# = 2 ]; then
  printf '\\033[?1007$p\\033[c' # as Codex asks what the terminal can do
  stty -echo -icanon min 0 time 5; dd bs=200 count=1 >/dev/null 2>&1; stty echo icanon
  echo "接上了 $2"
  while read -r said; do # what the terminal answers can come late, before the words
    case "$said" in
      *leave) echo bye; exit 0;;
      *break) echo "出错了"; exit 7;;
      *) printf '{"type":"user","message":{"content":"%s"}}\\n' "$said" >> "$records/$2.jsonl"; echo "记下 $said";;
    esac
  done
  exit
fi
mkdir -p "$records"
if [ -f "$records/$id.jsonl" ]; then
  told=$(grep -c 在网页终端里说的 "$records/$id.jsonl")
  printf '{"type":"system","subtype":"init","session_id":"%s"}\\n' "$id"
  printf '{"type":"result","result":"终端里说过 %s 句"}\\n' "$told"
  exit
fi
printf '{"type":"user","cwd":"%s","sessionId":"%s"}\\n' "$(pwd)" "$id" > "$records/$id.jsonl"
printf '{"type":"system","subtype":"init","session_id":"%s"}\\n' "$id"
case "$*" in *写很久*)
  trap 'stop=1' INT TERM
  until [ "$stop" ] || [ ! -f "$0" ]; do echo . >> writes; sleep 0.1; done
  sleep 1
  exit 130
esac
echo '{"type":"result","result":"写好了"}'
`;
test.use({ claude, entry: "domain" });
test.describe.configure({ timeout: 90_000 });
const expect = patient.configure({ timeout: 20_000 });

async function begun(page, request, prompt) {
  expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } })).ok()).toBeTruthy();
  const sent = await request.post("/api/v1/chat/send", { data: { prompt, tier: "workhorse" } });
  expect(sent.ok(), await sent.text()).toBeTruthy();
  const { thread_id } = await sent.json();
  await page.goto("/c/" + thread_id);
  return thread_id;
}
const pick = async (page, name) => {
  await more(page, "终端接管");
  await page.getByRole("dialog", { name: "在终端里继续" }).getByRole("button", { name, exact: true }).click();
};
const screen = (page) => page.locator("[data-web-terminal=live] .xterm-rows");
const type = async (page, text) => {
  await page.locator("[data-web-terminal=live] .xterm-screen").click();
  await page.keyboard.type(text + "\n");
};
const draft = (page) => page.locator("main .composer-editor [role=textbox]:visible").first();

for (const width of [390, 1440]) {
  test(width + "px 在网页里接管，说几句再退出，自动交还，Alex 知道终端里说过什么", async ({ page, request }) => {
    await page.setViewportSize({ width, height: 900 });
    await begun(page, request, "写一份说明");
    await expect(page.getByText("写好了")).toBeVisible();
    await more(page, "终端接管");
    await capture(page, "ways");
    await page.getByRole("dialog").getByRole("button", { name: "在这里接管", exact: true }).click();
    await expect(screen(page)).toContainText("接上了 " + id);
    await type(page, "在网页终端里说的");
    await expect(screen(page)).toContainText("记下 在网页终端里说的");
    if (width < 768) {
      // 顶栏和底栏都不压着：标签点得到，按键条也点得到。
      const keys = page.getByRole("toolbar", { name: "终端按键" });
      await keys.getByRole("button", { name: "Tab" }).click({ trial: true });
      await expect(keys).toBeInViewport({ ratio: 1 });
    }
    await capture(page, "terminal");
    await page.getByRole("tab", { name: "对话" }).click();
    await expect(page.locator("[data-in-terminal]")).toBeVisible();
    await page.locator("[data-in-terminal]").getByRole("button", { name: "打开终端" }).click();
    await expect(screen(page)).toContainText("记下 在网页终端里说的"); // 以前的画面还在
    await type(page, "leave");
    await expect(page.locator("[data-web-terminal]")).toHaveCount(0);
    await expect(page.getByText("这条对话交还给 Alex 了")).toBeVisible();
    await expect(draft(page)).toBeEnabled();
    await draft(page).fill("终端里说了什么");
    await page.getByRole("button", { name: "发送消息" }).click();
    await expect(page.getByText("终端里说过 1 句")).toBeVisible();
  });
}

test("正在写的时候接管，先停下，停好自动打开；Alex 重启、刷新网页，里面的程序都还在", async ({ page, request, site }) => {
  await begun(page, request, "写很久");
  await expect(page.getByRole("button", { name: "停下", exact: true }).first()).toBeVisible();
  await pick(page, "在这里接管");
  await expect(page.locator("[data-web-terminal=stopping]")).toBeVisible();
  await expect(screen(page)).toContainText("接上了 " + id);
  await type(page, "重启之前");
  await expect(screen(page)).toContainText("记下 重启之前");
  await site.restart();
  await expect(page.locator("[data-web-terminal=live]")).toBeVisible({ timeout: 20_000 });
  await expect(screen(page)).toContainText("记下 重启之前");
  await type(page, "重启之后");
  await expect(screen(page)).toContainText("记下 重启之后");
  await page.reload();
  await expect(page.locator("[data-web-terminal]")).toHaveCount(0); // 刷新不会自己又开一个
  await page.getByRole("tab", { name: "接管的终端" }).click();
  await expect(screen(page)).toContainText("记下 重启之后");
  // 不退出，直接交还：先结束里面的程序。
  await page.getByRole("button", { name: "交还给 Alex" }).click();
  await expect(page.getByText("这条对话交还给 Alex 了")).toBeVisible();
  await expect(page.getByRole("tab", { name: "接管的终端" })).toHaveCount(0);
});

test("只开命令行时对话照常；刷屏时别的话照样有回音；换一处打开，这里写明", async ({ page, request, context }) => {
  const thread = await begun(page, request, "写一份说明");
  await expect(page.getByText("写好了")).toBeVisible();
  await pick(page, "只开命令行");
  await expect(page.locator("[data-web-terminal=live]")).toBeVisible();
  await type(page, "echo $((40+2)); stty size");
  await expect(screen(page)).toContainText("42");
  const sent = await request.post("/api/v1/chat/send", { data: { prompt: "照常说一句", thread_id: thread } });
  expect(sent.ok(), await sent.text()).toBeTruthy();
  await type(page, "i=0; while [ $i -lt 60000 ]; do echo row-$i-............................; i=$((i+1)); done; echo flood''ed");
  const quick = await request.post("/api/v1/chat/send", { data: { prompt: "另一条", harness: "fake" } });
  const { thread_id } = await quick.json();
  await expect.poll(async () => JSON.stringify((await (await request.get("/api/v1/threads/" + thread_id)).json()).messages), { timeout: 5000 }).toContain("ack: 另一条");
  await expect(screen(page)).toContainText("flooded", { timeout: 30_000 });

  const other = await context.newPage();
  await other.goto("/c/" + thread);
  await other.getByRole("button", { name: "终端", exact: true }).click();
  await expect(screen(other)).toContainText("flooded");
  await expect(page.locator("[data-web-terminal=taken]")).toContainText("这个终端已在别处打开");
  await capture(page, "taken");
  await page.getByRole("button", { name: "拿回来" }).click();
  await expect(page.locator("[data-web-terminal=live]")).toBeVisible();
  await expect(other.locator("[data-web-terminal=taken]")).toBeVisible();
  await expect(draft(page)).toBeEnabled(); // 对话就在旁边
  await type(page, "exit");
  await expect(page.locator("[data-web-terminal]")).toHaveCount(0);
  await expect(page.getByRole("region", { name: "旁边的终端" })).toHaveCount(0);
});

test("程序出错退出时画面留着，对话已经交还", async ({ page, request }) => {
  await begun(page, request, "写一份说明");
  await expect(page.getByText("写好了")).toBeVisible();
  await pick(page, "在这里接管");
  await expect(screen(page)).toContainText("接上了");
  await type(page, "break");
  const ended = page.locator("[data-web-terminal=ended]");
  await expect(ended).toContainText("程序退出了，返回 7");
  await expect(ended.locator(".xterm-rows")).toContainText("出错了");
  await ended.getByRole("button", { name: "回到对话" }).click();
  await expect(page.getByText("这条对话交还给 Alex 了")).toBeVisible();
});

test("票据只用一次，别的网站连不上，结束了的接不回；接管只有本人的网页能开", async ({ page, request, outsider, site }) => {
  const thread = await begun(page, request, "写一份说明");
  await expect(page.getByText("写好了")).toBeVisible();
  const path = "/api/v1/terminals", data = { thread, cols: 80, rows: 24 };
  for (const to of [path, "/api/v1/threads/" + thread + "/takeover"]) expect((await outsider.post(site.hub + to, { data })).status()).toBe(403);
  const opened = await request.post(path, { data });
  expect(opened.ok(), await opened.text()).toBeTruthy();
  const { id: term, node, ticket } = await opened.json();
  const connect = (word) => page.evaluate((word) => new Promise((done) => {
    const ws = new WebSocket(location.origin.replace(/^http/, "ws") + "/api/v1/connect", ["alex.terminal", "alex.ticket." + word]);
    ws.onopen = () => { ws.close(); done("open"); };
    ws.onerror = () => done("refused");
  }), word);
  expect(await connect("t_wrong")).toBe("refused");
  expect(await connect(ticket)).toBe("open");
  expect(await connect(ticket)).toBe("refused");
  const back = path + "/" + term + "/open";
  const { ticket: next } = await (await request.post(back, { data: { node } })).json();
  const foreign = await fetch(site.hub + "/api/v1/connect", { headers: { Origin: "https://evil.example", "Sec-WebSocket-Protocol": "alex.terminal, alex.ticket." + next } });
  expect(foreign.status).toBe(403);
  expect((await request.post(path + "/" + term + "/end", { data: {} })).ok()).toBeTruthy();
  expect((await request.post(back, { data: { node } })).status()).toBe(410);
});
