import { test, expect, capture } from "./fixture.js";
import { decider, useDecider } from "./decider.js";
import { execFileSync } from "node:child_process";
import { writeFile } from "node:fs/promises";
import { join } from "node:path";

// 有量的那个库里有三台在线的设备。哪台做的，看对话里写的设备，再向它要目录核对。
test.use({ volume: true });
const button = (page, name) => page.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main textarea:visible");
const session = async (request, page) => (await (await request.get("/api/v1/threads/" + page.url().match(/\/c\/(thr_\w+)/)[1])).json()).session;

let service;
test.afterEach(() => { service?.close(); service = undefined; });

async function open(page, width, name) {
  if (width === 390) await button(page, "更多页面").click();
  await page.getByRole("link", { name }).first().click();
}
async function say(page, text) {
  await box(page).fill(text);
  await box(page).press("Enter");
  if (new URL(page.url()).pathname === "/") await page.locator("[data-route-banner]").getByRole("link", { name: "打开" }).click();
  await expect(page.getByText("ack: " + text)).toBeVisible();
}

for (const [entry, width] of [["local", 390], ["domain", 1440]])
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry });
    test(width + "px 在设备页填别名，刷新后还在，说出别名就派到那台，不说就照旧", async ({ page, request }) => {
      await page.setViewportSize({ width, height: 860 });
      service = await decider({}, undefined, { "跑一遍压测，派到小黑去做": "小黑", "换到小黑上再跑一遍": "小黑" });
      await useDecider(request, service);
      await page.goto("/");
      await open(page, width, /^设备/);
      await page.getByRole("button", { name: /^构建机/ }).first().click();
      await button(page, "名称和别名").click();
      const dialog = page.getByRole("dialog");
      await dialog.getByLabel("别名").fill(" 小黑, 编译那台 ");
      await dialog.evaluate((e) => Promise.all(e.getAnimations({ subtree: true }).map((a) => a.finished)));
      await capture(page, "alias-" + entry);
      await dialog.getByRole("button", { name: "保存", exact: true }).click();
      await expect(dialog).toBeHidden();
      await expect(page.getByText("也叫 小黑、编译那台")).toBeVisible();
      await page.reload();
      await expect(page.getByRole("heading", { name: "构建机" })).toBeAttached();
      await expect(page.getByText("也叫 小黑、编译那台")).toBeVisible();
      await capture(page, "saved-" + entry);

      await page.goto("/");
      await say(page, "跑一遍压测，派到小黑去做");
      expect((await session(request, page)).NodeID).toBe("nod_build");
      await capture(page, "placed-" + entry);

      await page.goto("/");
      await say(page, "整理值班手册");
      const before = await session(request, page);
      expect(before.NodeID).not.toBe("nod_build");
      await say(page, "换到小黑上再跑一遍");
      expect((await session(request, page)).NodeID).toBe("nod_build");
      expect(service.placed.map((p) => p.said)).toEqual(["跑一遍压测，派到小黑去做", "整理值班手册", "换到小黑上再跑一遍"]);

      // 清掉别名，这个叫法就不再认得。
      await page.goto("/nodes/nod_build");
      await button(page, "名称和别名").click();
      await expect(dialog.getByLabel("别名")).toHaveValue("小黑、编译那台");
      await dialog.getByLabel("别名").fill("");
      await dialog.getByRole("button", { name: "保存", exact: true }).click();
      await expect(page.getByText(/也叫/)).toHaveCount(0);
      await page.goto("/");
      await say(page, "跑一遍压测，派到小黑去做");
      expect((await session(request, page)).NodeID).not.toBe("nod_build");
    });
  });

test.describe("域名入口", () => {
  test.use({ entry: "domain" });
  test("首页点名项目，就去放着它的设备和目录；清单里没有的不会乱猜", async ({ page, request, hubHome }) => {
    const own = join(hubHome, "devices", "nod_study");
    await writeFile(join(own, "nodes", "nod_study", "project-roots.json"), JSON.stringify([own]));
    const project = await request.post("/api/v1/projects", { data: { name: "账单服务", folders: [{ node_id: "nod_study", path: own }] } });
    expect(project.ok(), await project.text()).toBeTruthy();
    service = await decider({}, undefined, { "账单服务项目里跑一下测试": "账单服务", "信用卡账单怎么这么多": undefined });
    await useDecider(request, service);
    await page.goto("/");
    await say(page, "账单服务项目里跑一下测试");
    const sent = await session(request, page);
    expect([sent.NodeID, sent.CWD]).toEqual(["nod_study", own]);
    await capture(page, "in-project");
    await page.goto("/");
    await say(page, "信用卡账单怎么这么多");
    expect((await session(request, page)).CWD).not.toBe(own);
  });
});

