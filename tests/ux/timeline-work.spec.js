import { execFileSync } from "node:child_process";
import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";
import { answers, within, info } from "./home.js";

// 首页那一行答完以后：改了哪些文件、用了多久、是谁用哪一档在哪台设备上做的、用了多少。都来自真做过的一轮，没记下的就不写。
const claude = `#!/bin/sh
[ "$1" = -p ] || exit 0
echo '{"type":"system","subtype":"init","session_id":"s1","model":"claude-opus-5-6"}'
case "$*" in
*对账*)
  echo '{"type":"assistant","message":{"model":"claude-opus-5-6","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"sh 改账单.sh"}}]}}'
  printf '口径二\\n口径三\\n' > 账单.md
  sleep 1
  echo '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":false,"content":"改了 3 行"}]}}' ;;
*拆成两份*) echo 甲 > 甲.md; echo 乙 > 乙.md ;;
esac
echo '{"type":"assistant","message":{"model":"claude-opus-5-6","content":[{"type":"text","text":"做完了"}]}}'
echo '{"type":"result","subtype":"success","is_error":false,"result":"做完了","usage":{"input_tokens":3000,"cache_read_input_tokens":27000,"output_tokens":2000}}'
`;
const headers = { "X-Alex-Web": "1" };
async function repository(home) {
  const repo = join(home, "ledger");
  const git = (...args) => execFileSync("git", ["-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", ...args], { encoding: "utf8" });
  await mkdir(repo);
  git("init", "-q", "-b", "main");
  await writeFile(join(repo, "账单.md"), "口径一\n");
  git("add", "-A");
  git("commit", "-qm", "base");
  return repo;
}

for (const [entry, width] of [["domain", 1440], ["local", 390]])
  test.describe(entry + " " + width, () => {
    test.use({ entry, claude, viewport: { width, height: 844 }, hasTouch: width === 390 });

    test("用命令改的文件也写在汇报卡上，过程到对话里看，写着哪一档、用了多少；没记下的不写也不留空位", async ({ page, request, hubHome }) => {
      const repo = await repository(hubHome);
      const tier = await request.put("/api/v1/tiers/workhorse", { headers, data: { candidates: [{ harness: "cc", effort: "high" }], is_default: true } });
      expect(tier.ok(), await tier.text()).toBeTruthy();
      const send = async (prompt) => (await request.post("/api/v1/chat/send", { headers, data: { prompt, cwd: repo, tier: "workhorse" } })).json();
      const { thread_id } = await send("把账单对账");
      await page.goto("/");
      const answer = answers(page), changed = answer.locator("[data-f=files]"), steps = answer.locator("[data-f=proc]");
      await expect(answer).toContainText("做完了", { timeout: 15_000 });
      await expect(answer.locator("[data-report-state]")).toHaveText("做完了");
      await expect(answer.locator("[data-report-took]")).toHaveText(/^用时 \d+ 秒$/);
      await expect(changed).toHaveText("改了 1 个文件+2−1");
      await expect(changed).toHaveAttribute("title", "账单.md");
      await steps.click();
      await expect(page).toHaveURL(new RegExp("/c/" + thread_id));
      await expect(page.locator("[data-trace-cmd]"), "过去就摊开着").toContainText("sh 改账单.sh");
      await expect(page.locator("[data-ran]")).toContainText("日常主力 高");
      await expect(page.locator("[data-ran]")).toContainText("3.2万 token · 缓存 90%");
      expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "ran");
      await page.goto("/");
      await changed.click();
      await expect(page).toHaveURL(new RegExp("/c/" + thread_id));
      await expect((await info(page)).getByRole("group", { name: "改动" })).toContainText("+2");

      await send("拆成两份");
      await page.goto("/");
      await expect(changed).toHaveText("改了 2 个文件+2", { timeout: 15_000 });

      // 以前的版本没有记这些。
      within(hubHome, (db) => {
        db.exec("UPDATE instructions SET files='', item=json_remove(item,'$.started_at')");
        db.exec("UPDATE usage_events SET command_id=''");
        db.exec("UPDATE sessions SET model='', effort='', tier=''");
      });
      await page.reload();
      const old = page.locator("[data-answer]").first();
      await expect(old.locator("[data-f=proc]")).toHaveText("过程 1 步");
      await expect(page.locator("[data-f=files]")).toHaveCount(0);
      await old.locator("[data-f=proc]").click();
      await expect(page.locator("[data-ran]").first()).toHaveText("local");
      await capture(page, "old");
    });
  });
