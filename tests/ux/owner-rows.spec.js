import { test, expect, capture } from "./fixture.js";

// “等你”里一按就生效，所以按下去的必须是看着的那一条。
const headers = { "X-Alex-Web": "1" };
const button = (root, name) => root.getByRole("button", { name, exact: true });
const post = async (request, path, data) => {
  const res = await request.post("/api/v1/" + path, { headers, data });
  expect(res.ok(), await res.text()).toBeTruthy();
  return res.json();
};
const send = async (request, prompt) => (await post(request, "chat/send", { prompt, harness: "fake" })).thread_id;
const progress = async (request) => (await request.get("/api/v1/progress", { headers })).json();
const waiting = async (request) => (await progress(request)).owner.map((i) => i.title[0]).sort().join("");
const fail = async (request, title) => {
  const id = await send(request, title + " [FAKE:503]");
  await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("failed");
};
/** 做完一轮、后面有一件在等它的，要本人确认是否做完。 */
const ready = async (request, title) => {
  const { mission } = await post(request, "missions", { title, goal: title, milestones: ["写完了"] });
  await post(request, `missions/${mission.ID}/instruct`, { request_id: "r" + mission.ID, instruction: title });
  const next = (await post(request, "missions", { title: "等" + title, goal: "等" + title })).mission.ID;
  await post(request, `missions/${next}/wait`, { kind: "mission", mission_id: mission.ID, instruction: "接着做" });
  await expect.poll(async () => (await progress(request)).owner.find((i) => i.mission_id === mission.ID)?.phase).toBe("confirm");
  return mission.ID;
};
/** 改一改接口的回答。换页时还没答完的那次就不管了。 */
const amend = (page, url, change) =>
  page.route(url, async (r) => {
    const json = await r.fetch().then((res) => res.json()).catch(() => null);
    await (json ? r.fulfill({ json: change(json) }) : r.abort()).catch(() => {});
  });
const long = (page) =>
  amend(page, /\/api\/v1\/(approvals\?|threads\/thr_)/, (json) => {
    for (const a of json.approvals ?? []) if (a.Shown) a.Shown.parts = [{ form: "bash", text: Array.from({ length: 24 }, (_, i) => "echo 第 " + (i + 1) + " 步").join("\n") + "\nrm -rf /data/releases" }];
    return json;
  });

