import { laptop } from "./device.js";
import { test, expect, capture, wearSkin } from "./fixture.js";
import { showAll, NOW, sample, still } from "./sidebar.js";

// 首页的样子以定稿的原型为准。这里守着几处量得出来的：换了样式文件、升了 Tailwind、哪个组件又写回自己的字号，这里先红。
// 正文和输入区跟随对话页，保留具名主题的配色。
// These are the Alex prototype colors, still available as a named preset.
async function useAlexPalette(page, mode) {
  await page.goto("/settings?section=appearance");
  await wearSkin(page, mode, "alex");
  await expect(page.locator("html")).toHaveAttribute("data-skin", "alex");
}
const at = (minutes) => new Date(Date.now() - minutes * 60_000).toISOString();
const thread = (id, title) => ({ id, title });
const said = (id, minutes, text, on, state = "done") => ({ id, kind: "said", at: at(minutes), text, thread: on, turn: id, from: { entry: "feishu" }, state,
  route: { id: "rte_" + id, at: at(minutes), channel: "web", by: "local", choice: "say_" + on.id, sure: 0.9, ms: 200, why: "按意思判断", movable: true } });
const book = thread("thr_1", "值班手册"), reads = thread("thr_2", "阅读小站"), photos = thread("thr_3", "照片备份");
const approval = { ID: "apr_1", SessionID: "ses_2", ThreadID: "thr_2", NodeID: "", Kind: "command", Payload: "", Status: "pending", Resolver: "", ExpiresAt: at(-600), CreatedAt: at(80),
  Shown: { kind: "跑命令", title: "要删掉 3 份旧备份", parts: [{ text: "rm 7 月 8 月 9 月", form: "bash" }] } };
async function filled(page) {
  const say = (path, json) => page.route(path, (r) => r.fulfill({ json }));
  await say(/\/api\/v1\/timeline(\?|$)/, { before: "", seen: { id: "msg_1", at: at(100) }, away: { from: at(100), to: at(1), done: 1, failed: 1, owner: 1, items: [] }, rows: [
    said("msg_1", 110, "第二节重写一下，写给第一次值班的人看", book), said("msg_2", 105, "旧备份太占地方，清一清", reads, "owner"), said("msg_3", 103, "把上个月的照片也补拷过去", photos, "failed"),
    { id: "msg_1a", kind: "answer", at: at(90), text: "第二节重写好了，从 1,180 字减到 620 字，没看过文档的人也能照着做。", more: true, steps: 4, took_ms: 45 * 60_000, files: [{ path: "/work/手册/值班手册.md", added: 27, removed: 58 }], session_id: "ses_1", thread: book, turn: "msg_1", to: [{ id: "msg_1", text: "第二节重写一下，写给第一次值班的人看" }] },
    { id: "msg_3f", kind: "failed", at: at(60), text: "", open: "msg_3", thread: photos, turn: "msg_3", to: [{ id: "msg_3", text: "把上个月的照片也补拷过去" }], stop: { why: "备用硬盘连不上", next: "接上再说「继续」", detail: "no response" } },
  ] });
  await say(/\/api\/v1\/timeline\/msg_1a/, { id: "msg_1a", session_id: "ses_1", text: "第二节重写好了，从 1,180 字减到 620 字，没看过文档的人也能照着做。\n\n改动只在第二节。", tool_runs: [
    { id: "t1", message_id: "msg_1a", kind: "command", tool: "shell", target: "npm run check-links", output_preview: "检查 31 个链接\n全部能打开", status: "ok", duration_ms: 4200 }],
    ran: { harness: "cc", model: "claude-opus-5-6", tier: "主力", effort: "high", node: "书房主机" }, usage: { input_tokens: 30_000, cached_input_tokens: 26_700, output_tokens: 2_000 } });
  await say(/\/api\/v1\/approvals\?/, { approvals: [approval] });
  await say(/\/api\/v1\/threads\/thr_2(\?|$)/, { thread: { ID: "thr_2", Title: "阅读小站", Status: "running" }, tool_runs: [], approvals: [approval], session: { ID: "ses_2", ThreadID: "thr_2", Status: "waiting_approval", Harness: "codex", NodeID: "" },
    messages: [{ ID: "msg_2", ThreadID: "thr_2", SenderType: "user", SenderID: "owner", Content: "旧备份太占地方，清一清", CreatedAt: at(105) }] });
  await page.route(/\/api\/v1\/progress$/, async (r) => r.fulfill({ json: { ...(await (await r.fetch()).json()), can_answer: true,
    owner: [{ approval_id: "apr_1", thread_id: "thr_2", title: "阅读小站", detail: "等你批准", phase: "approval", since: at(80) }],
    doing: [{ thread_id: "thr_1", title: "值班手册", detail: "正在执行", phase: "running", since: at(1), step: "读文件" }] } }));
}

