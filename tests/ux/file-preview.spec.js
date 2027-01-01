import { mkdir, mkdtemp, realpath, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { crc32 } from "node:zlib";
import { test as base, expect, capture } from "./fixture.js";

// Says back what is between the marks, as an executor that hands over files would.
const claude = `#!${process.execPath}
const args = process.argv.slice(2);
if (args[0] !== "-p") { console.log("2.1.0"); process.exit(0); }
const line = (v) => console.log(JSON.stringify({ ...v, session_id: "native-qa" }));
line({ type: "system", subtype: "init" });
line({ type: "result", subtype: "success", is_error: false, result: args.at(-1).match(/【([^]*?)】/)[1], usage: { input_tokens: 1, output_tokens: 1 } });
`;

/** An archive that packs nothing, which is all that Office files have to be. */
function zip(files) {
  const parts = [], list = [];
  let at = 0;
  for (const [name, text] of Object.entries(files)) {
    const data = Buffer.from(text), title = Buffer.from(name), head = Buffer.alloc(30);
    head.writeUInt32LE(0x04034b50, 0); head.writeUInt16LE(20, 4); head.writeUInt32LE(crc32(data), 14);
    head.writeUInt32LE(data.length, 18); head.writeUInt32LE(data.length, 22); head.writeUInt16LE(title.length, 26);
    const entry = Buffer.alloc(46);
    entry.writeUInt32LE(0x02014b50, 0); entry.writeUInt16LE(20, 4); head.copy(entry, 6, 4, 30); entry.writeUInt32LE(at, 42);
    parts.push(head, title, data); list.push(entry, title);
    at += 30 + title.length + data.length;
  }
  const names = Buffer.concat(list), end = Buffer.alloc(22), count = Object.keys(files).length;
  end.writeUInt32LE(0x06054b50, 0); end.writeUInt16LE(count, 8); end.writeUInt16LE(count, 10); end.writeUInt32LE(names.length, 12); end.writeUInt32LE(at, 16);
  return Buffer.concat([...parts, names, end]);
}
const xml = '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>', office = "http://schemas.openxmlformats.org/", types = office + "package/2006/content-types", rels = office + "package/2006/relationships", of = office + "officeDocument/2006/relationships";
const start = (target) => `${xml}<Relationships xmlns="${rels}"><Relationship Id="r1" Type="${of}/officeDocument" Target="${target}"/></Relationships>`;
const word = () => zip({
  "[Content_Types].xml": `${xml}<Types xmlns="${types}"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
  "_rels/.rels": start("word/document.xml"),
  "word/_rels/document.xml.rels": `${xml}<Relationships xmlns="${rels}"><Relationship Id="bad" Type="${of}/hyperlink" Target="javascript:window.hacked=1" TargetMode="External"/></Relationships>`,
  "word/document.xml": `${xml}<w:document xmlns:w="${office}wordprocessingml/2006/main" xmlns:r="${of}"><w:body><w:p><w:r><w:t>季度复盘</w:t></w:r></w:p><w:p><w:hyperlink r:id="bad"><w:r><w:t>点我</w:t></w:r></w:hyperlink></w:p><w:sectPr><w:pgSz w:w="11906" w:h="16838"/></w:sectPr></w:body></w:document>`,
});
const sheet = (rows) => `${xml}<worksheet xmlns="${office}spreadsheetml/2006/main"><sheetData>${rows.map((row, i) => `<row r="${i + 1}">${row.map((v, j) => `<c r="${"ABC"[j]}${i + 1}" t="inlineStr"><is><t>${v}</t></is></c>`).join("")}</row>`).join("")}</sheetData></worksheet>`;
const excel = () => zip({
  "[Content_Types].xml": `${xml}<Types xmlns="${types}"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/></Types>`,
  "_rels/.rels": start("xl/workbook.xml"),
  "xl/workbook.xml": `${xml}<workbook xmlns="${office}spreadsheetml/2006/main" xmlns:r="${of}"><sheets><sheet name="容量" sheetId="1" r:id="r1"/><sheet name="负责人" sheetId="2" r:id="r2"/></sheets></workbook>`,
  "xl/_rels/workbook.xml.rels": `${xml}<Relationships xmlns="${rels}"><Relationship Id="r1" Type="${of}/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="r2" Type="${of}/worksheet" Target="worksheets/sheet2.xml"/></Relationships>`,
  "xl/worksheets/sheet1.xml": sheet([["集群", "水位"], ["缓存甲", "71%"]]),
  "xl/worksheets/sheet2.xml": sheet([["集群", "谁"], ["缓存甲", "阿青"]]),
});
function pdf() {
  const draw = "BT /F 40 Tf 40 120 Td (Report) Tj /G 40 Tf 0 -60 Td <4E2D6587> Tj ET", all = ["<</Type/Catalog/Pages 2 0 R>>", "<</Type/Pages/Kids[3 0 R 3 0 R]/Count 2>>", "<</Type/Page/Parent 2 0 R/MediaBox[0 0 300 200]/Contents 4 0 R/Resources<</Font<</F 5 0 R/G 6 0 R>>>>>>", `<</Length ${draw.length}>>stream\n${draw}\nendstream`, "<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>",
    // 中文字体没有带在文件里，要去取它的字表。
    "<</Type/Font/Subtype/Type0/BaseFont/STSong-Light/Encoding/UniGB-UCS2-H/DescendantFonts[7 0 R]>>", "<</Type/Font/Subtype/CIDFontType0/BaseFont/STSong-Light/CIDSystemInfo<</Registry(Adobe)/Ordering(GB1)/Supplement 2>>>>"];
  let text = "%PDF-1.4\n";
  const at = all.map((body, i) => { const here = text.length; text += `${i + 1} 0 obj${body}endobj\n`; return here; });
  return `${text}xref\n0 ${all.length + 1}\n0000000000 65535 f \n${at.map((n) => String(n).padStart(10, "0") + " 00000 n \n").join("")}trailer<</Size ${all.length + 1}/Root 1 0 R>>\nstartxref\n${text.length}\n%%EOF`;
}
function wav() {
  const b = Buffer.alloc(44 + 8000);
  b.write("RIFF"); b.writeUInt32LE(8036, 4); b.write("WAVEfmt ", 8); b.writeUInt32LE(16, 16); b.writeUInt16LE(1, 20); b.writeUInt16LE(1, 22);
  b.writeUInt32LE(8000, 24); b.writeUInt32LE(8000, 28); b.writeUInt16LE(1, 32); b.writeUInt16LE(8, 34); b.write("data", 36); b.writeUInt32LE(8000, 40);
  return b.fill(128, 44);
}
const webm = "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";
const svg = '<svg xmlns="http://www.w3.org/2000/svg" width="120" height="60"><rect width="120" height="60" fill="#2563eb"/></svg>';
const files = {
  "main.go": "package main\n\n// 入口 <script>\nfunc main() {\n" + "\tprintln(\"你好\")\n".repeat(200) + "}\n",
  "方案.md": "---\ntitle: 迁移\n---\n# 迁移方案\n\n| 阶段 | 谁 |\n|---|---|\n| 一 | 阿青 |\n\n![架构](图/架构.svg)\n\n见 [清单](清单.csv)\n",
  "图/架构.svg": svg,
  "报表.html": "<!doctype html><html><body><h1>水位</h1><p id=a></p><script>localStorage.setItem('k','存得住');document.getElementById('a').textContent=localStorage.getItem('k');try{parent.document.title='改了'}catch{document.body.dataset.apart=1}</script></body></html>",
  "清单.csv": '名字,说明\n甲,"有逗号, 有""引号"""\n乙,"两\n行"\n',
  "旧表.csv": Buffer.from([0xc3, 0xfb, 0xd7, 0xd6, 0x2c, 0x61, 0x0a, 0xd6, 0xd0, 0xb9, 0xfa, 0x2c, 0x31, 0x0a]), // 名字,a / 中国,1 in GBK
  "分析.ipynb": JSON.stringify({ metadata: {}, cells: [{ cell_type: "markdown", source: ["# 结论"] }, { cell_type: "code", execution_count: 3, source: ["print(6*7)"], outputs: [{ text: ["42\n"] }] }] }),
  "报告.pdf": pdf(), "复盘.docx": word(), "容量.xlsx": excel(), "提示音.wav": wav(), "录屏.webm": Buffer.from(webm, "base64"),
  "坏了.xlsx": zip({ "a.txt": "x" }), "数据.bin": Buffer.from([0, 1, 2, 3, 0, 255]),
};

const test = base.extend({
  made: async ({}, use) => {
    const top = await realpath(await mkdtemp(join(tmpdir(), "alex-files-")));
    const opened = join(top, "opened"), elsewhere = join(top, "elsewhere");
    await Promise.all([mkdir(join(opened, "图"), { recursive: true }), mkdir(elsewhere)]);
    for (const [name, data] of Object.entries(files)) await writeFile(join(opened, name), data);
    for (const name of ["截图.svg", "没说过.txt"]) await writeFile(join(elsewhere, name), svg);
    try { await use({ opened, elsewhere }); } finally { await rm(top, { recursive: true, force: true }); }
  },
  roots: async ({ made }, use) => use([made.opened, "/"]),
});
test.use({ entry: "domain", sealed: true, claude });

async function answered(page, request, text) {
  expect((await request.put("/api/v1/tiers/workhorse", { headers: { "X-Alex-Web": "1" }, data: { candidates: [{ harness: "cc" }], is_default: true } })).ok()).toBeTruthy();
  await page.goto("/c");
  await page.locator("main .composer-editor [role=textbox]:visible").fill("把文件给我【" + text + "】");
  await page.getByRole("button", { name: "发送消息", exact: true }).click();
  return page.locator("[data-turn-answer]").last();
}
const fits = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), "没有横着滚").toBeLessThanOrEqual(0);

