import { useEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  ArrowUpRight,
  Bell,
  Check,
  ChevronRight,
  GitBranch,
  Globe,
  Inbox as Tray,
  Mail,
  MessageCircle,
  RefreshCw,
  Send,
  Sparkles,
  X,
} from "lucide-react";
import {
  api,
  type InboxChoice,
  type InboxMessage,
  type InboxReplyDraftResponse,
  type MatterDTO,
} from "../../api/client";
import { inboxChannel } from "../ade/SourceBadge";
import { compactTime } from "../../lib/topics";
import { systemMatter, unfinished } from "../../lib/workStatus";
import { Pending, useRead } from "./session";
import "./inbox.css";

function ChannelIcon({ channel }: { channel: string }) {
  const ch = (channel || "").trim().toLowerCase();
  if (ch.includes("feishu") || ch.includes("lark") || ch.includes("slack") || ch.includes("telegram") || ch.includes("wechat")) {
    return <MessageCircle size={16} className="inbox-ch-icon" />;
  }
  if (ch.includes("mail") || ch.includes("email")) {
    return <Mail size={16} className="inbox-ch-icon" />;
  }
  if (ch.includes("github") || ch.includes("gitlab") || ch.includes("git")) {
    return <GitBranch size={16} className="inbox-ch-icon" />;
  }
  if (ch.includes("event") || ch.includes("alert") || ch.includes("system") || ch.includes("cron") || ch.includes("timer")) {
    return <Bell size={16} className="inbox-ch-icon" />;
  }
  if (ch === "web" || ch === "api" || ch === "webhook") {
    return <Globe size={16} className="inbox-ch-icon" />;
  }
  return <Tray size={16} className="inbox-ch-icon" />;
}

type Props = {
  space: string;
  matters: MatterDTO[];
  open: (id: string) => void;
  close: () => void;
  scope: string;
  revision: number;
  changed: () => void;
};

export function InboxButton({
  show,
  counts,
}: {
  show: () => void;
  counts?: { unread: number; pending: number };
}) {
  const actionable = Math.max(counts?.pending ?? 0, counts?.unread ?? 0);
  return (
    <button type="button" className="inbox-entry" title="外部与异常收件箱" onClick={show}>
      <Tray size={15} />
      <span>收件箱</span>
      {actionable > 0 ? (
        <b className="inbox-warn-pill">待处理 {actionable}</b>
      ) : (
        <span className="inbox-read-muted">已清空</span>
      )}
      <ChevronRight size={14} className="inbox-entry-arrow" />
    </button>
  );
}

