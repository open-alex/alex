import { copyFile, mkdir, readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { nativePairPlatform } from "./device.js";
import { test, expect, capture } from "./fixture.js";

test.use({ entry: "domain", video: "off", trace: "off" }); // the dialog shows one-time tokens

const binary = resolve(process.env.UX_BIN || "./bin/alex");

for (const width of [390, 1440]) {
  test(width + "px 给新设备装 Alex 时写明安装包自己的版本，不是同一版就提醒", async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 900 });
    const alex = (await (await request.get("/api/v1/status")).json()).version;
    const label = `${alex.version} · ${alex.commit.slice(0, 8)}${alex.commit.endsWith("-dirty") ? "（有改动）" : ""}`;
    const releases = join(hubHome, "releases");
    await mkdir(releases);
    // The same program as this one, said to come from an earlier commit.
    const program = (await readFile(binary)).toString("latin1");
    const earlier = alex.version.replace(/\d+$/, (n) => "1".padStart(n.length, "0"));
    const stale = program.replaceAll("version.Version=" + alex.version, "version.Version=" + earlier).replaceAll("version.Commit=" + alex.commit.slice(0, 40), "version.Commit=" + "1".repeat(40));
    expect(stale).not.toBe(program);
    // The live program always wins on the Hub's own platform. Exercise
    // staged versions on two other targets, including on Linux runners.
    const [staleTarget, unknownTarget] = ["linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64"].filter(p => p !== nativePairPlatform);
    const staged = target => join(releases, "alex-" + target.replace("/", "-"));
    await writeFile(staged(staleTarget), stale, "latin1");
    await writeFile(staged(unknownTarget), "no build information");

    await page.goto("/nodes");
    await page.getByRole("button", { name: "配对设备" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("设备名称").fill("书房电脑");
    await dialog.getByRole("button", { name: "生成配对命令" }).click();
    await dialog.getByRole("radio", { name: "先安装再配对" }).click();
    const shown = dialog.locator("[data-package-version]");

    const select = target => dialog.locator(`[data-pair-platform="${target}"]`).click();
    await select(nativePairPlatform);
    await expect(shown).toHaveText(label);
    await expect(dialog.getByText("这个安装包")).toHaveCount(0);

    await select(unknownTarget);
    await expect(shown).toHaveText("版本未知");
    await expect(dialog).toContainText("这个安装包没有提交号，看不出和 Alex 是不是同一版");

    await select(staleTarget);
    await expect(shown).toHaveText(new RegExp("^" + earlier.replaceAll(".", "\\.") + " · 1{8}"));
    await expect(dialog).toContainText("这个安装包比 Alex 旧，要更新");
    await dialog.getByText("这个安装包比 Alex 旧").scrollIntoViewIfNeeded();
    expect(await dialog.evaluate((d) => d.scrollWidth - d.clientWidth)).toBeLessThanOrEqual(1);
    await capture(page, "stale-package");

    // Once the package is built again, a new token brings it.
    await copyFile(binary, staged(staleTarget));
    await page.clock.setFixedTime(new Date(Date.now() + 9 * 60000));
    await dialog.getByRole("button", { name: "刷新令牌" }).click();
    await expect(dialog.getByRole("radio", { name: "先安装再配对" })).not.toBeChecked();
    await dialog.getByRole("radio", { name: "先安装再配对" }).click();
    await select(staleTarget);
    await expect(shown).toHaveText(label);
    await expect(dialog.getByText("这个安装包")).toHaveCount(0);
  });
}