/** 颜色两边写法不同，画到画布上取出来再比，差一两级算一样。 */
const paint = (page, css) => page.evaluate((css) => css.map((c) => {
  const pen = Object.assign(document.createElement("canvas"), { width: 1, height: 1 }).getContext("2d", { colorSpace: "srgb" });
  pen.fillStyle = c;
  pen.fillRect(0, 0, 1, 1);
  return [...pen.getImageData(0, 0, 1, 1).data];
}), css);
// Chromium's OKLab serialization can differ by a few last digits on macOS and Linux.
// Keep the complete shadow geometry and compare the color components at six decimals.
const normalizeShadow = (value) => value.replace(/oklab\(([^)]*)\)/g, (_, color) =>
  `oklab(${color.replace(/-?\d+\.\d+/g, (part) => Number(part).toFixed(6))})`);

async function measures(page, table) {
  for (const [where, want] of Object.entries(table)) {
    const el = page.locator(where).first();
    await expect(el, where).toBeVisible();
    for (const [prop, value] of Object.entries(want)) {
      const got = await el.evaluate((n, p) => getComputedStyle(n).getPropertyValue(p), prop);
      if (prop === "box-shadow") expect.soft(normalizeShadow(got), `${where} ${prop}`).toBe(normalizeShadow(value));
      else if (!/color/.test(prop)) expect.soft(got, `${where} ${prop}`).toBe(value);
      else {
        const [a, b] = await paint(page, [got, value]);
        for (let i = 0; i < 4; i++) expect.soft(Math.abs(a[i] - b[i]), `${where} ${prop} ${got} 应当是 ${value}`).toBeLessThanOrEqual(3);
      }
    }
  }
}

const both = {
  ".companion-msg-user-bubble": { "font-size": "15px", "line-height": "23.4px", padding: "9px 15px", "border-radius": "15px 15px 5px" },
  ".companion-msg-bubble": { "border-radius": "0px" },
  ".companion-msg-body p": { "font-size": "15px", "line-height": "25.05px" },
  ".hm-go": { "font-size": "11px" },
  ".companion-msg-foot-btn": { "font-size": "11px" },
  ".companion-talk-capsule": { "border-radius": "999px", "font-size": "12px" },
  ".hm-needs .ui-ap": { "border-radius": "16px" },
  ".ui-ap__title": { "font-size": "14px", "font-weight": "550" },
  "[data-stopped]": { "border-radius": "10px", "border-top-width": "0px" },
};
const size = {
  1440: { ".companion-msg-bubble": { padding: "2px 0px" }, ".topbar": { height: "48px" }, ".composer": { "border-radius": "12px", height: "108px" }, ".composer .send": { width: "30px", height: "30px" },
    ".composer-editor": { "font-size": "15px" } },
  390: { ".companion-msg-bubble": { padding: "2px 0px" }, ".mob-scope-pill": { height: "40px" }, ".hm-strip": { height: "32px", "border-radius": "999px", "font-size": "12px" }, ".composer": { height: "52px" }, ".composer .send": { width: "44px", height: "44px" } },
};
// 气泡的底是中性的，不是原型的浅蓝。
const colour = {
  light: { ".companion-msg-user-bubble": { "background-color": "color(srgb 0.94902 0.94902 0.952941)", color: "rgb(24, 25, 29)" }, ".companion-msg-body p": { color: "rgb(24, 25, 29)" }, ".hm-go": { color: "rgb(94, 98, 108)" },
    ".hm-needs .ui-ap": { "background-color": "rgb(255, 255, 255)" } },
  dark: { ".companion-msg-user-bubble": { "background-color": "color(srgb 0.145098 0.14902 0.168627)", color: "rgb(237, 239, 244)" }, ".companion-msg-body p": { color: "rgb(237, 239, 244)" }, ".hm-go": { color: "rgb(159, 165, 178)" },
    ".hm-needs .ui-ap": { "background-color": "rgb(32, 34, 41)" } },
};

