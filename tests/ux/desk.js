import { connect, pair } from "./device.js";
import { expect } from "./fixture.js";
import { mine, settled } from "./home.js";

const button = (root, name) => root.getByRole("button", { name, exact: true });

/** 一台由用例说了算的设备，总台也在它上面：一轮里登记什么、答什么，都由用例定。 */
export async function desk(page, request, site) {
  expect((await request.put("/api/v1/classifier", { data: { on: false, candidates: [] } })).ok()).toBeTruthy();
  expect((await request.put("/api/v1/desk", { data: { on: true } })).ok()).toBeTruthy();
  const active = [];
  const device = await connect(site.hub, "laptop", await pair(request, "laptop"), { desk: true, active_session_ids: active });
  const uses = async (cmd, tool_name, args) => {
    const got = await device.call("node.mcp_proxy", { session_id: cmd.session_id, tool_name, arguments: args });
    expect(got, tool_name).toMatchObject({ allowed: true });
  };
  return {
    device,
    turn: async () => {
      const cmd = await device.turn();
      active.push(cmd.session_id);
      device.report(cmd, "session.started", { cli_session_ref: "native-" + cmd.session_id });
      const events = [...new Set(cmd.ledger_block?.match(/evt_\w+/g))];
      let put = !cmd.desk || !events.length;
      return {
        cmd,
        asks: (args) => uses(cmd, "alex_owner_request", args),
        /** 总台把送来的每一件都写成这样。 */
        settles: async (as) => {
          await uses(cmd, "alex_desk_settle", { items: events.map((event_id) => ({ event_id, ...as })) });
          put = true;
        },
        starts: (part, title) => uses(cmd, "alex_desk_start", { event_id: events[0], part, title, task: title, done_when: title + "，能打开看" }),
        edits: () => device.report(cmd, "tool.completed", { id: "edit", kind: "file", tool: "file_change", target: "label.css", status: "ok" }),
        /** last 以前是等后台时说的话。 */
        ends: async (last, before = "") => {
          if (!put) await uses(cmd, "alex_desk_settle", { items: events.map((event_id) => ({ event_id, as: "done" })) });
          active.splice(active.indexOf(cmd.session_id), 1);
          device.report(cmd, "assistant.message", { text: before + last, last_answer: before ? new TextEncoder().encode(last).length : 0 });
          device.report(cmd, "session.completed", {});
        },
        breaks: (message) => {
          active.splice(active.indexOf(cmd.session_id), 1);
          device.report(cmd, "session.error", { error_class: "protocol_error", message });
        },
      };
    },
    /** 在首页上说。 */
    says: async (text) => {
      const box = page.locator("main .composer-editor [role=textbox]:visible");
      await box.fill(text);
      await button(page, "发送").click();
      await expect(mine(page, text)).toBeVisible();
      await settled(page);
    },
    /** 直接说给另一条对话。 */
    sends: async (prompt) => expect((await request.post("/api/v1/chat/send", { data: { prompt, harness: "fake" } })).ok()).toBeTruthy(),
  };
}
