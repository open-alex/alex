import { test as fixture, expect, capture } from "./fixture.js";
import { seedGo } from "./go-seed.js";
import { small } from "./small.js";
import { execFileSync } from "node:child_process";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { folders } from "./home.js";
import { openNow } from "./sidebar.js";
import { inProjects, part } from "./project.js";

const linux = process.platform === "linux";

// A real device with a real checkout and the owner's own check. Only claude is a
// stand-in: it writes the files that the test put down for the next turn.
const claude = `#!${process.execPath}
if(!process.argv.includes("-p")) {console.log("qa");process.exit(0);}
const fs=require("node:fs");${small()}
for(const [name,text] of Object.entries(JSON.parse(fs.readFileSync(__dirname+"/next.json","utf8")))) fs.writeFileSync(name,text);
console.log(JSON.stringify({type:"system",subtype:"init",session_id:"native-qa"}));
console.log(JSON.stringify({type:"result",result:"改好了",usage:{input_tokens:8,output_tokens:6}}));`;

const test = fixture.extend({
  initialPermission: "auto",
  claude,
  verification: ["command", { option: true }],
  repo: async ({ hubHome, verification }, use) => {
    const work = join(hubHome, "work"), path = join(work, "shop"), scratch = join(hubHome, "scratch"), device = join(hubHome, "nodes", "local");
    await Promise.all([path, scratch, device].map((dir) => mkdir(dir, { recursive: true })));
    const git = (...args) => execFileSync("git", ["-c", "core.hooksPath=/dev/null", "-c", "user.name=QA", "-c", "user.email=qa@local", "-C", path, ...args], { encoding: "utf8" }).trim();
    git("init", "-q", "-b", "main");
    await writeFile(join(path, "price.txt"), "0\n");
    await writeFile(join(path, "check.sh"), 'p=$(cat price.txt)\n[ "$p" = 42 ] || { echo "价格应为 42，现在是 $p"; exit 1; }\n');
    if (linux && verification === "command") {
      // The device puts TMPDIR in scratch for both kinds of project checks.
      // A shell must never start here. The built-in Go check must actually run.
      await seedGo(scratch);
      await writeFile(join(path, "go.mod"), "module shop\n\ngo 1.23\n");
      await writeFile(join(path, "price_test.go"), `package shop

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrice(t *testing.T) {
	p, err := os.ReadFile("price.txt")
	if err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(os.TempDir(), "checked-price"), p, 0600); err != nil { t.Fatal(err) }
	if string(p) != "42\\n" { t.Fatalf("价格应为 42，现在是 %s", p) }
}
`);
    }
    git("add", ".");
    git("commit", "-qm", "initial");
    await writeFile(join(device, "workspace-grant.json"), JSON.stringify({ work_root: work, scratch_root: scratch, checkout: path, verification, target_branch: "main" }));
    await use({ git, path, scratch, next: (files) => writeFile(join(hubHome, "next.json"), JSON.stringify(files)) });
  },
  // The device reads what it may do when it starts, so the checkout comes first.
  site: async ({ repo, site }, use) => {
    void repo;
    await use(site);
  },
});

async function project(page, folder) {
  await page.goto("/c");
  const id = await page.evaluate(async (path) => {
    const call = async (method, at, body) => (await fetch("/api/v1/" + at, { method, body: body && JSON.stringify(body), headers: { "Content-Type": "application/json", "X-Alex-Web": "1" } })).json();
    const node_id = (await call("GET", "nodes")).nodes[0].ID;
    await call("PUT", "tiers/workhorse", { candidates: [{ harness: "cc" }], is_default: true });
    return (await call("POST", "projects", { name: "小店", folders: [{ node_id, path }] })).id;
  }, folder);
  await page.goto("/projects/" + id + "?tab=set");
  return id;
}

const command = (page) => page.getByLabel("检查命令");
const say = async (page, text) => {
  await page.locator(".composer-editor [role=textbox]:visible").fill(text);
  await page.getByRole("button", { name: "发送消息" }).click();
};

