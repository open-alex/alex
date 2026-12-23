import { createHash } from "node:crypto";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";

// A library that has been in use for two months: 300 conversations and four
// devices, one of them away. Every word in it is made up here. Never fill it
// from a real backup.
export const devices = [
  { id: "nod_local", name: "local" },
  { id: "nod_study", name: "书房台式机" },
  { id: "nod_build", name: "构建机" },
  { id: "nod_laptop", name: "旧笔记本", away: true },
];
export const tokenOf = (device) => "made-up-" + device.id;

const places = ["支付页", "登录页", "商品搜索", "账单导出", "库存同步", "消息推送", "图片上传", "优惠券", "收货地址", "售后工单",
  "报表后台", "会员积分", "物流跟踪", "评价列表", "购物车", "客服入口", "数据看板", "活动页", "发票", "权限管理"];
const jobs = ["打开很慢，找一下原因", "补一组边界用例", "把重复的代码合成一处", "偶尔白屏，帮我复现", "写一页交接说明", "核对一遍文案",
  "加一个导出按钮", "依赖升到最新的小版本", "接口超时改成 30 秒", "夜间任务没跑，查日志", "手机上排版错位", "列一份上线前要查的事",
  "把日志里的手机号遮住", "统计上周的报错", "旧接口什么时候能下线"];
const steps = ["先看了最近一周的日志。", "问题能稳定复现。", "改动只有一处，没有碰别的模块。", "相关用例都跑过，没有新的失败。",
  "还差一份线上数据，先按现有的写。", "建议先在一台机器上试一天。"];

const day = 86_400_000;
const iso = (at) => new Date(at).toISOString();

// How each conversation ended. The ones that still wait are on the device that
// is away, so nothing settles them while a test runs.
function ending(i) {
  if (i === 4 || i === 9 || i === 14) return "waiting_approval";
  if (i === 6 || i === 58) return "outcome_unknown";
  if (i === 3 || i === 12 || i % 20 === 17) return "failed";
  if (i === 8 || i % 25 === 21) return "interrupted";
  return "completed";
}

const answer = (title, i, n) =>
  [`**${title}**，第 ${n + 1} 轮的结果：`, ...steps.slice(0, 2 + ((i + n) % 5)).map((s) => "- " + s), "```bash\nmake check\n```", steps[(i + n) % steps.length]].join("\n\n");

/** Fills a fresh library, after "hub init" and before the Hub opens it. */
export function seed(home, now = Date.now()) {
  // The Hub starts the local device itself and reads its token from here.
  mkdirSync(join(home, "nodes", "local"), { recursive: true });
  writeFileSync(join(home, "nodes", "local", "token"), tokenOf(devices[0]), { mode: 0o600 });
  const db = new DatabaseSync(join(home, "alex.db"));
  const into = (table, row) => {
    const names = Object.keys(row);
    db.prepare(`INSERT INTO ${table}(${names}) VALUES(${names.map(() => "?")})`).run(...Object.values(row));
  };
  try {
    db.exec("BEGIN");
    const agent = db.prepare("SELECT id, default_persona_id AS persona FROM agents").get();
    const chat = "cht_volume";
    into("chats", { id: chat, channel: "web", external_chat_id: "main", agent_id: agent.id, persona_id: agent.persona, created_at: iso(now - 62 * day) });
    for (const d of devices) {
      into("nodes", { id: d.id, name: d.name, auth_token_hash: createHash("sha256").update(tokenOf(d)).digest("hex"),
        last_seen_at: iso(now - 3 * day), created_at: iso(now - 62 * day) });
      if (d.away) into("node_harnesses", { node_id: d.id, harness: "fake", version: "0.1-fake" });
    }
    for (let i = 0; i < places.length * jobs.length; i++) {
      const title = places[i % places.length] + jobs[(Math.floor(i / places.length) + (i % places.length) * 7) % jobs.length]; // each pair once
      const status = ending(i);
      const waits = status === "waiting_approval";
      const device = devices[waits ? 3 : i % 7 === 0 ? 3 : i % 3].id;
      const last = now - 600_000 - (i < 20 ? i * 1_800_000 : i * 0.2 * day); // twenty today and yesterday, then five a day
      const own = { id: "thr_volume_" + i, session: "ses_volume_" + i };
      const turns = i === 30 ? 90 : 1 + (i % 4);
      into("threads", { id: own.id, chat_id: chat, agent_id: agent.id, persona_id: agent.persona, target_node_id: device, title, status,
        slot_state: waits ? "waiting_approval" : "released", created_at: iso(last - turns * 240_000), updated_at: iso(last) });
      into("sessions", { id: own.session, thread_id: own.id, node_id: device, harness: "fake", cwd: ".", scope_roots_json: '["."]', status,
        cli_session_ref: "fake_" + own.session, ledger_json: JSON.stringify({ objective: title, active_task: title }), created_at: iso(last - turns * 240_000), updated_at: iso(last) });
      const say = (n, at, sender, direction, content) =>
        into("messages", { id: `msg_volume_${i}_${n}_${sender}`, chat_id: chat, thread_id: own.id, session_id: sender === "user" ? "" : own.session,
          sender_type: sender, sender_id: sender === "user" ? "web" : "fake", direction, content, created_at: iso(at) });
      for (let n = 0; n < turns; n++) {
        const at = last - (turns - n) * 240_000;
        say(n, at, "user", "inbound", n === 0 ? title : `${title}，再看看第 ${n + 1} 点`);
        if (n < turns - 1 || status === "completed") {
          say(n, at + 120_000, "assistant", "outbound", answer(title, i, n));
          into("usage_events", { id: `usg_volume_${i}_${n}`, session_id: own.session, thread_id: own.id, node_id: device, harness: "fake", model: "fake-default",
            input_tokens: 900 + i, cached_input_tokens: i % 2 ? 400 : 0, output_tokens: 60 + (i % 90), cost_usd: 0.001, created_at: iso(at + 120_000) });
        } else if (status === "failed") say(n, at + 120_000, "system", "outbound", "[error: api_5xx] 503 upstream unavailable");
      }
      if (waits)
        into("approvals", { id: "apr_volume_" + i, session_id: own.session, thread_id: own.id, node_id: device, kind: "tool_perm",
          payload_json: JSON.stringify({ command: "git push origin release-" + i }), expires_at: iso(last + day / 2), created_at: iso(last) });
    }
    db.exec("COMMIT");
  } finally {
    db.close();
  }
}
