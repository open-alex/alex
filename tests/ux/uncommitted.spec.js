import { seedGo } from "./go-seed.js";
import { test as fixture, expect, capture } from "./fixture.js";
import { commitLine, small } from "./small.js";
import { execFileSync } from "node:child_process";
import { mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { folders, changes, info } from "./home.js";
import { showAll, talk } from "./sidebar.js";
import { itemRow, nextStep, openedItem, openItem, part, view } from "./items.js";

// A real device with a real checkout, and a stand-in for the claude program: it
// does what the test wrote down for the next turn. What was changed, whether it
// passes and what is committed all come from the device.
const claude = `#!${process.execPath}
if(!process.argv.includes("-p")) {console.log("qa");process.exit(0);}
const fs=require("node:fs"),after=n=>process.argv[process.argv.indexOf(n)+1];
const plan=JSON.parse(fs.readFileSync(__dirname+"/plan.json","utf8"));${small("plan.turn.wait","plan.turn.title")}
fs.writeFileSync(__dirname+"/told",process.argv.at(-1));
const act=process.argv.at(-1).includes("独立检查 go-test 未通过")?plan.repair:plan.turn;
if(act.trackLimit) fs.appendFileSync(__dirname+"/quota-turns",JSON.stringify({step:act.limit?"limited":"resumed",at:Date.now()})+"\\n");
const ask=args=>{
  const alex=JSON.parse(fs.readFileSync(after("--mcp-config"),"utf8")).mcpServers.alex;
  const input=[["initialize",{}],["tools/call",{name:"alex_owner_request",arguments:args}]].map(([method,params],i)=>JSON.stringify({jsonrpc:"2.0",id:i+1,method,params})+"\\n").join("");
  require("node:child_process").execFileSync(alex.command,alex.args,{input,env:{...process.env,...alex.env}});
};
console.log(JSON.stringify({type:"system",subtype:"init",session_id:"native-qa"}));
if(act.copy && process.cwd()===act.copy) {
  ask({action:"work_in_copy"});
  console.log(JSON.stringify({type:"result",result:"准备切换到副本"}));
  process.exit(0);
}
if(act.goal) ask({action:"goal",goal:act.goal,hold:true}); // these are about the changes, and its rounds would write them anew
if(act.queues) ask({action:"wait",until:"conversation",...act.queues});
if(act.confirm) ask({action:"confirm_done",generation:fs.readFileSync(0,"utf8").match(/confirm_done，generation 填 (\\w+)/)[1]});
if(act.write) fs.writeFileSync("calc.go",act.write);
if(act.drops) fs.rmSync(act.drops);
if(act.secret) {fs.writeFileSync(act.secret,"x");fs.chmodSync(act.secret,0);}
if(act.limit) {
  const limit={type:"rate_limit_event",rate_limit_info:{status:"rejected",resetsAt:Math.floor(Date.now()/1000)+act.limit,rateLimitType:"five_hour"}};
  for(const line of [limit,{type:"assistant",error:"rate_limit",message:{content:[]}},{type:"result",is_error:true,api_error_status:429,terminal_reason:"api_error",result:"You've hit your limit"}]) console.log(JSON.stringify(line));
  process.exit(1);
}
if(act.fails) {console.log(JSON.stringify({type:"result",is_error:true,api_error_status:500,terminal_reason:"api_error",result:"API Error: 500 upstream"}));process.exit(1);}
// Keep this executor in the owner's checkout until the other turn has
// acquired its automatic copy. The independent check starts after it exits.
if(act.holdCheckout) {
  console.log(JSON.stringify({type:"stream_event",event:{type:"content_block_delta",delta:{type:"text_delta",text:act.says}}}));
  const delay=new Int32Array(new SharedArrayBuffer(4));
  for(let until=Date.now()+90000;!fs.existsSync(__dirname+"/finish-first");) {
    if(Date.now()>until) throw Error("no second turn");
    Atomics.wait(delay,0,0,50);
  }
}
if(act.hangs) setTimeout(()=>{},120000);
else console.log(JSON.stringify({type:"result",result:act.says,usage:{input_tokens:8,output_tokens:6}}));`;

// Keep the first real Go check pending until the second task is on record.
// Its marker lives outside the checkout in this test's private scratch folder.
const waitForQueue = -1;
const calc = (result, seconds = 0) => `package qa\n\nconst seconds = ${seconds}\n\nfunc result() int { return ${result} }\n`;

const test = fixture.extend({
  initialPermission: "auto",
  claude,
  repo: async ({ hubHome }, use) => {
    const work = join(hubHome, "work"), repo = join(work, "repo"), scratch = join(hubHome, "scratch");
    await Promise.all([mkdir(repo, { recursive: true }), mkdir(scratch), mkdir(join(hubHome, "nodes", "local"), { recursive: true })]);
    await seedGo(scratch);
    const git = (...args) => execFileSync("git", ["-c", "core.hooksPath=/dev/null", "-c", "user.name=QA", "-c", "user.email=qa@local", "-C", repo, ...args], { encoding: "utf8" }).trim();
    git("init", "-q", "-b", "main");
    await writeFile(join(repo, "go.mod"), "module qa\n\ngo 1.23\n");
    await writeFile(join(repo, "calc.go"), calc(0));
    await writeFile(join(repo, "calc_test.go"), `package qa

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResult(t *testing.T) {
	if seconds == ${waitForQueue} {
		if err := os.WriteFile(filepath.Join(os.TempDir(), "checking"), []byte("ready"), 0600); err != nil {
			t.Fatal(err)
		}
		for until := time.Now().Add(90 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(os.TempDir(), "queued")); err == nil {
				break
			} else if !os.IsNotExist(err) || time.Now().After(until) {
				t.Fatal(err)
			}
		}
	} else {
		time.Sleep(seconds * time.Second)
	}
	if result() != 42 {
		t.Fatal("calculation mismatch")
	}
}
`);
    git("add", ".");
    git("commit", "-qm", "initial");
    await writeFile(join(hubHome, "nodes", "local", "workspace-grant.json"),
      JSON.stringify({ work_root: work, scratch_root: scratch, checkout: repo, verification: "go-test", target_branch: "main" }));
    const owners = async () => [git("status", "--porcelain"), git("diff", "--cached"), git("diff"), await readFile(join(repo, "draft.txt"), "utf8")];
    const checking = () => expect.poll(() => readFile(join(scratch, "checking"), "utf8").catch(() => ""), { timeout: 45_000 }).toBe("ready");
    await use({
      git,
      checking,
      head: () => git("rev-parse", "HEAD"),
      finishFirst: () => writeFile(join(hubHome, "finish-first"), ""),
      copyContents: async (dir) => {
        expect(dir.startsWith(join(hubHome, "nodes", "local", "worktrees") + "/")).toBe(true);
        return readFile(join(dir, "calc.go"), "utf8");
      },
      releaseCheck: async () => {
        await checking();
        await writeFile(join(scratch, "queued"), "");
      },
      now: () => readFile(join(repo, "calc.go"), "utf8"),
      told: () => readFile(join(hubHome, "told"), "utf8"),
      quotaTurns: async () => (await readFile(join(hubHome, "quota-turns"), "utf8")).trim().split("\n").map(s => JSON.parse(s)),
      plan: (turn, repair = { fails: true }) => writeFile(join(hubHome, "plan.json"), JSON.stringify({ turn, repair })),
      path: repo,
      busy: async () => {
        await writeFile(join(repo, "notes.txt"), "one\n");
        git("add", "notes.txt");
        await writeFile(join(repo, "notes.txt"), "one\ntwo\n");
        await writeFile(join(repo, "draft.txt"), "half a senten");
        return owners();
      },
      owners,
    });
  },
  // The device reads what it may do when it starts, so the checkout comes first.
  site: async ({ repo, site }, use) => {
    void repo;
    await use(site);
  },
});

// Each test has a private checkout, device, server and grant.
test.describe.configure({ mode: "parallel" });

// host opens the page and does there what its forms do.
async function host(page, repo) {
  await page.goto("/c");
  const call = (method, path, data) => page.evaluate(async ([method, path, body]) => {
    const res = await fetch("/api/v1/" + path, { method, body, headers: { "Content-Type": "application/json", "X-Alex-Web": "1" } });
    if (!res.ok) throw Error(path + " " + res.status + " " + (await res.text()));
    return res.json();
  }, [method, path, data && JSON.stringify(data)]);
  const node_id = (await call("GET", "nodes")).nodes[0].ID;
  const { id } = await call("POST", "projects", { name: "计算库", folders: [{ node_id, path: repo.path }] });
  await call("PUT", "projects/policy", { project_id: id, policy: { node_id, repository: repo.path, check: "go-test", branch: "main", finish: "commit", default: true } });
  await call("PUT", "tiers/workhorse", { candidates: [{ harness: "cc" }], is_default: true });
}

async function say(page, text) {
  await page.locator(".composer-editor [role=textbox]:visible").fill(text);
  await page.getByRole("button", { name: "发送消息" }).click();
}

async function sendQueued(page, text) {
  const submitted = page.waitForResponse((r) => r.request().method() === "POST" && new URL(r.url()).pathname === "/api/v1/chat/send");
  await say(page, text);
  const response = await submitted;
  expect(response.ok()).toBeTruthy();
  return response;
}

// The owner did not request a copy. A simultaneous writer requires one,
// while an independent check takes place in its own checkout.
async function queueCalculation(page, mode) {
  const response = await sendQueued(page, "等上一处做完，把计算结果改对");
  const requested = response.request().postDataJSON().write_intent ?? false;
  expect(requested).toBe(false);
  const next = await response.json();
  expect(next.worktree_mode).toBe(mode);
  await test.info().attach("queue-placement.json", {
    body: JSON.stringify({ requested, mode: next.worktree_mode }),
    contentType: "application/json",
  });
  return next.thread_id;
}

// The owner has begun something of his own in the file as well. The work is done in a
// copy of all that, and then he puts it back.
const half = (n) => calc(n) + "\n// 本人写到一半\n";
async function inACopy(page, repo) {
  await host(page, repo);
  await folders(page);
  await page.getByRole("checkbox", { name: "在副本里改，原目录保持不变" }).check();
  const path = page.getByLabel("自定义 Workdir 路径");
  await path.fill(repo.path);
  await path.press("Enter");
}
async function applyToOriginal(page) {
  await page.locator("[data-copy-notice]").getByRole("button", { name: "应用到原目录", exact: true }).click();
  const panel = page.locator("[data-diff-tab-panel]");
  await panel.getByRole("button", { name: "确认应用", exact: true }).click();
  await expect(panel.getByRole("status")).toContainText("放回去了 1 个文件", { timeout: 30_000 });
  await page.locator("main").getByRole("tab", { name: "对话", exact: true }).click();
}
async function putsBack(page, repo, plan) {
  await writeFile(join(repo.path, "calc.go"), half(0));
  await inACopy(page, repo);
  await repo.plan({ write: half(42), says: "改好了", ...plan });
  await say(page, "把计算结果改对");
  await expect(page.locator("[data-copy-notice]")).toContainText("副本有未提交的改动", { timeout: 30_000 });
  expect(await repo.now()).toBe(half(0));
  await expect(page.getByText("没提交的文件 ·")).toHaveCount(0);
  await applyToOriginal(page);
  await expect(page.locator("[data-system-notice]").first()).toContainText("放回去了 1 个文件", { timeout: 30_000 });
  await expect.poll(repo.now).toBe(half(42));
}

// 事项页上的那一件。等他的可能是要他定、没做完，或者等他看过。
const HIS = /^(you|stuck|review)$/;
/** 回复里没交代的另列一条（rem_），名字里也有这几个字，不是它。 */
const its = (page) => itemRow(page, "计算结果改对").and(page.locator(':not([data-item^="rem_"])'));
const open = async (page) => {
  await openItem(page, its(page)); // 办完以前它用那句话的名字「把计算结果改对」
  return openedItem(page);
};
// A short title can end before the queued task is named. Go by the conversation it runs in.
async function openQueued(page, thread) {
  const id = await page.evaluate(async (id) => (await (await fetch("/api/v1/threads/" + id)).json()).thread.MissionID, thread);
  await page.goto("/missions/" + (id || thread));
  await expect(openedItem(page)).toBeVisible();
  return page.locator(`[data-item="${id || thread}"]`);
}
const waiting = (page) => page.getByRole("region", { name: "这件事等你决定" });
/** 资料里这条对话归的那件事。 */
const itsItem = (side) => side.locator('a[href^="/missions/mis_"]').first();

// Both widths have to show the same words and buttons, inside the window.
async function bothWidths(page, name, shown, look) {
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await look();
    await expect(() => shown.scrollIntoViewIfNeeded({ timeout: 1000 })).toPass({ timeout: 7000 }); // the page may just be putting a new one in its place
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), name + " " + width).toBeLessThanOrEqual(0);
    await capture(page, name + "-" + width);
  }
  await page.setViewportSize({ width: 1440, height: 900 });
}