for (const width of [1440, 390])
  test.describe(() => {
    test.use({ viewport: { width, height: 844 } });
    test(width + "px 点开回答里的文件就能看：代码、文档、网页、表格、录像、声音、PDF 和 Office，看不了的说清楚", async ({ page, request, made }) => {
      test.setTimeout(90_000);
      const at = (name) => join(made.opened, name);
      const answer = await answered(page, request, Object.keys(files).filter((n) => !n.includes("/") && n !== "main.go").map((n) => `- [${n}](${at(n)})`).join("\n") + `\n- [入口](${at("main.go")}:5)`);
      const panel = page.getByRole("region", { name: "文件预览", exact: true }), body = panel.locator(".fp-body");
      const open = async (name) => {
        await answer.getByRole("button", { name: "预览 " + name, exact: true }).click();
        await expect(panel.getByRole("tab", { name: name.replace(/:\d+$/, ""), exact: true })).toHaveAttribute("aria-selected", "true");
        await expect(panel.locator(".fp-tab[data-on]"), "开得再多，点的那个也看得见").toBeInViewport({ ratio: 0.9 });
      };
      const seen = async (name) => {
        await fits(page);
        await capture(page, `file-${name}-${width}`);
        // 手机上它盖住整页，关了才点得到下一个。
        if (width < 1100) await panel.getByRole("button", { name: "关闭预览", exact: true }).click();
      };
      await open("main.go:5");
      const fifth = body.locator('[data-n="5"]');
      await expect(fifth).toBeInViewport();
      await expect(fifth).toHaveAttribute("data-at", "");
      await expect(body.locator(".hljs-keyword").first()).toHaveText("package");
      await expect(body.locator('[data-n="3"]')).toHaveText("// 入口 <script>");
      await seen("code");

      await open("方案.md");
      await expect(body.getByRole("heading", { name: "迁移方案" })).toBeVisible();
      await expect.poll(() => body.getByRole("img", { name: "架构", exact: true }).evaluate((el) => el.naturalWidth), "相对路径从这份文档的目录算起").toBe(120);
      await panel.getByRole("button", { name: "源码", exact: true }).click();
      await expect(body.locator('[data-n="4"]')).toHaveText("# 迁移方案");
      await panel.getByRole("group", { name: "怎么看" }).getByRole("button", { name: "预览", exact: true }).click();
      await seen("markdown");

      await open("报表.html");
      const framed = body.frameLocator("iframe");
      await expect(framed.getByRole("heading", { name: "水位" })).toBeVisible();
      await expect(framed.locator("#a")).toHaveText("存得住");
      await expect(framed.locator("body"), "碰不到 Alex 自己的页面").toHaveAttribute("data-apart", "1");
      await seen("page");

      await open("清单.csv");
      await expect(body.getByRole("cell", { name: '有逗号, 有"引号"' })).toBeVisible();
      await expect(body.getByRole("row")).toHaveCount(3);
      await seen("table");
      await open("旧表.csv");
      await expect(body.getByRole("cell", { name: "中国" })).toBeVisible();
      await seen("gbk");

      await open("分析.ipynb");
      await expect(body.getByRole("heading", { name: "结论" })).toBeVisible();
      await expect(body.getByText("42", { exact: true })).toBeVisible();
      await seen("notebook");

      const table = page.waitForResponse(/\/cmaps\//);
      await open("报告.pdf");
      await expect(body.locator("canvas")).toHaveCount(2);
      await expect(body.locator("canvas[data-drawn]").first()).toBeVisible();
      await expect.poll(() => body.locator("canvas").first().evaluate((el) => el.getContext("2d").getImageData(0, 0, el.width, el.height).data.some((v, i) => i % 4 < 3 && v < 100)), "字画出来了").toBe(true);
      expect([(await table).status(), (await table).headers()["cache-control"]], "字表只下一次").toEqual([200, expect.stringContaining("immutable")]);
      await seen("pdf");

      await open("复盘.docx");
      await expect(body.getByText("季度复盘")).toBeVisible();
      await expect(body.getByText("点我")).toBeVisible();
      expect(await body.locator("[data-office=document]").evaluate((el) => el.shadowRoot.querySelectorAll("a[href^=javascript]").length)).toBe(0);
      await seen("word");

      await open("容量.xlsx");
      await expect(body.getByRole("cell", { name: "71%" })).toBeVisible();
      await body.getByRole("tab", { name: "负责人" }).click();
      await expect(body.getByRole("cell", { name: "阿青" })).toBeVisible();
      await seen("excel");

      await open("录屏.webm");
      await expect.poll(() => body.locator("video").evaluate((el) => el.videoWidth)).toBe(32);
      await seen("video");
      await open("提示音.wav");
      await expect.poll(() => body.locator("audio").evaluate((el) => el.duration)).toBe(1);
      await seen("audio");

      await open("坏了.xlsx");
      await expect(body.getByRole("alert")).toContainText("这个文件画不出来");
      await seen("broken");
      await open("数据.bin");
      await expect(body).toContainText("这种文件不能在这里看");
      const file = page.waitForEvent("download");
      await panel.getByRole("button", { name: "下载", exact: true }).click();
      expect((await file).suggestedFilename()).toBe("数据.bin");
      await seen("unknown");
    });
  });

test("回答里给他看的文件放在别处也打得开，没给他看的照旧不给；标签能切能关，Esc 收起，附件也在这里看", async ({ page, request, made }) => {
  const shown = join(made.elsewhere, "截图.svg"), other = join(made.elsewhere, "没说过.txt");
  const answer = await answered(page, request, `![截图](${shown})\n\n源码在 \`${shown}\`，还有 [入口](${join(made.opened, "main.go")})`);
  await expect.poll(() => answer.getByRole("img", { name: "截图", exact: true }).evaluate((el) => el.naturalWidth)).toBe(120);
  const { session } = await (await request.get("/api/v1/threads/" + new URL(page.url()).pathname.split("/").at(-1), { headers: { "X-Alex-Web": "1" } })).json();
  const refused = await request.get(`/api/v1/sessions/${session.ID}/file?path=${encodeURIComponent(other)}`, { headers: { "X-Alex-Web": "1" } });
  expect([refused.status(), await refused.text()]).toEqual([409, expect.stringContaining("不在允许取用的目录里")]);

  const panel = page.getByRole("region", { name: "文件预览", exact: true }), tab = (name) => panel.getByRole("tab", { name, exact: true });
  await answer.getByRole("button", { name: "预览 截图.svg", exact: true }).click();
  await expect.poll(() => panel.locator(".fp-body img").evaluate((el) => el.naturalWidth)).toBe(120);
  await answer.getByRole("button", { name: "预览 main.go", exact: true }).click();
  await expect(tab("main.go")).toHaveAttribute("aria-selected", "true");
  await expect(panel.locator('[data-n="1"]')).toHaveText("package main");
  // 旁边的对话还在，照样能说话。
  await expect(page.locator("main .composer-editor [role=textbox]:visible")).toBeInViewport();
  const before = (await panel.boundingBox()).width;
  await panel.getByRole("separator").press("ArrowLeft");
  await expect.poll(async () => (await panel.boundingBox()).width).toBeGreaterThan(before + 20);
  await panel.getByRole("button", { name: "铺满", exact: true }).click();
  await expect(answer).toBeHidden();
  await panel.getByRole("button", { name: "还原", exact: true }).click();
  await tab("截图.svg").click();
  await panel.getByRole("button", { name: "关闭 截图.svg", exact: true }).click();
  await expect(tab("main.go")).toHaveAttribute("aria-selected", "true");
  await tab("main.go").press("Escape");
  await expect(panel).toBeHidden();

  await page.locator("input[type=file]").setInputFiles({ name: "说明.md", mimeType: "text/markdown", buffer: Buffer.from("# 附件里的说明") });
  await page.locator("main .composer-editor [role=textbox]:visible").fill("看看这份【收到】");
  await page.getByRole("button", { name: "发送消息", exact: true }).click();
  await page.getByRole("button", { name: "预览 说明.md", exact: true }).click();
  await expect(panel.getByRole("heading", { name: "附件里的说明" })).toBeVisible();
  await capture(page, "file-attachment");
});
