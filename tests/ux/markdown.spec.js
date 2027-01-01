import { test, expect, capture } from "./fixture.js";
import { copies } from "./home.js";

test.use({ trace: "off" });

// The fake one says back what it was told, so a test can have Alex say anything.
const said = `首推**「楼下见」**。咱们终于要**「见面」**啦！**前三天全场八折！**会在**每天早上 8 点（台北时间）**开门，原价~~「38 元」~~。
平时 9:00~21:00，周末 10:00~22:00。

小店临街巷，灯暖照门窗。
招牌书见面，老灶煮家常。

1. 先定店名
2. 再定菜单
   - 面
     - 细面
   - 浇头

- [ ] 印菜单
- [x] 买碗

> 开业那天早点来
> 位子不多

| 名 | 价 |
|---|---|
| **「见面」** | 28 |

---

\`\`\`
第一行
第二行 **不加粗**
\`\`\`

| 排名 | 行数 | 文件 | 它管什么 |
|---|---|---|---|
| 1 | 12,679 | internal/hub/server.go | 总台的接口都在这里，一条一条登记 |

做好的在 [周报](sandbox:/private/tmp/work/weekly-report.ics) 和 [菜单](file:///Users/me/%E8%8F%9C%E5%8D%95.md)。

官网在 [苏州博物馆](https://example.com/museum)，记录在 [这条对话](/c?from=here)。`;

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`中文里的加粗、换行、列表、表格、链接都照写的样子显示 ${entry} ${width}`, async ({ page, context }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto("/c");
      await page.locator("main .composer-editor [role=textbox]:visible").fill("照着说：\n\n" + said);
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      const answer = page.locator("[data-turn-answer]").last();
      await expect(answer).toContainText("记录在");
      await expect(answer).not.toContainText(/\*\*[「前每]|~~/);
      await expect(answer.locator("strong")).toHaveText(["「楼下见」", "「见面」", "前三天全场八折！", "每天早上 8 点（台北时间）", "「见面」"]);
      await expect(answer.locator("del")).toHaveText(["「38 元」"]);
      expect(await answer.innerText()).toContain("灯暖照门窗。\n招牌书见面");
      expect(await answer.locator("blockquote").innerText()).toContain("早点来\n位子不多");
      await expect(answer.locator("pre")).toContainText("第二行 **不加粗**");

      const marker = (text) => answer.locator("li").filter({ hasText: text }).last().evaluate((e) => getComputedStyle(e).listStyleType);
      expect([await marker("再定菜单"), await marker("浇头"), await marker("细面")]).toEqual(["decimal", "disc", "circle"]);
      expect(await marker("印菜单")).toBe("none");
      await expect(answer.getByRole("checkbox")).toHaveCount(2);
      expect(await answer.getByRole("checkbox").nth(1).isChecked()).toBe(true);
      // Nothing in front of a line sticks out over the edge of the answer.
      const left = (await answer.boundingBox()).x;
      expect((await answer.getByRole("checkbox").first().boundingBox()).x).toBeGreaterThanOrEqual(left - 1);
      // 同一刻量的，页面这时还可能在跟着滚。
      const [frame, table] = await answer.locator("table").first().evaluate((el) => [el.parentElement, el].map((it) => it.getBoundingClientRect().toJSON()));
      expect(table.y - frame.y, "表格上面没有多出来的空行").toBeLessThan(3);
      expect(frame.y + frame.height - table.y - table.height, "表格下面也没有").toBeLessThan(3);
      // How many lines the text in a cell takes.
      const lines = (text) => answer.locator("th, td").getByText(text, { exact: true }).evaluate((e) => {
        const range = document.createRange();
        range.selectNodeContents(e);
        return new Set([...range.getClientRects()].map((r) => Math.round(r.top))).size;
      });
      expect([await lines("12,679"), await lines("排名")]).toEqual([1, 1]);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
      const files = answer.locator("[data-checkout-file]");
      await expect(files).toHaveCount(2);
      await expect(files.first()).toContainText("weekly-report.ics");
      await expect(files.first()).not.toContainText("/private/tmp/");
      await expect(files.last()).not.toContainText("/Users/me/");
      for (const file of [files.first(), files.last()]) {
        const reveal = file.getByRole("button", {name:/^展开文件路径/});
        await expect(reveal).toHaveAttribute("aria-expanded", "false");
        await reveal.press("Enter");
        await expect(file.locator("button[aria-expanded]")).toHaveAttribute("aria-expanded","true");
      }
      await expect(files.first()).toContainText("周报 /private/tmp/work/weekly-report.ics 下载 复制路径");
      await expect(files.last()).toContainText("菜单 /Users/me/菜单.md 下载 复制路径");
      await capture(page,"paths-expanded");
      for (const file of [files.first(),files.last()]) await file.getByRole("button", {name:/^收起文件路径/}).click();
      await page.evaluate(() => Object.defineProperty(navigator, "clipboard", { configurable:true, value:{writeText:async (text)=>{window.lastCopied=text}} }));
      await files.first().getByRole("button", {name:"复制路径"}).click();
      await expect.poll(()=>page.evaluate(()=>window.lastCopied)).toBe("/private/tmp/work/weekly-report.ics");
      await page.evaluate(()=>{navigator.clipboard.writeText=async ()=>{throw new Error("not available")}});
      await files.last().getByRole("button", {name:"复制路径"}).click();
      await expect(files.last()).toContainText("请选择路径复制");
      await expect(files.last().locator("code")).toHaveText("/Users/me/菜单.md");
      await page.evaluate(()=>{delete navigator.clipboard});
      await answer.locator("ol").first().scrollIntoViewIfNeeded();
      await capture(page, "markdown");

      await context.route("https://example.com/**", (route) => route.fulfill({ contentType: "text/html", body: "外站" }));
      const here = page.url();
      const opened = context.waitForEvent("page");
      await answer.getByRole("link", { name: "苏州博物馆" }).click();
      const away = await opened;
      expect(away.url()).toBe("https://example.com/museum");
      expect(await away.evaluate(() => window.opener)).toBe(null);
      expect(page.url()).toBe(here);
      await away.close();
      await answer.getByRole("link", { name: "这条对话" }).click();
      await expect(page).toHaveURL(/\/c\?from=here$/);
      expect(context.pages()).toHaveLength(1);
    });
  });
}