test.describe("从域名", () => {
  test.use({ entry: "domain" });
  test("只在对话里说先改在副本里，原目录不动，看过再放回", async ({ page, repo }) => {
    test.setTimeout(60_000);
    await host(page, repo);
    await folders(page);
    await expect(page.getByRole("checkbox", { name: "在副本里改，原目录保持不变" })).not.toBeChecked();
    const path = page.getByLabel("自定义 Workdir 路径");
    await path.fill(repo.path);
    await path.press("Enter");
    await repo.plan({ copy: repo.path, write: calc(42), says: "改在了副本里" });
    await say(page, "把计算结果改对，先改在副本里给我看看，别放回来");
    const copy = page.locator("[data-copy-notice]");
    await expect(copy).toContainText("副本有未提交的改动", { timeout: 30_000 });
    expect(await repo.now()).toBe(calc(0));
    await page.reload();
    await expect(copy).toContainText("1 个文件");
    await capture(page, "spoken-copy");
    await applyToOriginal(page);
    await expect.poll(repo.now, { timeout: 15_000 }).toBe(calc(42));
  });
  test("排着等前一件的活，做完检查并提交就算完成，不再问他做完没有", async ({ page, repo }) => {
    test.setTimeout(120_000);
    await host(page, repo);
    await repo.plan({ write: calc(42, waitForQueue), says: "先改了一版" });
    await say(page, "先改一版计算");
    await expect(page).toHaveURL(/\/c\/thr_/);
    const first = page.url().split("/").at(-1).split("?")[0], before = repo.head();
    await expect(page.getByText("先改了一版").first()).toBeVisible({ timeout: 30_000 });
    await repo.plan({ queues: { thread_id: first, then: "把计算结果改对" }, says: "排好了" });
    await page.goto("/c");
    await repo.checking();
    const next = await queueCalculation(page, "none");
    await expect(page.getByText("那条做完，做完就开始这一件").first()).toBeVisible({ timeout: 30_000 });
    await expect(page.getByText("排好了").first()).toBeVisible({ timeout: 30_000 });
    expect(repo.head(), "前一件在检查时就排上了").toBe(before);
    await repo.plan({ write: calc(42), says: "改好了" });
    await repo.releaseCheck();
    await expect(page.getByText("这一处改动检查通过，已提交到").first()).toBeVisible({ timeout: 60_000 });
    await expect(page.getByText("由你确认")).toHaveCount(0);
    expect(repo.git("rev-list", "--count", before + "..HEAD")).toBe("2");
    await bothWidths(page, "queued-done", page.getByText("这一处改动检查通过，已提交到").first(), async () => {});
    const listed = await openQueued(page, next);
    await expect(listed).toContainText("这一处改动检查通过，已提交到");
    await expect(openedItem(page), "不在等他、在做、在等里").toHaveAttribute("data-state", "done");
    await capture(page, "queued-done-progress");
  });

  test("排着等前一件的活只要回答，答完就算完成，事项页不说没有核实", async ({ page, repo }) => {
    test.setTimeout(120_000);
    await host(page, repo);
    await repo.plan({ write: calc(42, waitForQueue), says: "先改了一版" });
    await say(page, "先改一版计算");
    await expect(page).toHaveURL(/\/c\/thr_/);
    const first = page.url().split("/").at(-1).split("?")[0];
    await expect(page.getByText("先改了一版").first()).toBeVisible({ timeout: 30_000 });
    await repo.plan({ queues: { thread_id: first, then: "核对计算结果改对没有" }, says: "排好了" });
    await page.goto("/c");
    const { thread_id: next } = await (await sendQueued(page, "等上一处做完，核对计算结果改对没有")).json();
    await expect(page.getByText("排好了").first()).toBeVisible({ timeout: 30_000 });
    await repo.plan({ says: "核对过了，结果是对的" });
    await repo.releaseCheck();
    await expect(page.getByText("核对过了，结果是对的").first()).toBeVisible({ timeout: 60_000 });
    const listed = await openQueued(page, next);
    await expect(openedItem(page), "不在等他、在做、在等里").toHaveAttribute("data-state", "done");
    // 答完到收尾还有一小会儿。打开时它要是还在「要你处理」里，做完了就不列在那个视图里了，换到「完成」去看。
    await view(page, "完成");
    await expect(listed).toContainText("已回复。");
    await listed.getByRole("button").first().click();
    await expect(await part(page, "成果"), "结论不用回原对话也看得到").toContainText("核对过了，结果是对的");
    await part(page, "验收");
    const state = page.getByRole("region", { name: "交付核验" });
    await bothWidths(page, "queued-answered", state, async () => {
      await expect(state).toContainText("已完成");
      await expect(state).toContainText("已回复。");
      for (const not of ["未核实", "没有独立检查记录", "你看过以后点的完成"]) await expect(state).not.toContainText(not);
    });
  });

  test("排着等前一件的活轮到时额度用完，写明几点接着做，到点自己做完再提交，不来问他", async ({ page, request, repo }) => {
    test.setTimeout(240_000);
    await host(page, repo);
    await repo.plan({ holdCheckout: true, write: calc(42, waitForQueue), says: "先改了一版" });
    await say(page, "先改一版计算");
    await expect(page).toHaveURL(/\/c\/thr_/);
    const first = page.url().split("/").at(-1).split("?")[0], before = repo.head();
    await expect(page.getByText("先改了一版").first()).toBeVisible({ timeout: 30_000 });
    await repo.plan({ queues: { thread_id: first, then: "把计算结果改对" }, says: "排好了" });
    await page.goto("/c");
    const next = await queueCalculation(page, "auto");
    await repo.finishFirst();
    await expect(page.getByText("排好了").first()).toBeVisible({ timeout: 30_000 });
    await repo.plan({ write: calc(8), limit: 20, trackLimit: true });
    await repo.releaseCheck();
    const stopped = page.locator("[data-stopped]").last();
    await expect(stopped).toContainText(/额度用完了，约 .+ 恢复，到点自己接着做/, { timeout: 60_000 });
    const thread = page.url();
    const detail = await page.evaluate(async (id) => (await fetch("/api/v1/threads/" + id)).json(), next);
    expect(detail.session.Status).toBe("paused_quota");
    const inCopy = await repo.copyContents(detail.session.WorktreePath);
    expect(inCopy).toBe(calc(8));
    const original = await repo.now();
    expect(original).toBe(calc(42, waitForQueue));
    await test.info().attach("while-waiting.json", {
      body: JSON.stringify({ state: detail.session.Status, original, inCopy }),
      contentType: "application/json",
    });
    await repo.plan({ write: calc(42), says: "改好了", trackLimit: true });
    await expect(await openQueued(page, next)).toContainText(/额度用完了，约 .+ 恢复，到点自己接着做/);
    await expect(openedItem(page), "不算等他的").toHaveAttribute("data-state", "wait");
    await capture(page, "queued-limit");
    expect(repo.git("rev-list", "--count", before + "..HEAD"), "做到一半的没有提交").toBe("1");
    expect(await repo.now(), "半截还在副本里").toBe(calc(42, waitForQueue));
    const status = await (await request.get("/api/v1/progress")).json();
    const due = Date.parse(status.waiting.find(i => i.thread_id === next && i.limit)?.next_check);
    expect((await repo.quotaTurns()).map(t => t.step)).toEqual(["limited"]);
    expect(due, "核对原目录和副本时依然在等额度").toBeGreaterThan(Date.now());
    await page.goto(thread);
    await expect(page.getByText("额度恢复了，接着做。", { exact: true })).toBeVisible({ timeout: 60_000 });
    await expect.poll(repo.told, { timeout: 30_000 }).toContain("那一轮要做的是：\n\n把计算结果改对");
    await expect(page.getByText("这一处改动检查通过，已提交到").first()).toBeVisible({ timeout: 60_000 });
    expect(repo.git("rev-list", "--count", before + "..HEAD")).toBe("2");
    expect(await repo.now()).toBe(calc(42));
    const attempts = await repo.quotaTurns();
    expect(attempts.map(t => t.step)).toEqual(["limited", "resumed"]);
    expect(attempts[1].at, "执行器在额度恢复后才重启本轮").toBeGreaterThanOrEqual(due);
    await bothWidths(page, "queued-limit-done", page.getByText("这一处改动检查通过，已提交到").first(), async () => {
      await expect(page.locator("main")).not.toContainText("在这里说一声");
      await expect(waiting(page)).toHaveCount(0);
    });
    await expect(await openQueued(page, next)).toContainText("这一处改动检查通过，已提交到");
    await expect(openedItem(page), "不在等他、在做、在等里").toHaveAttribute("data-state", "done");
  });

  test("改到一半出错断了，又做完他说的另一句，写明前一句没做完来问，只再查一遍也不提交，让它做完才一起提交", async ({ page, repo }) => {
    test.setTimeout(240_000);
    await host(page, repo);
    const before = repo.head(), card = waiting(page), unit = "\n// 单位：元\n";
    const both = "前面「把计算结果改对」没做完，calc.go 改了还没有检查和提交。";
    await repo.plan({ write: calc(42), fails: true });
    await say(page, "把计算结果改对");
    await expect(card).toContainText("没做完：模型服务出错", { timeout: 60_000 });
    await repo.plan({ write: calc(42) + unit, says: "单位写上了" });
    await say(page, "另外写上单位");
    await expect(page.getByText("单位写上了")).toBeVisible({ timeout: 40_000 });
    await expect(card).toContainText(both, { timeout: 40_000 });
    await bothWidths(page, "half-and-more", card, async () => {
      await expect(card.getByRole("button", { name: "检查并提交" })).toBeVisible();
      await expect(page.getByText(both + "想接着做，在这里说一声。")).toHaveCount(1);
    });
    const thread = page.url();
    await open(page);
    await expect(openedItem(page)).toHaveAttribute("data-state", HIS);
    await expect(nextStep(page)).toContainText(both);
    expect(repo.head(), "做到一半的没有提交").toBe(before);
    await page.goto(thread);
    const passed = "检查通过了，前面「把计算结果改对」没做完，所以还没提交。";
    await say(page, "重新检查");
    await expect(card).toContainText(passed, { timeout: 90_000 });
    await bothWidths(page, "half-only-checked", card, async () => {
      await expect(card.getByRole("button", { name: "检查并提交" })).toBeVisible();
      await expect(page.getByText(passed + "想接着做，在这里说一声。")).toHaveCount(1);
    });
    expect(repo.head(), "只说再查一遍，没有提交").toBe(before);
    await repo.plan({ says: "核对过了，前面断掉的那句其实已经改对" }); // and it writes nothing more
    await say(page, "接着把它改对");
    await expect(page.getByText("没有推送（calc.go）").first()).toBeVisible({ timeout: 90_000 });
    await expect(card).toHaveCount(0);
    expect(repo.git("rev-parse", "HEAD^"), "一起提交，只有一次").toBe(before);
    expect(await repo.now()).toBe(calc(42) + unit);
    await capture(page, "half-finished");
  });

  test("改到一半停下，问一句，接着改，检查中再停下，最后提交并确认做完，改动一直记着", async ({ page, repo }) => {
    test.setTimeout(150_000);
    await host(page, repo);
    const before = repo.head();
    // The owner is writing something in the same directory all the while.
    const his = await repo.busy();
    await repo.plan({ goal: "计算结果改对", write: calc(7), hangs: true });
    await say(page, "把计算结果改对，你盯到做完");
    await expect.poll(repo.now).toBe(calc(7));
    await page.getByRole("button", { name: "停止执行" }).click();
    const thread = page.url();
    const card = waiting(page);
    await bothWidths(page, "stopped", card, async () => {
      await expect(card).toContainText("你停下了这一轮，calc.go 改了还没有检查和提交。");
      await expect(card.getByText("没提交的文件 · 1")).toBeVisible();
      await expect(card.getByRole("button", { name: "检查并提交" })).toBeVisible();
    });

    await repo.plan({ says: "只改了一个文件，结果还不对" });
    await say(page, "现在改到哪了");
    await expect(page.getByText("只改了一个文件，结果还不对")).toBeVisible();
    await open(page);
    await expect(openedItem(page)).toHaveAttribute("data-state", HIS);
    await expect(nextStep(page)).toContainText("calc.go 改了还没有检查和提交");
    await nextStep(page).getByText("没提交的文件 · 1").click();
    await expect(nextStep(page).locator("[data-uncommitted]").getByRole("listitem")).toHaveText(["calc.go"]);

    await page.goto(thread);
    await repo.plan({ write: calc(42, 100), says: "改好了" });
    await say(page, "接着改");
    await open(page);
    const stop = page.getByRole("button", { name: "停止检查" });
    await bothWidths(page, "checking", stop, async () => {
      await expect(nextStep(page)).toContainText("正在独立检查候选改动", { timeout: 20_000 });
      await expect(stop).toBeVisible();
    });
    await stop.click();
    await expect(page.getByText("已停下检查，calc.go 改了还没有提交。").first()).toBeVisible();
    await bothWidths(page, "check-stopped", nextStep(page), async () => {
      await expect(openedItem(page)).toHaveAttribute("data-state", HIS);
      await expect(nextStep(page)).toContainText("你停下了检查，calc.go 改了还没有提交。");
      await expect(nextStep(page).getByRole("button", { name: "检查并提交" })).toBeVisible();
    });
    expect(repo.head()).toBe(before);

    await page.goto(thread);
    await repo.plan({ write: calc(42), says: "检查会快一些" });
    await say(page, "接着做，检查别那么久");
    await expect.poll(repo.head, { timeout: 60_000 }).not.toBe(before);
    expect(repo.git("rev-parse", "HEAD^")).toBe(before);
    expect(repo.git("diff", "--name-only", before, "HEAD")).toBe("calc.go");
    await expect(card).toContainText("没有推送（calc.go）", { timeout: 20_000 });
    expect(await repo.owners()).toEqual(his);
    await expect(card.getByText("没提交的文件 ·")).toHaveCount(0);

    await repo.plan({ confirm: true, says: "好" });
    await say(page, "这个目标做完了");
    await expect(page.getByText("已算做完")).toBeVisible();
    await open(page);
    await expect(openedItem(page)).toHaveAttribute("data-state", "done");
    await expect(itemRow(page, "计算结果改对")).toHaveCount(1);
    await expect(itemRow(page, "计算结果改对")).toContainText("检查通过，已提交到");
  });

  test("改到一半额度用完，等着的时候只写几点接着做，不等了才来问，到点接着做完再提交", async ({ page, repo }) => {
    test.setTimeout(150_000);
    await host(page, repo);
    const before = repo.head(), card = waiting(page), half = page.getByText("calc.go 改了还没有检查和提交");
    const when = page.locator("main").getByText(/额度用完了，约 .+ 恢复，到点自己接着做/);
    await repo.plan({ write: calc(7), limit: 7200 });
    await say(page, "把计算结果改对");
    await expect(page.locator("[data-stopped]").last()).toContainText("到点自己接着做", { timeout: 20_000 });
    expect(await repo.now()).toBe(calc(7));
    const thread = page.url();
    await bothWidths(page, "limit-half-done", page.locator("[data-stopped]").last(), async () => {
      await expect(when).toHaveCount(1);
      await expect(card).toHaveCount(0);
      await expect(half).toHaveCount(0);
    });
    await open(page);
    await bothWidths(page, "limit-half-done-lane", nextStep(page), async () => {
      await expect(openedItem(page)).toHaveAttribute("data-state", "wait");
      await expect(nextStep(page)).toContainText(/额度用完了，约 .+ 恢复，到点自己接着做/);
      await expect(nextStep(page).getByText("没提交的文件 · 1")).toBeVisible();
    });
    await nextStep(page).getByRole("button", { name: "不用了", exact: true }).click();
    await expect(openedItem(page)).toHaveAttribute("data-state", HIS);
    await expect(nextStep(page)).toContainText("这一轮没做完，calc.go 改了还没有检查和提交。");
    await expect(nextStep(page).getByRole("button", { name: "检查并提交" })).toBeVisible();
    expect(repo.head()).toBe(before);

    await page.goto(thread);
    await expect(card).toContainText("这一轮没做完，calc.go 改了还没有检查和提交。");
    const told = await half.count();
    await repo.plan({ write: calc(8), limit: 8 });
    await say(page, "接着改");
    await expect.poll(repo.now).toBe(calc(8));
    await repo.plan({ write: calc(42), says: "改好了" });
    await expect(when).toHaveCount(1);
    await expect(card).toHaveCount(0);
    await expect(page.getByText("额度恢复了，接着做。", { exact: true })).toBeVisible({ timeout: 40_000 });
    await expect.poll(repo.head, { timeout: 60_000 }).not.toBe(before);
    expect(repo.git("rev-parse", "HEAD^"), "做到一半的没有单独提交").toBe(before);
    expect(await repo.now()).toBe(calc(42));
    await expect(page.getByText("没有推送（calc.go）").first()).toBeVisible({ timeout: 20_000 });
    expect(await half.count(), "第二次等的时候没有另说一句").toBeLessThanOrEqual(told);
    await capture(page, "limit-gone-on");
  });

  test("改到一半额度用完，放回去写明到点在他的目录里接着做，补一句又用完也不丢前一句，一起做完才提交", async ({ page, repo }) => {
    test.setTimeout(150_000);
    await inACopy(page, repo);
    const before = repo.head(), stopped = page.locator("[data-stopped]").last();
    await repo.plan({ write: calc(7), limit: 7200 });
    await say(page, "把计算结果改对");
    await expect(stopped).toContainText("到点自己接着做", { timeout: 30_000 });
    expect(await repo.now()).toBe(calc(0));
    await applyToOriginal(page);
    const back = page.locator("[data-system-notice]").filter({ hasText: "放回去了 1 个文件" });
    await bothWidths(page, "limit-put-back", back, async () => {
      await expect(back).toContainText(/额度恢复后会在你的目录里接着做$/, { timeout: 30_000 });
      await expect(stopped).toContainText("到点自己接着做");
      await expect(page.locator("main")).not.toContainText("想接着做，在这里说一声");
      await expect(waiting(page)).toHaveCount(0);
    });
    expect(await repo.now()).toBe(calc(7));

    await repo.plan({ limit: 5 });
    await say(page, "另外写上单位");
    await expect.poll(repo.told).toContain("另外写上单位");
    await repo.plan({ write: calc(42), says: "两样都改好了" });
    await expect(page.getByText("两样都改好了")).toBeVisible({ timeout: 40_000 });
    expect(await repo.told()).toMatch(/1\. 把计算结果改对\n\n2\. 另外写上单位/);
    await expect(page.locator("[data-user-message]")).toHaveCount(2);
    await expect.poll(repo.head, { timeout: 60_000 }).not.toBe(before);
    expect(repo.git("rev-parse", "HEAD^"), "做到一半的没有单独提交").toBe(before);
    expect(await repo.now()).toBe(calc(42));
    await capture(page, "limit-both-done");
  });

  test("设备看不清目录里有哪些改动时写明原因，处理好以后列出文件先问一声再提交", async ({ page, repo }) => {
    test.setTimeout(420_000);
    await host(page, repo);
    const before = repo.head();
    // Git takes no snapshot of a file it may not read.
    await repo.plan({ goal: "计算结果改对", write: calc(42), secret: "secret", says: "改好了" });
    await say(page, "把计算结果改对，你盯到做完");
    const card = waiting(page);
    await expect(card).toContainText('看不清项目目录里有哪些改动，原因是「open("secret"): Permission denied」', { timeout: 120_000 });
    await bothWidths(page, "blind", card, () => expect(card).toContainText("处理好以后会自动接着看，在那之前不检查，也不提交。"));
    await page.reload();
    await showAll(page);
    const told = page.getByText("看不清项目目录里有哪些改动");
    await expect(told.and(page.locator(":not(.rb *)"))).toHaveCount(2); // on the card, and once in the conversation
    await expect(page.locator('#hm-threads [data-thread][title*="看不清项目目录里有哪些改动"]')).toHaveCount(1); // the list tells it when he points at the row
    expect(repo.head()).toBe(before);

    await writeFile(join(repo.path, "notes.md"), "本人写到一半\n"); // nobody can tell afterwards whose it is
    await rm(join(repo.path, "secret"));
    await bothWidths(page, "in-doubt", card, () => expect(card).toContainText("分不清 calc.go、notes.md 是谁改的，先不检查也不提交", { timeout: 200_000 }));
    expect(repo.head()).toBe(before);
    await card.getByRole("button", { name: "检查并提交" }).click();
    await expect(card).toContainText("没有推送（calc.go、notes.md）", { timeout: 200_000 });
  });

  test("副本里的改动放回来，检查并提交只带放回来的，本人写到一半的先问", async ({ page, repo }) => {
    test.setTimeout(240_000);
    const his = await repo.busy(), before = repo.head();
    await putsBack(page, repo);
    const card = waiting(page), commit = card.getByRole("button", { name: "检查并提交" });
    await bothWidths(page, "back-from-copy", card, async () => {
      await expect(card).toContainText("副本里的改动放回来了，calc.go 还没有检查和提交。");
      await expect(card.getByText("没提交的文件 · 1")).toBeVisible();
      await expect(commit).toBeVisible();
    });
    await commit.click();
    await bothWidths(page, "back-and-mixed", card, () => expect(card).toContainText("动手之前，calc.go 里就有没提交的改动。", { timeout: 60_000 }));
    expect(repo.head()).toBe(before);
    await commit.click();
    await expect(page.getByText("检查通过，已提交到 local 的 main，没有推送（calc.go）。").first()).toBeVisible({ timeout: 180_000 });
    await expect(card).toHaveCount(0); // nobody set a goal, so nothing is left to confirm
    expect(repo.git("diff", "--name-only", before, "HEAD")).toBe("calc.go");
    expect(await repo.owners()).toEqual(his);
    // The home page says so too, each time once.
    await page.goto("/");
    const results = page.locator("[data-result]");
    await expect(results).toHaveCount(3);
    for (const [i, words] of ["副本里的改动放回来了，calc.go 还没有检查和提交", "动手之前，calc.go 里就有没提交的改动", "检查通过，已提交到 local 的 main，没有推送（calc.go）"].entries())
      await expect(results.nth(i)).toContainText(words);
    await bothWidths(page, "results-at-home", results.last(), () => expect(results.last()).toBeInViewport());
    await results.last().getByRole("button").click();
    await expect(page).toHaveURL(/\/c\/thr_/);
  });

  test("放回来又撤销，进度和目标页不再写没提交，本人写到一半的还在", async ({ page, repo }) => {
    test.setTimeout(180_000);
    await putsBack(page, repo, { goal: "计算结果改对" });
    const thread = page.url(), card = waiting(page);
    await expect(card).toContainText("副本里的改动放回来了，calc.go 还没有检查和提交。");
    await open(page);
    await expect(openedItem(page)).toHaveAttribute("data-state", HIS);
    await expect(nextStep(page)).toContainText("副本里的改动放回来了，calc.go 还没有检查和提交。");
    await page.goto(thread);
    await itsItem(await info(page)).click();
    const ask = page.locator("[data-next] [data-progress-card]"), done = page.getByRole("button", { name: "验收并完成" });
    await expect(ask).toBeVisible();
    await part(page, "验收");
    const goal = page.url();
    await done.click();
    await expect(page.getByText("还有 1 个文件改了没提交：calc.go。算做完以后它们留在设备上不动")).toBeVisible();

    await page.goto(thread);
    await changes(page);
    const panel = page.locator("[data-diff-tab-panel]");
    await panel.getByRole("button", { name: "撤销上轮", exact: true }).click();
    await panel.getByRole("button", { name: "确认撤销", exact: true }).click();
    await expect.poll(repo.now).toBe(half(0));
    await page.locator("main").getByRole("tab", { name: "对话", exact: true }).click();
    const undone = page.getByText("改动已经回到原样，没有要提交的了。").filter({ visible: true }).first();
    await bothWidths(page, "back-and-undone", undone, async () => {
      await expect(undone).toBeVisible();
      await expect(page.getByText("没提交的文件 ·")).toHaveCount(0);
    });
    await page.goto(goal);
    await expect(openedItem(page)).toHaveAttribute("data-state", "todo");
    await expect(page.getByText(/没有检查和提交|没提交/)).toHaveCount(0);
    await expect(done).toBeEnabled();
    await expect(ask).toHaveCount(0);
    await done.click();
    await expect(openedItem(page)).toHaveAttribute("data-state", "done");
    await expect(done).toHaveCount(0);
  });

  test("说了先别提交就留着等他看，他说可以了或者点了才提交，提交是他的名字，写清改了什么", async ({ page, repo }) => {
    test.setTimeout(240_000);
    await host(page, repo);
    repo.git("config", "user.name", "QA");
    repo.git("config", "user.email", "qa@local");
    const before = repo.head(), card = waiting(page), first = "把计算结果改对，先别提交，我看过再说", again = "加一行说明，这处也先放着";
    await repo.plan({ write: calc(42), says: "改好了", wait: first, title: "得数不对" });
    await say(page, first);
    await bothWidths(page, "kept-back", card, async () => {
      await expect(card).toContainText("检查通过了，你说过先别提交，等你看。", { timeout: 90_000 });
      await expect(card.getByText("没提交的文件 · 1")).toBeVisible();
      await expect(card.getByRole("button", { name: "检查并提交" })).toBeVisible();
    });
    // What Alex opened for it goes by the name of the conversation.
    await expect(itsItem(await info(page))).toContainText("得数不对");
    await showAll(page);
    await expect(talk(page, /^得数不对/).first()).toBeVisible();
    await page.waitForTimeout(12_000); // a round of looking at everything passes, and it still waits
    expect(repo.head()).toBe(before);
    // Neither a question nor another check lets it go, and he hears so.
    await repo.plan({ says: "一处", wait: "改了几处" });
    await say(page, "改了几处");
    await expect(page.getByText("还没提交。要提交，回「检查并提交」。", { exact: true })).toBeVisible({ timeout: 60_000 });
    await say(page, "重新检查");
    await expect(page.getByText("好，再查一遍。", { exact: true })).toBeVisible();
    await expect(page.getByText("检查通过了，你说过先别提交，等你看。想接着做")).toHaveCount(2, { timeout: 90_000 });
    expect(repo.head()).toBe(before);
    await repo.plan({ says: "好" });
    await say(page, "看过了，没问题");
    await expect.poll(repo.head, { timeout: 60_000 }).not.toBe(before);
    expect(repo.git("log", "-1", "--format=%an <%ae>|%cn <%ce>|%s")).toBe("QA <qa@local>|Alex <alex@local>|" + commitLine);
    expect(repo.git("log", "-1", "--format=%b")).toMatch(/^Alex-Job: job_\w+$/);
    await expect(page.getByText("没有推送（calc.go）").first()).toBeVisible({ timeout: 20_000 });

    const once = repo.head();
    await repo.plan({ write: calc(42) + "\n// 得数\n", says: "加好了", wait: again });
    await say(page, again);
    await expect(card).toContainText("检查通过了，你说过先别提交，等你看。", { timeout: 90_000 });
    expect(repo.head()).toBe(once);
    await expect(itsItem(await info(page))).toContainText(commitLine); // and what comes later by its commit
    await card.getByRole("button", { name: "检查并提交" }).click();
    await expect(page.getByText("检查已经通过，这就提交。").first()).toBeVisible();
    await expect.poll(repo.head, { timeout: 60_000 }).not.toBe(once);
    await expect(card).toHaveCount(0, { timeout: 20_000 });
  });

  test("他说检查并提交以后马上在另一条对话里接着改同一个文件，两次提交各是各的，不问要不要一起提交", async ({ page, repo }) => {
    test.setTimeout(300_000);
    await host(page, repo);
    const before = repo.head(), his = calc(42, 6), more = his + "\n// 另一条对话加的\n";
    await repo.plan({ write: his, fails: true });
    await say(page, "把计算结果改对");
    await expect(waiting(page)).toContainText("还有 1 个文件改了没提交：calc.go", { timeout: 60_000 });
    await repo.plan({ write: more, says: "加好了" });
    await say(page, "检查并提交");
    await expect(page.getByText("好，检查通过就提交。", { exact: true })).toBeVisible();
    await page.goto("/c");
    await say(page, "给计算结果加一行说明");
    const after = page.getByText("里前面的改动还在检查和提交，那边提交完就接着检查这一处。").first();
    await expect(after).toBeVisible({ timeout: 60_000 });
    await expect.poll(() => repo.git("rev-list", "--count", before + "..HEAD"), { timeout: 180_000 }).toBe("2");
    expect(repo.git("show", "HEAD^:calc.go")).toBe(his.trim());
    expect(repo.git("show", "HEAD:calc.go")).toBe(more.trim());
    expect(repo.git("status", "--porcelain")).toBe("");
    await expect(page.getByText("没有推送（calc.go）").first()).toBeVisible({ timeout: 20_000 });
    await expect(page.getByText("要一起提交")).toHaveCount(0);
  });

  test("模型出错中断后让它检查并提交，页面跟着检查结果走", async ({ page, repo }) => {
    test.setTimeout(240_000);
    await host(page, repo);
    const before = repo.head();
    await repo.plan({ goal: "计算结果改对", write: calc(42), fails: true });
    await say(page, "把计算结果改对，你盯到做完");
    const card = waiting(page);
    await expect(card).toContainText("没做完：模型服务出错", { timeout: 60_000 });
    expect(repo.head()).toBe(before);
    const start = performance.now();
    await card.getByRole("button", { name: "检查并提交" }).click();
    await expect(card).toContainText("检查通过，已提交到", { timeout: 120_000 });
    const elapsedMs = Math.round(performance.now() - start);
    expect(repo.git("rev-list", "--count", before + "..HEAD")).toBe("1");
    expect(repo.git("show", "HEAD:calc.go")).toBe(calc(42).trim());
    await test.info().attach("review-to-commit.json", {
      body: JSON.stringify({ elapsedMs }), contentType: "application/json",
    });
    await bothWidths(page, "after-failure", card, async () => {
      await expect(card).not.toContainText("没做完：");
      await expect(page.getByText("没做完：")).toHaveText(["没做完：模型服务出错"]); // only what that turn itself came to
    });
    await open(page);
    await expect(openedItem(page)).toHaveAttribute("data-state", HIS);
    await expect(nextStep(page)).toContainText("检查通过，已提交到");
  });
});

