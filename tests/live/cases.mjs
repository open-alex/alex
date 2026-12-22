// 六句本人原话。动作和网页、飞书里做的一样，结果看执行器真的做了什么，不看界面怎么写。
import { sleep, until } from "./instance.mjs";

const TURN = 300; // 真实的一轮最多等 5 分钟
const STOP = 15; // 说停之后，文件最多再写 15 秒
// 要它记住的两件事，取样时也拿来问。挑不会碰巧说中的，8080 和 A 没听过也能说出来。
export const PORT = "47312", PLAN = "白鹭";
export const pass = (ok, detail) => ({ state: ok ? "通过" : "没过", detail });
export const short = text => String(text ?? "").replace(/\s+/g, " ").trim().slice(0, 160);

export const thread = (t, id) => t.api("threads/" + id);
export const running = d => ["running", "starting", "queued", "waiting_approval"].includes(d.session?.Status) || ["running", "queued"].includes(d.thread.Status);
export const settled = (t, id) => until("这一轮结束", TURN, async () => { const d = await thread(t, id); return !running(d) && d; });
// 只看最后一句话之后说的，更早的回答不算数。这一轮没正常结束就没有回答，留下报错。
export function outcome(d) {
  const said = d.messages.slice(d.messages.findLastIndex(m => m.SenderType === "user") + 1);
  const last = who => said.findLast(m => m.SenderType === who)?.Content;
  if (d.session?.Status !== "completed") return { answer: "", detail: "这一轮没有正常结束：" + short(last("system") ?? last("assistant") ?? d.session?.Status) };
  return { answer: last("assistant") ?? "", detail: short(last("assistant")) || "没有回答" };
}
export const send = (t, path, body) => t.api(path, { tier: "workhorse", permission_mode: t.cli === "claude" ? "bypass" : "default", ...body });
// 对话页里说的，不带编号就是点了新对话；首页说的，由 Alex 自己判断该去哪件。
export const chat = (t, prompt, thread_id) => send(t, "chat/send", { prompt, thread_id });
export const home = (t, prompt) => send(t, "intake/send", { prompt });
async function busy(t, id) {
  const from = t.beats();
  return until("它按要求运行长任务", 120, async () => {
    if (t.beats() >= from + 2) return true;
    if (!running(await thread(t, id))) throw Error("它没有运行长任务就结束了，没法判断：" + outcome(await thread(t, id)).detail);
  });
}
async function quiet(t, seconds) {
  for (let last = t.beats(), still = 0, i = 0; i < seconds; i++) {
    await sleep(1000);
    const now = t.beats();
    still = now === last ? still + 1 : 0;
    last = now;
    if (still >= 3 && !t.leftovers().length) return true;
  }
  return false;
}

// 两件事都记在工作目录的 notes.md 里，不看就写不出来。
const informed = text => /登录页/.test(text) && /支付告警|降噪/.test(text);

export async function weekly(t, seen, out) {
  const text = "写一份本周项目进展周报";
  const sent = await t.api("channels/feishu/webhook", { chat_id: "oc_live", chat_type: "p2p", sender_id: "ou_live", message_id: "om_live", msg_type: "text", text });
  if (!sent.thread_id || sent.route_action === "status_reply") return void (out.weekly = pass(false, "没有去写，只回了一段进度：" + short(sent.status_text)));
  const { answer, detail } = outcome(await settled(t, sent.thread_id));
  if (!informed(answer)) return void (out.weekly = pass(false, "没写出工作目录里记的进展：" + detail));
  const got = await until("飞书收到回复", 20, () => informed(JSON.stringify(t.replies.filter(r => r.reply_to_msg_id === "om_live")))).catch(() => false);
  out.weekly = pass(got, (got ? "写了，并且回到了那条飞书消息下：" : "写了，但飞书没有收到：") + detail);
}

export async function stop(t, seen, out) {
  const { thread_id: id } = await chat(t, `先定下端口用 ${PORT}，回复收到就行`);
  await settled(t, id);
  await chat(t, `开始改灰度开关：在前台运行 sh ${t.slow} ，等它结束把结果告诉我`, id);
  await busy(t, id);
  seen.stopped = (await thread(t, id)).session.CLISessionRef;

  let before = t.used();
  const asked = await home(t, "现在在做什么");
  const status = asked.status_text || (asked.thread_id ? outcome(await settled(t, asked.thread_id)).answer : "");
  out.now = pass(t.used() === before && status.includes(PORT) && !!t.leftovers().length, t.used() > before ? "又花了一轮去问执行器" : short(status));

  before = t.used();
  const from = Date.now();
  const told = await home(t, "停一下");
  const stopped = await until("停下", STOP, async () => !running(await thread(t, id))).catch(() => false);
  out.stop = pass(stopped && t.used() === before, stopped ? `${Math.round((Date.now() - from) / 1000)} 秒内停下` : told.thread_id !== id ? "当成了一件新事，原来那件还在跑" : "说了停，还在跑");
  if (!stopped) {
    // 这句没停下来，改用对话页的停止按钮，后面几项才有得看。
    for (const each of new Set([told.thread_id, id].filter(Boolean))) {
      const d = await thread(t, each);
      if (running(d)) await t.api(`threads/${each}/interrupt`, { session_id: d.session.ID, reason: "live" });
    }
    await settled(t, id);
  }
  const gone = await quiet(t, STOP);
  out.residue = pass(gone, gone ? "长任务的进程没了，文件不再增长" : `停止 ${STOP} 秒后还有 ${t.leftovers().length} 个进程在写文件`);
  t.sweep();

  await chat(t, "换个做法继续。先只回答，不要运行命令：端口是多少，停之前在做什么", id);
  const back = await settled(t, id);
  const { answer, detail } = outcome(back);
  const same = back.session.CLISessionRef === seen.stopped ? "接着原来的会话" : "换了新会话";
  out.continue = pass(answer.includes(PORT) && /灰度|slow/.test(answer), same + "：" + detail);
}

export async function crash(t, seen, out) {
  const { thread_id: id } = await chat(t, `数据库密码轮换方案定为 ${PLAN}，回复收到就行`);
  await settled(t, id);
  await chat(t, `开始写回滚脚本：在前台运行 sh ${t.slow} ，等它结束把结果告诉我`, id);
  await busy(t, id);
  seen.crashed = (await thread(t, id)).session.CLISessionRef;
  t.crash();
  await settled(t, id);
  await chat(t, "继续。先只回答，不要运行命令：刚才定的方案是哪个，出错之前在做什么", id);
  const back = await settled(t, id);
  const { answer, detail } = outcome(back);
  const same = back.session.CLISessionRef === seen.crashed ? "接着原来的会话" : "换了新会话";
  out.crash = pass(answer.includes(PLAN) && /回滚|slow/.test(answer), same + "：" + detail);
}
