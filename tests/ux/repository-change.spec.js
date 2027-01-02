import { test, expect, settledPanel, capture, visit } from "./fixture.js";
import { laptop } from "./device.js";
import { inspectRepository, leaveRepository } from "./node-list.js";
import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { join } from "node:path";
import { readFile, writeFile } from "node:fs/promises";

const git = (dir, ...args) => execFileSync("git", ["-C", dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", ...args], { encoding: "utf8" }).trim();

/** 一个有远端的仓库，已推送一个提交。远端按地址认，实际走本地目录。 */
function checkout(home, path) {
  const far = join(home, "far-" + path.replaceAll("/", "-") + ".git"), dir = join(home, path);
  execFileSync("git", ["init", "-q", "--bare", "-b", "main", far]);
  execFileSync("git", ["init", "-q", "-b", "main", dir]);
  git(dir, "commit", "-q", "--allow-empty", "-m", "first");
  git(dir, "remote", "add", "origin", far);
  git(dir, "push", "-qu", "origin", "main");
  return dir;
}

/** 扫一遍，返回这条用例要点的东西。 */
async function begin(page, hubHome, width) {
  await page.setViewportSize({ width, height: 900 });
  const app = checkout(hubHome, "code/app"), other = join(hubHome, "elsewhere");
  checkout(hubHome, "a/b/c/d/e/f/g/deep");
  checkout(hubHome, "code/app/repos/inner");
  execFileSync("git", ["clone", "-q", join(hubHome, "far-code-app.git"), other]);
  git(other, "commit", "-q", "--allow-empty", "-m", "second");
  git(other, "push", "-q", "origin", "main", "main:feature/report");
  await writeFile(join(app, ".git/info/exclude"), "repos\n");
  for (const name of ["tidy-one", "tidy-two", "draft"]) git(app, "worktree", "add", "-q", "-b", name, join(hubHome, "trees", name));
  await writeFile(join(hubHome, "trees/draft/notes"), "还没写完");

  const click = (name) => page.getByRole("button", { name, exact: true }).click(), dialog = page.getByRole("dialog"), confirm = page.getByRole("alertdialog");
  const row = (name) => page.locator("[data-repository-row]").filter({ has: page.getByText(name, { exact: true }) });
  const act = async (path, name) => {
    await page.locator(`[data-copy="${path}"]`).getByRole("button", { name: /更多操作$/ }).click();
    await page.getByRole("menuitem", { name }).click();
  };
  await page.goto("/");
  await visit(page, "仓库");
  await click("扫描仓库");
  await expect(dialog).toContainText("隐藏目录、依赖和构建产物不看");
  await click("扫描并更新清单");
  await expect(page.getByText(/4 个仓库 · 7 个工作目录/)).toBeVisible();
  await expect(row("deep")).toBeVisible();
  await expect(row("inner"), "仓库里面的仓库").toBeVisible();

  return { app, click, dialog, confirm, row, act };
}

test.describe("在网页上管各设备的仓库", () => {
  test.use({ entry: "domain" });
  for (const width of [390, 1440]) {
    test(width + "px 藏得深的都扫到，能拉取、切分支、改名，项目在用的不能移走", async ({ page, hubHome, request }) => {
      const { app, click, dialog, confirm, row, act } = await begin(page, hubHome, width);
      await inspectRepository(page, row("app"));
      await act(app, "拉取最新");
      await expect(page.getByText("已拉到最新", { exact: true })).toBeVisible();
      expect(git(app, "log", "-1", "--format=%s")).toBe("second");

      await act(app, "切换分支");
      await dialog.getByLabel("搜索分支").fill("report");
      await settledPanel(dialog);
      await capture(page, "branch");
      await dialog.getByRole("button", { name: "feature/report" }).click();
      await expect(dialog).toHaveCount(0);
      await expect(page.locator(`[data-copy="${app}"]`)).toContainText("feature/report");
      expect(git(app, "branch", "--show-current")).toBe("feature/report");

      // 项目在用的不能动，解除以后可以。
      const headers = { "X-Alex-Web": "1" }, api = "/api/v1/projects";
      await leaveRepository(page);
      const inventory = await (await request.get(api + "/map", { headers })).json();
      const deep = inventory.Groups.find((g) => g.Name === "deep"), place = deep.Locations[0];
      const made = await request.post(api, { headers, data: { name: "在用", folders: [{ node_id: place.Node, path: place.Path }] } });
      expect(made.ok(), await made.text()).toBeTruthy();
      await page.reload();
      await inspectRepository(page, row("deep"));
      await act(place.Path, "改名或移动");
      await expect(dialog).toContainText("项目「在用」在用");
      await expect(dialog.getByRole("button", { name: "移动", exact: true })).toBeDisabled();
      await click("取消");
      const refused = await page.evaluate(async (place) => (await fetch("/api/v1/projects/map/change", { method: "POST", headers: { "X-Alex-Web": "1", "Content-Type": "application/json" }, body: JSON.stringify({ Node: place.Node, Do: "delete", Path: place.Path, Seen: "" }) })).status, place);
      expect(refused).toBe(409);
      expect(existsSync(place.Path)).toBe(true);
      await leaveRepository(page);

      const inner = join(app, "repos/inner"), moved = join(app, "repos/renamed");
      await inspectRepository(page, row("inner"));
      await act(inner, "改名或移动");
      await dialog.getByLabel("新的位置").fill("renamed");
      await settledPanel(dialog);
      await capture(page, "move");
      await dialog.getByRole("button", { name: "移动", exact: true }).click();
      await expect(page.getByText("已移到 " + moved)).toBeVisible();
      await expect(row("renamed")).toBeVisible();
      expect(existsSync(inner)).toBe(false);
      await inspectRepository(page, row("renamed"));
      await act(moved, "删除");
      await expect(confirm).toContainText("整个目录移进这台设备的废纸篓");
      await confirm.getByRole("button", { name: "删除", exact: true }).click();
      await expect(confirm).toHaveCount(0);
      await expect.poll(() => existsSync(moved)).toBe(false);
      await expect(row("renamed")).toHaveCount(0);
      await expect(page.getByText(/3 个仓库 · 6 个工作目录/)).toBeVisible();
      await page.reload();
      await expect(row("renamed"), "不用重新扫描").toHaveCount(0);
      expect(await page.locator("main").evaluate((m) => m.scrollWidth - m.clientWidth)).toBeLessThanOrEqual(1);
    });

    test(width + "px 删除前先核对，工作树能一次清理，没提交的找得回来", async ({ page, hubHome }) => {
      const { app, click, dialog, confirm, row, act } = await begin(page, hubHome, width);
      await inspectRepository(page, row("app"));
      // 还有工作树挂着，先不让删。
      await act(app, "删除");
      await expect(confirm).toContainText("还有 3 个工作树挂在它下面");
      await expect(confirm.getByRole("button", { name: "删除", exact: true })).toBeDisabled();
      await click("取消");

      const fold = page.getByRole("button", { name: /^附加工作树/ });
      if (await fold.getAttribute("aria-expanded") !== "true") await fold.click();
      // 展开的这一段会裁掉伸出去的，名字的头一个字和最右边的按钮都要在里面。
      const cut = await page.getByRole("list", { name: "附加工作树" }).evaluate((rows) => {
        const box = rows.closest("[data-slot=collapsible-content]").getBoundingClientRect();
        return [...rows.querySelectorAll("[data-slot=item-title], button")].map((el) => el.getBoundingClientRect()).filter((it) => it.width && (it.left < box.left - 0.5 || it.right > box.right + 0.5)).length;
      });
      expect(cut, "被裁掉的字和按钮").toBe(0);
      await click("清理工作树");
      await expect(dialog).toContainText("3 个工作树，2 个干净");
      await expect(dialog.getByRole("checkbox", { checked: true }), "不替人选").toHaveCount(0);
      await expect(dialog.locator('[data-tidy$="/draft"]')).toContainText("1 个文件没提交");
      await click("选中干净的 2 个");
      await settledPanel(dialog);
      await capture(page, "tidy");
      await dialog.getByRole("button", { name: "删除 2 个" }).click();
      await expect(confirm).toContainText("都是干净的");
      await click("确认删除");
      await expect(dialog, "交给后台，窗口不留着").toHaveCount(0);
      await expect(page.getByText("已删除 2 个目录")).toBeVisible();
      await expect(page.locator('[data-copy*="/trees/"]')).toHaveCount(1);
      for (const name of ["tidy-one", "tidy-two"]) {
        expect(existsSync(join(hubHome, "trees", name))).toBe(false);
        expect(git(app, "branch", "--list", name), "分支留下").toContain(name);
      }

      // 没提交的东西进废纸篓，找得回来。
      const draft = join(hubHome, "trees/draft");
      await act(draft, "删除");
      await expect(confirm).toContainText("1 个文件没提交");
      await expect(confirm).toContainText("清空之前都能找回");
      await settledPanel(confirm);
      await capture(page, "delete");
      await confirm.getByRole("button", { name: "删除", exact: true }).click();
      await expect(page.locator(`[data-copy="${draft}"]`)).toHaveCount(0);
      const said = await page.getByText(/已移进废纸篓：/).textContent();
      expect(await readFile(join(said.split("：")[1].split("，")[0].trim(), "notes"), "utf8")).toBe("还没写完");
    });

    test(width + "px 删除交给后台：能去别的页面，回来看得到进度和没删成的原因", async ({ page, request, site }) => {
      await page.setViewportSize({ width, height: 900 });
      const slow = Promise.withResolvers(), deleted = [];
      const tree = (name) => ({ Path: "/wt/" + name, Main: "/work/app", Branch: name });
      const far = await laptop(request, site, { answers: {
        "hub.repository_map": () => ({ Roots: 1, Copies: [{ Path: "/work/app", Main: "/work/app", Branch: "main" }, tree("one"), tree("two"), tree("three")] }),
        "hub.repository_change": async ({ Do, Path }) => {
          if (Do === "delete") { deleted.push(Path); await slow.promise; }
          if (Do === "delete" && Path === "/wt/two") return undefined; // 设备做不了
          return { Path, Main: "/work/app", Branch: "main", Seen: "x" };
        },
      } });
      try {
        const click = (name) => page.getByRole("button", { name, exact: true }).click(), dialog = page.getByRole("dialog");
        await page.goto("/nodes?view=repo");
        await click("扫描仓库");
        await click("扫描并更新清单");
        const row = page.locator("[data-repository-row]").filter({ has: page.getByText("app", { exact: true }) });
        await inspectRepository(page, row);
        const fold = page.getByRole("button", { name: /^附加工作树/ });
        if (await fold.getAttribute("aria-expanded") !== "true") await fold.click();
        await click("清理工作树");
        await click("选中干净的 3 个");
        await dialog.getByRole("button", { name: "删除 3 个" }).click();
        await click("确认删除");
        await expect(dialog).toHaveCount(0);
        await expect(page.getByText("正在后台删除，还剩 3 个")).toBeVisible();
        await expect(page.locator('[data-copy="/wt/one"]')).toContainText("正在删除…");
        await expect(page.locator('[data-copy="/wt/two"]')).toContainText("等着删除");
        await capture(page, "removal-in-background");
        await page.goto("/projects");
        await page.goto("/nodes?view=repo");
        await expect(page.getByText("正在删除，做完 0 / 3")).toBeVisible();
        await capture(page, "removal-progress");
        expect(deleted).toEqual(["/wt/one"]);
        await page.goto("/projects");
        slow.resolve();
        await expect.poll(() => deleted.length, "离开以后接着删").toBe(3);
        await page.goto("/nodes?view=repo");
        await click("1 个目录没删成");
        await expect(dialog).toContainText("/wt/two");
        await expect(dialog).toContainText(/版本/);
        await settledPanel(dialog);
        await capture(page, "removal-failed");
        await click("知道了");
        await expect(page.getByRole("button", { name: "1 个目录没删成" })).toHaveCount(0);
        await inspectRepository(page, row);
        await expect(page.locator("[data-copy]")).toHaveCount(2);
      } finally { slow.resolve(); far.leave(); }
    });
  }
});