for (const [path, width] of [["/", 1440], ["/progress", 1440], ["/", 390], ["/progress", 390]])
  test.describe(path + " " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 844 }, hasTouch: width === 390 });
    const where = (width === 390 ? "手机上" : "电脑上") + (path === "/" ? "首页" : "事项页");
    const rows = (page) => page.locator(path === "/" ? "[data-owner-card] [data-progress-card]" : "[data-progress-lane=owner] [data-progress-card]");
    const names = async (page) => (await rows(page).allInnerTexts()).map((text) => text.match(/[甲乙丙丁]/)[0]).join("");
    const middle = async (target) => {
      await target.scrollIntoViewIfNeeded();
      const box = await target.boundingBox();
      return [box.x + box.width / 2, box.y + box.height / 2];
    };
    const press = (page, [x, y]) => (width === 390 ? page.touchscreen.tap(x, y) : page.mouse.click(x, y));
    const tops = (page) => rows(page).evaluateAll((all) => all.map((row) => Math.round(row.getBoundingClientRect().top)));
    /** 在一条上连点几下，它原地写明结果，下面的一条也不动。 */
    const twice = async (page, row, verb, said, gaps) => {
      await expect(button(row, verb)).toBeEnabled();
      const spot = await middle(button(row, verb));
      const before = await tops(page);
      await press(page, spot);
      for (const gap of gaps) {
        await page.waitForTimeout(gap);
        await press(page, spot);
      }
      await expect(row).toContainText(said);
      expect(await tops(page), "处理完的留在原地").toEqual(before);
    };

    test(where + "的批准先来的在上，连点几下只办一件，处理完的留在原地，收走时下一条先不收点击", async ({ page, request }) => {
      test.setTimeout(60_000);
      for (const name of "甲乙丙") await send(request, name + "：推送发布分支 [FAKE:APPROVAL]");
      await expect.poll(() => waiting(request)).toHaveLength(3);
      await page.goto(path);
      await expect(rows(page)).toHaveCount(3);
      expect(await names(page)).toBe("甲乙丙");
      await twice(page, rows(page).nth(0), "批准", "已批准", [120, 120, 300]);
      await capture(page, "approved");
      expect(await waiting(request)).toBe("丙乙");
      await twice(page, rows(page).nth(1), "拒绝", "已拒绝", [600]);
      await capture(page, "both");
      expect(await waiting(request)).toBe("丙");
      // 收走那一刻，一帧都不差地按下去。
      const moved = page.evaluate(() => new Promise((done) => {
        const step = () => {
          const left = document.querySelectorAll("[data-approval-row]");
          if (left.length !== 1) return requestAnimationFrame(step);
          const yes = left[0].querySelectorAll("button").item(left[0].querySelectorAll("button").length - 1);
          yes.focus();
          yes.click();
          done([yes.textContent, yes.getAttribute("aria-disabled")]);
        };
        step();
      }));
      expect(await moved).toEqual(["批准", "true"]);
      await page.waitForTimeout(400);
      expect(await waiting(request)).toBe("丙");
      await expect(button(rows(page), "批准")).toBeEnabled();
      await press(page, await middle(button(rows(page), "批准")));
      await expect.poll(() => waiting(request)).toBe("");
      await expect(rows(page)).toHaveCount(0);
    });

    test(where + "瞄准一条时来了新的批准，新的排在后面，按下去的还是看着的那条", async ({ page, request }) => {
      await send(request, "乙：删掉旧的发布分支 [FAKE:APPROVAL]");
      await page.goto(path);
      await expect(button(rows(page), "批准")).toBeEnabled();
      const spot = await middle(button(rows(page), "批准"));
      const [top] = await tops(page);
      await send(request, "甲：后来的一件 [FAKE:APPROVAL]");
      await expect(rows(page)).toHaveCount(2);
      await press(page, spot);
      await expect.poll(() => waiting(request)).toBe("甲");
      expect((await tops(page))[0]).toBe(top);
      await expect(rows(page).first()).toContainText("已批准");
      await capture(page, "aimed");
    });

    test(where + "的知道了和确认做完，连点几下也只收一条", async ({ page, request }) => {
      test.setTimeout(90_000);
      for (const name of "丁丙") await fail(request, name + "同步账单");
      for (const name of "乙甲") await ready(request, name + "整理接口文档");
      await page.goto(path);
      await expect(rows(page)).toHaveCount(4);
      expect(await names(page)).toBe("甲乙丙丁");
      await twice(page, rows(page).nth(0), "确认做完", "已确认做完", [300, 450]);
      await twice(page, rows(page).nth(1), "确认做完", "已确认做完", [450]);
      expect(await waiting(request)).toBe("丁丙");
      await twice(page, rows(page).filter({ hasText: "丙同步账单" }), "知道了", "已收起", [300, 450]);
      await capture(page, "kept");
      expect(await waiting(request)).toBe("丁");
      await expect(rows(page)).toHaveCount(1);
      await twice(page, rows(page).nth(0), "知道了", "已收起", [450]);
      await expect(rows(page)).toHaveCount(0);
      expect(await waiting(request)).toBe("");
    });
  });

