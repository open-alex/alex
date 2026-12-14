import {ApiError} from "../api/client";
import { useEffect, useRef, useState } from "react";
import { api, type AgentAction, type AgentRecord, type AgentDirectory } from "../api/client";

const states: Record<string, string> = {
  queued: "排队中",
  unconfirmed: "待核实，不会重发",
  replied: "对方已回复",
  accepted: "对方已接收，尚无完成证据",
  failed: "未完成",
  unknown: "结果未知",
  canceled: "已停止",
};
type Form = { kind: "enable" | "disable" | "send" | "retire" | "refresh"; agent: AgentRecord; id: string };
export function Agents({
  space,
  query,
  data,
  refresh,
}: {
  space: string;
  query: string;
  data?: AgentDirectory;
  refresh: () => Promise<void>;
}) {
  const [card, write] = useState("");
  const [preview, show] = useState<AgentRecord>();
  const [form, edit] = useState<Form>();
  const [text, compose] = useState("");
  const [adding, toggle] = useState(false);
  const [busy, working] = useState(false);
  const [problem, fail] = useState("");
  const [note, info] = useState("");
  const [approved, review] = useState(false);
  const [checking, check] = useState(0);
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    if (form && !dialog.current?.open) dialog.current?.showModal();
  }, [form]);
  useEffect(() => {
    if (!checking || !data?.receipts.some((r) => r.state === "queued" || r.state === "unconfirmed")) return;
    const handle = setTimeout(() => {
      void refresh();
      check((n) => Math.max(0, n - 1));
    }, 3000);
    return () => clearTimeout(handle);
  }, [data, checking, refresh]);
  function start(agent: AgentRecord, kind: Form["kind"]) {
    compose("");
    review(false);
    fail("");
    info("");
    edit({ agent, kind, id: crypto.randomUUID() });
  }
  async function submit(action: AgentAction) {
    if (busy) return;
    working(true);
    fail("");
    info("");
    try {
      const record = await api.agentAction(space, action);
      if (action.action === "preview") {
        show(record);
        return;
      }
      edit(undefined);
      show(undefined);
      write("");
      toggle(false);
      compose("");
      info(
        action.action === "send"
          ? "已记录本次委托，请以下方接收回执为准。"
          : action.action === "register"
            ? "已登记，默认停用。"
            : action.action==="refresh"?"已更新对方的任务进度。":"接入状态已更新。",
      );
      if (action.action === "send") check(8);
      await refresh();
    } catch (e) {
      fail(e instanceof Error ? e.message : "没有确认结果，请刷新核对。");
      if (action.action === "send") {
        if(e instanceof ApiError && [400,401,403,404].includes(e.status)){
          fail("本次未发送。请检查登录状态、收件方及内容。")
          review(false)
          return
        }
        edit(undefined);
        compose("");
        info("发送结果未确认。请先核对委托记录，避免重复发送。");
        await refresh();
      }
    } finally {
      working(false);
    }
  }
  const list = (data?.agents || []).filter(
    (a) =>
      !a.retired &&
      [a.name, a.endpoint, ...a.skills].join(" ").toLowerCase().includes(query.trim().toLowerCase()),
  );
  return (
    <section className="space-y-3">
      <div className="library-row">
        <button
          className="library-cta"
          onClick={() => {
            toggle(!adding);
            show(undefined);
            write("");
            fail("");
          }}
        >
          {adding ? "取消登记" : "添加外部 Agent"}
        </button>
        <button className="library-sub" onClick={() => void refresh()}>
          刷新回执
        </button>
        <small>仅限当前空间 · 每次委托都需本人确认</small>
      </div>
      {note && <p role="status">{note}</p>}
      {!form && problem && <p role="alert">{problem}</p>}
      {adding && (
        <section className="cap-card">
          <strong>导入 Agent Card</strong>
          <p>
            粘贴对方提供的公开名片。支持无需凭据的 HTTPS、A2A 0.3.0 JSON-RPC
            和纯文本。只检查格式，不会联网或验证身份。请勿粘贴密钥。
          </p>
          <textarea
            aria-label="Agent Card"
            className="rounded-lg bg-inset p-3 font-mono text-xs"
            rows={6}
            value={card}
            onChange={(e) => {
              write(e.target.value);
              show(undefined);
            }}
            disabled={busy}
          />
          {!preview ? (
            <button
              disabled={busy || !card.trim()}
              className="library-sub"
              onClick={() => void submit({ action: "preview", card })}
            >
              检查名片
            </button>
          ) : (
            <>
              <p>
                {preview.name} · {preview.version}
              </p>
              <code dir="ltr">{preview.endpoint}</code>
              <p>声明技能 · {preview.skills.join("、")}</p>
              <button
                className="library-cta"
                disabled={busy}
                onClick={() => void submit({ action: "register", card, confirmation: preview.endpoint })}
              >
                确认登记并保持停用
              </button>
            </>
          )}
        </section>
      )}
      <div className="cap-list">
        {list.map((agent) => (
          <article key={agent.id} className="cap-card">
            <small>
              A2A · {agent.version} · {agent.enabled ? "逐次确认" : "已停用"}
            </small>
            <strong>{agent.name}</strong>
            <code dir="ltr">{agent.endpoint}</code>
            <p>声明技能 · {agent.skills.join("、")}</p>
            <div className="library-row">
              <button
                className="library-sub"
                onClick={() => start(agent, agent.enabled ? "disable" : "enable")}
              >
                {agent.enabled ? "停用" : "启用"}
              </button>
              {!agent.enabled && (
                <button className="library-sub" onClick={() => start(agent, "retire")}>
                  移出目录
                </button>
              )}
              {agent.enabled && (
                <button className="library-cta" onClick={() => start(agent, "send")}>
                  发起一次委托
                </button>
              )}
            </div>
          </article>
        ))}
      </div>
      {!list.length && !adding && (
        <p>{query ? "没有匹配的外部 Agent。" : "尚未登记外部 Agent。可以导入名片，核对服务和可用范围。"}</p>
      )}
      <h3>最近委托</h3>
      {!data?.receipts.length && <small>还没有发送记录</small>}
      {data?.receipts.map((r) => (
        <details className="cap-card" key={r.id}>
          <summary>
            {new Date(r.recorded).toLocaleString()} · {data.agents.find((a) => a.id === r.agent_id)?.name} ·{" "}
            {states[r.state] || "未知"}
          </summary>
          <p className="whitespace-pre-wrap">{r.result || "暂无回执"}</p>
          {r.state === "accepted" &&
            data.agents.find((a) => a.id === r.agent_id && a.enabled && !a.retired) && (
              <button
                type="button"
                className="library-sub"
                disabled={busy}
                onClick={() => {
                  const agent = data.agents.find((a) => a.id === r.agent_id);
                  if (agent) {
                    fail("");
                    info("");
                    edit({ agent, kind: "refresh", id: r.id });
                  }
                }}
              >
                查询对方进度
              </button>
            )}
          <small>请求 {r.id} · 外部文字仅供核对，不触发新的任务或审批。</small>
        </details>
      ))}
      {form && (
        <dialog
          ref={dialog}
          className="inbox-modal"
          onCancel={(e) => {
            if (busy) e.preventDefault();
            else edit(undefined);
          }}
        >
          <h2>
            {form.kind === "send"
              ? "核对外部委托"
              : form.kind === "refresh"
                ? "确认查询对方进度？"
                : form.kind === "enable"
                  ? "启用此 Agent？"
                  : form.kind === "retire"
                    ? "移出当前目录？"
                    : "停用此 Agent？"}
          </h2>
          <h3>{form.agent.name}</h3>
          <code dir="ltr">{form.agent.endpoint}</code>
          {form.kind === "send" ? (
            <>
              <p>
                确认后将把下方完整文字发送给这个外部地址，可能产生对方的费用。不会附带对话历史、文件、账号或密钥。请先检查正文是否包含敏感信息。
              </p>
              <textarea
                aria-label="委托正文"
                rows={6}
                className="w-full rounded-lg bg-inset p-3"
                value={text}
                disabled={busy}
                onChange={(e) => {
                  compose(e.target.value);
                  review(false);
                }}
              />
              <small>{new TextEncoder().encode(text).length} / 8192 字节</small>
              <label className="flex items-center gap-2">
                <input
                  type="checkbox"
                  checked={approved}
                  disabled={busy}
                  onChange={(e) => review(e.target.checked)}
                />
                我已核对地址和正文，只发送这一次
              </label>
            </>
          ) : (
            <p>
              {form.kind === "enable"
                ? "允许在当前空间发起委托。每次仍需确认，启用时不联系对方。"
                : form.kind === "refresh"
                  ? "向此外部地址查询该任务的最新进度？仅发送对方的任务标识，不会重新委托，也不会触发新的本地任务或审批。"
                  : form.kind === "retire"
                    ? "移出后保留旧回执，但无法再查询旧委托的最新进度。如有未完成的委托，请先核实结果。之后可以登记同一地址的新版本。"
                    : "停止新的委托和未领取的请求，已经发送的消息无法撤回。保留历史回执。"}
            </p>
          )}
          {problem && <p role="alert">{problem}</p>}
          <div className="inbox-actions">
            <button disabled={busy} onClick={() => edit(undefined)}>
              返回
            </button>
            <button
              className="library-cta"
              disabled={
                busy ||
                (form.kind === "send" &&
                  (!text.trim() || !approved || new TextEncoder().encode(text).length > 8192))
              }
              onClick={() =>
                void submit({
                  action: form.kind,
                  id: form.agent.id,
                  request_id: form.id,
                  confirmation: form.agent.endpoint,
                  message: text,
                })
              }
            >
              {form.kind === "send"
                ? "确认发送一次"
                : form.kind === "refresh"
                  ? "确认查询进度"
                  : form.kind === "enable"
                    ? "确认启用"
                    : form.kind === "retire"
                      ? "确认移出"
                      : "确认停用"}
            </button>
          </div>
        </dialog>
      )}
    </section>
  );
}
