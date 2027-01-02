import { execFileSync } from "node:child_process";
import { mkdir, mkdtemp, readFile, realpath, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { deflateSync } from "node:zlib";
import { feishuTown, ownerInFeishu } from "./feishu-town.js";
import { test, expect, capture } from "./fixture.js";

// A PNG with bands of colour, so that one is told from another by looking at it.
function png(deflate, width, height, colour) {
  const table = Array.from({ length: 256 }, (_, n) => { for (let k = 0; k < 8; k++) n = n & 1 ? 0xedb88320 ^ (n >>> 1) : n >>> 1; return n >>> 0; });
  const crc = (b) => { let c = ~0; for (const x of b) c = table[(c ^ x) & 255] ^ (c >>> 8); return ~c >>> 0; };
  const u32 = (n) => { const b = Buffer.alloc(4); b.writeUInt32BE(n); return b; };
  const chunk = (type, data) => { const all = Buffer.concat([Buffer.from(type), data]); return Buffer.concat([u32(data.length), all, u32(crc(all))]); };
  const rows = Buffer.alloc((width * 3 + 1) * height);
  for (let y = 0; y < height; y++) for (let x = 0; x < width; x++) for (let c = 0; c < 3; c++) rows[y * (width * 3 + 1) + 1 + x * 3 + c] = y % 80 < 40 ? colour[c] : 240;
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", Buffer.concat([u32(width), u32(height), Buffer.from([8, 2, 0, 0, 0])])), chunk("IDAT", deflate(rows)), chunk("IEND", Buffer.alloc(0))]);
}
const first = png(deflateSync, 1280, 720, [37, 99, 235]);
const report = "# 登录页检查\n\n三处文字看不清。\n";

// Works like the real one, and leaves what it made in the directory of the turn.
const claude = `#!${process.execPath}
const args = process.argv.slice(2);
if (args[0] !== "-p") { console.log("2.1.0"); process.exit(0); }
const { writeFileSync } = require("node:fs"), { deflateSync } = require("node:zlib");
const id = args.includes("--resume") ? args[args.indexOf("--resume") + 1] : require("node:crypto").randomUUID();
const line = (v) => console.log(JSON.stringify({ ...v, session_id: id }));
${png}
line({ type: "system", subtype: "init" });
const again = args.at(-1).includes("再截一张");
writeFileSync("登录页.png", again ? png(deflateSync, 640, 360, [22, 163, 74]) : png(deflateSync, 1280, 720, [37, 99, 235]));
writeFileSync("检查.md", ${JSON.stringify(report)});
const text = again ? "字调深了：\\n\\n![改过的登录页](./登录页.png)\\n\\n系统自带的是 ![壁纸](/tmp/没有/壁纸.png)。"
  : "截好了，登录页现在是这样：\\n\\n![登录页](./登录页.png)\\n\\n逐条写在这份里：![逐条的检查](检查.md)";
line({ type: "assistant", message: { content: [{ type: "text", text }] } });
line({ type: "result", subtype: "success", is_error: false, result: text, usage: { input_tokens: 1, output_tokens: 1 } });
`;

const works = (request) => request.put("/api/v1/tiers/workhorse", { headers: { "X-Alex-Web": "1" }, data: { candidates: [{ harness: "cc" }], is_default: true } });
const answers = (page) => page.locator("[data-turn-answer]");
const fits = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), "没有横着滚").toBeLessThanOrEqual(0);
const size = (img) => img.evaluate((el) => [el.naturalWidth, el.naturalHeight]);

// 图片退回到文件展示时先显示文件名，点开仍能逐字核对设备上的原路径。
async function expandPath(answer, path) {
  const name = path.split("/").at(-1);
  const open = answer.getByRole("button", { name: "展开文件路径 " + name, exact: true });
  await expect(open).toHaveAttribute("aria-expanded", "false");
  await expect(answer.getByRole("button", { name: "预览 " + name, exact: true })).toHaveText(name);
  await expect(answer).not.toContainText(path);
  await open.click();
  const close = answer.getByRole("button", { name: "收起文件路径 " + name, exact: true });
  await expect(close).toHaveAttribute("aria-expanded", "true");
  await expect(close.locator("xpath=..").locator("code")).toHaveText(path);
}