test.describe("域名入口，仓库只在书房台式机上", () => {
  test.use({ entry: "domain" });
  test.beforeEach(async ({ request, hubHome }) => {
    const own = join(hubHome, "devices", "nod_study");
    execFileSync("git", ["init", "-q", "-b", "main", join(own, "todo-cli")]);
    await writeFile(join(own, "nodes", "nod_study", "project-roots.json"), JSON.stringify([own]));
    const scan = await request.post("/api/v1/projects/map", { data: { Action: "scan", Revision: 0, Nodes: ["nod_study"] } });
    expect((await scan.json()).Groups?.map((g) => g.Name), await scan.text()).toEqual(["todo-cli"]);
  });

  test("说到这个仓库的活派到那台；那台不在线就说清楚在等它", async ({ page, request, site }) => {
    service = await decider({}, undefined, { "todo-cli 里最大的三个文件是哪些": "todo-cli" });
    await useDecider(request, service);
    await page.goto("/");
    await say(page, "todo-cli 里最大的三个文件是哪些");
    expect((await session(request, page)).NodeID).toBe("nod_study");
    await capture(page, "repository-placed");
    await page.goto("/");
    await say(page, "整理值班手册");
    expect((await session(request, page)).NodeID).not.toBe("nod_study");
    await site.leave("nod_study");
    await page.goto("/");
    await box(page).fill("todo-cli 里最大的三个文件是哪些");
    await box(page).press("Enter");
    await expect(page.getByText("「todo-cli」这个仓库在 书房台式机 上，它现在不在线。等它连上后再发一次")).toBeVisible();
    await expect(box(page)).toHaveValue("todo-cli 里最大的三个文件是哪些");
    await capture(page, "repository-away");
  });

  test("派错了设备，执行器自己换过去接着做，不用本人授权，话只显示一次", async ({ page, request }) => {
    await page.goto("/c");
    const text = 'todo-cli 里最大的三个文件是哪些 [FAKE:TOOL:alex_go_to_repository:{"name":"todo-cli"}]';
    await box(page).fill(text);
    await box(page).press("Enter");
    await expect(page.getByText(/已换新会话，原因是「todo-cli」不在 .+ 上，改到有它的 书房台式机 接着做/)).toBeVisible();
    await expect(page.getByText(/「todo-cli」就在这台设备的 .+\/todo-cli，直接到那里做/)).toBeVisible(); // 替身在那台又照着做了一遍
    const now = await session(request, page);
    expect([now.NodeID, now.CWD.endsWith("/nod_study/todo-cli")]).toEqual(["nod_study", true]);
    await capture(page, "repository-moved");
    await expect(page.getByText(text, { exact: true })).toHaveCount(1);
    // 撤回这句，也只说一次撤回了，对话不再拿它当名字。
    const { messages } = await (await request.get("/api/v1/threads/" + now.ThreadID)).json();
    const said = messages.find((m) => m.SenderType === "user").ExternalMsgID;
    expect((await request.post("/api/v1/channels/feishu/recall", { data: { message_id: said } })).ok()).toBeTruthy();
    await expect(page.getByRole("link", { name: /^已撤回 · \d\d:\d\d/ }).first()).toBeVisible();
    await expect(page.getByText("该飞书消息已撤回 · 正文已隐藏")).toHaveCount(1);
    await expect(page.getByText(text, { exact: true })).toHaveCount(0);
    await capture(page, "taken-back");
  });
});

for (const width of [390, 1440])
  test(width + "px 哪台都没有这个目录时当场说清，话还在输入框里，改对目录就发得出去", async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 860 });
    await page.goto("/c");
    const choose = async (dir) => {
      await page.locator("[data-workdir-trigger]:visible").first().click();
      await page.getByLabel("自定义 Workdir 路径").fill(dir);
      await page.getByLabel("自定义 Workdir 路径").press("Enter");
    };
    await choose("/no/such/repo");
    await box(page).fill("跑一下测试");
    await box(page).press("Enter");
    await expect(page.getByText(/3 台设备上都没有这个目录：\/no\/such\/repo。旧笔记本 不在线/)).toBeVisible();
    await expect(box(page)).toHaveValue("跑一下测试");
    await capture(page, "no-such-directory-" + width);
    const own = join(hubHome, "devices", "nod_study"); // 替身设备共用一块磁盘，哪台都有
    await choose(own);
    await box(page).press("Enter");
    await expect(page.getByText("ack: 跑一下测试")).toBeVisible();
    expect((await session(request, page)).CWD).toBe(own);
  });