test("检查时本人又改了同一个文件，先问一声再提交", async ({ page, repo }) => {
  test.setTimeout(480_000);
  await host(page, repo);
  const before = repo.head();
  await repo.plan({ goal: "计算结果改对", write: calc(42, 8), says: "改好了" });
  await say(page, "把计算结果改对，你盯到做完");
  await expect(page.getByText("正在独立检查候选改动").first()).toBeVisible({ timeout: 60_000 });
  await writeFile(join(repo.path, "calc.go"), calc(42) + "\n// 本人写的\n");
  const card = waiting(page);
  await bothWidths(page, "written-since", card, async () => {
    await expect(card).toContainText("这件事改完以后，calc.go 又被改过，那部分不是这件事改的。", { timeout: 180_000 });
    await expect(card.getByRole("button", { name: "检查并提交" })).toBeVisible();
  });
  expect(repo.head()).toBe(before);
  await card.getByRole("button", { name: "检查并提交" }).click();
  await expect(card).toContainText("没有推送（calc.go）", { timeout: 180_000 });
  expect(repo.git("show", "HEAD:calc.go")).toContain("本人写的");
});

test("删掉已提交过的文件不来问，和别的改动一起提交，历史里还在", async ({ page, repo }) => {
  test.setTimeout(240_000);
  await writeFile(join(repo.path, "help.go"), "package qa\n");
  repo.git("add", "help.go");
  repo.git("commit", "-qm", "help");
  await host(page, repo);
  const before = repo.head(), card = waiting(page);
  await repo.plan({ write: calc(42), drops: "help.go", says: "改好了" });
  await say(page, "把计算结果改对");
  await expect.poll(repo.head, { timeout: 90_000 }).not.toBe(before);
  expect(repo.git("diff", "--name-status", before, "HEAD")).toBe("M\tcalc.go\nD\thelp.go");
  expect(repo.git("show", before + ":help.go")).toBe("package qa");
  await expect(card).toHaveCount(0, { timeout: 20_000 });
});

