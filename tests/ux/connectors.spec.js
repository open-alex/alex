import { once } from "node:events";
import { writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { join } from "node:path";
import { test, expect, capture, visit, settingsSection, kept, openKept, closeKept } from "./fixture.js";
test.use({ entry: "domain" });

async function checkReview(page, home, click) {
  const service = createServer(async (req, res) => {
    if (req.method !== "POST") return res.writeHead(405).end();
    let raw = "";
    for await (const chunk of req) raw += chunk;
    const { id, method, params } = JSON.parse(raw);
    if (id == null) return res.writeHead(202).end();
    const result = method === "initialize"
      ? { protocolVersion: params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: "express", version: "1" } }
      : { tools: [{ name: "track", description: "查询包裹物流", annotations: { readOnlyHint: true },
          inputSchema: { type: "object", properties: { number: { type: "string", description: "快递单号" } } } }] };
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify({ jsonrpc: "2.0", id, result }));
  });
  service.listen(0, "127.0.0.1");
  await once(service, "listening");
  try {
    const url = "http://127.0.0.1:" + service.address().port;
    await writeFile(join(home, "connectors.json"), JSON.stringify({ express: { url } }));
    await click("导入 MCP");
    await page.getByLabel("MCP 服务名").fill("express");
    await page.getByLabel("MCP 服务地址").fill(url);
    await click("保存连接草稿");
    await openKept(page, "express");
    await click("连接并检查工具");
    const tool = page.getByRole("button", { name: /^track/ });
    await tool.click();
    await expect(page.getByText("查询包裹物流")).toBeVisible();
    await expect(page.getByLabel("track 的参数")).toContainText("快递单号");
    const mode = (name) => page.getByRole("radiogroup", { name: "调用权限" }).getByRole("radio", { name });
    await expect(mode(/会改东西/)).toBeChecked();
    await capture(page, "review-tool");
    await click("授权此工具");
    await expect(tool).toContainText("会改东西");
    await click("撤权并清除知识");
    await mode(/只读/).click();
    await click("授权此工具");
    await expect(tool).toContainText("已授权 · 只读");
    await page.reload();
    await expect(kept(page, "express")).toContainText("1 项授权");
    await openKept(page, "express");
    await expect(tool).toContainText("已授权 · 只读");
    await tool.click();
    await expect(page.getByRole("button", { name: "调用并同步知识" })).toBeVisible();
  } finally {
    service.closeAllConnections();
    service.close();
  }
}

for (const width of [390, 1440]) {
  test(width + "px 本人从设置导入 MCP，未授权时不执行", async ({ page, hubHome }) => {
    await page.setViewportSize({ width, height: 870 });
    await page.goto("/");
    await visit(page, "设置");
    await settingsSection(page,"mcp","MCP 服务");
    const click = (name) =>
      page.getByRole("button", { name, exact: true }).click();
    await click("导入 MCP");
    await page.getByRole("radio", { name: "粘贴 JSON 或 TOML" }).click();
    await page
      .getByLabel("MCP 配置")
      .fill(
        width === 390
          ? '[mcp_servers.example]\nurl="https://example.invalid/mcp"'
          : '{"mcpServers":{"example":{"url":"https://example.invalid/mcp"}}}',
      );
    await click("保存连接草稿");
    const row = kept(page, "example");
    await expect(row).toContainText("http · 0 项授权");
    await expect(row).toBeVisible();
    await page.reload();
    await openKept(page, "example");
    await click("连接并检查工具");
    await expect(page.getByText(/尚未配置 connectors.json/)).toBeVisible();
    await capture(page, "connection-refused");
    await click("移除连接");
    await page.getByRole("alertdialog").getByRole("button", { name: "移除连接" }).click();
    await expect(row).toHaveCount(0);
    await checkReview(page, hubHome, click);

    // A refused call is a normal step too. Its argument preview survives a reload.
    await page.goto("/c");
    const call = { Service: "express", Tool: "track", Digest: "stale", RequestID: "once", Arguments: { number: "AX2207" } };
    await page.locator("main .composer-editor [role=textbox]:visible").fill(`查快递 [FAKE:TOOL:alex_extension_call:${JSON.stringify(call)}]`);
    await click("发送消息");
    const process = page.locator("[data-trace-disclosure]");
    await expect(process).toContainText("不允许");
    await page.reload();
    const head = process.locator("[data-f=proc]");
    await expect(head).toHaveAttribute("aria-expanded", "false");
    await head.click();
    const step = process.locator("[data-trace-tool]").filter({ hasText: "express/track" });
    await expect(step).toContainText("不允许");
    await step.click();
    await expect(process.locator("pre.tool-in")).toHaveText(JSON.stringify(call.Arguments));
    await capture(page, "external-call");
  });
}
