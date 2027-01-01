import { test, expect, capture } from "./fixture.js";
import { here, openBar } from "./home.js";

test.use({ entry: "domain", viewport: { width: 320, height: 690 }, hasTouch: true, colorScheme: "dark" });
test.beforeEach(async ({ request }) => {
  const config = await (await request.get("/api/v1/config")).json();
  expect((await request.patch("/api/v1/config", { data: { ...config, language: "en" } })).ok()).toBeTruthy();
});

test("窄屏英文总台，后续等待说明已翻译，操作文字不挤出按钮", async ({ page, request }) => {
  const post = async (path, data) => {
    const res = await request.post("/api/v1/missions" + path, { data });
    expect(res.ok(), await res.text()).toBeTruthy();
    return res.json();
  };
  const { mission } = await post("", { title: "Release readiness", goal: "Check the release", milestones: ["Check the build", "List changes"] });
  await post("/" + mission.ID + "/instruct", { request_id: "check-build", instruction: "Check the build" });
  const next = await post("", { title: "Release notes", goal: "Draft notes" });
  await post("/" + next.mission.ID + "/wait", { kind: "mission", mission_id: mission.ID, instruction: "Write the final notes" });
  await page.goto("/");
  await expect(page.locator("html")).toHaveAttribute("lang", "en-GB");
  await openBar(page);
  const card = here(page, "Release readiness");
  const holds = card.locator("[data-holds]");
  await expect(holds).toContainText("Release notes");
  const actions = card.locator("[data-choices] button");
  await expect(actions).not.toHaveCount(0);
  await expect(actions.first()).toBeEnabled();
  await actions.first().scrollIntoViewIfNeeded();
  await capture(page, "waiting");
  const label = await holds.innerText();
  expect.soft(label).toContain("Waiting for this task");
  expect.soft(label).not.toMatch(/[「」、]/);
  // 按钮外有触摸热区，只量文字本身和按钮可见的边界。
  for (const button of await actions.filter({ hasText: /\S/ }).all()) {
    const inset = await button.evaluate((el) => {
      const range = document.createRange();
      range.selectNodeContents(el);
      const text = range.getBoundingClientRect(), box = el.getBoundingClientRect();
      return Math.min(text.left - box.left, box.right - text.right);
    });
    expect.soft(inset, await button.innerText()).toBeGreaterThan(0);
  }
  expect(await card.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
});

test("窄屏英文表头不拆单词，横向滚到末列仍能排序", async ({ page }) => {
  await page.goto("/c");
  await expect(page.locator("html")).toHaveAttribute("lang", "en-GB");
  const reply = "| Area | Build | Status | Assigned team |\n|---|---|---|---|\n| API | 4 | Pass | Search |\n| DB | 2 | Review | Data |";
  await page.locator("main .composer-editor [role=textbox]:visible").fill("[FAKE:SAY:" + reply + "]");
  await page.getByRole("button", { name: "Send message", exact: true }).click();
  await page.locator("[data-turn-answer]").getByRole("button", { name: "View full table" }).click();
  const dialog = page.getByRole("dialog", { name: "Full table" });
  const grid = dialog.getByRole("region", { name: "Table contents" });
  const last = grid.getByRole("button", { name: "Assigned team" });
  await grid.evaluate((el) => { el.scrollLeft = el.scrollWidth; });
  await expect(last).toBeInViewport();
  await last.click();
  await expect(grid.locator("tbody tr").first()).toContainText("Data");
  await capture(page, "headings");
  // 可以在两个词之间换行，不能把单个短词折成两半。
  for (const word of ["Status", "Assigned"]) {
    const lines = await grid.getByRole("button", { name: new RegExp(word) }).evaluate((el, word) => {
      const range = document.createRange();
      range.setStart(el.firstChild, 0);
      range.setEnd(el.firstChild, word.length);
      return new Set([...range.getClientRects()].map((r) => Math.round(r.y))).size;
    }, word);
    expect.soft(lines, word).toBe(1);
  }
  expect(await dialog.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
});
