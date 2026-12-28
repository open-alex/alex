import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { connect, pair } from "./device.js";
import { test, expect, capture } from "./fixture.js";
import { option, unfold } from "./home.js";

// 首页输入框旁边的每一样都要真的能点，选了什么，这一句就带着什么走。
const button = (page, name) => page.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main textarea:visible");
const one = (page, name) => page.getByRole("menuitemradio", { name });
const levels = ["low", "medium", "high"];
const laptop = async (request, site) =>
  connect(site.hub, "laptop", await pair(request, "laptop"), {
    workdir_probe: true,
    answers: { "hub.workdir_info": ({ dir }) => ({ dir, exists: true, git_root: existsSync(join(dir, ".git")) ? dir : undefined }) },
    harnesses: [{ Harness: "fake", Status: "ready", Capabilities: { catalog: { supported_efforts: levels, models: ["fake-big", "fake-small"].map((id) => ({ id, label: id, supported_efforts: levels })) } } }],
  });

for (const [entry, width] of [["domain", 1440], ["local", 390]])
  test.describe(entry + " " + width, () => {
    test.use({ entry, viewport: { width, height: 844 }, hasTouch: width === 390 });
    const phone = width === 390;
    /** 模型在桌面上收在档位那张单子里，手机上自己一行。 */
    const models = async (page) => {
      if (phone) return option(page, "模型");
      await option(page, "档位");
      await page.getByRole("menuitem", { name: /^模型/ }).click();
    };

    test("档位、执行器、设备、模型、思考强度、项目、附件、权限都选得到，都跟着这一句发出去，发完回到原样", async ({ page, request, site, hubHome }) => {
      const device = await laptop(request, site);
      const dir = join(hubHome, "scratch");
      mkdirSync(dir);
      await page.goto("/");
      await box(page).fill("把清单整理成一张表");

      await option(page, "档位");
      await one(page, /^便宜快速/).click();
      await option(page, "执行器");
      await one(page, /^Fake/).click();
      await option(page, "执行器");
      await one(page, "laptop").click();

      await models(page);
      const seek = page.getByLabel("搜索模型"), model = (name) => page.getByRole("dialog", { name: "模型" }).getByRole("radio", { name });
      await seek.fill("small");
      await expect(model(/^fake-big/)).toHaveCount(0);
      await expect(model(/^fake-small/)).toBeVisible();
      await seek.fill("my-own-model");
      await expect(model("使用自定义: my-own-model")).toBeVisible();
      await capture(page, "models");
      await seek.press("Enter");
      await option(page, "档位");
      await page.getByRole("group", { name: "思考强度" }).getByRole("menuitemradio", { name: /^高/ }).click();

      await option(page, "项目");
      await page.getByLabel("自定义 Workdir 路径").fill(dir);
      await page.getByLabel("自定义 Workdir 路径").press("Enter");
      await option(page, "项目");
      await page.getByRole("checkbox", { name: "在副本里改，看过再放回这个目录" }).click();
      await page.keyboard.press("Escape");
      await option(page, "权限");
      await one(page, /^询问/).click();

      const chooser = page.waitForEvent("filechooser");
      if (phone) {
        await button(page, "附件、引用和其他选项").click();
        await page.getByRole("menuitem", { name: "添加附件" }).click();
      } else await button(page, "添加附件").click();
      await (await chooser).setFiles({ name: "清单.txt", mimeType: "text/plain", buffer: Buffer.from("灯 42") });
      await expect(button(page, "移除 清单.txt")).toBeVisible();
      await expect(page.locator(".rsheet, .pop"), "单子都收起来了").toHaveCount(0);
      await capture(page, "chosen");

      // 没送到的，原因写全，写好的字和选好的都还在。
      await button(page, "发送").click();
      const why = page.getByRole("alert").filter({ hasText: "不是 Git 仓库，没法另开一份副本" });
      await expect(why).toBeVisible();
      expect(await why.evaluate((el) => el.scrollWidth - el.clientWidth), "再长的路径也不出边").toBeLessThanOrEqual(0);
      await expect(box(page)).toHaveValue("把清单整理成一张表");
      await capture(page, "refused");
      const git = (...args) => execFileSync("git", ["-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", ...args]);
      git("init", "-q", "-b", "main");
      git("commit", "-q", "--allow-empty", "-m", "start");
      const sent = page.waitForRequest(/\/api\/v1\/intake\/send$/);
      await button(page, "发送").click();
      expect((await sent).postDataJSON()).toMatchObject({
        prompt: "把清单整理成一张表", tier: "fast", harness: "fake", node: "laptop", model: "my-own-model", effort: "high",
        cwd: dir, write_intent: true, permission_mode: "default", asset_ids: [expect.any(String)],
      });
      expect((await device.turn()).model).toBe("my-own-model");
      await unfold(page);
      await expect(page.locator("[data-perm-trigger]:visible")).toHaveText("完全放开");
      if (phone) await expect(page.locator("[data-chosen]")).toHaveCount(0);
      else await expect(page.locator(".composer .chip .lbl-opt")).toHaveText(["完全放开", "不绑定目录", /^接着《/, "自动"]);
      device.leave();
    });

    test("选了的都写在输入框边上，能换回原样", async ({ page, request, site }) => {
      const device = await laptop(request, site);
      await page.goto("/");
      await option(page, "执行器");
      await one(page, /^Fake/).click();
      await option(page, "执行器");
      await one(page, "laptop").click();
      if (phone) {
        await expect(page.locator("[data-chosen] > span")).toHaveText(["Fake", "laptop"]);
        await button(page, "Fake，恢复原样").click();
        await button(page, "laptop，恢复原样").click();
        await expect(page.locator("[data-chosen]")).toHaveCount(0);
      } else {
        const chip = page.locator("[data-model-node-trigger]");
        await expect(chip).toHaveText("Fake · laptop");
        for (const group of ["谁来做", "在哪台设备上"]) {
          await option(page, "执行器");
          await page.getByRole("group", { name: group }).getByRole("menuitemradio", { name: /^自动/ }).click();
        }
        await expect(chip).toHaveText("自动");
      }
      await box(page).fill("整理值班手册");
      const sent = page.waitForRequest(/\/api\/v1\/intake\/send$/);
      await button(page, "发送").click();
      const body = (await sent).postDataJSON();
      expect([body.harness, body.node, body.model]).toEqual([undefined, undefined, undefined]);
      device.leave();
    });
  });
