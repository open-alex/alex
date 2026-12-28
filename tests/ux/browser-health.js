import { execFile } from "node:child_process";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

const run = promisify(execFile);
const self = fileURLToPath(import.meta.url);
const done = "ALEX_BROWSER_HEALTH_OK";

// Keep the deadline outside the renderer. A stalled renderer cannot fire a
// page timer and a stuck launch or browser.close must not hang the gate.
async function isolated(options) {
  try {
    const { stdout } = await run(process.execPath, [self, "--alex-browser-probe", JSON.stringify(options)], {
      timeout: 8000, killSignal: "SIGKILL", maxBuffer: 64 * 1024,
    });
    if (stdout.trim() !== done) throw new Error("missing probe result");
  } catch (e) {
    if (e.killed) throw new Error("probe process exceeded 8s");
    throw new Error(e.stderr?.trim().split("\n").at(-1) || e.message);
  }
}

export async function exercise(chromium, { launchOptions, viewport, locale }, frameLimit = 2500) {
  const browser = await chromium.launch(launchOptions);
  try {
    const page = await browser.newPage({ viewport, locale });
    page.setDefaultTimeout(2000);
    await page.setContent('<button onclick="this.textContent=\'clicked\'">ready</button>');
    let timer;
    try {
      await Promise.race([
        page.evaluate(() => new Promise((resolve) => {
          requestAnimationFrame(() => requestAnimationFrame(() => resolve(true)));
        })),
        new Promise((_, reject) => {
          timer = setTimeout(() => reject(new Error("two animation frames did not arrive")), frameLimit);
        }),
      ]);
    } finally {
      clearTimeout(timer);
    }
    const button = page.getByRole("button");
    await button.click();
    if (await button.textContent() !== "clicked") throw new Error("click did not reach the button");
    const png = await page.screenshot({ type: "png" });
    if (png.length < 24 || png.toString("ascii", 1, 4) !== "PNG") throw new Error("no PNG screenshot");
  } finally {
    await browser.close();
  }
}

// Executed only by the disposable probe. The static gate audit runs before
// Playwright is installed, so importing this module must not require it.
if (process.argv[1] === self && process.argv[2] === "--alex-browser-probe") {
  import("@playwright/test")
    .then(({ chromium }) => exercise(chromium, JSON.parse(process.argv[3])))
    .then(() => console.log(done))
    .catch((error) => {
      console.error(error.message.split("\n")[0]);
      process.exitCode = 1;
    });
}

export default async function browserHealth(config, probe = isolated) {
  if (!["1", "selected"].includes(process.env.ALEX_UX_STRICT)) return;
  const { launchOptions, viewport, locale, headless, channel } = config.projects[0].use;
  const options = { launchOptions: { ...launchOptions }, viewport, locale };
  if (headless !== undefined) options.launchOptions.headless = headless;
  if (channel !== undefined) options.launchOptions.channel = channel;
  const failures = [];
  for (let attempt = 1; attempt <= 2; attempt++) {
    try {
      await probe(options);
      console.log(`Browser preflight passed (attempt ${attempt})`);
      return;
    } catch (error) {
      failures.push(error.message);
    }
  }
  throw new Error("INFRA browser preflight failed, UI regression incomplete: " + failures.join(" / "));
}
