import {settingsSection} from "./fixture.js";
import { test, expect } from "@playwright/test";
import { execFileSync, spawn } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { once } from "node:events";
import { chmod, mkdtemp, readFile, rm } from "node:fs/promises";
import http from "node:http";
import https from "node:https";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";

// Use a real HTTPS hop. A direct loopback request would bypass the production
// browser identity gate, even with a synthetic cookie.
test.use({ ignoreHTTPSErrors: true, trace: "off", video: "off" });
for (const width of [390, 1440]) {
  test(
    width + "px HTTPS 本人从知识库直达登录，恢复原页并管理本人资料",
    async ({ page }, info) => {
      const binary = resolve(process.env.UX_BIN || "./bin/alex");
      const home = await mkdtemp(join(tmpdir(), "alex-private-web-"));
      const opts = {
        cwd: home,
        env: {
          HOME: home,
          ALEX_HOME: home,
          TMPDIR: tmpdir(),
          PATH: process.env.PATH,
        },
      };
      let hub,
        proxy,
        base,
        log = "";
      try {
        execFileSync(binary, ["hub", "init"], opts);
        const token = randomUUID();
        const file = join(home, "owner-access.db");
        const db = new DatabaseSync(file);
        try {
          await chmod(file, 0o600);
          db.exec(
            "CREATE TABLE owner_tokens(id TEXT PRIMARY KEY,hash TEXT UNIQUE NOT NULL,expires_at INTEGER NOT NULL);CREATE TABLE owner_sessions(hash TEXT PRIMARY KEY,token_id TEXT NOT NULL REFERENCES owner_tokens(id),expires_at INTEGER NOT NULL)",
          );
          db.prepare("INSERT INTO owner_tokens VALUES('fixture',?,0)").run(
            createHash("sha256").update(token).digest("hex"),
          );
        } finally {
          db.close();
        }
        execFileSync(
          "openssl",
          [
            "req",
            "-new",
            "-x509",
            "-newkey",
            "rsa:2048",
            "-nodes",
            "-subj",
            "/CN=localhost",
            "-days",
            "1",
            "-keyout",
            "test.key",
            "-out",
            "test.crt",
          ],
          { ...opts, stdio: "ignore" },
        );
        proxy = https.createServer(
          {
            key: await readFile(join(home, "test.key")),
            cert: await readFile(join(home, "test.crt")),
          },
          (req, res) => {
            const forward = http.request(
              base + req.url,
              {
                method: req.method,
                headers: {
                  ...req.headers,
                  "x-forwarded-proto": "https",
                  "x-forwarded-for": "192.0.2.5",
                },
              },
              (reply) => {
                res.writeHead(reply.statusCode, reply.headers);
                reply.pipe(res);
              },
            );
            forward.on("error", () => {
              if (!res.headersSent) res.writeHead(502);
              res.end();
            });
            res.on("close", () => forward.destroy());
            req.pipe(forward);
          },
        );
        proxy.listen(0, "127.0.0.1");
        await once(proxy, "listening");
        const origin = "https://127.0.0.1:" + proxy.address().port;
        hub = spawn(
          binary,
          [
            "hub",
            "serve",
            "--addr",
            "127.0.0.1:0",
            "--owner-origin",
            origin,
            "--trusted-proxy",
            "127.0.0.1/32",
            "--local-harnesses",
            "fake",
          ],
          { ...opts, stdio: ["ignore", "ignore", "pipe"] },
        );
        hub.stderr.on("data", (b) => (log += b.toString()));
        await expect
          .poll(
            () =>
              log.match(/hub listening on (http:\/\/127\.0\.0\.1:\d+)/)?.[1],
          )
          .toBeTruthy();
        base = log.match(/hub listening on (http:\/\/127\.0\.0\.1:\d+)/)[1];
        await page.setViewportSize({ width, height: 844 });
        const click = (name) =>
          page.getByRole("button", { name, exact: true }).click();
        const endpoint = origin + "/api/v1/settings/knowledge";
        await page.goto(origin + "/knowledge");
        expect((await page.request.get(endpoint)).status()).toBe(401);
        await page.getByLabel("访问令牌").fill(token);
        await click("登录");
        await expect(page).toHaveURL(origin + "/knowledge");
        await expect(
          page.getByText("已登录 · 本人", { exact: true }),
        ).toBeVisible();
        await click("新建页面");
        await page.getByRole("textbox", { name: "标题" }).fill("示例知识");
        await page
          .getByRole("textbox", { name: "知识内容" })
          .fill("周一验证公网访问");
        await click("保存记忆");
        if(width===390)await click("目录");
        await expect(
          page.getByRole("button", { name: /示例知识/ }),
        ).toBeVisible();
        await page.reload();
        if(width===390)await click("目录");
        await page.getByRole("button", { name: /示例知识/ }).click();
        await expect(
          page.getByText("周一验证公网访问", { exact: true }),
        ).toBeVisible();
        await expect(page.getByText("维护记录", { exact: true })).toBeVisible();
        await page.screenshot({
          path: info.outputPath("private-knowledge.png"),
        });
        expect(
          (
            await page.request.post(endpoint, {
              data: { action: "forget", id: "unknown" },
            })
          ).status(),
        ).toBe(403);
        await page.goto(origin + "/settings");
        await page.getByLabel("我的称呼").fill("测试本人");
        await settingsSection(page,"scope","使用范围");
        await page.getByText("在本人网页共用档案", { exact: true }).click();
        await click("保存设置");
        await expect(page.getByRole("status")).toContainText("已保存");
        await settingsSection(page,"instructions","全局指令");
        await expect(
          page.getByRole("textbox", { name: "Markdown 指令" }),
        ).toBeVisible();
        await settingsSection(page,"skills","技能");
        await expect(
          page.getByRole("button", { name: "导入技能", exact: true }),
        ).toBeEnabled();
        await page.goto(origin + "/c");
        await page.locator("main textarea").fill("我是谁？");
        await click("发送消息");
        await expect(
          page.getByText(/根据你确认的个人档案，你希望我称呼你为「测试本人」/),
        ).toBeVisible();
        // The card in Feishu links to one conversation, not to a list page.
        const chat = page.url();
        expect(chat).toMatch(/\/c\/thr_\w+$/);
        await page.locator("main textarea").fill("写到一半的话");
        await page.context().clearCookies();
        await page.goto(chat);
        await page.getByLabel("访问令牌").fill("mistyped");
        await click("登录");
        await expect(page.getByText("令牌无效或已经过期，请核对后重试。")).toBeVisible();
        await page.getByLabel("访问令牌").fill(token);
        await click("登录");
        await expect(page).toHaveURL(chat);
        await expect(
          page.getByText(/根据你确认的个人档案，你希望我称呼你为「测试本人」/),
        ).toBeVisible();
        await expect(page.locator("main textarea")).toHaveValue("写到一半的话");
        await click("退出登录");
        await expect(page.getByLabel("访问令牌")).toBeVisible();
        await page.goto(chat);
        await page.getByLabel("访问令牌").fill(token);
        await click("登录");
        await expect(page).toHaveURL(chat);
        await expect(page.locator("main textarea")).toBeEnabled();
        await expect(page.locator("main textarea")).toHaveValue("");
        await page.context().clearCookies();
        expect((await page.request.get(endpoint)).status()).toBe(401);
        await page.goto(origin + "/repositories");
        expect((await page.request.get(origin + "/api/v1/projects/map")).status()).toBe(401);
        await page.getByLabel("访问令牌").fill(token);
        await click("登录");
        await expect(page).toHaveURL(origin + "/repositories");
        await expect(page.getByLabel("搜索仓库")).toBeVisible();
        await expect(page.getByRole("button", {name:"扫描设备",exact:true})).toBeEnabled();
      } finally {
        await page.goto("about:blank");
        if (hub && hub.exitCode === null && hub.signalCode === null) {
          const exit = once(hub, "exit");
          hub.kill("SIGTERM");
          const timer = setTimeout(() => hub.kill("SIGKILL"), 6000);
          try {
            await exit;
          } finally {
            clearTimeout(timer);
          }
        }
        if (proxy) {
          proxy.closeAllConnections();
          proxy.close();
        }
        await rm(home, { recursive: true, force: true });
      }
    },
  );
}
