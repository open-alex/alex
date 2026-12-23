import {settingsSection} from "./fixture.js";
import { test, expect, capture } from "./fixture.js";
import { looks } from "./tools.js";
import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { randomUUID } from "node:crypto";

for (const width of [390, 1440]) {
  test(
    width + "px 个人档案自动汇总所有授权会话，直接回读并保护手动修改",
    async ({ page, hubHome }) => {
      await page.setViewportSize({ width, height: 870 });
      const cwd = join(hubHome, "example");
      const records = async (kind, age, id = randomUUID()) => {
        const timestamp = new Date(Date.now() - age * 86400000).toISOString();

        const dir =
          kind === "cc"
            ? join(hubHome, ".claude", "projects", "demo")
            : join(
                hubHome,
                ".codex",
                "sessions",
                ...timestamp.slice(0, 10).split("-"),
              );
        await mkdir(dir, { recursive: true });
        const text = "先说结论，验证界面改动 qaPrivate" + age;
        const lines =
          kind === "cc"
            ? [
                {
                  timestamp,
                  cwd,
                  entrypoint: "cli",
                  sessionId: id,
                  type: "user",
                  message: { role: "user", content: text },
                },
                {
                  timestamp,
                  cwd,
                  entrypoint: "cli",
                  sessionId: id,
                  type: "assistant",
                  message: { role: "assistant", content: "我喜欢数据库" },
                },
              ]
            : [
                { type: "session_meta", payload: { id, cwd, source: "cli" } },
                {
                  timestamp,
                  type: "response_item",
                  payload: {
                    type: "message",
                    role: "user",
                    content: [{ type: "input_text", text }],
                  },
                },
              ];
        await writeFile(
          join(dir, (kind === "cc" ? "" : "rollout-") + id + ".jsonl"),
          lines.map((v) => JSON.stringify(v)).join("\n") + "\n",
        );
      };
      await records("cc", 10);
      await records("codex", 2);
      const split = randomUUID();
      await records("codex", 1, split);
      await records("codex", 3, split);
      await records("codex", 5, split);
      const click = (name) =>
        page.getByRole("button", { name, exact: true }).click();
      await page.goto("/");
      if (width === 390) await click("更多页面");
      await page.getByRole("link", { name: "设置", exact: true }).click();
      await expect(
        page.getByRole("heading", { name: "个人档案", exact: true }),
      ).toHaveCount(1);
      await expect(page.getByText("跨节点画像", { exact: true })).toHaveCount(
        0,
      );
      await page.getByLabel("我的称呼").fill("林舟");
      await click("保存设置");
      await expect(page.getByRole("status")).toContainText("已保存");
      await click("生成画像");
      await expect(page.getByText(/设备账号/).first()).toBeVisible();
      await expect(
        page.getByRole("switch", { name: "使用真实模型提炼和复核" }),
      ).not.toBeChecked();
      await click("确认并更新档案");
      await expect(page.getByText("已汇总", { exact: true })).toBeVisible();
      const prefs = page.getByLabel("沟通偏好", { exact: true });
      const focus = page.getByLabel("近期关注", { exact: true });
      await expect(prefs).toHaveValue("先给结论，再解释依据");
      await expect(focus).toHaveValue("界面设计与交互体验");
      await page.reload();
      await expect(prefs).toHaveValue("先给结论，再解释依据");
      await expect(page.getByLabel("我的称呼")).toHaveValue("林舟");
      await expect(
        page.getByRole("button", { name: "重新生成画像" }),
      ).toBeEnabled();
      const receipt = page.getByRole("link", { name: "查看生成会话" });
      await expect(receipt).toBeVisible();
      const initialThread = await receipt.getAttribute("href");
      await click("来源会话");
      const list = page.getByRole("region", { name: "来源会话" });
      await expect(list).toContainText("列出 3 个会话");
      await expect(list).toContainText("Codex");
      await expect(list).toContainText("Claude Code");
      await expect(list).toContainText("先给结论，再解释依据");
      await expect(list).not.toContainText("qaPrivate");
      await list.getByRole("searchbox").fill("Claude Code");
      await expect(list).not.toContainText("Codex");
      await click("收起会话");
      await receipt.click();
      await expect(page.locator("main")).toContainText("已保存到个人档案");
      await expect(page.locator("main")).toContainText("本地规则");
      await expect(page.locator("main")).toContainText(
        "共 3 个会话、5 条有效输入",
      );
      await page.goto("/settings");
      await capture(page, "personal-profile");
      await click("来源与更新记录");
      const row = page
        .locator("article")
        .filter({ hasText: "先给结论，再解释依据" });
      await expect(row).toContainText("长期偏好");
      await expect(row).toContainText("3 个独立会话");
      await row.getByText("查看来源记录").click();
      await expect(row).toContainText("Claude Code");
      await expect(row).toContainText("Codex");
      await expect(page.locator("main")).not.toContainText("qaPrivate");
      await expect(page.locator("main")).not.toContainText("数据库与存储");
      await row.getByRole("button", { name: "固定到档案" }).click();
      await expect(row).toContainText("取消固定");
      await row.getByRole("button", { name: "更正", exact: true }).click();
      await page.getByLabel("更正档案内容").fill("简短列出结论和依据");
      await click("确认更正并固定");
      await expect(row).toContainText("简短列出结论和依据");
      await expect(prefs).toHaveValue("简短列出结论和依据");
      await capture(page, "profile-sources");
      await page.reload();
      await click("来源与更新记录");
      await expect(row).toContainText("取消固定");
      await expect(row).toContainText("简短列出结论和依据");
      await page.goto("/c");
      await page.locator("main textarea").fill(looks("查看画像进度", { all: true }));
      await click("发送消息");
      await expect(page.getByText(/2\/2 个来源已完成/)).toBeVisible();
      await page.goto("/settings");
      await focus.fill("用户自己维护的关注方向");
      await click("保存设置");
      await expect(page.getByRole("status")).toContainText("已保存");
      await click("重新生成画像");
      const modelSwitch = page.getByRole("switch", {
        name: "使用真实模型提炼和复核",
      });
      if (await modelSwitch.isChecked()) await modelSwitch.click();
      await click("仅本地重算");
      await click("来源与更新记录");
      await expect(page.getByText(/复用 0 个/).first()).toBeVisible();
      await expect(page.getByText("已汇总", { exact: true })).toBeVisible();
      await expect(receipt).not.toHaveAttribute("href", initialThread);
      await expect(prefs).toHaveValue("简短列出结论和依据");
      await row.getByRole("button", { name: "遗忘此项" }).click();
      await expect(row).toHaveCount(0);
      await expect(prefs).toHaveValue("");
      await expect(focus).toHaveValue("用户自己维护的关注方向");
      await page.getByRole("button", { name: "撤销来源" }).first().click();
      await expect(page.getByRole("button", { name: "撤销来源" })).toHaveCount(
        1,
      );
      await settingsSection(page,"scope","使用范围");
      await expect(
        page.getByRole("switch", { name: "在本人网页共用档案" }),
      ).not.toBeChecked();
      await settingsSection(page,"profile","个人档案");
      // The first online node failed. Prefer the previously verified pair,
      // while still requiring an explicit per-run confirmation.
      const pair = [
        { Node: "primary", Harness: "codex" },
        { Node: "verifier", Harness: "cc" },
      ];
      await page.route("**/api/v1/nodes", (route) =>
        route.fulfill({
          json: {
            nodes: ["failed", "other", "verifier", "primary"].map((ID) => ({
              ID,
              Name: ID,
              Status: "online",
              Harnesses: ["codex", "cc"].map((Harness) => ({
                Harness,
                Status: "ready",
                Capabilities: { catalog: { default_model: "demo-" + ID } },
              })),
            })),
          },
        }),
      );
      await page.route("**/api/v1/settings/native-profile", async (route) => {
        const res = await route.fetch();
        const job = await res.json();
        await route.fulfill({
          json: {
            ...job,
            Status: "partial",
            LastVerified: pair,
            Reviewers: pair,
            Reviewed: false,
            Receipts: [
              {
                Node: "failed",
                Harness: "codex",
                Result: { Model: "", Problem: "测试模型未响应" },
              },
            ],
          },
        });
      });
      await page.reload();
      await expect(
        page.getByRole("alert").filter({ hasText: "测试模型未响应" }),
      ).toBeVisible();
      await click("重新生成画像");
      await expect(page.getByRole("combobox", { name: /Codex/ })).toHaveValue(
        "primary",
      );
      await expect(
        page.getByRole("combobox", { name: /Claude Code/ }),
      ).toHaveValue("verifier");
      await expect(
        page.getByRole("button", { name: "确认使用模型生成" }),
      ).toBeEnabled();
      await click("取消");
    },
  );
}
