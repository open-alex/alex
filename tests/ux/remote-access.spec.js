import { test, expect, capture } from "./fixture.js";
import { createHash, randomUUID } from "node:crypto";

// The fixture is loopback-only. Simulate the peer boundary here and keep the
// real chat, attachment and approval handlers. The Go suite exercises the
// server gate on actual loopback and non-loopback TCP listeners.
async function remote(page) {
  const secret = randomUUID();
  const state = { writes: [], revoked: false, secret };
  await page.route("**/api/v1/**", async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const headers = req.headers();
    const actor = headers["x-alex-principal"];
    const valid =
      !state.revoked &&
      actor === "operator" &&
      headers.authorization === "Bearer " + secret;
    if (url.pathname === "/api/v1/web/access") {
      if (!actor)
        return route.fulfill({ json: { remote: true, can_write: false } });
      if (actor === "observer")
        return route.fulfill({
          json: {
            remote: true,
            can_write: false,
            id: "observer",
            role: "viewer",
          },
        });
      if (!valid) return route.fulfill({ status: 401, body: "invalid" });
      return route.fulfill({
        json: {
          remote: true,
          can_write: true,
          id: actor,
          role: "collaborator",
        },
      });
    }
    if (req.method() !== "GET") {
      if (!valid)
        return route.fulfill({
          status: 403,
          headers: { "X-Alex-Access": "login-required" },
        });
      state.writes.push(url.pathname);
    }
    return route.continue();
  });
  return state;
}
const button = (root, name) => root.getByRole("button", { name, exact: true });
async function login(dialog, id, token) {
  await dialog.getByLabel("身份 ID", { exact: true }).fill(id);
  const secret = dialog.getByLabel("访问令牌", { exact: true });
  await expect(secret).toHaveAttribute("type", "password");
  await secret.fill(token);
  await button(dialog, "登录").click();
}
for (const mobile of [false, true]) {
  test(
    (mobile ? "手机" : "桌面") +
      "远端只读登录，保留文字，不重放操作，刷新后清除",
    async ({ page }) => {
      if (mobile) await page.setViewportSize({ width: 390, height: 844 });
      const state = await remote(page);
      await page.goto("/c");
      await expect(page.locator("[data-remote-access]")).toContainText(
        "远端只读",
      );
      const text = page.locator(".composer-editor [role=textbox]:visible");
      await text.fill("保留这条草稿");
      await button(page, "发送消息").click();
      const dialog = page.getByRole("dialog", { name: "登录当前实例" });
      await expect(dialog).toBeVisible();
      await expect(dialog).toContainText("登录后请重新操作");
      await capture(page, "readonly-login");
      await login(dialog, "operator", "wrong");
      await expect(dialog.getByRole("alert")).toContainText("身份或令牌无效");
      await login(dialog, "observer", state.secret);
      await expect(dialog.getByRole("alert")).toContainText("只有查看权限");
      await login(dialog, "operator", state.secret);
      await expect(dialog).toBeHidden();
      await expect(text).toHaveValue("保留这条草稿");
      expect(state.writes).toEqual([]);
      await expect(page.locator("[data-remote-access]")).toContainText(
        "operator",
      );
      expect(
        await page.evaluate(
          (s) =>
            [
              location.href,
              document.cookie,
              JSON.stringify(localStorage),
              JSON.stringify(sessionStorage),
            ].some((v) => v.includes(s)),
          state.secret,
        ),
      ).toBe(false);
      await button(page, "发送消息").click();
      await expect(page.getByText(/ack: 保留这条草稿/)).toBeVisible();
      expect(state.writes).toEqual(["/api/v1/chat/send"]);
      await page.reload();
      await expect(page.locator("[data-remote-access]")).toContainText(
        "远端只读",
      );
      await expect(page.getByText(/ack: 保留这条草稿/)).toBeVisible();
      expect(state.writes).toHaveLength(1);
    },
  );
}
test("远端登录可上传附件和处理审批，令牌撤销时保留输入并回到只读", async ({
  page,
  request,
}) => {
  const state = await remote(page);
  // Approving goes by who began the conversation, so the Hub has to know this one.
  const known = await request.post("/api/v1/principals", {
    data: { id: "operator", role: "collaborator", token_hash: createHash("sha256").update(state.secret).digest("hex") },
  });
  expect(known.ok(), await known.text()).toBe(true);
  await page.goto("/c");
  const dialog = page.getByRole("dialog", { name: "登录当前实例" });
  await button(page, "登录").click();
  await login(dialog, "operator", state.secret);
  await expect(dialog).toBeHidden();
  await page
    .locator("input[type=file]")
    .setInputFiles({
      name: "report.txt",
      mimeType: "text/plain",
      buffer: Buffer.from("test"),
    });
  const input = page.locator(".composer-editor [role=textbox]:visible");
  await input.fill("演练审批 [FAKE:APPROVAL]");
  await button(page, "发送消息").click();
  await button(page.locator("[data-approval-card]"), "批准").click();
  await expect(page.getByText(/ack: 演练审批/)).toBeVisible();
  expect(state.writes[0]).toBe("/api/v1/assets");
  expect(state.writes.at(-1)).toMatch(/\/approvals\/.+\/resolve$/);
  state.revoked = true;
  await input.fill("令牌过期时的草稿");
  await button(page, "发送消息").click();
  await expect(dialog.getByRole("alert")).toContainText("登录已失效");
  await button(dialog, "取消").click();
  await expect(dialog).toBeHidden();
  await expect(input).toHaveValue("令牌过期时的草稿");
  await expect(page.locator("[data-remote-access]")).toContainText("远端只读");
  state.revoked = false;
  await button(page, "登录").click();
  await login(dialog, "operator", state.secret);
  await button(page, "退出登录").click();
  await expect(page.locator("[data-remote-access]")).toContainText("远端只读");
  await expect(input).toHaveValue("令牌过期时的草稿");
});
test("本机继续直接使用，不显示远端登录", async ({ page }) => {
  const ok = page.waitForResponse("**/api/v1/web/access");
  await page.goto("/c");
  expect(await (await ok).json()).toEqual({ remote: false });
  await expect(page.locator("[data-remote-access]")).toHaveCount(0);
});