test("分支移不动时本人的暂存区不变，下次提交只有他自己的文件", async ({ page, repo }) => {
  test.setTimeout(480_000);
  await host(page, repo);
  const before = repo.head(), his = await repo.busy(), lock = join(repo.path, ".git", "refs", "heads", "main.lock");
  await writeFile(lock, "");
  await repo.plan({ goal: "计算结果改对", write: calc(42), says: "改好了" });
  await say(page, "把计算结果改对，你盯到做完");
  const card = waiting(page);
  await expect(card).toContainText("无法快进目标分支", { timeout: 180_000 });
  expect(repo.git("diff", "--cached", "--name-only")).toBe("notes.txt");
  expect(repo.git("diff", "--cached")).toBe(his[1]);
  await rm(lock);
  repo.git("commit", "-qm", "his own");
  expect(repo.git("diff", "--name-only", before, "HEAD")).toBe("notes.txt");

  await card.getByRole("button", { name: "检查并提交" }).click();
  await expect(card).toContainText("没有推送（calc.go）", { timeout: 180_000 });
  expect(repo.git("diff", "--name-only", "HEAD^", "HEAD")).toBe("calc.go");
});

test("改动随另一件事一起提交，写明是随哪一件", async ({ page, repo }) => {
  test.setTimeout(480_000);
  await host(page, repo);
  await repo.plan({ goal: "计算结果改对", write: calc(7), fails: true });
  await say(page, "把计算结果改对，你盯到做完");
  const card = waiting(page);
  await expect(card).toContainText("还有 1 个文件改了没提交：calc.go", { timeout: 60_000 });
  const first = page.url();
  await page.goto("/c");
  await repo.plan({ goal: "计算结果写成常量", write: calc(42), says: "改好了" });
  await say(page, "把计算结果写成常量，你盯到做完");
  await expect(card).toContainText("calc.go（「计算结果改对」留下的）", { timeout: 180_000 });
  await card.getByRole("button", { name: "检查并提交" }).click();
  await expect(card).toContainText("没有推送（calc.go）", { timeout: 180_000 });
  await page.goto(first);
  await expect(page.getByText("calc.go 的改动已经在「计算结果写成常量」那次提交里了。").first()).toBeVisible({ timeout: 180_000 });
  await expect(page.getByText("不是 Alex 提交的")).toHaveCount(0);
});

