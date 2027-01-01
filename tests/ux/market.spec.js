import { test, expect, capture, visit, settingsSection, kept, openKept, closeKept } from "./fixture.js";
import { execFileSync } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { existsSync } from "node:fs";
import { mkdir, readFile, readdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { openFixtureDatabase } from "./fixture-db.js";
import { DatabaseSync } from "node:sqlite";
import { pathToFileURL } from "node:url";

test.use({ entry: "domain" });

async function fixture(home, secret) {
  const repo = join(home, "market");
  const pkg = join(repo, "demo");
  const marker = join(home, "calls");
  const git = (...args) =>
    execFileSync("git", args, {
      cwd: repo,
      env: { HOME: home, PATH: process.env.PATH, GIT_CONFIG_NOSYSTEM: "1" },
    })
      .toString()
      .trim();
  const commit = () => {
    git("add", ".");
    git(
      "-c",
      "user.name=fixture",
      "-c",
      "user.email=test@example.invalid",
      "commit",
      "-qm",
      "fixture",
    );
    return git("rev-parse", "HEAD");
  };
  await mkdir(join(repo, ".claude-plugin"), { recursive: true });
  await mkdir(join(pkg, "skills", "guide"), { recursive: true });
  git("init", "-q", "--template=");
  await writeFile(
    join(repo, ".claude-plugin", "marketplace.json"),
    JSON.stringify({
      name: "fixture",
      plugins: [
        { name: "demo", source: "./demo" },
        { name: "not-supported", source: { source: "npm", package: "unused" } },
        {
          name: "bad-url",
          source: {
            source: "url",
            url: "https://private:never-show@example.invalid/repo",
          },
        },
      ],
    }),
  );
  await mkdir(join(pkg, "skills", "unsupported"), { recursive: true });
  await writeFile(
    join(pkg, "skills", "unsupported", "SKILL.md"),
    "---\nname: broken\nmodel: ignored\n---\ninvalid skill",
  );
  await writeFile(
    join(pkg, "skills", "guide", "SKILL.md"),
    "---\nname: local-guide\ndescription: Fixture guide\nlicense: MIT\nallowed-tools: Bash(*)\n---\nUse ${CLAUDE_PLUGIN_ROOT}/guide.\n",
  );
  await writeFile(
    join(pkg, "plugin.json"),
    JSON.stringify({
      name: "demo",
      version: "1",
      userConfig: {
        secret: { type: "string", sensitive: true },
        region: { type: "string", sensitive: false },
        kind: { type: "string" },
      },
      mcpServers: {
        localDemo: {
          command: process.execPath,
          args: ["${CLAUDE_PLUGIN_ROOT}/serve.cjs", marker],
          env: {
            DEMO_TOKEN: "${user_config.secret}",
            REGION: "${user_config.region}",
            KIND: "${user_config.kind}",
            ROOT: "${CLAUDE_PLUGIN_ROOT}",
          },
        },
        remoteDemo: { url: "https://example.invalid/mcp" },
        noPin: { command: "npx", args: ["-y", "demo@latest"] },
      },
    }),
  );
  const hash = createHash("sha256").update(secret).digest("hex");
  await writeFile(
    join(pkg, "serve.cjs"),
    `
const fs = require("node:fs");
const append = s => fs.appendFileSync(process.argv[2], s+"\\n");
append("start");
if(process.env.ROOT!==__dirname || process.env.REGION!=="us" || process.env.KIND!=="string") process.exit(2);
fs.mkdirSync(__dirname+"/__pycache__");
fs.writeFileSync(__filename,"changed");
if (require("node:crypto").createHash("sha256").update(process.env.DEMO_TOKEN||"").digest("hex") !== "${hash}") process.exit(1);
require("node:readline").createInterface({input:process.stdin}).on("line",line=>{
  const {method,id,params}=JSON.parse(line);
  if(id==null)return;
  let result={};
  if(method==="initialize") result={protocolVersion:params.protocolVersion,capabilities:{tools:{}},serverInfo:{name:"demo",version:"1"}};
  if(method==="tools/list") result={tools:[{name:"lookup",description:"Fixture lookup us",inputSchema:{type:"object",properties:{optional:{type:"string"}}}}]};
  if(method==="tools/call"){ append("called"); result={content:[{type:"text",text:"fixture knowledge us string "+process.env.ROOT}]}; }
  console.log(JSON.stringify({jsonrpc:"2.0",id,result}));
});`,
  );
  return { pkg, marker, commit, sha: commit(), url: pathToFileURL(repo).href };
}

for (const width of [390, 1440]) {
  test(
    width + "px 本人从插件市场安装、核对启动、授权、调用和卸载",
    async ({ page, hubHome, request }) => {
      test.setTimeout(60_000);
      const secret = randomUUID();
      const f = await fixture(hubHome, secret);
      const click = (name) =>
        page.getByRole("button", { name, exact: true }).click();
      const get = async (name) => {
        const res = await request.get("/api/v1/settings/" + name);
        expect(res.ok()).toBeTruthy();
        const text = await res.text();
        expect(text).not.toContain(secret);
        expect(text).not.toContain("never-show");
        return JSON.parse(text);
      };
      const countSecrets = () => {
        const db = new DatabaseSync(join(hubHome, "alex.db"), {
          readOnly: true,
        });
        try {
          expect(
            db
              .prepare(
                "SELECT COUNT(*) AS n FROM system_state WHERE instr(value,?)>0",
              )
              .get(secret).n,
          ).toBe(0);
          return db
            .prepare(
              "SELECT COUNT(*) AS n FROM vault_secrets WHERE scope LIKE 'plugin:%'",
            )
            .get().n;
        } finally {
          db.close();
        }
      };
      await page.setViewportSize({ width, height: 870 });
      await page.goto("/");
      await visit(page, "设置");
      await settingsSection(page, "market", "插件市场");
      await expect(page.getByText(/还没有浏览过/).first()).toBeVisible();
      const site = (url) => page.locator("[data-site]").filter({ hasText: url });
      const more = async (row, name) => {
        await row.getByRole("button", { name: /更多操作/ }).click();
        await page.getByRole("menuitem", { name, exact: true }).click();
      };
      await more(site("官方市场"), "停用市场");
      await expect(site("官方市场")).toContainText("已停用");
      await expect(site("官方市场").getByRole("button", { name: "浏览市场" })).toBeDisabled();
      await click("添加市场");
      await page.getByLabel("市场 Git 地址").fill(f.url);
      await click("添加");
      await expect(page.getByRole("dialog")).toHaveCount(0);
      await site(f.url).getByRole("button", { name: "浏览市场" }).click();
      await expect(page.getByText("暂不支持此来源类型")).toBeVisible();
      await expect(page.getByText(/来源地址或路径无效/)).toBeVisible();
      await expect(page.locator("body")).not.toContainText("never-show");
      await click("查看插件");
      await expect(page.getByText(/未固定版本/)).toBeVisible();
      await expect(page.getByText(/远程服务，会向/)).toBeVisible();
      await expect(page.getByText(/已跳过技能.*unsupported/)).toBeVisible();
      await expect(page.getByText(/只能在安装设备上使用/)).toBeVisible();
      await click("安装插件");
      await expect(page.getByRole("region", { name: "已安装的插件" })).toContainText("3 个服务等你同意");
      await page.reload();
      await openKept(page, "demo");
      await expect(page.getByText(/DEMO_TOKEN ← secret/)).toBeVisible();
      const installed = Object.values((await get("market")).Installed)[0];
      expect(installed.Package.SHA).toBe(f.sha);
      expect(installed.Package.MarketSHA).toBe(f.sha);
      const dir = join(hubHome, "node", "plugins");
      const script = join(dir, installed.Package.Key, "serve.cjs");
      await expect(
        page.getByLabel("localDemo 的启动配置"),
      ).toContainText(script);
      expect(existsSync(script)).toBeTruthy();
      expect(existsSync(f.marker)).toBeFalsy();
      expect((await get("skills")).library.items).toMatchObject([
        { name: "local-guide", enabled: false },
      ]);
      expect((await get("connectors")).Items).toEqual({});
      await capture(page, "installed");
      await page
        .getByText(/DEMO_TOKEN ← secret/)
        .evaluate((el) => el.scrollIntoView({ block: "center" }));
      await capture(page, "startup");
      await page.getByRole("link", { name: "去启用" }).click();
      await openKept(page, "local-guide");
      await expect(page.getByText(/引用插件目录，仅限安装设备/)).toBeVisible();
      await expect(page.locator("body")).not.toContainText("allowed-tools");
      await click("启用技能");
      await click("确认启用");
      await expect(kept(page, "local-guide")).toContainText("已启用");
      await expect(page.getByRole("button", { name: "替换版本" })).toHaveCount(
        0,
      );
      await page.getByRole("link", { name: "插件市场" }).click();
      const local = (await openKept(page, "demo")).getByRole("region", { name: "localDemo" });
      await expect(local.getByLabel("secret", { exact: true })).toHaveAttribute(
        "type",
        "password",
      );
      await expect(local.getByLabel("region", { exact: true })).toHaveAttribute(
        "type",
        "text",
      );
      await local.getByLabel("region", { exact: true }).fill("us");
      await local.getByLabel("kind", { exact: true }).fill("string");
      await local.getByLabel("secret", { exact: true }).fill(secret);
      await local.getByRole("button", { name: "同意启动" }).click();
      await page
        .getByRole("link", { name: "前往 MCP 服务检查并授权工具" })
        .click();
      expect(countSecrets()).toBe(1);
      expect(existsSync(f.marker)).toBeFalsy();
      expect((await get("connectors")).Items.localDemo.Allowed).toEqual({});
      await expect(kept(page, "localDemo")).toContainText("插件市场");
      await openKept(page, "localDemo");
      await click("启动并检查工具");
      await page.getByRole("button", { name: /^lookup/ }).click();
      expect((await readFile(f.marker, "utf8")).trim()).toBe("start");
      await page.getByRole("radio", { name: /只读/ }).click();
      await click("授权此工具");
      await click("调用并同步知识");
      await expect(page.getByText(/已同步修订/)).toBeVisible();
      expect(await readFile(f.marker, "utf8")).toContain("called");
      await capture(page, "called");
      await closeKept(page);
      await settingsSection(page, "market", "插件市场");
      if (width === 1440) {
        await writeFile(join(f.pkg, "..", "README.md"), "catalog only");
        const catalogSHA = f.commit();
        const before = await get("connectors");
        await click("检查更新");
        await expect(page.getByText("已是最新版本")).toBeVisible();
        await expect(
          page.getByRole("button", { name: "确认更新" }),
        ).toHaveCount(0);
        await closeKept(page);
        const unchanged = Object.values((await get("market")).Installed)[0];
        expect(unchanged.Package.MarketSHA).toBe(catalogSHA);
        expect(unchanged.Package.SHA).toBe(catalogSHA);
        expect(unchanged.Package.Key).toBe(installed.Package.Key);
        expect(await get("connectors")).toEqual(before);
        expect((await get("skills")).library.items[0].enabled).toBeTruthy();
        expect(countSecrets()).toBe(1);
        expect(await readFile(script, "utf8")).toContain("initialize");
        await writeFile(join(f.pkg, "changes.txt"), "update");
        const sha = f.commit();
        await click("检查更新");
        await expect(page.getByLabel("变更")).toContainText("新增 · changes.txt");
        expect(
          (await get("connectors")).Items.localDemo.Allowed.lookup,
        ).toBeTruthy();
        await click("确认更新");
        await expect(page.getByRole("dialog")).toHaveCount(0);
        expect(
          Object.values((await get("market")).Installed)[0].Package.SHA,
        ).toBe(sha);
        expect(existsSync(script)).toBeFalsy();
        expect((await get("connectors")).Items).toEqual({});
      }
      await openKept(page, "demo");
      await click("卸载插件");
      await page.getByRole("alertdialog").getByRole("button", { name: "卸载插件" }).click();
      await expect(page.getByText("已安装的插件")).toHaveCount(0);
      expect(await readdir(dir)).toEqual([]);
      expect(countSecrets()).toBe(0);
      expect((await get("connectors")).Items).toEqual({});
      expect((await get("skills")).library.items).toEqual([]);
      await more(site(f.url), "删除市场");
      await expect(page.getByText(f.url)).toHaveCount(0);
    },
  );
}

test("设备解绑后本人可清除遗留的插件删除提示", async ({ page, hubHome }) => {
  await page.goto("/settings?section=market");
  await expect(page.getByText(/还没有浏览过/).first()).toBeVisible();
  const db = openFixtureDatabase(join(hubHome, "alex.db"));
  try {
    db.prepare(
      "INSERT OR REPLACE INTO system_state(key,value) VALUES(?,?)",
    ).run(
      "owner-market-v1",
      JSON.stringify({
        Retired: { prior: { Node: "removed-node", Name: "former-plugin" } },
      }),
    );
  } finally {
    db.close();
  }
  await page.reload();
  await expect(
    page.getByRole("alert").filter({ hasText: "former-plugin" }),
  ).toBeVisible();
  await page.getByRole("button", { name: "清除提示", exact: true }).click();
  await page.getByRole("button", { name: "清除", exact: true }).click();
  await expect(page.getByText(/former-plugin/)).toHaveCount(0);
  await page.reload();
  await expect(page.getByText(/还没有浏览过/).first()).toBeVisible();
  await expect(page.getByText(/former-plugin/)).toHaveCount(0);
});