for (const width of [1440, 390])
  test.describe(() => {
    test.use({ entry: "domain", sealed: true, claude, viewport: { width, height: 844 } });

    test(width + "px 回答里的图直接看得到，点一下看大图；不是图的给文件；同名的图换过就是新的那张；拿不到的说为什么", async ({ page, request }) => {
      expect((await works(request)).ok()).toBeTruthy();
      await page.goto("/c");
      const say = async (text) => {
        await page.locator("main .composer-editor [role=textbox]:visible").fill(text);
        await page.getByRole("button", { name: "发送消息", exact: true }).click();
      };
      await say("截个登录页的图给我看看");
      const shown = answers(page).last().getByRole("img", { name: "登录页", exact: true });
      await expect(shown).toBeInViewport({ ratio: 0.9 });
      expect(await size(shown)).toEqual([1280, 720]);
      const box = await shown.boundingBox();
      expect(Math.abs(box.width / box.height - 16 / 9), "没有压扁").toBeLessThan(0.03);
      // 不是图的照文件的样子给，点了下载。
      const line = answers(page).last().getByText("逐条写在这份里：");
      await expect(line).toContainText("逐条的检查 检查.md");
      const file = page.waitForEvent("download");
      await line.getByRole("button", { name: "下载", exact: true }).click();
      expect((await file).suggestedFilename()).toBe("检查.md");
      expect(await readFile(await (await file).path(), "utf8")).toBe(report);
      await expect(answers(page).last().getByRole("img")).toHaveCount(1);
      await expect(answers(page).last().getByRole("alert")).toHaveCount(0);
      await fits(page);
      await capture(page, "picture-" + width);

      await page.getByRole("button", { name: "放大 登录页", exact: true }).click();
      const large = page.getByRole("dialog", { name: "登录页", exact: true });
      await expect(large.getByRole("img")).toBeInViewport({ ratio: 0.9 });
      const download = page.waitForEvent("download");
      await large.getByRole("button", { name: "下载", exact: true }).click();
      expect((await download).suggestedFilename()).toBe("登录页.png");
      await capture(page, "picture-large-" + width);
      await page.keyboard.press("Escape");
      await expect(large).toBeHidden();

      await say("字太浅了，改完再截一张");
      const next = answers(page).last();
      await expect(next).toContainText("字调深了");
      const changed = next.getByRole("img", { name: "改过的登录页", exact: true });
      await expect(changed).toBeInViewport({ ratio: 0.9 });
      expect(await size(changed)).toEqual([640, 360]);
      await expect(next).toContainText("壁纸 壁纸.png 下载");
      await expandPath(next, "/tmp/没有/壁纸.png");
      await expect(next).toContainText("壁纸 /tmp/没有/壁纸.png");
      await expect(next.getByRole("alert")).toHaveText("这个文件不在允许取用的目录里，请到设备上拿。");
      await expect(next.getByRole("img")).toHaveCount(1);
      await next.getByRole("alert").scrollIntoViewIfNeeded();
      await expect(next.getByRole("alert")).toBeInViewport({ ratio: 0.9 });
      await fits(page);
      await capture(page, "picture-path-" + width);
      await page.reload();
      await expect(answers(page).last().getByRole("img", { name: "改过的登录页", exact: true })).toBeVisible();
      const later = page.getByText("这张图后来改过，这是现在的样子。", { exact: true });
      await expect(answers(page).first().locator(later), "上面那张和那时的话对不上了").toHaveCount(1);
      await expect(later).toHaveCount(1);
      await fits(page);
      await capture(page, "picture-changed-" + width);
    });
  });

test.describe(() => {
  test.use({ entry: "domain", sealed: true, claude, viewport: { width: 1440, height: 844 } });

  test("在飞书私聊里要的图和文件，不用再点就收到，和设备上的一个字节不差，网页上也看得到同一张", async ({ page, request, hubHome }) => {
    test.setTimeout(60_000);
    const town = await feishuTown();
    try {
      const feishu = await ownerInFeishu(request, hubHome, town);
      expect((await works(request)).ok()).toBeTruthy();
      feishu.says("截个登录页的图发我看看");
      const got = () => town.files.find((f) => f.data.equals(first));
      await expect.poll(() => !!got(), { timeout: 20_000 }).toBe(true);
      await expect.poll(() => town.told, { timeout: 15_000 }).toContain(`![登录页](${got().key})`);
      await expect.poll(() => town.files.filter((f) => f.kind === "file").map((f) => [f.name, f.data.toString()]), { timeout: 15_000 }).toEqual([["检查.md", report]]);
      const sent = () => town.posts.filter((p) => p.body.includes("file_v3_") && JSON.parse(p.body).msg_type === "file");
      await expect.poll(() => sent().length).toBe(1);
      expect(town.posts.indexOf(sent()[0]), "先看到回答，文件跟在下面").toBeGreaterThan(0);

      await page.goto("/");
      const shown = answers(page).last().getByRole("img", { name: "登录页", exact: true });
      await expect(shown).toBeInViewport({ ratio: 0.9 });
      expect(await size(shown)).toEqual([1280, 720]);
      await expect(page.getByText("这张图后来改过", { exact: false })).toHaveCount(0);
      await capture(page, "picture-from-feishu");
    } finally { town.close(); }
  });
});

