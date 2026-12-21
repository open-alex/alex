import { test as base, expect } from "@playwright/test";
import { execFileSync, spawn } from "node:child_process";
import { mkdir, mkdtemp, rm, writeFile, realpath } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { once } from "node:events";

export { expect };

// Never reuse an existing Hub or the operator's ALEX_HOME, even on retries.
export const test = base.extend({
  hubHome: async ({}, use) => {
    const home = await realpath(await mkdtemp(join(tmpdir(), "alex-ux-")));
    try { await use(home); } finally { await rm(home, { recursive: true, force: true }); }
  },
  baseURL: async ({hubHome: home}, use, info) => {
    const binary = resolve(process.env.UX_BIN || "./bin/alex");
    const options = { cwd: home, env: { PATH: process.env.PATH, HOME: home, TMPDIR: tmpdir(), ALEX_HOME: home } };
    let child, log = "";
    try {
      execFileSync(binary, ["hub", "init"], options);
      await mkdir(join(home,"nodes","local"),{recursive:true});
      await writeFile(join(home,"nodes","local","project-roots.json"),JSON.stringify([home]));
      child = spawn(binary, ["hub", "serve", "--addr", "127.0.0.1:0", "--local-harnesses", "fake"], options);
      child.stderr.on("data", chunk => { log += chunk; });
      const address = () => log.match(/hub listening on (http:\/\/127\.0\.0\.1:\d+)/)?.[1];
      await expect.poll(address).toBeTruthy();
      const url = address();
      await expect.poll(async () => (await (await fetch(url + "/api/v1/status")).json()).nodes_online).toBe(1);
      const setup = await fetch(url + "/api/v1/tiers/workhorse", {
        method: "PUT", body: JSON.stringify({ candidates: [{ harness: "fake" }], is_default: true }),
      });
      expect(setup.ok).toBeTruthy();
      await use(url);
    } finally {
      if (child && child.exitCode === null && child.signalCode === null) {
        const exit = once(child, "exit");
        child.kill("SIGTERM");
        const timer = setTimeout(() => child.kill("SIGKILL"), 6500);
        try { await exit; } finally { clearTimeout(timer); }
      }
      await info.attach("hub.log", { body: log, contentType: "text/plain" });
    }
  },
  page: async ({ page, baseURL }, use) => {
    const errors = [];
    page.on("pageerror", e => errors.push(e.message));
    await page.route("**/*", route => {
      const url = new URL(route.request().url());
      return url.origin === baseURL ? route.continue() : route.abort();
    });
    await use(page);
    expect(errors, "页面未捕获异常").toEqual([]);
  },
});

export async function capture(page, name) {
  const path = test.info().outputPath(name + ".png");
  await page.screenshot({ path });
  await test.info().attach(name, { path, contentType: "image/png" });
}

export async function settingsSection(page,key,label){
 const select=page.getByRole("combobox",{name:"设置分类"})
 if((page.viewportSize()?.width??1280)<768)await select.selectOption(key)
 else await page.getByRole("navigation",{name:"设置分类"}).getByRole("link",{name:label,exact:true}).click()
 await expect(page).toHaveURL(new RegExp("settings"+(key==="profile"?"$":"[?]section="+key+"$")))
}