for (const width of [1440, 390]) for (const theme of ["light", "dark"])
  test.describe(width + " " + theme, () => {
    test.use({ entry: width === 390 ? "domain" : "local", viewport: { width, height: 844 }, colorScheme: theme, hasTouch: width === 390 });

    test("首页保留原色、发送气泡和控件，回答改为无底色的通栏正文", async ({ page }) => {
      await useAlexPalette(page, theme);
      await filled(page);
      await page.goto("/");
      await expect(page.locator("[data-doing] [data-approval-card]")).toBeVisible();
      await page.waitForTimeout(600); // 等进场的动效走完
      await measures(page, both);
      await measures(page, size[width]);
      if (width === 1440) {
        const pane = page.locator("[data-work-panel]");
        const aligned = async (when) => {
          const edges = await pane.evaluate((el) => {
            /* 记号四周有 3 的空，量的是点本身；在跑的圈转着，外框会变，中心不变。 */ const box = el.getBoundingClientRect(), x = (at) => Math.round(at.getBoundingClientRect().x);
            const row = el.querySelector("[data-item]").getBoundingClientRect(), words = (at) => { const range = document.createRange(); range.selectNodeContents(at); return Math.round(range.getBoundingClientRect().x); };
            return { left: Math.round(row.x - box.x), right: Math.round(box.right - row.right),
              marks: [...el.querySelectorAll("[data-item-group] .k-mark")].filter((m) => !m.closest("[data-next]")).map((m) => { const at = m.getBoundingClientRect(); return Math.round(at.x + at.width / 2 - 4); }), head: words(document.querySelector("[data-needs]").previousElementSibling) };
          });
          expect(edges.left, "左右一样宽" + when).toBe(edges.right);
          expect(new Set([...edges.marks, edges.head]).size, "标题、分组和每一行从同一条线开始" + when).toBe(1);
        };
        await aligned("");
        // 接着鼠标的 Mac、Windows 和 Linux 上滚动条占地方，这里的浏览器默认不占。
        const bars = await page.addStyleTag({ content: "* { scrollbar-width: auto !important; scrollbar-color: auto !important } *::-webkit-scrollbar { width: 15px !important }" });
        await aligned("，滚动条占地方时");
        await bars.evaluate((el) => el.remove());
      }
      await measures(page, { ...colour[theme], ".companion-msg-bubble": { "background-color": "rgba(0, 0, 0, 0)" } });
      expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "look");
      const answer = page.locator("[data-answer=msg_1a]");
      await expect(answer.locator("[data-f=files]")).toHaveText("值班手册.md+27−58");
      await expect(answer.getByRole("button", { name: "过程 45 分钟" })).toBeVisible();
    });

    if (theme === "light") test("回答里的表格、有序列表、代码和长行都在阅读栏里，放不下的横着滚", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      const names = ["房间", "搬家前几天装箱", "箱子数量", "易碎品数量", "谁来负责", "放在新家哪里", "预计几点搬完", "备注"];
      const many = [...names, "签收时间", "验货人", "楼层", "电梯编号"];
      const row = (n) => `| ${["书房", 9 + n, 12, 17, "小李", "二楼靠窗", "下午三点半", "先装不常用的"].join(" | ")} |`;
      const code = 'rsync -a --delete --exclude node_modules --exclude .cache "/Volumes/照片备份/2026/12" "/Volumes/备用硬盘/照片/2026/12" && echo 完成';
      const long = "https://example.com/" + "a1b2c3d4e5".repeat(18);
      await request.post("/api/v1/chat/send", { headers: { "X-Alex-Web": "1" }, data: { prompt: "把搬家清单排好，按最晚哪天要买的先后写，分清哪些是易碎的", harness: "fake" } });
      (await device.turn()).ends([
        "清单排好了，分三步。", "1. 先装不常用的\n2. 再装易碎的\n   - 杯子\n   - 相框\n3. 最后装天天用的", "| | 原来 | 现在 |\n|---|---|---|\n| 字数 | 1,180 | 620 |\n| 步骤 | 没写 | 6 步 |",
        `| ${names.join(" | ")} |\n|${"---|".repeat(8)}\n${[1, 2, 3].map(row).join("\n")}`,
        `| ${many.join(" | ")} |\n|${"---|".repeat(many.length)}\n${row(4)} 明早 | 小王 | 3 | 5 |`, "```bash\n" + code + "\nls\n```", "照着这一页核对：" + long, "核对完了。"].join("\n\n"));
      await page.goto("/");
      const bubble = page.locator("[data-answer] .companion-msg-bubble");
      await page.getByRole("button", { name: "看全文" }).click();
      await expect(bubble).toContainText("核对完了。");
      await expect(bubble.locator("ol > li")).toHaveCount(3);
      await expect(bubble.locator("ol")).toHaveCSS("list-style-type", "decimal");
      await expect(bubble.locator("ul > li")).toHaveCount(2);
      // 横着能滚的那一层：表格自己，或者包着它的框。
      const scrolls = (el) => el.evaluate(async (node) => {
        for (; !node.matches(".companion-msg-bubble"); node = node.parentElement) {
          if (!/auto|scroll/.test(getComputedStyle(node).overflowX) || node.scrollWidth - node.clientWidth <= 1) continue;
          node.scrollLeft = 1e4;
          const went = node.scrollLeft;
          node.scrollLeft = 0;
          if (went > 0) return true;
        }
        return false;
      });
      const [small, wide] = [bubble.locator("table").first(), bubble.locator("table").nth(1)];
      await expect(small.locator("td")).toHaveCount(6);
      expect(await scrolls(small), "三列的不用滚").toBe(false);
      await expect(wide.locator("td")).toHaveCount(24);
      expect(await scrolls(wide), "桌面通栏能装下八列，手机只横滚表格").toBe(width === 390);
      const extra = bubble.locator("table").nth(2);
      await expect(extra.locator("td")).toHaveCount(12);
      expect(await scrolls(extra), "十二列超过阅读栏时仅表格横向滚动").toBe(true);
      for (const cell of await wide.locator("tbody tr").first().locator("td").all())
        expect(await cell.evaluate((el) => el.clientWidth), "每一格都还能看").toBeGreaterThan(60);
      const block = bubble.locator("pre").first();
      await expect(block).toContainText(code);
      // 长命令先折行，点一下「已换行」就改成横着滚。
      expect(await scrolls(block)).toBe(false);
      await expect(bubble.locator(".ui-codec__head")).toHaveCSS("padding-left", "14px");
      const wraps = bubble.getByRole("button", { name: "已换行" });
      await expect(wraps, "代码块自己的字号和边距还在").toHaveCSS("font-size", "11px");
      await wraps.click();
      expect(await scrolls(block), "一行很长的命令横着滚").toBe(true);
      const room = await page.locator("[data-timeline]").boundingBox(), box = await bubble.boundingBox();
      expect(box.x + box.width).toBeLessThanOrEqual(room.x + room.width - 12);
      for (const it of [small, wide, extra, block]) {
        const frame = await it.evaluate((el) => (el.closest(".ui-codec, .overflow-x-auto") ?? el).getBoundingClientRect().right);
        expect(frame, "没有超出气泡").toBeLessThanOrEqual(box.x + box.width + 1);
      }
      expect(await bubble.evaluate((el) => el.scrollWidth - el.clientWidth), "长网址折行").toBeLessThanOrEqual(1);
      expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      // 标题很长的那条，写到一半省略，不冲出屏幕。
      const edge = await page.evaluate(() => Math.max(...[...document.querySelectorAll("[data-timeline] .hm-to, .composer .chip")].map((el) => el.getBoundingClientRect().right)));
      expect(edge).toBeLessThanOrEqual(room.x + room.width);
      await bubble.scrollIntoViewIfNeeded();
      await capture(page, "markdown");
      device.leave();
    });
  });