// Answers with the pictures it is asked for, whatever they are.
const echo = `#!${process.execPath}
const args = process.argv.slice(2);
if (args[0] !== "-p") { console.log("2.1.0"); process.exit(0); }
const line = (v) => console.log(JSON.stringify({ ...v, session_id: "native-qa" }));
line({ type: "system", subtype: "init" });
line({ type: "result", subtype: "success", is_error: false, result: args.at(-1).match(/!\\[[^]*\\)/)[0], usage: { input_tokens: 1, output_tokens: 1 } });
`;

test.describe(() => {
  test.use({ entry: "domain", sealed: true, claude: echo, viewport: { width: 1440, height: 844 } });

  test("设备上的图放在哪个目录都看得到，取不到就说为什么；站内自己的附件照旧", async ({ page, request }) => {
    expect((await works(request)).ok()).toBeTruthy();
    const { id } = await (await request.post("/api/v1/assets", { headers: { "Content-Type": "image/png" }, data: png(deflateSync, 320, 180, [22, 163, 74]) })).json();
    // This stands in for a device where Alex runs as root, and for one with its data on a disk of its own.
    const seen = [];
    await page.route(/\/file\?path=%2F(?:root|Volumes)%2F/, (route) => {
      const path = new URL(route.request().url()).searchParams.get("path");
      seen.push(path);
      return route.fulfill(path.endsWith(".png") ? { contentType: "image/png", body: first } : { contentType: "application/octet-stream", body: "<h1>账本</h1>" });
    });
    await page.goto("/c");
    await page.locator("main .composer-editor [role=textbox]:visible").fill("都发我：![甲](/root/.alex/nodes/lab/work/thr_a/甲.png)，![乙](/Volumes/data/alex/乙.png)，![指南](/root/.alex/nodes/lab/work/thr_a/使用指南.html)，"
      + `![没有](/opt/alex/没有.png)，![附件](/api/v1/assets/${id}?inline=1)`);
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    const answer = answers(page).last(), picture = (name) => answer.getByRole("img", { name, exact: true });
    for (const name of ["甲", "乙"]) await expect.poll(() => size(picture(name)), name).toEqual([1280, 720]);
    await expect.poll(() => size(picture("附件"))).toEqual([320, 180]);
    await expect(answer).toContainText("指南 使用指南.html 下载");
    await expandPath(answer, "/root/.alex/nodes/lab/work/thr_a/使用指南.html");
    await expect(answer).toContainText("指南 /root/.alex/nodes/lab/work/thr_a/使用指南.html 下载");
    // Nothing stands in for this one: the device is asked, and says so.
    await expect(answer).toContainText("没有 没有.png 下载");
    await expandPath(answer, "/opt/alex/没有.png");
    await expect(answer).toContainText("没有 /opt/alex/没有.png 下载");
    await expect(answer.getByRole("alert")).toHaveText("这个文件不在允许取用的目录里，请到设备上拿。");
    await expect(answer.getByRole("img")).toHaveCount(3);
    expect(seen.sort()).toEqual(["/Volumes/data/alex/乙.png", "/root/.alex/nodes/lab/work/thr_a/使用指南.html", "/root/.alex/nodes/lab/work/thr_a/甲.png"]);
    await fits(page);
    await capture(page, "picture-from-any-directory");
  });
});