test("返修一直出错就写已自动暂停，没通过时确认做完先说还有哪些文件没提交，再确认一次才关", async ({ page, repo }) => {
  test.setTimeout(240_000);
  await host(page, repo);
  const before = repo.head();
  await repo.plan({ goal: "计算结果改对", write: calc(1), says: "改好了" });
  await say(page, "把计算结果改对，你盯到做完");
  const card = waiting(page);
  for (const n of [2, 3]) {
    await expect(card).toContainText("没做完", { timeout: 90_000 });
    await repo.plan({ write: calc(n), says: "再改一次" });
    await say(page, "接着做");
    await expect(card).toBeHidden();
  }
  await bothWidths(page, "paused", card, async () => {
    await expect(card).toContainText("连续 3 次没做完，已自动暂停。", { timeout: 90_000 });
    await expect(card).toContainText("还有 1 个文件改了没提交：calc.go。想接着做，在原对话里说一声。");
    await expect(card.getByRole("button", { name: "重新检查" })).toBeVisible();
  });
  const talk = page.url();
  await open(page);
  await expect(openedItem(page)).toHaveAttribute("data-state", HIS);
  await expect(nextStep(page)).toContainText("已自动暂停");

  await page.goto(talk);
  await repo.plan({ write: calc(4), says: "再改一次" }, { write: calc(5), says: "返修好了" });
  await say(page, "接着做");
  await expect(card).toContainText("返修没有产生新改动", { timeout: 90_000 });
  await expect(card.getByRole("button", { name: "重新检查" })).toBeVisible();
  await itsItem(await info(page)).click();
  await expect(page).toHaveURL(/\/missions\/mis_/);
  const done = page.getByRole("button", { name: "验收并完成" }), leave = page.getByRole("button", { name: "留下这些文件，算做完" });
  await part(page, "验收");
  await bothWidths(page, "leftover", leave, async () => {
    await page.reload();
    await done.click(); // the button to confirm with is where he has just pressed
    await expect(page.getByText("还有 1 个文件改了没提交：calc.go。算做完以后它们留在设备上不动，不会检查也不会提交。")).toBeVisible();
    await expect(leave).toBeInViewport();
  });
  await page.reload();
  await expect(leave).toHaveCount(0); // it was not done with one click
  await done.click();
  await leave.click();
  await expect(openedItem(page)).toHaveAttribute("data-state", "done");
  await expect(leave).toHaveCount(0);
  await page.goto("/missions?view=done");
  await expect(its(page)).toContainText("还有 1 个文件改了没提交：calc.go");
  expect(repo.head()).toBe(before);
  expect(repo.git("status", "--porcelain")).toBe("M calc.go");
});
