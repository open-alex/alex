import { connect, pair } from "./device.js";
import { capture, expect, settledPanel, test } from "./fixture.js";
import { models, runBy, tiers } from "./home.js";

// 输入框旁边挑模型和思考强度的那张单子：键盘走得通，换了设备就换清单，发出去的值和单子上勾着的一致。
test.use({ here: false, sealed: true });
const button = (page, name) => page.getByRole("button", { name, exact: true });
const input = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const levels = ["low", "medium", "high", "xhigh", "max", "ultra"];
const many = [
  { id: "gpt-5.4", description: "Most capable model for long coding and research tasks that need several tools in a row", is_default: true, supported_efforts: levels },
  { id: "gpt-5.4-mini", description: "Fast and affordable", supported_efforts: ["low", "medium"] },
  { id: "gpt-gone" }, ...Array.from({ length: 18 }, (_, i) => ({ id: `gpt-lab-${i + 1}` })),
];
async function device(site, request, name, list) {
  const token = await pair(request, name);
  const link = (seq) => connect(site.hub, name, token, { seq, harnesses: [{ Harness: "codex", Status: "ready", Capabilities: {
    asks: true, refused_models: ["gpt-gone"], catalog: { default_model: list[0].id, supported_efforts: ["low", "medium", "high"], models: list.map((m) => ({ label: m.id, ...m })) },
  } }] });
  let it = await link(0);
  return {
    turn: () => it.turn(), report: (...args) => it.report(...args), leave: () => it.leave(),
    /** Alex 重启，这一台再连上来。 */
    restart: async () => { it.leave(); await site.restart(); it = await link(it.seq()); },
  };
}
async function send(page, to, words) {
  await input(page).fill(words);
  const posting = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/api/v1/chat/send"));
  await button(page, "发送消息").click();
  const sent = (await posting).postDataJSON(), turn = await to.turn();
  to.report(turn, "session.started", {});
  to.report(turn, "assistant.message", { text: "核对好了" });
  to.report(turn, "session.completed", {});
  await expect(page.locator("[data-turn-answer]").last()).toContainText("核对好了");
  return sent;
}

