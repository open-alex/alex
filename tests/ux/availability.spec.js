import { connect, pair } from "./device.js";
import { captureProof } from "./demo-device.js";
import { test, expect, settingsSection, visit } from "./fixture.js";
import { mode, models, option, runBy, tiers } from "./home.js";

test.use({ entry: "domain", here: false, sealed: true });
const button = (p, name) => p.getByRole("button", { name, exact: true });
const input = (p) => p.locator("main .composer-editor [role=textbox]:visible");
const point = "/api/v1/settings/availability";
const api = async (request, path) => {
  const answer = await request.get(path);
  expect(answer.ok(), await answer.text()).toBeTruthy();
  return answer.json();
};

async function paired(site, request) {
  const name = "MacBook-Pro";
  const token = await pair(request, name);
  const ready = (Harness, ...ids) => ({
    Harness, Status: "ready", Capabilities: { asks: true, catalog: {
      default_model: ids[0], models: ids.map((id, i) => ({ id, label: id, is_default: !i })),
    } },
  });
  const harnesses = [ready("codex", "gpt-5.4", "gpt-5.4-mini"), ready("cc", "claude-sonnet-4-6")];
  const link = (seq) => connect(site.hub, name, token, { harnesses, seq });
  const candidates = [
    { harness: "codex", model: "gpt-5.4" }, { harness: "codex", model: "gpt-5.4-mini" },
    { harness: "cc", model: "claude-sonnet-4-6" },
  ];
  const saved = await request.put("/api/v1/tiers/workhorse", { data: { candidates, is_default: true } });
  expect(saved.ok(), await saved.text()).toBeTruthy();
  let device = await link(0);
  return {
    restart: async () => {
      device.leave();
      await site.restart();
      device = await link(device.seq());
    },
    close: () => device.leave(),
    reportPi: () => device.tell("node.harnesses", {
      harnesses: [...harnesses, ready("pi", "pi-default", "qwen3-8b", "qwen3-14b")],
    }),
    async say(page, words, expected) {
      await input(page).fill(words);
      const posting = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/api/v1/chat/send"));
      await button(page, "发送消息").click();
      const sent = (await posting).postDataJSON();
      const turn = await device.turn();
      expect(turn).toMatchObject(expected);
      expect(turn.user_prompt).toContain(words);
      device.report(turn, "session.started", { permission_mode: turn.permission_mode });
      device.report(turn, "assistant.message", { text: "已核对值班表，周三上午还有一处空缺。" });
      device.report(turn, "session.completed", {});
      await expect(page.locator("[data-turn-answer]").last()).toContainText("周三上午还有一处空缺");
      return sent;
    },
  };
}