test("手机附件换行时逗号和句号紧跟最后一个操作", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/c");
  await page.locator("main .composer-editor [role=textbox]:visible").fill("请查收[文件](sandbox:/tmp/weekly-handover-report.pdf)，核对[附件](sandbox:/tmp/monthly-handover-report.pdf)。");
  await page.getByRole("button", { name: "发送消息", exact: true }).click();
  const answer = page.locator("[data-turn-answer]").last();
  const files = answer.locator("[data-checkout-file]");
  await expect(files).toHaveCount(2);
  await capture(page, "file-punctuation");
  for (const [i, mark] of ["，", "。"].entries()) {
    const copy = files.nth(i).getByRole("button", { name: "复制路径" });
    expect(await copy.evaluate((button, mark) => {
      const walker = document.createTreeWalker(button.closest("p"), NodeFilter.SHOW_TEXT);
      walker.currentNode = button;
      for (let node; (node = walker.nextNode());) {
        const at = node.data.indexOf(mark);
        if (at < 0) continue;
        const range = document.createRange();
        range.setStart(node, at);
        range.setEnd(node, at + 1);
        const rect = range.getBoundingClientRect(), box = button.getBoundingClientRect();
        return rect.top < box.bottom && rect.bottom > box.top;
      }
      return false;
    }, mark), mark + " 和复制路径在同一行").toBe(true);
  }
});

const code = `改了这一处：

\`\`\`diff
@@ -1,2 +1,2 @@
-旧的一行
+新的一行
 没动的
\`\`\`

全文：

\`\`\`python
${Array.from({ length: 40 }, (_, i) => "print(" + (i + 1) + ")").join("\n")}
\`\`\``;

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`长代码先露出开头，写明还有多少，一按就看全；改动按增删标颜色 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto("/c");
      await page.locator("main .composer-editor [role=textbox]:visible").fill("照着说：\n\n" + code);
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      const answer = page.locator("[data-turn-answer]").last();
      const colour = (text) => answer.getByText(text, { exact: true }).evaluate((e) => getComputedStyle(e).color);
      await expect(answer.getByText("+新的一行", { exact: true })).toBeVisible();
      const [added, gone, same] = [await colour("+新的一行"), await colour("-旧的一行"), await colour(" 没动的")];
      expect(new Set([added, gone, same]).size).toBe(3);

      // The band behind a word of code in a sentence has no place behind the lines of a block.
      expect(await answer.locator("figure code").last().evaluate((e) => getComputedStyle(e).backgroundColor)).toBe("rgba(0, 0, 0, 0)");
      const more = answer.getByRole("button", { name: "展开全部 40 行" });
      await expect(more).toHaveCount(1);
      await more.scrollIntoViewIfNeeded();
      await capture(page, "folded");
      // What is folded away fades out, and does not scroll inside while it is folded.
      const lines = answer.locator("figure").last().locator("[class$=scroll]");
      expect(await lines.evaluate((e) => getComputedStyle(e).maskImage)).toContain("linear-gradient");
      await lines.hover();
      await page.mouse.wheel(0, 200);
      await page.waitForTimeout(300);
      expect(await lines.evaluate((e) => e.scrollTop)).toBe(0);
      const cut = () => answer.locator("figure").last().evaluate((e) => { const s = e.querySelector("[class$=scroll]"); return s.scrollHeight - s.clientHeight; });
      expect(await cut()).toBeGreaterThan(100);
      await more.click();
      await expect.poll(cut).toBeLessThanOrEqual(1);
      expect(await lines.evaluate((e) => getComputedStyle(e).maskImage)).toBe("none");
      await answer.getByRole("button", { name: "收起" }).click();
      await expect(more).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    });
  });
}

const cells = `| 菜 | 备注 |
|---|---|
| 面 | 汤底：骨汤<br>加料：**葱**<br/>辣度：微 |