for (const width of [1440, 390])
  test.describe("域名入口 " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 844 } });

    test(width + "px 命令没显示全就写还有几行，看全之前不能批准，可以拒绝，对话页也一样", async ({ page, request }) => {
      const thread = await send(request, "清理磁盘 [FAKE:APPROVAL]");
      await long(page);
      for (const [path, card] of [["/", "[data-approval-row]"], ["/progress", "[data-approval-row]"], ["/c/" + thread, "[data-approval-card]"]]) {
        await page.goto(path);
        const row = page.locator(card);
        await expect(row).toContainText(/还有 \d+ 行没显示/);
        const hidden = Number((await row.innerText()).match(/还有 (\d+) 行没显示/)[1]);
        const height = await row.locator("[data-approval-content] pre").evaluate((pre) => pre.clientHeight);
        expect(hidden, "一共 25 行，每行 18 像素，上边空 4").toBe(25 - Math.round((height - 4) / 18));
        await expect(button(row, "拒绝")).toBeEnabled();
        await expect(button(row, "批准")).toBeDisabled();
        await button(row, "批准").click({ force: true });
        await capture(page, "folded" + path.replace(/\W+/g, "-").slice(0, 6));
        await button(row, "展开").click();
        await expect(row.getByText("rm -rf /data/releases")).toBeVisible();
        await expect(row).not.toContainText("没显示");
        await expect(button(row, "批准")).toBeEnabled();
      }
      await capture(page, "open");
      await button(page.locator("[data-approval-card]"), "批准").click();
      await expect(page.getByText(/ack: 清理磁盘/)).toBeVisible();
    });

    test(width + "px 批准没办成的说法和事实一致：代理连不上、回音丢了，都不给看网页代码", async ({ page, request }) => {
      test.setTimeout(120_000);
      await send(request, "推送发布分支 [FAKE:APPROVAL]");
      await page.goto("/");
      const card = page.locator("[data-owner-card]");
      const row = page.locator("[data-approval-row]");
      await expect(button(row, "批准")).toBeEnabled();
      await page.route("**/resolve", (r) => r.fulfill({ status: 502, contentType: "text/html", body: "<html><head><title>502 Bad Gateway</title></head><body><h1>502 Bad Gateway</h1></body></html>" }), { times: 1 });
      await page.route("**/api/v1/progress", (r) => r.abort());
      await button(row, "批准").click();
      await expect(card.getByRole("alert")).toContainText("没有连上 Alex");
      await expect(card).not.toContainText(/html|Bad Gateway/i);
      await capture(page, "gateway");
      await expect(button(row, "批准")).toBeEnabled();
      await page.unroute("**/api/v1/progress");
      await expect(card.getByRole("alert")).toHaveCount(0, { timeout: 30_000 });
      await expect(button(row, "批准")).toBeEnabled();
      // 已经批下去了，只是回音断在路上。
      await page.route("**/resolve", async (r) => { await r.fetch(); await r.abort("connectionreset"); });
      await button(row, "批准").click();
      await expect(card.getByRole("alert")).toHaveText("没收到回音，以下面的清单为准");
      await capture(page, "no-reply");
      await expect(row).toHaveCount(0);
      await expect(card.getByRole("alert")).toHaveCount(0);
    });

    test(width + "px 对话页里确认做完没成要写明，再按一次能成", async ({ page, request }) => {
      const id = await ready(request, "整理接口文档");
      const item = (await progress(request)).owner.find((i) => i.mission_id === id);
      await page.goto("/c/" + item.thread_id);
      const region = page.getByRole("region", { name: "这件事等你决定" });
      await page.route("**/workspace", (r) => r.fulfill({ status: 409, contentType: "text/plain", body: "正在检查结果，检查完再确认。" }), { times: 1 });
      await button(region, "确认做完").click();
      await expect(region.getByRole("alert")).toHaveText("正在检查结果，检查完再确认。");
      await capture(page, "refused");
      await button(region, "确认做完").click();
      await expect(region).toContainText("已确认做完");
      await capture(page, "confirmed");
      await expect.poll(() => waiting(request)).toBe("");
    });
  });

