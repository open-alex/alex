import { readFile } from "node:fs/promises";
import { decider, useDecider } from "./decider.js";
import { connect, pair } from "./device.js";
import { test, expect, capture, go as inApp } from "./fixture.js";
import { efforts, letGo, models, option, runBy, unfold } from "./home.js";

test.use({ initialPermission: "auto" });

// Answers the way the real one does. The words decide what it does with the turn.
const claude = `#!${process.execPath}
const args = process.argv.slice(2);
if (args[0] !== "-p") { console.log("2.1.0"); process.exit(0); }
const id = args.includes("--resume") ? args[args.indexOf("--resume") + 1] : require("node:crypto").randomUUID();
const line = (v) => console.log(JSON.stringify(v));
const say = (text, more) => line({ type: "assistant", message: { content: [{ type: "text", text }] }, session_id: id, ...more });
const end = (result, more) => line({ type: "result", subtype: "success", is_error: false, result, session_id: id, usage: { input_tokens: 1, output_tokens: 1 }, ...more });
const model = args.includes("--model") ? args[args.indexOf("--model") + 1] : "";
const asked = args.at(-1);
(async () => {
  line({ type: "system", subtype: "init", session_id: id });
  if (model === "claude-gone" || (!model && asked.includes("用默认的"))) {
    const why = "There's an issue with the selected model (" + (model || "claude-default") + ").";
    say(why, { error: "model_not_found", is_api_error_message: true, api_error_status: 404 });
    return end(why, { is_error: true, terminal_reason: "api_error", api_error_status: 404 });
  }
  let text = "Claude 记下了";
  if (asked.includes("写一份手册")) {
    require("node:fs").writeFileSync("从零装修手册.html", "<h1>从零装修</h1>");
    text = "做好了：[手册](./" + encodeURIComponent("从零装修手册.html") + ")，参照了 [系统文件](/tmp/别处/没有.txt)，全路径 [手册](file://" + process.cwd() + "/从零装修手册.html)";
  }
  if (asked.includes("先说说清单")) text = "清单会放进 ^清单.md^ 里。".replaceAll("^", String.fromCharCode(96));
  if (asked.includes("写一份清单")) {
    require("node:fs").writeFileSync("清单.md", "- 灯");
    const full = process.cwd() + "/清单.md";
    text = ("写在 ^清单.md^ 里，第一行是 ^清单.md:1^。全路径 ^" + full + "^，单独一行也行：||^^^|./清单.md|^^^||" +
      "再说一遍 ^清单.md^。用 ^npm run build^ 看，参照了 ^/etc/hosts^，^没有.md^ 没有写。").replaceAll("^", String.fromCharCode(96)).replaceAll("|", String.fromCharCode(10));
  }
  if (asked.includes("写报告")) {
    require("node:fs").mkdirSync("src", { recursive: true });
    for (const name of ["report.md", "my report.md"]) require("node:fs").writeFileSync("src/" + name, "# 报告");
    text = "写好了：[报告](src/report.md:12)，[第二段](src/report.md#L3)，[原样](src/report.md)，[带空格](src/my%20report.md:7)";
  }
  if (asked.includes("慢慢写")) {
    say("我先列提纲");
    await new Promise((done) => setTimeout(done, 6000));
  }
  say(text);
  end(text);
})();
`;

const headers = { "X-Alex-Web": "1" };
const button = (page, name) => page.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const picker = (page) => page.locator("[data-model-node-trigger]");
/** 这一句交给谁做。桌面写在输入框边上，手机点开加号看。 */
async function runsBy(page, by, on = "") {
  const words = on ? by + " · " + on : by;
  if (page.viewportSize().width >= 768) return expect(picker(page)).toContainText(words);
  await button(page, "附件、引用和其他选项").click();
  await expect(page.getByRole("menuitem", { name: /^执行器和设备/ })).toContainText(words);
  await page.keyboard.press("Escape");
}
const read = async (request, path) => (await request.get("/api/v1/" + path, { headers })).json();
const thread = (page) => page.url().split("/").at(-1);

const claudeFirst = async (request) => {
  const tier = await request.put("/api/v1/tiers/workhorse", { headers, data: { candidates: [{ harness: "cc" }], is_default: true } });
  expect(tier.ok()).toBeTruthy();
};

async function say(page, text) {
  await box(page).fill(text);
  const sent = page.waitForRequest((r) => r.method() === "POST" && /\/(chat|intake)\/send$/.test(r.url()));
  await button(page, "发送消息").click();
  await expect(page).toHaveURL(/\/c\/[^/]+$/);
  return (await sent).postDataJSON();
}