先煮面，<br>再下菜。<BR />最后 <b>关火</b>，<img src=x onerror="window.ran=1">，\`写成 <br> 就是换行\`。

价格（5）*3，数量（2）*4，一共 5*3，2*4；2**10 是 1024，2**20 是 1048576。这句*照旧*是斜的，这句**照旧**是粗的。`;

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`写成 <br> 的换行就是换行，别的 HTML 还是字；乘号不当成斜体 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto("/c");
      await page.locator("main .composer-editor [role=textbox]:visible").fill("照着说：\n\n" + cells);
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      const answer = page.locator("[data-turn-answer]").last();
      await expect(answer).toContainText("1048576");
      const cell = answer.locator("td").last();
      expect((await cell.innerText()).trim()).toBe("汤底：骨汤\n加料：葱\n辣度：微");
      await expect(cell.locator("strong")).toHaveText("葱");
      const said = await answer.innerText();
      expect(said).toContain("先煮面，\n再下菜。\n最后 <b>关火</b>，<img src=x onerror=\"window.ran=1\">，");
      await expect(answer.locator("code")).toHaveText("写成 <br> 就是换行");
      await expect(answer.locator("img, b")).toHaveCount(0);
      expect(await page.evaluate(() => window.ran)).toBeUndefined();
      expect(said).toContain("价格（5）*3，数量（2）*4，一共 5*3，2*4；2**10 是 1024，2**20 是 1048576。");
      await expect(answer.locator("em")).toHaveText(["照旧"]);
      await expect(answer.locator("strong")).toHaveText(["葱", "照旧"]);
      await answer.locator("table").scrollIntoViewIfNeeded();
      await capture(page, "breaks");
    });
  });
}

const slow = `#!${process.execPath}
if (process.argv.includes("--version")) process.exit(0);
const line = (v) => console.log(JSON.stringify(v));
line({ type: "system", subtype: "init", session_id: "native" });
const parts = ["首推**「楼下", "见」**，好记。", "\\n\\n准备这些：\\n-", " 面\\n- 汤\\n\\n价钱：", "\\n--", "-\\n", "收工。", "\\n\\n1. 洗碗\\n2", ". 擦桌"];
(function next(i) {
  if (i < parts.length) line({ type: "stream_event", event: { type: "content_block_delta", delta: { type: "text_delta", text: parts[i] } } });
  else {
    line({ type: "assistant", message: { content: [{ type: "text", text: parts.join("") }] } });
    return line({ type: "result", is_error: false, result: parts.join(""), usage: { input_tokens: 1, output_tokens: 1 } });
  }
  setTimeout(next, 500, i + 1);
})(0);
`;

test.describe(() => {
  test.use({ claude: slow });

  test("写到一半时，没写完的加粗不露星号，刚起头的一横不把上一段变成大标题，下一条的编号不先当成字", async ({ page }) => {
    await page.goto("/");
    await page.request.put("/api/v1/tiers/workhorse", { headers: { "X-Alex-Web": "1", Origin: new URL(page.url()).origin }, data: { candidates: [{ harness: "cc" }], is_default: true } });
    await page.goto("/c");
    await page.evaluate(() => {
      window.seen = [];
      const look = () => {
        const live = document.querySelector("[data-live-activity] [data-turn-answer]");
        const now = live && live.innerHTML.replace(/<!--.*?-->/g, "");
        if (now && window.seen.at(-1) !== now) window.seen.push(now);
        requestAnimationFrame(look);
      };
      look();
    });
    await page.locator("main .composer-editor [role=textbox]:visible").fill("写一段");
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    await expect(copies(page)).toHaveCount(1, { timeout: 15000 });
    const seen = await page.evaluate(() => window.seen);
    expect(seen.length).toBeGreaterThan(4);
    expect(seen[0]).toContain("<strong>「楼下</strong>");
    expect(seen.filter((html) => html.includes("**"))).toEqual([]);
    expect(seen.filter((html) => /洗碗\s*2/.test(html.replace(/<[^>]+>/g, "")))).toEqual([]);
    expect(seen.slice(0, 4).filter((html) => /<h\d/.test(html))).toEqual([]);
  });
});