test.describe("域名入口", () => {
  test.use({ entry: "domain" });

  test("用键盘批准，焦点留在这一条，收走后到下一条，再按回车不会批准别的", async ({ page, request }) => {
    for (const name of "甲乙") await send(request, name + "：推送发布分支 [FAKE:APPROVAL]");
    await page.goto("/progress");
    const rows = page.locator("[data-approval-row]");
    await expect(rows).toHaveCount(2);
    const focused = () => page.evaluate(() => document.activeElement?.closest("[data-approval-row]")?.textContent.match(/[甲乙]/)?.[0]);
    await expect(button(rows.first(), "批准")).toBeEnabled();
    await button(rows.first(), "批准").focus();
    await page.keyboard.press("Enter");
    await expect(rows.first()).toContainText("已批准");
    expect(await focused()).toBe("甲");
    await page.keyboard.press("Enter");
    await expect(rows).toHaveCount(1);
    expect(await focused()).toBe("乙");
    await capture(page, "next");
    await page.keyboard.press("Enter");
    await page.waitForTimeout(800);
    expect(await waiting(request)).toBe("乙");
    // 从这一条接着往下走，不用从页面开头走起。
    for (let i = 0; i < 4 && (await page.evaluate(() => document.activeElement.textContent)) !== "批准"; i++) await page.keyboard.press("Tab");
    await page.keyboard.press("Enter");
    await expect(rows.first()).toContainText("已批准");
    await expect(rows).toHaveCount(0);
    await capture(page, "last");
    expect(await page.evaluate(() => document.activeElement.textContent)).toContain("已批准「乙：");
  });

  test("第一条收走时第二条还在办，办好以后也留在原来的位置", async ({ page, request }) => {
    for (const name of "甲乙丙") await send(request, name + "：推送发布分支 [FAKE:APPROVAL]");
    await page.goto("/");
    const rows = page.locator("[data-approval-row]");
    await expect(rows).toHaveCount(3);
    const names = async () => (await rows.allInnerTexts()).map((text) => text.match(/[甲乙丙]/)[0]).join("");
    await button(rows.nth(0), "批准").click();
    await expect(rows.nth(0)).toContainText("已批准");
    await page.route("**/resolve", async (r) => {
      await new Promise((done) => setTimeout(done, 6000));
      await r.fallback();
    });
    await button(rows.nth(1), "批准").click();
    await expect.poll(names).toBe("乙丙");
    await expect(rows.filter({ hasText: "乙：" })).toContainText("已批准", { timeout: 15_000 });
    expect(await names()).toBe("乙丙");
    await expect.poll(names).toBe("丙");
  });

  test("定时任务的一条写明类别，点名字到它那一页；说明里写了没做完就不再标一遍（约定的数据）", async ({ page }) => {
    const since = new Date(Date.now() - 3_600_000).toISOString();
    const missed = (n, path) => ({ trigger_id: "trg_" + n, trigger_name: "晨报", path, title: "第 " + n + " 个晨报", phase: "failed", detail: "「第 " + n + " 个晨报」没有按时运行。", since });
    await amend(page, "**/api/v1/progress", (json) => ({ ...json, can_answer: true, owner: [
      missed(1, "/automations"), { ...missed(2, "/c/thr_x"), thread_id: "thr_x" },
      { thread_id: "thr_y", message_id: "msg_y", title: "同步账单", phase: "failed", detail: "没做完：模型服务暂时不可用。稍后再说一次就会接着做。", since, unassigned: true },
    ] }));
    for (const path of ["/", "/progress"]) {
      await page.goto(path);
      const rows = page.locator(path === "/" ? "[data-owner-card] [data-progress-card]" : "[data-progress-lane=owner] [data-progress-card]");
      await expect(rows).toHaveCount(3);
      for (const [i, to, name] of [[0, "/automations", "打开自动化"], [1, "/c/thr_x", "打开对话"]]) {
        await expect(rows.nth(i)).toContainText("定时任务");
        await expect(rows.nth(i).getByRole("link", { name })).toHaveAttribute("href", to);
        await expect(rows.nth(i).getByRole("link")).toHaveCount(1);
      }
      expect((await rows.nth(2).innerText()).match(/没做完/g)).toHaveLength(1);
      await capture(page, "trigger" + path.replace("/", "-"));
    }
  });

  test("还在检查的事项，验收并完成先不能按，写明为什么（约定的数据）", async ({ page, request }) => {
    const { mission } = await post(request, "missions", { title: "整理接口文档", goal: "整理接口文档" });
    const path = "/missions/" + mission.ID;
    await amend(page, "**/api/v1" + path, (json) => ({ ...json, delivery: { ...json.delivery, unfinished: "有改动正在检查，还没有提交" } }));
    await page.goto(path);
    await expect(page.locator("main")).toContainText("有改动正在检查，还没有提交");
    await expect(button(page, "验收并完成")).toBeDisabled();
    await capture(page, "checking");
    await page.unroute("**/api/v1" + path);
    await page.goto(path);
    await expect(button(page, "验收并完成")).toBeEnabled();
  });
});