const answered = (page, n) => expect(page.locator("[data-turn-answer]").filter({ hasText: "Claude 记下了" })).toHaveCount(n);

const levels = ["low", "medium", "high"];
const laptopOf = async (site, request) =>
  connect(site.hub, "laptop", await pair(request, "laptop"), {
    harnesses: ["cc", "fake", "agy"].map((h) => ({
      Harness: h,
      Status: "ready",
      Capabilities: { catalog: { supported_efforts: levels, models: [{ id: h + "-low", label: h, supported_efforts: h === "agy" ? [] : levels }] } },
    })),
  });

function flows(entry, width) {
  const name = (text) => `${text} ${entry} ${width}`;
  test.describe(() => {
    test.use({ entry, claude, viewport: { width, height: 880 } });
    test.beforeEach(({ request }) => claudeFirst(request));

    test(name("选了用不了的模型：说清楚，一下换回默认，话还在，执行器不停用"), async ({ page, request }) => {
      await page.goto("/c");
      const list = await models(page);
      await list.getByLabel("搜索模型").fill("claude-gone");
      await capture(page, "picker");
      await list.getByRole("option", { name: "使用自定义: claude-gone" }).click();
      await say(page, "列一份采购单");
      const card = page.locator("[data-model-refused]");
      await expect(card).toContainText("在 Claude Code 里用不了「claude-gone」这个模型，这一轮没有做");
      await capture(page, "refused");
      const { nodes } = await read(request, "nodes");
      const cc = nodes[0].Harnesses.find((h) => h.Harness === "cc");
      expect([cc.Health?.state ?? "healthy", cc.Capabilities.refused_models]).toEqual(["healthy", ["claude-gone"]]);

      await button(card, "换回默认模型").click();
      await expect(box(page)).toHaveValue("列一份采购单");
      await runsBy(page, "Claude Code");
      expect((await say(page, "列一份采购单")).model).toBe("default");
      await answered(page, 1);
      await expect(button(card, "换回默认模型")).toHaveCount(0);
      await expect(card).toContainText("在 Claude Code 里用不了选的模型");
    });

    test(name("默认模型用不了：有候补就自己换它接着做，没有才停下，卡片给走得通的路"), async ({ page, request }) => {
      const tier = (...candidates) => request.put("/api/v1/tiers/workhorse", { headers, data: { candidates: candidates.map((harness) => ({ harness })), is_default: true } });
      await tier("cc", "fake");
      await page.goto("/c");
      await say(page, "列一份采购单，用默认的");
      const card = page.locator("[data-model-refused]");
      await expect(page.getByText("ack: 列一份采购单，用默认的")).toBeVisible();
      await expect(card).toContainText("你的账号在 Claude Code 里用不了选的模型。");
      await expect(card, "已经有人接着做了").not.toContainText("这一轮没有做");
      await expect(card.getByRole("button", { name: /改用|换回/ }), "已经有人接着做了").toHaveCount(0);
      await expect(page.getByText(/改由 Fake（local）接着做/)).toBeVisible();
      await capture(page, "taken-over");

      await tier("cc");
      await page.goto("/c");
      await say(page, "再列一份，用默认的");
      await expect(card).toContainText("你的账号用不了 Claude Code 的默认模型，这一轮没有做。");
      await expect(button(card, "换回默认模型")).toHaveCount(0);
      await capture(page, "default-refused");
      const first = page.url();
      await page.goto("/c");
      await runBy(page, { by: "Claude Code" });
      await expect((await models(page)).getByRole("option").first()).toContainText("上次用不了");
      await page.keyboard.press("Escape");
      // He names it all the same. That one cannot, so the other goes on here as well.
      await tier("cc", "fake");
      await say(page, "点名再试一次，用默认的");
      await expect(page.getByText("ack: 点名再试一次，用默认的")).toBeVisible();
      await expect(page.getByText(/改由 Fake（local）接着做/)).toBeVisible();
      await expect(card).not.toContainText("这一轮没有做");
      await capture(page, "named-replaced");

      await tier("cc");
      await page.goto(first);
      await expect(card.getByRole("link", { name: "到设置里改", exact: true })).toHaveAttribute("href", "/settings?section=executors");
      await button(card, "改用 Fake").click();
      await expect(box(page)).toHaveValue("再列一份，用默认的");
      expect((await say(page, "再列一份，用默认的")).harness).toBe("fake");
      await expect(page.getByText("ack: 再列一份，用默认的")).toBeVisible();
    });

    test(name("只动一项，别的沿用这条对话的"), async ({ page, request }) => {
      await page.goto("/c");
      await say(page, "列一份采购单");
      await answered(page, 1);
      // The default is another executor now. This conversation stays with its own.
      await request.put("/api/v1/tiers/workhorse", { headers, data: { candidates: [{ harness: "fake" }], is_default: true } });
      await page.reload();
      await runsBy(page, "Claude Code");
      await runBy(page, { effort: "高" });
      await expect(page.getByText("配置已变更")).toBeVisible();
      const sent = await say(page, "再加两盏灯");
      expect([sent.harness, sent.effort, sent.node, sent.tier]).toEqual(["cc", "high", "local", undefined]);
      await answered(page, 2);
      const { session } = await read(request, "threads/" + thread(page));
      expect([session.Harness, session.Effort]).toEqual(["cc", "high"]);
      await expect(page.getByText("原因是换了模型或思考强度")).toBeVisible();
    });

    test(name("只换设备，执行器还是这条对话的"), async ({ page, request, site }) => {
      await page.goto("/c");
      await say(page, "列一份采购单");
      await answered(page, 1);
      const laptop = await laptopOf(site, request);
      try {
        await request.put("/api/v1/tiers/workhorse", { headers, data: { candidates: [{ harness: "fake" }], is_default: true } });
        await page.reload();
        await runBy(page, { on: "laptop" });
        await runsBy(page, "Claude Code", "laptop");
        const sent = await say(page, "再加两盏灯");
        expect([sent.harness, sent.node]).toEqual(["cc", "laptop"]);
        const turn = await laptop.turn();
        expect(turn.harness).toBe("cc");
        laptop.report(turn, "turn.completed", { result: "加好了" });
        await expect(page.getByText("原因是换了设备", { exact: false })).toBeVisible();
        await expect(page.getByText("执行器从", { exact: false })).toHaveCount(0);
        await capture(page, "moved");
      } finally {
        laptop.leave();
      }
    });

    test(name("模型自带强度的，选了它就没有别的强度可选"), async ({ page, request, site }) => {
      const laptop = await laptopOf(site, request);
      try {
        await page.goto("/c");
        await runBy(page, { by: "Antigravity", effort: "中" });
        await (await models(page)).getByRole("option", { name: "agy-low", exact: true }).click();
        await expect(page.locator("[data-tier-trigger], [data-chosen=model] > span")).toHaveText("agy-low");
        await expect((await efforts(page)).getByRole("radio")).toHaveText(["默认"]);
      } finally {
        laptop.leave();
      }
    });

    // the phone hides this page's link behind a menu
    const go = (page, path) => width > 1024 ? inApp(page, path) : page.goto(path);

    test(name("选好执行器去别的页看一眼再回来，还是选好的"), async ({ page }) => {
      await page.goto("/c");
      await expect(box(page)).toBeEnabled();
      await runBy(page, { by: "Fake" });
      await box(page).fill("换它来写");
      await go(page, "/nodes");
      await go(page, "/c");
      await expect(box(page)).toHaveValue("换它来写");
      await runsBy(page, "Fake");
      await capture(page, "still-picked");
      expect((await say(page, "换它来写")).harness).toBe("fake");
    });

    test(name("首页选好的执行器，去别的页看一眼再回来也还在"), async ({ page }) => {
      await page.goto("/");
      await option(page, "执行器");
      await page.getByRole("menuitemradio", { name: "Fake" }).click();
      await go(page, "/nodes");
      await go(page, "/");
      if (width >= 768) await expect(picker(page)).toHaveAttribute("title", /执行器：Fake/);
      const chosen = page.locator("[data-model-node-trigger], [data-chosen=exec]");
      await expect(chosen, "不用点开就看得到").toBeInViewport({ ratio: 1 });
      await expect(chosen).toHaveText(/^Fake/);
      await runsBy(page, "Fake");
      const sent = page.waitForRequest((r) => /\/intake\/send$/.test(r.url()));
      await box(page).fill("换它来写");
      await button(page, "发送").click();
      expect((await sent).postDataJSON().harness).toBe("fake");
    });

    test(name("完全放开离开就退回默认，写好的话和别的选择还在"), async ({ page }) => {
      const asks = page.locator("[data-perm-trigger]");
      const allow = async (mode) => {
        await unfold(page);
        await asks.click();
        await page.locator(`[data-perm-option="${mode}"]`).click();
        if (mode === "bypass") await letGo(page).click();
      };
      for (const path of ["/", "/c"]) {
        await page.goto(path);
        await expect(box(page)).toBeEnabled();
        await allow("default");
        await go(page, "/nodes");
        await go(page, path);
        await expect(asks).toContainText("询问");
        await box(page).fill("看看有哪些旧文件");
        for (const leave of [
          async () => {
            await go(page, "/nodes");
            await go(page, path);
          },
          () => page.reload(),
        ]) {
          await allow("bypass");
          await expect(asks).toContainText("完全放开");
          await leave();
          await expect(box(page)).toHaveValue("看看有哪些旧文件");
          await expect(asks).toContainText("自动");
          await expect(page.locator("[data-bypass-banner]")).toHaveCount(0);
        }
      }
      await capture(page, "asks-again");
      // 另一条对话里也不会跟过去。
      const first = await say(page, "看看有哪些旧文件");
      expect(first.permission_mode, "没选过的由设置定").toBeUndefined();
      // 没送到的那句还是照它再发，刷新以后就不是了。
      await allow("bypass");
      await page.route(/\/chat\/send$/, (r) => r.fulfill({ status: 400, contentType: "text/plain", body: "磁盘满了" }), { times: 1 });
      await box(page).fill("都删掉");
      await box(page).press("Enter");
      await expect(box(page)).toHaveValue("都删掉");
      await expect(asks).toContainText("完全放开");
      await page.reload();
      await expect(box(page)).toHaveValue("都删掉");
      await expect(asks).toContainText("询问"); // 做这条的执行器没有自动这一档，照询问来
      await expect(page.locator("[data-bypass-banner]")).toHaveCount(0);
      await allow("bypass");
      expect((await say(page, "都删掉")).permission_mode).toBe("bypass");
    });

    test(name("它做好的文件显示中文名，点一下就拿到；不给的说为什么"), async ({ page }) => {
      await page.goto("/c");
      await say(page, "写一份手册");
      // The streamed draft can be replaced between reading the name and
      // measuring the link. Exercise the saved message, including both downloads.
      const answer = page.locator('[id^="reply-"] [data-turn-answer]').filter({ hasText: "做好了" });
      await expect(answer).toBeVisible();
      await expect(page.locator("[data-live-activity]")).toHaveCount(0);
      const [made, other, full] = [0, 1, 2].map((n) => answer.locator("[data-checkout-file]").nth(n));
      await expect(made).toContainText("./从零装修手册.html");
      await expect(full).toContainText("从零装修手册.html");
      await expect(full).not.toContainText(/thr_|\/private\/|\/var\//);
      await expect.poll(async () => (await full.boundingBox())?.height || Infinity).toBeLessThan(52);
      await capture(page,"file-links");
      await full.getByRole("button",{name:/^展开文件路径/}).click();
      await expect(full).toContainText(/手册 \/.+\/从零装修手册\.html/);
      await expect(full.locator("code")).toBeVisible();
      await full.getByRole("button",{name:/^收起文件路径/}).click();
      await expect(full).not.toContainText(/thr_|\/private\/|\/var\//);
      for (const one of [made, full]) {
        const download = page.waitForEvent("download");
        await button(one, "下载").click();
        const file = await download;
        expect(file.suggestedFilename()).toBe("从零装修手册.html");
        expect(await readFile(await file.path(), "utf8")).toBe("<h1>从零装修</h1>");
      }
      await button(other, "下载").click();
      await expect(other.getByRole("alert")).toHaveText("这个文件不在允许取用的目录里，请到设备上拿。");
      await capture(page, "files");
    });

    test(name("写成代码的文件名也能取；不是文件的、不给的、说第二遍的没有按钮"), async ({ page }) => {
      await page.goto("/c");
      const asked = page.waitForResponse((r) => /\/sessions\/[^/]+\/files$/.test(r.url()));
      await say(page, "先说说清单"); // 这时文件还没有，做出来以后再提到就能取
      await expect(page.locator("[data-turn-answer]").filter({ hasText: "清单会放进" })).toBeVisible();
      expect((await asked).status()).toBe(200);
      await expect(page.locator("[data-file-in-code]")).toHaveCount(0);
      await say(page, "写一份清单");
      const answer = page.locator("[data-turn-answer]").filter({ hasText: "写在" });
      const files = answer.locator("[data-file-in-code]");
      const check = async () => {
        await expect(files).toHaveCount(4);
        await expect(answer).not.toContainText(/thr_|\/private\/|\/var\//);
        const reveal = answer.getByRole("button",{name:"展开文件路径 清单.md"});
        await reveal.click();
        await expect(answer.locator("code:has(+ button + [data-file-in-code])")).toHaveText(["清单.md", "清单.md:1", /^\/.+\/清单\.md$/, /^\.\/清单\.md\s*$/]);
        await answer.getByRole("button",{name:"收起文件路径 清单.md"}).click();
        await expect(answer).toContainText("/etc/hosts"); // Not a served file.
        await expect(answer).not.toContainText(/thr_|\/private\/|\/var\//);
        for (const i of [0, 1, 2, 3]) {
          const download = page.waitForEvent("download");
          await files.nth(i).click();
          const file = await download;
          expect(file.suggestedFilename()).toBe("清单.md");
          expect(await readFile(await file.path(), "utf8")).toBe("- 灯");
        }
      };
      await check();
      await capture(page, "file-in-code");
      await page.reload();
      await check();
    });

    test(name("带行号的英文名文件，存下来还是原来的名字"), async ({ page }) => {
      await page.goto("/c");
      await say(page, "写报告");
      const files = page.locator("[data-turn-answer] [data-checkout-file]");
      await expect(files).toHaveCount(4);
      for (const [i, saved] of ["report.md", "report.md", "report.md", "my report.md"].entries()) {
        const download = page.waitForEvent("download");
        await button(files.nth(i), "下载").click();
        expect((await download).suggestedFilename()).toBe(saved);
      }
    });

    test(name("写长东西时一直有一行说在做什么、多久了"), async ({ page }) => {
      await page.goto("/c");
      await say(page, "慢慢写");
      await expect(page.locator("[data-turn-answer]").filter({ hasText: "我先列提纲" })).toBeVisible();
      const row = page.locator("[data-live-activity]");
      await expect(row.locator("[data-live-activity-header]")).toHaveText(/^正在写/, { timeout: 5000 });
      await expect(row.locator(".hm-clock")).toHaveText("0:02", { timeout: 5000 });
      await capture(page, "at-work");
      await expect(row.locator(".hm-clock")).toHaveText("0:04", { timeout: 5000 });
      await answered(page, 1);
      await expect(row).toHaveCount(0);
    });

    test(name("话里点名另一个执行器就换它；没把握不换，给一个按钮"), async ({ page, request }) => {
      const service = await decider({}, undefined, { "继续让 Fake 看看": "by Fake", "Fake 也许行": { name: "by Fake", sure: 0.8 } });
      try {
        await useDecider(request, service);
        await page.goto("/c");
        await say(page, "列一份采购单");
        await answered(page, 1);
        await say(page, "Fake 上次说的不对");
        await answered(page, 2);
        const offer = page.locator("[data-offered-executor]");
        await expect(offer).toHaveCount(0);

        await say(page, "Fake 也许行");
        await answered(page, 3);
        await expect(offer).toContainText("刚才那句没有换执行器");
        await capture(page, "offered");
        await button(offer, "改用 Fake").click();
        await expect(offer).toHaveCount(0);
        await expect(box(page)).toHaveValue("Fake 也许行");
        await runsBy(page, "Fake");
        await page.reload();
        await box(page).fill("");
        await option(page, "执行器");
        await page.getByRole("menuitem", { name: /^重置/ }).click();
        await runsBy(page, "Claude Code");

        await say(page, "继续让 Fake 看看");
        await expect(page.getByText("ack: 继续让 Fake 看看")).toBeVisible();
        await expect(page.getByText("执行器从 Claude Code 换成了 Fake")).toBeVisible();
        await expect(page.locator("[data-turn-executor]")).toHaveText(["Claude Code", "fake"]); // 换了人才写是谁答的
        await expect(offer).toHaveCount(0);
        await capture(page, "handed-over");
      } finally {
        service.close();
      }
    });
  });
}

flows("local", 1440);
flows("domain", 390);

test.describe(() => {
  test.use({ entry: "domain", claude, codex: "#!/bin/sh\necho \"Error: Cannot find module\" >&2\nexit 1\n", viewport: { width: 1440, height: 880 } });

  // It starts and is gone. Once its rest is over it must not get the work again
  // while another one is known to do it.
  test("一启动就退出的执行器不再接活，由好的那个做完", async ({ page, request }) => {
    test.setTimeout(150_000);
    await request.put("/api/v1/tiers/workhorse", { headers, data: { candidates: [{ harness: "codex" }, { harness: "cc" }], is_default: true } });
    for (const n of [1, 2, 3]) {
      if (n > 1) await page.waitForTimeout(31_000);
      await page.goto("/c");
      await say(page, "列一份采购单 " + n);
      await answered(page, 1);
      await expect(page.locator("[data-turn-executor]")).toHaveText(["Claude Code"]);
    }
  });
});