export function Inbox({ space, matters, scope, open, close, revision, changed }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [message, read] = useState("");
  const [which, filter] = useState("");
  const [source, pick] = useState("");
  const [stack, history] = useState<string[]>([]);
  const [target, link] = useState("");
  const [busy, wait] = useState(false);
  const [error, fail] = useState("");
  const [notice, status] = useState("");
  const [localRead, setLocalRead] = useState<Record<string, boolean>>({});
  const [draftOpen, setDraftOpen] = useState(false);
  const [draftLoading, setDraftLoading] = useState(false);
  const [draftSending, setDraftSending] = useState(false);
  const draftSendingRef = useRef(false);
  const [draftData, setDraftData] = useState<InboxReplyDraftResponse | null>(null);
  const [draftText, setDraftText] = useState("");
  const [draftInstruction, setDraftInstruction] = useState("");
  const before = stack.at(-1) || "";
  const page = useRead(JSON.stringify([space, scope, source, which, before, message, revision]), (signal) =>
    api.inbox(
      space,
      message ? { message } : { filter: which, channel: source, before, matter: scope },
      signal,
    ),
  );
  const rows = page.data?.messages;
  const currentRaw = message ? rows?.[0] : undefined;
  const current = currentRaw ? { ...currentRaw, read: localRead[currentRaw.id] ?? currentRaw.read } : undefined;
  const visible = matters.filter((m) => m.space_id === space && !systemMatter(m));
  const linked = visible.find((m) => m.id === current?.matter);
  const targets = visible.filter(unfinished);
  const actionableCount = Math.max(page.data?.pending ?? 0, page.data?.unread ?? 0);

  useEffect(() => {
    const el = dialog.current;
    if (el && !el.open) el.showModal();
  }, []);

  function resetDraftState() {
    setDraftOpen(false);
    setDraftLoading(false);
    setDraftSending(false);
    setDraftData(null);
    setDraftText("");
    setDraftInstruction("");
  }

  function choose(item: InboxMessage | "") {
    resetDraftState();
    if (item === "") {
      read("");
      link("");
      fail("");
      status("");
      return;
    }
    read(item.id);
    link("");
    fail("");
    status("");
    const alreadyRead = localRead[item.id] ?? item.read;
    if (!alreadyRead) {
      setLocalRead((prev) => ({ ...prev, [item.id]: true }));
      void api
        .classifyInbox(space, { id: item.id, version: item.version, action: "read" })
        .then(() => changed())
        .catch(() => setLocalRead((prev) => ({ ...prev, [item.id]: false })));
    }
  }

  async function dismissAll() {
    if (busy) return;
    wait(true);
    fail("");
    try {
      await api.classifyInbox(space, {
        id: "",
        version: 0,
        action: "dismiss_all",
        ...(scope ? { matter: scope } : {}),
      });
      setLocalRead({});
      status("已全部已阅归档");
      changed();
    } catch (e) {
      fail(e instanceof Error ? e.message : "未能全部归档，请刷新");
    } finally {
      wait(false);
    }
  }

  function go(id: string) {
    close();
    open(id);
  }

  async function act(item: InboxMessage, action: InboxChoice["action"], returnToList = false) {
    if (busy) return;
    wait(true);
    fail("");
    try {
      await api.classifyInbox(space, {
        id: item.id,
        version: item.version,
        action,
        ...(action === "link" ? { matter: target } : {}),
      });
      if (action === "read" || action === "unread" || action === "dismiss") {
        setLocalRead((prev) => ({ ...prev, [item.id]: action !== "unread" }));
      }
      const msgMap: Record<InboxChoice["action"], string> = {
        read: "已标为已读",
        unread: "已标为未读",
        read_all: "已全部标为已读",
        dismiss: "已阅并移出待处理",
        dismiss_all: "已全部已阅归档",
        clear: "已撤销归类，原任务没有变化。",
        link: "已关联到任务。",
        reference: "已留作参考。",
      };
      status(msgMap[action]);
      link("");
      changed();
      if (returnToList) {
        read("");
        resetDraftState();
      }
    } catch (e) {
      fail(e instanceof Error ? e.message : "未能更新，请刷新");
      page.retry();
    } finally {
      wait(false);
    }
  }

  async function openAlexReplyDraft(item: InboxMessage, regenerate = false) {
    if (draftLoading) return;
    setDraftOpen(true);
    setDraftLoading(true);
    fail("");
    try {
      const res = await api.draftInboxReply(space, item.id, {
        instruction: draftInstruction.trim() || undefined,
        regenerate,
      });
      setDraftData(res);
      setDraftText(res.draft);
    } catch (e) {
      fail(e instanceof Error ? e.message : "生成拟回复内容失败，请重试");
    } finally {
      setDraftLoading(false);
    }
  }

  async function confirmSendAlexReply(item: InboxMessage) {
    const cleanReply = draftText.trim();
    if (!cleanReply || draftSendingRef.current) return;
    draftSendingRef.current = true;
    setDraftSending(true);
    fail("");
    try {
      // Deterministic verbatim send (WYSIWYG): persists & delivers exact approved text without LLM rewriting.
      const res = await api.sendInboxReply(space, item.id, {
        reply_text: cleanReply,
      });
      setLocalRead((prev) => ({ ...prev, [item.id]: true }));
      resetDraftState();
      // Keep dismissal decoupled so a version conflict on archiving never causes the user to retry sending.
      try {
        await api.classifyInbox(space, {
          id: item.id,
          version: item.version,
          action: "dismiss",
        });
        status(res.duplicate ? "该条完全相同的回复已发送过（已幂等去重），并已移出待处理。" : "已按确认原文由 Alex 发出，并移出待处理。");
      } catch {
        status(res.duplicate ? "该条回复此前已发送（已去重）；收件箱归档状态未同步，请刷新核对。" : "回复已按确认原文发出，但收件箱归档状态更新失败，请刷新核对。");
      }
      changed();
    } catch (e) {
      fail(e instanceof Error ? e.message : "发送回复失败，请重试");
    } finally {
      draftSendingRef.current = false;
      setDraftSending(false);
    }
  }

  return (
    <dialog ref={dialog} className="inbox-modal" aria-label="收件箱" onCancel={close}>
      <header>
        {message && (
          <button type="button" className="inbox-icon-btn" aria-label="返回消息列表" onClick={() => choose("")}>
            <ArrowLeft size={17} />
          </button>
        )}
        <h2>{message ? "消息详情" : scope ? "任务来源" : "收件箱"}</h2>
        <button type="button" className="inbox-icon-btn" aria-label="关闭收件箱" onClick={close}>
          <X size={17} />
        </button>
      </header>
      {error && <p role="alert" className="inbox-alert">{error}</p>}
      {notice && <p role="status" className="inbox-status">{notice}</p>}
      {!rows || !page.data ? (
        <Pending {...page} />
      ) : message ? (
        current ? (
          <section className="inbox-detail">
            <div className="inbox-detail-head">
              <ChannelIcon channel={current.channel} />
              <div>
                <h3>{current.subject || "无标题消息"}</h3>
                <small>
                  {inboxChannel(current.channel)} · {current.sender || "外部来源"} ·{" "}
                  {new Date(current.received).toLocaleString("zh-CN")}
                </small>
              </div>
            </div>
            {current.masked && (
              <p role="note" className="inbox-mask-note">
                外部隔离会话（external_safe）：发送给对方的回复将对外部发件人可见，请先核对下方拟回复内容，切勿包含私密信息。
              </p>
            )}
            {current.quoted && (current.quoted.text || current.quoted.unavailable_reason) && (
              <div className="inbox-quote-box">
                <small>
                  引用消息{current.quoted.sender ? ` · ${current.quoted.sender}` : ""}
                  {current.quoted.timestamp ? ` · ${current.quoted.timestamp}` : ""}
                </small>
                <p>{current.quoted.text || current.quoted.unavailable_reason}</p>
              </div>
            )}
            <blockquote>{current.body}</blockquote>

            {/* Show existing/live Alex reply preview synchronously when available */}
            {!draftOpen && current.reply_preview && (
              <div className="inbox-reply-preview-card">
                <div className="inbox-draft-head">
                  <strong>
                    {current.reply_status === "running" ? "Alex 正在生成回复" : "Alex 已有回复内容"}
                  </strong>
                  <button
                    type="button"
                    className="inbox-sub"
                    disabled={draftLoading}
                    onClick={() => void openAlexReplyDraft(current, false)}
                  >
                    编辑并追发
                  </button>
                </div>
                <p>{current.reply_preview}</p>
              </div>
            )}

            <div className="inbox-actions">
              {current.kind === "channel" && (
                <button
                  type="button"
                  className="inbox-cta"
                  disabled={draftLoading || draftSending}
                  onClick={() => void openAlexReplyDraft(current, false)}
                >
                  <Sparkles size={14} />
                  {draftLoading ? "正在生成拟回复…" : draftOpen ? "刷新拟回复" : "交给 Alex 回复"}
                </button>
              )}
              {(!current.reference || !current.read) && !current.matter && (
                <button
                  type="button"
                  className="inbox-sub"
                  disabled={busy}
                  onClick={() => void act(current, "dismiss", true)}
                >
                  <Check size={14} />
                  忽略 / 已阅
                </button>
              )}
              <button type="button" className="inbox-sub" onClick={() => go(current.thread)}>
                进入原会话 <ArrowUpRight size={14} />
              </button>
              {(current.manual || current.reference) && (
                <button
                  type="button"
                  className="inbox-sub"
                  disabled={busy}
                  onClick={() => void act(current, "clear")}
                >
                  撤销归档
                </button>
              )}
            </div>

            {/* Synchronous Proposed Reply Preview & Confirmation Panel */}
            {draftOpen && (
              <div className="inbox-draft-box">
                <div className="inbox-draft-head">
                  <strong>
                    Alex 拟回复内容预览
                    {draftData?.mode === "existing"
                      ? "（已有回复）"
                      : draftData?.mode === "generated"
                        ? "（已生成草稿）"
                        : draftData?.mode === "fallback"
                          ? "（模板草稿）"
                          : ""}
                  </strong>
                  {current.masked && <span className="inbox-warn-pill">对外可见</span>}
                </div>
                {draftData?.note && <small className="inbox-help">{draftData.note}</small>}
                {draftLoading ? (
                  <p className="inbox-help">正在同步生成 Alex 拟回复内容…</p>
                ) : (
                  <>
                    <textarea
                      rows={4}
                      aria-label="Alex 拟回复内容"
                      className="inbox-draft-textarea"
                      value={draftText}
                      onChange={(e) => setDraftText(e.target.value)}
                      placeholder="在这里审阅或微调 Alex 将要发送的回复正文…"
                    />
                    <div className="inbox-draft-regen">
                      <input
                        type="text"
                        className="inbox-draft-input"
                        value={draftInstruction}
                        onChange={(e) => setDraftInstruction(e.target.value)}
                        placeholder="可选补充要求（如：告知支持 Ubuntu 22.04 并附文档链接）"
                      />
                      <button
                        type="button"
                        className="inbox-sub"
                        disabled={draftLoading || draftSending}
                        onClick={() => void openAlexReplyDraft(current, true)}
                      >
                        <RefreshCw size={13} />
                        重新生成
                      </button>
                    </div>
                    <div className="inbox-actions">
                      {(() => {
                        const alreadySentUnchanged =
                          draftData?.mode === "existing" &&
                          draftText.trim() === (draftData.draft || "").trim();
                        return (
                          <button
                            type="button"
                            className="inbox-cta"
                            disabled={draftSending || !draftText.trim() || alreadySentUnchanged}
                            title={
                              alreadySentUnchanged
                                ? "这段回复已发送过；如需追发，请先修改正文或点击「重新生成」"
                                : "严格按上方正文原样发出，不再交模型改写"
                            }
                            onClick={() => void confirmSendAlexReply(current)}
                          >
                            <Send size={13} />
                            {draftSending
                              ? "发送中…"
                              : alreadySentUnchanged
                                ? "已发送（修改后可追发）"
                                : "确认并原样发送"}
                          </button>
                        );
                      })()}
                      <button
                        type="button"
                        className="inbox-sub"
                        disabled={draftSending}
                        onClick={() => resetDraftState()}
                      >
                        取消
                      </button>
                    </div>
                  </>
                )}
              </div>
            )}

            {current.matter ? (
              linked?.thread_id ? (
                <button type="button" className="inbox-item" onClick={() => go(linked.thread_id!)}>
                  <span>
                    <small>已关联任务</small>
                    <strong>{linked.title}</strong>
                  </span>
                  <ArrowUpRight size={15} />
                </button>
              ) : (
                <p className="inbox-help">已关联任务，当前无法直接打开。</p>
              )
            ) : (
              <details className="inbox-classify">
                <summary>归入已有任务（可选）</summary>
                <select aria-label="归入已有任务" value={target} onChange={(e) => link(e.target.value)}>
                  <option value="">选择本空间未结束的任务</option>
                  {targets.map((m) => (
                    <option value={m.id} key={m.id}>
                      {m.title}
                    </option>
                  ))}
                </select>
                <div className="inbox-actions">
                  <button
                    type="button"
                    className="inbox-cta"
                    disabled={busy || !target}
                    onClick={() => void act(current, "link")}
                  >
                    确认关联
                  </button>
                </div>
              </details>
            )}
          </section>
        ) : (
          <p className="inbox-help">消息已不可用</p>
        )
      ) : (
        <>
          <div className="inbox-actions">
            <div className="inbox-tabs">
              {(
                [
                  ["", "全部"],
                  ["pending", "待处理"],
                  ["notifications", "提醒"],
                ] as const
              ).map(([k, title]) => (
                <button
                  type="button"
                  key={k}
                  aria-pressed={k === which}
                  onClick={() => {
                    filter(k);
                    history([]);
                  }}
                >
                  {title}
                </button>
              ))}
            </div>
            <select
              aria-label="消息来源"
              value={source}
              onChange={(e) => {
                pick(e.target.value);
                history([]);
              }}
            >
              <option value="">全部来源</option>
              {(page.data.channels || []).map((c) => (
                <option key={c} value={c}>
                  {inboxChannel(c)}
                </option>
              ))}
            </select>
            {actionableCount > 0 && (
              <button
                type="button"
                className="inbox-sub ml-auto"
                disabled={busy}
                onClick={() => void dismissAll()}
              >
                <Check size={14} /> 全部已阅归档
              </button>
            )}
          </div>
          <small className="inbox-summary">
            {scope
              ? `当前任务 · ${actionableCount} 条待处理`
              : `仅汇总外部来信、告警与待处理提醒（本人飞书/Web 对话留在原会话） · 待处理 ${actionableCount}`}
          </small>
          {!rows.length && <p className="inbox-empty">收件箱已清空，没有需要你处理的外部来信或提醒。</p>}
          {rows.map((item) => {
            const isRead = localRead[item.id] ?? item.read;
            const linkedMatter = item.matter ? visible.find((m) => m.id === item.matter) : undefined;
            const needsAction = (!item.matter && !item.reference) || !isRead;
            return (
              <button type="button" key={item.id} className="inbox-item" onClick={() => choose(item)}>
                <ChannelIcon channel={item.channel} />
                <span className="inbox-item-body">
                  <small>
                    {inboxChannel(item.channel)} · {item.sender || "外部来源"} · {compactTime(item.received)}
                    {item.masked ? " · 外部访客" : ""}
                  </small>
                  <strong>{item.subject || "无标题消息"}</strong>
                  {item.preview && item.preview !== item.subject && (
                    <small className="inbox-preview">{item.preview}</small>
                  )}
                  {item.reply_preview && (
                    <small className="inbox-reply-snippet">
                      Alex 回复：{item.reply_preview}
                    </small>
                  )}
                  <small className={needsAction ? "inbox-item-warn" : ""}>
                    {linkedMatter
                      ? "归入 " + linkedMatter.title
                      : item.matter
                        ? "已关联任务"
                        : item.reference
                          ? "已阅归档"
                          : "待处理"}
                  </small>
                </span>
                {!needsAction ? (
                  <Check size={15} className="inbox-read-icon" aria-label="已处理" />
                ) : (
                  <i className="inbox-dot" aria-label="待处理" />
                )}
              </button>
            );
          })}
          {(stack.length > 0 || page.data.next) && (
            <div className="inbox-actions">
              {stack.length > 0 && (
                <button type="button" className="inbox-sub" onClick={() => history(stack.slice(0, -1))}>
                  上一页
                </button>
              )}
              {page.data.next && (
                <button
                  type="button"
                  className="inbox-sub"
                  onClick={() => history([...stack, page.data!.next])}
                >
                  下一页
                </button>
              )}
            </div>
          )}
        </>
      )}
    </dialog>
  );
}