// 左栏、卡片和对话顶上的标签，按第六版的尺寸：一行 30，小标题 28，图标 16，圆角 6，左栏里的东西左边对齐在 16。
const column = {
  ".sb": { width: "256px", "background-color": "rgba(0, 0, 0, 0)", "border-right-width": "0px" },
  ".app-name": { "font-size": "14px", "font-weight": "600" },
  ".sb .hm-find": { height: "28px", "font-size": "13px", "border-radius": "6px" },
  ".hm-nav .act": { height: "30px", "font-size": "13px", "border-radius": "6px" },
  ".hm-nav .act .i": { width: "16px", height: "16px" },
  ".sb-proj-head": { height: "28px" },
  ".sb-proj-head .t": { "font-size": "12px", "font-weight": "500" },
  "#hm-threads .row.ws": { height: "28px" },
  "#hm-threads .row.ws .n": { "font-size": "13px", "font-weight": "600" },
  "#hm-threads .row.agent .row-pill": { height: "30px", "border-radius": "6px" },
  "#hm-threads .row.agent .t": { "font-size": "13px" },
  "#hm-threads .row.agent .hm-when": { "font-size": "12px" },
  ".hm-usage": { height: "28px", "font-size": "12px" },
  ".tabs": { height: "48px" },
  ".tab[aria-selected=true] .tab-content": { height: "32px", "font-size": "13px", "font-weight": "500", "border-radius": "6px" },
};
for (const [width, entry] of [[1440, "domain"], [1066, "local"]]) for (const theme of ["light", "dark"])
  test.describe("左栏 " + width + " " + theme, () => {
    test.use({ entry, viewport: { width, height: 900 }, colorScheme: theme });

    test("左栏、标签和卡片的尺寸、左边线和定稿一样，掉线和飞书停着写在左栏最下面", async ({ page }) => {
      await page.clock.install({ time: new Date(NOW) });
      await sample(page);
      // 平时什么都不写。掉线一台、飞书停着，才有那两行。
      await page.route("**/api/v1/status", async (r) => {
        const now = await (await r.fetch()).json();
        await r.fulfill({ json: { ...now, nodes_total: now.nodes_online + 1 } });
      });
      await page.route("**/api/v1/channels/feishu/status", (r) => r.fulfill({ json: { configured: true, running: false, mode: "ws" } }));
      await page.goto("/");
      await showAll(page);
      await page.locator("#hm-threads .row.agent").first().dblclick();
      await expect(page.locator(".tab[aria-selected=true]")).toBeVisible();
      await expect(page.locator(".hm-now")).toHaveCount(2);
      await still(page);
      await measures(page, column);
      const left = (where) => page.locator(where).first().evaluate((el) => Math.round(el.getBoundingClientRect().x * 10) / 10);
      expect(await Promise.all([".app-name", ".hm-nav .act .i", ".sb-proj-head .t", "#hm-threads .row.ws .row-chev .i", ".hm-now > *:first-child"].map(left)), "名字、图标、小标题在一条左边线上").toEqual([16, 16, 16, 16, 16]);
      // 左栏和内容都贴着窗口，中间只有一条线，标签在最上面。
      const at = async (where) => page.locator(where).first().boundingBox();
      const side = await at(".sb"), main = await at("main"), tabs = await at(".tabs"), top = await at(".topbar");
      expect([side.x, main.x, main.y, main.y + main.height, tabs.x, tabs.y, top.y]).toEqual([0, 256, 48, 900, 256, 0, 0]);
      const pane = await at(".rb"), end = pane ? pane.x + pane.width : main.x + main.width;
      expect(Math.round(end), "右边也贴着窗口，不露出底色").toBe(width);
      expect(Math.round(top.x + top.width), "右栏从内容边上开始").toBe(Math.round(main.x + main.width));
      await capture(page, "column");
    });
  });