for (const width of [390, 1440]) {
  test(width + "px 从执行器设置里移除和恢复模型与执行器，档位和对话不再选用，跨标签、刷新及重启保持", async ({ page, site, request }) => {
    test.setTimeout(75_000);
    await page.setViewportSize({ width, height: 870 });
    const device = await paired(site, request);
    const draft = await page.context().newPage();
    await draft.setViewportSize({ width, height: 870 });
    const open = async (tab = page) => { await settingsSection(tab, "executors", "执行器与目录"); await button(tab, "管理可用的执行器和模型").click(); };
    const edit = async (action, name) => {
      await button(page, action + " " + name).click();
      await expect(button(page, (action === "移除" ? "恢复" : "移除") + " " + name)).toBeEnabled();
    };
    const main = "Codex · gpt-5.4";
    const off = { disabled_harnesses: ["cc"], disabled_models: [{ harness: "codex", model: "gpt-5.4" }] };
    try {
      // Pick only a model while the executor is automatic. After Codex
      // disappears, this ID cannot be sent to the remaining Claude candidate.
      await draft.goto("/c");
      await (await models(draft)).getByRole("option", { name: /^gpt-5\.4(?!-)/ }).click();
      await input(draft).fill("请核对本周日程");
      await page.goto("/");
      await visit(page, "模型");
      await open();
      await edit("移除", "Codex");
      const blocked = draft.locator("[data-unavailable-choice]");
      await expect(blocked).toBeVisible();
      await draft.reload();
      await expect(blocked).toBeVisible();
      await expect(button(draft, "发送消息")).toBeDisabled();
      await expect(input(draft)).toHaveValue("请核对本周日程");
      await (await tiers(draft)).getByRole("menuitemradio", { name: /^日常主力/ }).click();
      await expect(blocked).toHaveCount(0);
      const automatic = await device.say(draft, "请核对本周日程", { harness: "cc", model: "claude-sonnet-4-6" });
      expect([automatic.tier, automatic.harness, automatic.model]).toEqual(["workhorse", undefined, undefined]);
      await edit("恢复", "Codex");
      await draft.goto("/c");
      await runBy(draft, { by: "Codex" });
      await (await models(draft)).getByRole("option", { name: /^gpt-5\.4(?!-)/ }).click();
      await input(draft).fill("请核对这周的值班表");
      // Hold the first tab's write until another tab has saved its change.
      // Both started from an empty list. Neither may undo what the other did.
      const other = await page.context().newPage();
      const release = Promise.withResolvers();
      const write = (r) => r.url().endsWith(point) && r.method() !== "GET";
      const hold = async (route) => {
        if (write(route.request())) await release.promise;
        await route.continue();
      };
      try {
        await other.goto("/models");
        await open(other);
        await page.route("**" + point, hold);
        const first = page.waitForRequest(write);
        await button(page, "移除 " + main).click();
        const model = await first;
        const second = other.waitForRequest(write);
        await button(other, "移除 Claude Code").click();
        await expect(button(other, "恢复 Claude Code")).toBeEnabled();
        release.resolve();
        await expect(button(page, "恢复 " + main)).toBeEnabled();
        expect(await api(request, point)).toEqual(off);
        expect(model.method()).toBe("PATCH");
        expect(model.postDataJSON()).toEqual({ harness: "codex", model: "gpt-5.4", restore: false });
        expect((await second).postDataJSON()).toEqual({ harness: "cc", restore: false });
        await expect(button(other, "恢复 " + main)).toBeEnabled();
        await expect(button(page, "恢复 Claude Code")).toBeEnabled();
      } finally {
        release.resolve();
        await page.unroute("**" + point, hold);
        await other.close();
      }
      await expect(draft.locator("[data-unavailable-choice]")).toBeVisible();
      await expect(button(draft, "发送消息")).toBeDisabled();
      await input(draft).press("Control+Enter");
      await expect(input(draft)).toHaveValue("请核对这周的值班表");
      await page.reload();
      await open();
      await expect(button(page, "恢复 " + main)).toBeVisible();
      await expect(button(page, "恢复 Claude Code")).toBeVisible();
      await captureProof(page, "availability-" + width);
      await page.keyboard.press("Escape");
      await settingsSection(page, "tiers", "默认与档位");
      await button(page, "编辑日常主力").click();
      await expect(button(page, "保存档位")).toBeDisabled();
      await button(page, "展开候选 1").click();
      await page.getByRole("combobox", { name: "候选 #1 执行器" }).click();
      await expect(page.getByRole("option", { name: /Codex/ })).toBeVisible();
      await expect(page.getByRole("option", { name: /Claude/ })).toHaveCount(0);
      await page.keyboard.press("Escape");
      await page.getByRole("dialog").getByLabel("搜索模型").fill("GPT-5.4");
      await expect(page.getByRole("option", { name: /使用自定义/ })).toHaveCount(0);
      await expect(button(page, "保存档位")).toBeDisabled();
      await button(page, "取消").click();
      await device.restart();
      await page.reload();
      await open();
      await expect(button(page, "恢复 " + main)).toBeVisible();
      expect(await api(request, point)).toEqual(off);
      await draft.reload();
      await expect(draft.locator("[data-unavailable-choice]")).toBeVisible();
      await option(draft, "执行器");
      const group = draft.getByRole("group", { name: "谁来做" });
      await expect(group.getByRole("menuitemradio", { name: "Codex" })).toBeVisible();
      await expect(group.getByRole("menuitemradio", { name: /Claude/ })).toHaveCount(0);
      await draft.keyboard.press("Escape");
      const list = await models(draft);
      await expect(list.getByRole("option", { name: /^gpt-5\.4(?!-)/ })).toHaveCount(0);
      await list.getByLabel("搜索模型").fill(" GPT-5.4 ");
      await list.getByLabel("搜索模型").press("Enter");
      await expect(list.getByText(/这个模型已移除/)).toBeVisible();
      await expect(list.getByRole("option", { name: /使用自定义/ })).toHaveCount(0);
      await list.getByRole("option", { name: /^gpt-5\.4-mini/ }).click();
      await expect(button(draft, "发送消息")).toBeEnabled();
      await device.say(draft, "请核对这周的值班表", { harness: "codex", model: "gpt-5.4-mini" });
      await edit("恢复", "Claude Code");
      await edit("恢复", main);
      expect(await api(request, point)).toEqual({ disabled_harnesses: [], disabled_models: [] });
      await page.goto("/c");
      await option(page, "执行器");
      await expect(page.getByRole("menuitemradio", { name: /Claude Code/ })).toBeVisible();
      await page.keyboard.press("Escape");
      await device.say(page, "请再核对一次值班安排", { harness: "codex", model: "gpt-5.4" });
      // A custom ID is also a deliberate choice of this executor.
      await page.goto("/c");
      const picker = await models(page);
      await expect(picker.getByRole("option", { name: /^gpt-5\.4-mini/ })).toBeVisible();
      await picker.getByLabel("搜索模型").fill("gpt-5.3-codex");
      await picker.getByLabel("搜索模型").press("Enter");
      const pair = { harness: "codex", model: "gpt-5.3-codex" };
      const custom = await device.say(page, "请核对周末安排", pair);
      expect(custom).toMatchObject(pair);

      // Pi reports a placeholder when it cannot name its default. Once a
      // model is removed, choose an explicit model or restore the default.
      device.reportPi();
      await page.goto("/models");
      await open();
      await edit("移除", "Pi · qwen3-8b");
      await draft.goto("/c");
      await runBy(draft, { by: "Pi" });
      await input(draft).fill("核对周一交接记录");
      await expect(blocked).toBeVisible();
      await expect(button(draft, "发送消息")).toBeDisabled();
      const pi = await models(draft);
      await expect(pi.getByRole("option", { name: /默认|pi-default|qwen3-8b/ })).toHaveCount(0);
      await pi.getByLabel("搜索模型").fill("PI-DEFAULT");
      await pi.getByLabel("搜索模型").press("Enter");
      await expect(pi.getByRole("option", { name: /使用自定义/ })).toHaveCount(0);
      await pi.getByLabel("搜索模型").fill("");
      await pi.getByRole("option", { name: "qwen3-14b" }).click();
      await expect(blocked).toHaveCount(0);
      await expect(button(draft, "发送消息")).toBeEnabled();
    } finally {
      await draft.close();
      device.close();
    }
  });

  test(width + "px 本人新安装默认完全放开，自动和询问可手选，设置和实际派发经刷新与重启一致", async ({ page, site, request }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width, height: 870 });
    const device = await paired(site, request);
    try {
      expect((await api(request, "/api/v1/config")).default_permission).toBe("bypass");
      await page.goto("/");
      // Full Access must be visible without focusing the editor. Opening
      // it while status is pending would hide the phone's navigation bar.
      const visibleMode = page.locator("[data-perm-trigger]:visible");
      await expect(visibleMode).toHaveText("完全放开");
      await expect(visibleMode).toBeEnabled();
      await expect(input(page)).not.toBeFocused();
      await visit(page, "对话");
      await expect(visibleMode).toHaveText("完全放开");
      const first = await device.say(page, "核对下周值班表", { permission_mode: "bypass" });
      expect(first.permission_mode).toBeUndefined();
      await (await mode(page)).click();
      await page.locator('[data-perm-option="default"]').click();
      await expect(await mode(page)).toHaveText("询问");
      const next = await device.say(page, "再核对周三上午", { permission_mode: "default" });
      expect(next.permission_mode).toBe("default");
      await visit(page, "设置");
      await settingsSection(page, "permission", "权限");
      await expect(page.locator('[data-permission="bypass"]')).toBeVisible();
      await expect(page.getByText(/已绑定的飞书私聊中新开的对话/)).toBeVisible();
      await expect(page.getByText(/可在「执行器与目录」里移除不信任的执行器或模型/)).toBeVisible();
      await captureProof(page, "initial-permission-" + width);
      for (const tier of ["auto", "default", "bypass"]) {
        await page.getByRole("radiogroup", { name: "权限", exact: true }).getByRole("radio", { name: { auto: "自动", default: "询问", bypass: "完全放开" }[tier], exact: true }).click();
        if (tier === "bypass") await button(page.getByRole("alertdialog"), "换到「完全放开」").click();
        const selected = page.locator('[data-permission="' + tier + '"]');
        await expect(selected).toBeVisible();
        await page.reload();
        await expect(selected).toBeVisible();
        await device.restart();
        await page.reload();
        await expect(selected).toBeVisible();
        expect((await api(request, "/api/v1/config")).default_permission).toBe(tier);
        if (tier === "auto") {
          // A slow status response must not put a temporary Full Access
          // switch under the owner's finger while an explicit Auto is loading.
          let release;
          const loaded = new Promise((resolve) => { release = resolve; });
          const wait = async (route) => { await loaded; await route.continue(); };
          await page.route("**/api/v1/status", wait);
          try {
            await page.goto("/");
            const trigger = page.locator("[data-perm-trigger]");
            await expect(trigger).toHaveAttribute("data-perm", "pending");
            await expect(trigger).toBeDisabled();
            await expect(page.locator(".composer[data-bypass]")).toHaveCount(0);
            if (width === 390) await expect(page.locator(".composer[data-expanded]")).toHaveCount(0);
          } finally {
            release();
            await page.unroute("**/api/v1/status", wait);
          }
          await expect(page.locator("[data-perm-trigger]")).toHaveAttribute("data-perm", "auto");
          if (width === 390) await expect(page.locator(".composer[data-expanded]")).toHaveCount(0);
        }
        await page.goto("/c");
        await expect(await mode(page)).toHaveText({ auto: "自动", default: "询问", bypass: "完全放开" }[tier]);
        await device.say(page, "核对本周交接安排", { permission_mode: tier });
        await page.goto("/settings?section=permission");
        await expect(selected).toBeVisible();
      }
    } finally { device.close(); }
  });
}