test.describe("从域名", () => {
  test.use({ entry: "domain" });

  test("项目页填检查命令，刷新和重启后还在；写错了改对再查，没通过说出原因，通过后提交", async ({ page, repo, site }) => {
    test.setTimeout(240_000);
    const at = "/projects/" + (await project(page, repo.path)) + "?tab=set", before = repo.git("rev-parse", "HEAD");
    const initial = linux ? 'echo started > "$TMPDIR/shell-ran" && sh check.sh' : "sh chek.sh";
    const corrected = linux ? "go-test" : "sh check.sh";
    await expect(page.getByText("没有打开", { exact: true })).toBeVisible();
    await command(page).fill(initial);
    await page.getByRole("radio", { name: "提交到 main" }).click();
    await expect(page.getByText("只提交，不推送。")).toBeVisible();
    await page.getByRole("button", { name: "打开自动检查" }).click();
    const on = page.getByText(`跑「${initial}」，通过后提交到 main。`);
    await expect(on).toBeVisible();
    await page.reload();
    await expect(on).toBeVisible();
    await site.restart();
    await page.reload();
    await expect(on).toBeVisible();
    await expect(command(page)).toHaveValue(initial);
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 844 });
      // 过了手机那条线，清单和详情换一种摆法，要等换好。
      await expect(async () => command(page).scrollIntoViewIfNeeded({ timeout: 1000 })).toPass();
      await capture(page, "check-" + width);
    }
    await page.setViewportSize({ width: 1440, height: 900 });

    await page.goto("/c");
    await openNow(page);
    await folders(page);
    const dir = page.getByLabel("自定义 Workdir 路径");
    await dir.fill(repo.path);
    await dir.press("Enter");
    await repo.next({ "price.txt": "41\n" });
    await say(page, "把价格改成 42");
    if (linux) {
      await expect(page.getByText("自己填的检查命令现在只能在 Mac 上跑，这台设备没法限制它能改哪些文件").first()).toBeVisible({ timeout: 60_000 });
      await expect(readFile(join(repo.scratch, "shell-ran"))).rejects.toMatchObject({ code: "ENOENT" });
      expect(repo.git("rev-parse", "HEAD")).toBe(before);
      expect(repo.git("show", "HEAD:price.txt")).toBe("0");
      expect(await readFile(join(repo.path, "price.txt"), "utf8")).toBe("41\n");
      await capture(page, "command-refused");
    } else {
      await expect(page.getByText(/检查命令没能跑起来.*chek\.sh/).first()).toBeVisible({ timeout: 60_000 });
    }
    const talk = page.url();

    await page.goto(at);
    await command(page).fill(corrected);
    await page.getByRole("button", { name: "保存检查" }).click();
    await expect(page.getByText(`跑「${corrected}」，通过后提交到 main。`)).toBeVisible();
    await page.goto(talk);
    await say(page, "重新检查");
    const reason = linux ? /返修没有产生新改动[\s\S]*价格应为 42，现在是 41/ : /返修没有产生新改动.*价格应为 42，现在是 41/;
    await expect(page.getByText(reason).first()).toBeVisible({ timeout: 90_000 });
    if (linux) expect(await readFile(join(repo.scratch, "checked-price"), "utf8")).toBe("41\n");
    await capture(page, "failed");
    expect(repo.git("rev-parse", "HEAD")).toBe(before);

    await repo.next(linux ? { "price.txt": "42\n" } : { "price.txt": "42\n", "check.sh": '[ "$(cat price.txt)" = 42 ]\n' });
    await say(page, "价格还是不对，再改一次");
    await expect.poll(() => repo.git("rev-parse", "HEAD"), { timeout: 90_000 }).not.toBe(before);
    expect(repo.git("show", "HEAD:price.txt")).toBe("42");
    if (linux) {
      expect(await readFile(join(repo.scratch, "checked-price"), "utf8")).toBe("42\n");
      expect(repo.git("show", "--format=", "--name-only", "HEAD")).toBe("price.txt");
      await expect(page.getByText(/已提交到 .* 的 main，没有推送（price\.txt）。$/).first()).toBeVisible({ timeout: 30_000 });
    } else {
      await expect(page.getByText(/已提交到 .* 的 main，没有推送（check\.sh、price\.txt）。这次也改了检查要用的 check\.sh。$/).first()).toBeVisible({ timeout: 30_000 });
    }
    await capture(page, "committed");

    await page.goto(at);
    await page.getByRole("button", { name: "关闭自动检查" }).click();
    await expect(page.getByText("没有打开", { exact: true })).toBeVisible();
  });
});

test.describe("设备只登记了一种检查", () => {
  test.use({ verification: "go-test" });

  test("项目页照设备登记的来，说明怎么放开；没登记的目录说明不能检查", async ({ page, repo, hubHome }) => {
    await project(page, repo.path);
    await expect(command(page)).toHaveValue("go-test");
    await expect(command(page)).toHaveJSProperty("readOnly", true);
    await expect(page.getByText("把那台设备 workspace-grant.json 里的 verification 改成 command")).toBeVisible();
    await page.getByRole("button", { name: "打开自动检查" }).click();
    await expect(page.getByText("跑「go-test」，通过后不提交。")).toBeVisible();

    const other = join(hubHome, "work", "other");
    await mkdir(other);
    execFileSync("git", ["init", "-q", other]);
    await page.evaluate(async (path) => {
      const node_id = (await (await fetch("/api/v1/nodes")).json()).nodes[0].ID;
      await fetch("/api/v1/projects", { method: "POST", headers: { "Content-Type": "application/json", "X-Alex-Web": "1" }, body: JSON.stringify({ name: "别的", folders: [{ node_id, path }] }) });
    }, other);
    await page.reload();
    await inProjects(page, "别的").getByRole("button").click();
    await part(page, "项目设置");
    await expect(page.getByText("没有登记这个目录，不能自动检查")).toBeVisible();
    await expect(command(page)).toHaveCount(0);
    await expect(page.getByRole("button", { name: /^(保存检查|打开自动检查)$/ })).toHaveCount(0);
  });
});
