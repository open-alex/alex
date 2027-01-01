import { test, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";
import { waits } from "./home.js";

// Alex 换新版本要重启，电脑也会重启。没发出去的话和做到一半的事，回来以后自己接着，不用他再说一遍。
test.use({ initialPermission: "auto", entry: "domain", here: false, viewport: { width: 1440, height: 900 } });

test("排着的那句和做到一半的那一轮，重启以后自己接着做，都带着他的全局指令；中途改了指令就停下写明", async ({ page, request, site }) => {
  test.setTimeout(90_000); // Alex 重启一次，设备重启两次
  const button = (name) => page.getByRole("button", { name, exact: true });
  const publish = async (words, version) => {
    await page.goto("/settings?section=instructions");
    await page.getByRole("textbox", { name: "Markdown 指令" }).fill(words);
    await button("预览变更").click();
    await button("发布新版本").click();
    await expect(page.getByText(`当前版本 ${version} · 对我生效`)).toBeVisible();
  };
  const say = async (words) => {
    await page.locator("main .composer-editor [role=textbox]:visible").fill(words);
    await button("发送消息").click();
  };

  const token = await pair(request, "laptop");
  const doing = [];
  const program = { harnesses: [{ Harness: "cc", Status: "ready", Capabilities: { asks: true } }], active_session_ids: doing };
  let laptop = await connect(site.hub, "laptop", token, program);
  const back = async () => { laptop = await connect(site.hub, "laptop", token, { seq: laptop.seq(), ...program }); };
  const handed = async () => {
    const turn = await laptop.turn();
    doing.push(turn.session_id);
    laptop.report(turn, "session.started", { cli_session_ref: "native-" + turn.session_id, checkpoint_ready: true });
    return turn;
  };
  const answers = (turn, text) => {
    doing.length = 0;
    laptop.report(turn, "assistant.message", { text });
    laptop.report(turn, "session.completed", {});
  };
  const { nodes } = await (await request.get("/api/v1/nodes")).json();
  expect((await request.patch("/api/v1/nodes/" + nodes.find((n) => n.Name === "laptop").ID, { data: { turns: 1 } })).ok()).toBeTruthy();
  expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } })).ok()).toBeTruthy();
  await publish("交付时附核验记录", 1);

  await page.goto("/c");
  await say("先跑这个");
  const busy = await handed();
  // Dispatch can precede the send acknowledgement. Reloading /c during
  // that gap deliberately restores the first thread instead of opening a new one.
  await expect(page).toHaveURL(new RegExp("/c/" + busy.thread_id + "$"));
  await page.goto("/c");
  await say("再写一份说明");
  await expect(page).toHaveURL(/\/c\/thr_/);
  const queued = new URL(page.url()).pathname.split("/").at(-1);
  expect(queued).not.toBe(busy.thread_id);
  await expect(page.locator("main")).toContainText("排队");
  await site.restart();
  await back();
  answers(busy, "跑好了");
  const first = await handed();
  expect(first.thread_id).toBe(queued);
  expect(first.user_prompt).toContain("再写一份说明");
  expect(first.prefix_block).toContain("交付时附核验记录");

  laptop.leave();
  doing.length = 0;
  await back();
  const next = await handed();
  expect([next.prior_command_id, next.session_id, next.prefix_block]).toEqual([first.command_id, first.session_id, first.prefix_block]);
  answers(next, "说明写好了");
  const main = page.locator("main");
  await expect(main.getByText("说明写好了", { exact: true })).toHaveCount(1);
  await expect(main.locator("[data-user-message]")).toHaveText(["再写一份说明"]);
  await expect(waits(page)).toHaveCount(0);
  await expect(main).not.toContainText(/中断|断了|未确认/);
  await capture(page, "goes-on-by-itself");

  const at = page.url();
  await say("再补一节");
  const cut = await handed();
  laptop.leave();
  doing.length = 0;
  await publish("先给三条要点", 2);
  await page.goto(at);
  await back();
  await expect(main).toContainText("你的全局指令、角色、技能或外部服务和它开始时对不上了，所以没有自动接着做");
  await capture(page, "says-why-not");
  await say("继续");
  const anew = await handed();
  expect(anew.prior_command_id ?? "").toBe("");
  expect(anew.user_prompt).toContain("继续");
  expect(anew.prefix_block).toContain("先给三条要点");
  expect(anew.command_id).not.toBe(cut.command_id);
  laptop.leave();
});
