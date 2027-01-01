import { deviceMenu, inspectDevice } from "./node-list.js";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdir, mkdtemp, realpath, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { test, expect, capture } from "./fixture.js";
import { runBy } from "./home.js";

// Avoid recording the one-time credential screen or the exchange payload.
test.use({ video: "off", trace: "off", screenshot: "off" });

test("从页面配对第二个设备，指定设备执行，断开后显示离线", async ({
  page,
  request,
  baseURL,
}) => {
  await page.goto("/nodes");
  await page.getByRole("button", { name: "配对设备" }).click();
  await page.getByLabel("设备名称").fill("Quality Runner");
  const tokenResponse = page.waitForResponse("**/nodes/pair/tokens");
  await page.getByRole("button", { name: "生成配对命令" }).click();
  const { pairing_token } = await (await tokenResponse).json();
  expect(Boolean(pairing_token)).toBe(true);
  const dir = await mkdtemp(join(tmpdir(), "alex-second-node-"));
  await mkdir(join(dir, "nodes", "quality-runner"), { recursive: true });
  await mkdir(join(dir, "Remote application"));
  await writeFile(
    join(dir, "nodes", "quality-runner", "project-roots.json"),
    JSON.stringify([dir]),
  );
  const node = spawn(
    resolve(process.env.UX_BIN || "./bin/alex"),
    [
      "node",
      "up",
      "--hub-url",
      baseURL,
      "--node-id",
      "quality-runner",
      "--name",
      "Quality Runner",
      "--harnesses",
      "fake",
    ],
    {
      cwd: dir,
      env: {
        PATH: process.env.PATH,
        HOME: dir,
        TMPDIR: tmpdir(),
        ALEX_HOME: dir,
        ALEX_PAIR_TOKEN: pairing_token,
      },
      stdio: "ignore",
    },
  );
  const exited = once(node, "exit");
  try {
    await expect(page.getByText("Quality Runner 已连接上线")).toBeVisible();
    await capture(page, "paired");
    await page.getByRole("button", { name: "完成", exact: true }).click();
    await page.goto("/c");
    await runBy(page, { on: "Quality Runner" });
    await page.locator("main textarea").fill("指定设备运行");
    await page.getByRole("button", { name: "发送消息" }).click();
    await expect(page.getByText(/ack: 指定设备运行/)).toBeVisible();
    const id = page.url().split("/").pop();
    const result = await (await request.get("/api/v1/threads/" + id)).json();
    expect(result.session.NodeID).toBe("quality-runner");
    await capture(page, "dispatch");
    await page.goto("/settings?section=hooks");
    const click = (name) =>
      page.getByRole("button", { name, exact: true }).click();
    await click("导入扩展");
    await page.getByLabel("扩展名", { exact: true }).fill("remote-process");
    await page
      .getByRole("combobox", { name: "安装位置" })
      .selectOption({ label: "Quality Runner" });
    await click("保存扩展草稿");
    await page
      .locator("[data-installed] summary")
      .filter({
        hasText: "remote-process · v1",
        has: page.getByText("待验证", { exact: true }),
      })
      .locator("strong")
      .click();
    await click("安装并试运行");
    await expect(page.getByText("进程返回 · ALEX_PING")).toBeVisible();
    await expect
      .poll(
        async () =>
          await realpath(join(dir, "nodes", "quality-runner", "plugins")),
      )
      .toContain("quality-runner");

    await page.goto("/projects");
    await page.getByRole("button", { name: "新建项目" }).click();
    await page.getByLabel("项目名称").fill("远端路径验收");
    await page.getByRole("radio", { name: "用已有的" }).click();
    await page.getByRole("button", { name: "到设备上找目录" }).click();
    const device = page.getByLabel("设备", { exact: true });
    await device.selectOption({ label: "Quality Runner" });
    const remote = page.getByRole("button", { name: "Remote application" });
    await remote.click();
    const path = await realpath(join(dir, "Remote application"));
    await expect(page.locator("[data-current-path]")).toHaveText(path);
    await device.selectOption({ label: "local" });
    await expect(page.locator("[data-current-path]")).not.toHaveText(path);
    await expect(remote).toHaveCount(0);
    await device.selectOption({ label: "Quality Runner" });
    await remote.click();
    await expect(page.locator("[data-current-path]")).toHaveText(path);
    await page.getByRole("button", { name: "用这个目录" }).click();
    await page.getByRole("button", { name: "创建项目" }).click();
    await expect(page.locator("main code").getByText(path, { exact: true })).toBeVisible();
  } finally {
    node.kill("SIGTERM");
    const timeout = setTimeout(() => node.kill("SIGKILL"), 5000);
    try {
      await exited;
    } finally {
      clearTimeout(timeout);
      await rm(dir, { recursive: true, force: true });
    }
  }
  await page.reload();
  await page.getByRole("button", { name: "编辑项目" }).click();
  await page.getByLabel("项目说明").fill("设备离线也能编辑");
  await page.getByRole("button", { name: "保存项目" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await page.reload();
  await expect(page.locator("main").getByText("设备离线也能编辑")).toBeVisible();
  await page.getByRole("button", { name: "调整", exact: true }).click();
  await page.getByRole("button", { name: "到设备上找目录" }).click();
  await page.getByLabel("设备", { exact: true }).selectOption({ label: "Quality Runner（离线）" });
  await expect(page.getByRole("alert")).toContainText("设备离线");
  await page.getByRole("button", { name: "取消" }).click();
  await page.goto("/nodes");
  await page.getByRole("radio", { name: "离线", exact: true }).click();
  await expect(page.locator("[data-node-row]")).toHaveCount(1);
  await inspectDevice(page, "Quality Runner");
  await deviceMenu(page, "Quality Runner", "移除设备");
  await expect(page.getByRole("alertdialog")).toContainText("移除「Quality Runner」？");
});
