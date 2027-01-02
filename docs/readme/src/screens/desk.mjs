// What the laptops of studio.py show: the app in a window on a desktop, and a terminal.
// Run: node docs/readme/src/screens/desk.mjs DIR
// DIR holds the app at 1060x690, twice as dense: app.zh.dark.png and so on, as shot.mjs takes them with "desk" as its second argument.
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const { chromium } = createRequire(new URL("../../../../tests/ux/package.json", import.meta.url))("playwright");
const here = new URL(".", import.meta.url), shots = pathToFileURL(resolve(process.argv[2]) + "/").href, work = mkdtempSync(join(tmpdir(), "desk-"));
const browser = await chromium.launch();

// Slate at night, so that blue is left to the mark and to what has the job. By day the old laptop is the dark spot and may be blue.
const SLATE = "[.13 * body + .4 * rim * .5 * s + .008, .19 * body + .48 * rim * .5 * s + .011, .33 * body + .62 * rim * .5 * s + .018]";
const BLUE = "[.02 * body + .35 * rim * .55 * s + .004, .2 * body + .62 * rim * .55 * s + .01, .95 * body + rim * .55 * s + .035]";

/** The folds of a cloth, drawn by the browser: a line for each sheet, bright where it turns. */
const wall = (dark, sheet = SLATE) => `<canvas id="wall" width="1240" height="852"></canvas><script>{
  const c = document.getElementById("wall"), g = c.getContext("2d"), d = g.createImageData(c.width, c.height), e = Math.exp, mix = (a, b, k) => a + (b - a) * k, top = (v) => Math.max(v, 0);
  for (let j = 0; j < c.height; j++) for (let i = 0; i < c.width; i++) {
    const x = (i / c.width * 2 - 1) * 1.455, y = j / c.height * 2 - 1, a = x * .82 + y * .57, b = -x * .57 + y * .82;
    let p = ${dark ? "[.014, .018, .03]" : "[.8, .87, .97]"};
    for (let n = 0; n < 7; n++) {
      const l = b + 1.25 - n * .4 + .34 * Math.sin(a * 1.25 + n * .33) + .1 * Math.sin(a * 2.6 + n * .9), s = .5 + .5 * Math.sin(a * 1.5 + n * .7), rim = e(-top(l) / .055), body = e(-top(l) / .34) * (.25 + .75 * s);
      const k = Math.min(top(l / .004), 1), dim = 1 - e(-top(-l) / .1) * (1 - k) * ${dark ? .55 : .18};
      const sheet = ${dark ? sheet : "[.9 - .72 * body + .18 * rim, .94 - .46 * body + .15 * rim, 1 - .06 * body + .03 * rim]"};
      p = p.map((v, m) => mix(v, sheet[m], k) * dim);
    }
    p.forEach((v, m) => { d.data[(j * c.width + i) * 4 + m] = 255 * Math.min(top(v), 1) ** ${dark ? 1 / 2.2 : 1 / 1.25} + Math.random(); });
    d.data[(j * c.width + i) * 4 + 3] = 255;
  }
  g.putImageData(d, 0, 0);
}</script>`;

async function take(name, width, height, html) {
  const file = join(work, name + ".html"), page = await browser.newPage({ viewport: { width, height }, deviceScaleFactor: 2 });
  writeFileSync(file, `<!doctype html><meta charset="utf-8"><style>* { box-sizing: border-box; margin: 0; } body { width: ${width}px; height: ${height}px; overflow: hidden; position: relative; font: 13px -apple-system, "PingFang SC", sans-serif; } #wall { position: absolute; inset: 0; width: 100%; height: 100%; } .bar { position: absolute; inset: 0 0 auto; height: 28px; display: flex; gap: 18px; align-items: center; padding: 0 34px; } .win { position: absolute; border-radius: 12px; overflow: hidden; } .win i { width: 12px; height: 12px; border-radius: 9px; background: #3b4250; }</style>${html}`);
  await page.goto(pathToFileURL(file).href);
  await page.waitForTimeout(500);
  const png = (await page.screenshot()).toString("base64");
  const url = await page.evaluate(async (src) => { // the browser makes the WebP
    const image = Object.assign(new Image(), { src: "data:image/png;base64," + src }), c = document.createElement("canvas");
    await image.decode();
    [c.width, c.height] = [image.width, image.height];
    c.getContext("2d").drawImage(image, 0, 0);
    return c.toDataURL("image/webp", 0.92);
  }, png);
  writeFileSync(new URL(name + ".webp", here), Buffer.from(url.split(",")[1], "base64"));
  await page.close();
}

for (const mode of ["dark", "light"]) for (const lang of ["zh", "en"]) {
  const dark = mode === "dark", say = (zh, en) => (lang === "zh" ? zh : en);
  await take(`mac.${lang}.${mode}`, 1240, 852, `${wall(dark)}<div class="bar" style="color: ${dark ? "#fff" : "#0b1526"}"><b>Alex</b><span>${say("文件", "File")}</span><span>${say("编辑", "Edit")}</span><span>${say("显示", "View")}</span><span>${say("窗口", "Window")}</span><span style="margin-left: auto">${say("1月2日 周六 21:36", "Sat 2 Jan 21:36")}</span></div>
    <div class="win" style="left: 84px; top: 62px; width: 1072px; height: 698px; box-shadow: 0 30px 80px rgb(0 8 40 / ${dark ? 0.6 : 0.35}), 0 0 0 1px ${dark ? "#ffffff24" : "#0000001c"}"><img src="${shots}app.${lang}.${mode}.png" style="width: 1072px"></div>`);
}
const row = (what, is) => `  ${what.padEnd(9)}<span style="color: #5f6b7e">................</span>  ${is}\n`;
for (const mode of ["dark", "light"]) await take(`old.${mode}`, 1160, 739, `${wall(true, mode === "dark" ? SLATE : BLUE)}<div style="position: absolute; inset: 0; background: #0a102080"></div>
  <div class="win" style="left: 96px; top: 72px; width: 968px; height: 590px; background: #12161f; box-shadow: 0 30px 70px #000a, 0 0 0 1px #ffffff1c; color: #aab4c4; font: 22px/36px 'SF Mono', Menlo, monospace"><div style="height: 40px; background: #1d222d; border-bottom: 1px solid #ffffff12; display: flex; align-items: center; gap: 9px; padding: 0 16px"><i></i><i></i><i></i></div>
  <div style="padding: 26px 32px; white-space: pre"><span style="color: #6f9dff">~</span> <b style="color: #fff">alex node up</b>\nconnected to hub\n\n<b style="color: #fff">nightly backup</b>\n${row("dump", "12.4 GB")}${row("upload", "done")}${row("verify", "ok")}\n<span style="color: #6f9dff">ready for the next job</span> <span style="background: #6f9dff">&nbsp;</span></div></div>`);
await browser.close();
rmSync(work, { recursive: true });