// Leaves what it makes where Alex told it to, or else where it works. It is told once.
const maker = `#!${process.execPath}
const args = process.argv.slice(2);
if (args[0] !== "-p") { console.log("2.1.0"); process.exit(0); }
const fs = require("node:fs"), { deflateSync } = require("node:zlib"), notes = __dirname + "/notes";
const told = fs.readFileSync(0, "utf8").match(/\\[只给用户看的\\].*?都写到 (\\S+?)，/);
if (told) fs.writeFileSync(notes, told[1]);
const at = fs.existsSync(notes) ? fs.readFileSync(notes, "utf8") : process.cwd();
const line = (v) => console.log(JSON.stringify({ ...v, session_id: "native-qa" }));
${png}
line({ type: "system", subtype: "init" });
const page = args.at(-1).includes("README"), file = at + (page ? "/使用指南.html" : "/每月支出.png");
// It is asked for a title as well, and then the page may just be reading what is there.
fs.writeFileSync(file + "." + process.pid, page ? "<h1>账本</h1>" : png(deflateSync, 1280, 720, [37, 99, 235]));
fs.renameSync(file + "." + process.pid, file);
line({ type: "result", subtype: "success", is_error: false, result: (page ? "导好了：![使用指南](" : "画好了：\\n\\n![每月支出](") + file + ")", usage: { input_tokens: 1, output_tokens: 1 } });
`;

const hosted = test.extend({
  // A repository in which Alex checks and commits what changes.
  ledger: async ({ hubHome }, use) => {
    const top = await realpath(await mkdtemp(join(tmpdir(), "alex-ledger-"))), repo = join(top, "work", "ledger"), scratch = join(top, "scratch");
    await Promise.all([mkdir(repo, { recursive: true }), mkdir(scratch), mkdir(join(hubHome, "nodes", "local"), { recursive: true })]);
    const git = (...args) => execFileSync("git", ["-c", "core.hooksPath=/dev/null", "-c", "core.quotepath=off", "-c", "user.name=QA", "-c", "user.email=qa@local", "-C", repo, ...args], { encoding: "utf8" }).trim();
    git("init", "-q", "-b", "main");
    await writeFile(join(repo, "go.mod"), "module ledger\n\ngo 1.23\n");
    await writeFile(join(repo, "ledger.go"), "package ledger\n");
    await writeFile(join(repo, "README.md"), "# 账本\n");
    git("add", ".");
    git("commit", "-qm", "initial");
    await writeFile(join(hubHome, "nodes", "local", "workspace-grant.json"),
      JSON.stringify({ work_root: join(top, "work"), scratch_root: scratch, checkout: repo, verification: "go-test", target_branch: "main" }));
    try { await use({ path: repo, git, stands: () => git("status", "--porcelain", "-uall") + git("log", "--format=%s") }); } finally { await rm(top, { recursive: true, force: true }); }
  },
  roots: async ({ ledger }, use) => use([ledger.path]),
});

hosted.describe(() => {
  hosted.use({ initialPermission: "auto", entry: "domain", sealed: true, claude: maker, viewport: { width: 1440, height: 844 } });

  hosted("只要看一眼的图、只要拿走的文件，不算对仓库的改动：看得到，仓库里没有，也没有提交；Alex 重启以后还在", async ({ page, request, site, ledger }) => {
    hosted.setTimeout(90_000);
    const headers = { "X-Alex-Web": "1" };
    const node_id = (await (await request.get("/api/v1/nodes")).json()).nodes[0].ID;
    const { id } = await (await request.post("/api/v1/projects", { headers, data: { name: "ledger", folders: [{ node_id, path: ledger.path }] } })).json();
    expect((await request.put("/api/v1/projects/policy", { headers, data: { project_id: id, policy: { node_id, repository: ledger.path, check: "go-test", branch: "main", finish: "commit", default: true } } })).ok()).toBeTruthy();
    expect((await works(request)).ok()).toBeTruthy();
    await page.goto("/c");
    const say = async (text) => {
      await page.locator("main .composer-editor [role=textbox]:visible").fill(text);
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
    };
    await say("用示例数据画一张每月支出的柱状图，给我看看");
    const shown = page.getByRole("img", { name: "每月支出", exact: true });
    await expect(shown).toBeInViewport({ ratio: 0.9 });
    await say("把 ledger 的 README 导成一份 html 发给我");
    const line = answers(page).last().getByText("导好了：");
    await expect(line).toContainText("使用指南 使用指南.html");
    const file = page.waitForEvent("download");
    await line.getByRole("button", { name: "下载", exact: true }).click();
    expect(await readFile(await (await file).path(), "utf8")).toBe("<h1>账本</h1>");
    await capture(page, "picture-not-in-the-repository");

    await site.restart();
    await page.reload();
    await expect(shown).toBeVisible();
    expect(await size(shown)).toEqual([1280, 720]);
    await expect(page.locator("main")).not.toContainText(/检查通过|没提交的文件/);
    expect(ledger.stands()).toBe("initial");
  });
});