for (const [entry, width, colorScheme] of [["domain", 1440, "light"], ["local", 1440, "dark"], ["domain", 390, "light"], ["local", 390, "dark"]])
  test.describe(`${entry} ${width} ${colorScheme}`, () => {
    const phone = width < 768;
    test.use({ entry, colorScheme, viewport: { width, height: 844 }, hasTouch: phone, isMobile: phone });

    test("键盘挑型号和强度，发出去的就是勾着的，换设备和重启后按那台的清单", async ({ page, request, site }) => {
      await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "codex" }], is_default: true } });
      const study = await device(site, request, "study", many);
      const attic = await device(site, request, "attic", [{ id: "gpt-attic", supported_efforts: [] }]);
      try {
        await page.goto("/c");
        await runBy(page, { on: "study" });
        let list = await models(page);
        await settledPanel(list);
        const seek = list.getByLabel("搜索模型"), box = list.getByRole("listbox", { name: "模型" });
        const option = (name) => list.getByRole("option", { name, exact: true });
        const on = phone ? box : seek;
        await expect(on, "一打开就能用键盘").toBeFocused();
        await expect(list.getByRole("option")).toHaveCount(many.length + 1);
        await expect(list.getByRole("option").last(), "被拒绝过的排最后").toHaveText("gpt-gone上次用不了");
        await expect(list, "没有数据的不写").not.toContainText(/Speed|Cost|Varies|速度|成本|\$/);
        expect(await list.evaluate((el) => el.scrollWidth - el.clientWidth), "不出边").toBeLessThanOrEqual(0);
        await expect(list.locator(".ui-mdp__foot"), "清单让出地方，最下面那行不被切掉").toBeInViewport({ ratio: 1 });
        expect(await list.evaluate((el) => el.scrollHeight - el.clientHeight), "只有清单自己滚").toBeLessThanOrEqual(1);
        expect((await option("gpt-5.4").boundingBox()).height, "两行的不压扁").toBeGreaterThan(46);
        await capture(page, "open");

        // 上下键走，单子跟着滚，回车选中，焦点回到按钮。
        await on.press("ArrowUp");
        await expect(option("gpt-gone")).toBeInViewport();
        await on.press("ArrowDown");
        await on.press("ArrowDown");
        await expect(on).toHaveAttribute("aria-activedescendant", await option("gpt-5.4").getAttribute("id"));
        await settledPanel(list);
        await capture(page, "arrows");
        await on.press("Enter");
        await expect(list).toHaveCount(0);
        if (!phone) await expect(page.locator("[data-tier-trigger]")).toBeFocused();

        // 强度左右键换，单子不收；Esc 收起。
        list = await models(page);
        await expect(option("gpt-5.4")).toHaveAttribute("aria-selected", "true");
        const effort = (name) => list.getByRole("radiogroup", { name: "思考强度" }).getByRole("radio", { name, exact: true });
        await expect(list.getByRole("radio")).toHaveText(["默认", "低", "中", "高", "极高", "最高", "超高"]);
        await effort("默认").focus();
        await page.keyboard.press("ArrowRight");
        await page.keyboard.press("ArrowRight");
        await expect(effort("中")).toBeFocused();
        await expect(effort("中")).toBeChecked();
        await settledPanel(list);
        await capture(page, "effort");
        await page.keyboard.press("Escape");
        await expect(list).toHaveCount(0);
        expect(await send(page, study, "核对值班表")).toMatchObject({ node: "study", model: "gpt-5.4", effort: "medium" });

        // 换到另一台，清单就是那台的；重启后也一样。
        await page.goto("/c");
        await runBy(page, { on: "attic" });
        for (const again of [false, true]) {
          if (again) {
            await attic.restart();
            await page.reload();
          }
          list = await models(page);
          await expect(list.getByRole("option")).toHaveText([/^默认/, /^gpt-attic/]);
          await page.keyboard.press("Escape");
          await expect(list).toHaveCount(0);
        }
        await (await models(page)).getByRole("option", { name: "gpt-attic", exact: true }).click();
        list = await models(page);
        await expect(list.getByRole("radio"), "这个型号没有别的强度").toHaveText(["默认"]);
        await page.keyboard.press("Escape");
        const sent = await send(page, attic, "核对周末安排");
        expect([sent.node, sent.model, sent.effort]).toEqual(["attic", "gpt-attic", undefined]);
        // 没有自己目录的型号照样能走到档位。
        await page.goto("/c");
        await expect((await tiers(page)).getByRole("menuitemradio").first()).toBeVisible();
      } finally {
        study.leave();
        attic.leave();
      }
    });

    test("减少动态效果时直接到位，英文也放得下", async ({ page, request, site }) => {
      const study = await device(site, request, "study", many);
      try {
        await page.emulateMedia({ reducedMotion: "reduce" });
        await page.goto("/c");
        const list = await models(page);
        await list.getByLabel("搜索模型").fill("mini");
        await expect(list.getByRole("option")).toHaveText([/^默认/, "使用自定义: mini", /^gpt-5\.4-mini/]);
        expect(await list.locator(".ui-mdp").evaluate((el) => el.getAnimations({ subtree: true }).length)).toBe(0);
        // 换字的那一刻旧的就不在了，不和新的叠着。
        expect(await list.getByLabel("搜索模型").evaluate(async (el) => {
          el.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true }));
          await new Promise((done) => requestAnimationFrame(done));
          return [...el.closest(".ui-mdp").querySelectorAll(".ui-mdp__swap-item")].filter((x) => x.checkVisibility()).length;
        })).toBe(1);
        await capture(page, "calm");
        await page.keyboard.press("Escape");
        const config = await (await request.get("/api/v1/config")).json();
        expect((await request.patch("/api/v1/config", { data: { ...config, language: "en" } })).ok()).toBeTruthy();
        await page.reload();
        await expect(page.locator("html")).toHaveAttribute("lang", "en-GB");
        const panel = page.getByRole("dialog", { name: "Model and reasoning effort" });
        const open = async () => {
          if (!phone) return page.locator("[data-tier-trigger]").click();
          await page.locator("[data-composer-add]").click();
          await page.getByRole("menuitem", { name: /^Model and reasoning effort/ }).click();
        };
        await open();
        await panel.getByRole("option", { name: "gpt-5.4", exact: true }).click();
        await open();
        await expect(panel.getByRole("radio")).toHaveCount(7);
        expect(await panel.evaluate((el) => [el, ...el.querySelectorAll(".ui-mdp__seg-btn")].filter((x) => x.scrollWidth > x.clientWidth + 1).length), "英文不出边").toBe(0);
        await capture(page, "english");
      } finally {
        study.leave();
      }
    });
  });
