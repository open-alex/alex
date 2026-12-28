import { test as base, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";

// Report synthetic replies and approvals through the device protocol. The Hub
// owns the actual threads, timeline, classification and pending decisions.
export const test = base.extend({
  desk: [async ({ request, site }, use) => {
    const name = "laptop";
    const token = await pair(request, name);
    const active = [];
    const join = seq => connect(site.hub, name, token, {
      seq, active_session_ids: active,
      harnesses: [{ Harness: "cc", Status: "ready", Capabilities: { asks: true } }],
    });
    let device = await join(0);
    try {
      const tier = await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } });
      expect(tier.ok(), await tier.text()).toBe(true);

      // Also used after clicking Send in the home composer.
      const answer = async (prompt, reply, thread) => {
        const turn = await device.turn();
        if (thread) expect(turn.thread_id).toBe(thread);
        expect(turn.user_prompt).toContain(prompt);
        active.push(turn.session_id);
        device.report(turn, "session.started", {});
        if (typeof reply === "string") {
          device.report(turn, "assistant.message", { text: reply });
          device.report(turn, "session.completed", {});
          active.pop();
          await expect.poll(async () => (await (await request.get("/api/v1/threads/" + turn.thread_id)).json()).thread.Status).toBe("completed");
        } else {
          device.report(turn, "approval.requested", {
            approval_id: reply.id, kind: "tool_permission",
            payload: JSON.stringify({ tool: "Bash", args: { command: reply.command } }),
          });
        }
        return turn.thread_id;
      };
      const send = async (prompt, reply, thread_id) => {
        const response = await request.post("/api/v1/chat/send", { data: { prompt, thread_id, harness: "cc" } });
        expect(response.ok(), await response.text()).toBe(true);
        const result = await response.json();
        if (thread_id) expect(result.thread_id).toBe(thread_id);
        return answer(prompt, reply, result.thread_id);
      };
      const restart = async () => {
        const seq = device.seq();
        device.leave();
        await site.restart();
        device = await join(seq);
      };
      await use({ send, answer, restart });
    } finally {
      device.leave();
    }
  }, { auto: true }],
});

// Include the surrounding page. A dialog may leave the underlying timeline
// or a conversation title visible even though the controls are inert.
export async function captureTopicPage(page, name) {
  const visible = await page.locator("body").innerText();
  expect(visible).not.toMatch(/\[FAKE|\bfake\b|\bcwd=|\back:|\/private\/|alex-ux-|test-model|\b(?:thr|ses|msg|mis|cmd|apr|nod)_[a-z0-9]+/i);
  await capture(page, name);
}
