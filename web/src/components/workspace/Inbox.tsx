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
  X,
} from "lucide-react";
import { api, type InboxChoice, type InboxMessage, type MatterDTO } from "../../api/client";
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
  return (
    <button type="button" className="inbox-entry" title="渠道收件箱" onClick={show}>
      <Tray size={15} />
      <span>收件箱</span>
      {counts && counts.unread > 0 ? (
        <span className="inbox-unread-pill">{counts.unread} 未读</span>
      ) : (
        <span className="inbox-read-muted">已读</span>
      )}
      {counts && counts.pending > 0 && <b className="inbox-warn-pill">{counts.pending} 待归类</b>}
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
  useEffect(() => {
    const el = dialog.current;
    if (el && !el.open) el.showModal();
  }, []);
  function choose(item: InboxMessage | "") {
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
  async function markAllRead() {
    if (busy) return;
    wait(true);
    fail("");
    try {
      await api.classifyInbox(space, {
        id: "",
        version: 0,
        action: "read_all",
        ...(scope ? { matter: scope } : {}),
      });
      setLocalRead({});
      status("已全部标为已读");
      changed();
    } catch (e) {
      fail(e instanceof Error ? e.message : "未能全部标为已读，请刷新");
    } finally {
      wait(false);
    }
  }
  function go(id: string) {
    close();
    open(id);
  }
  async function act(item: InboxMessage, action: InboxChoice["action"]) {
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
      if (action === "read" || action === "unread") {
        setLocalRead((prev) => ({ ...prev, [item.id]: action === "read" }));
      }
      status(
        {
          read: "已标为已读",
          unread: "已标为未读",
          read_all: "已全部标为已读",
          clear: "已撤销归类，原任务没有变化。",
          link: "已关联，未派工或回复。",
          reference: "已留作参考。",
        }[action],
      );
      link("");
      changed();
    } catch (e) {
      fail(e instanceof Error ? e.message : "未能更新，请刷新");
      page.retry();
    } finally {
      wait(false);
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
        <h2>{message ? "消息原文" : scope ? "任务来源" : "渠道收件箱"}</h2>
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
                该会话绑定了对外身份面具，进入会话发送的内容可能对外部发件人可见，请勿发送私密信息。
              </p>
            )}
            <blockquote>{current.body}</blockquote>
            <div className="inbox-actions">
              <button type="button" className="inbox-sub" onClick={() => go(current.thread)}>
                原始会话 <ArrowUpRight size={14} />
              </button>
              <button
                type="button"
                className="inbox-sub"
                disabled={busy}
                onClick={() => void act(current, current.read ? "unread" : "read")}
              >
                <Check size={14} />
                {current.read ? "标为未读" : "标为已读"}
              </button>
              {(current.manual || current.reference) && (
                <button
                  type="button"
                  className="inbox-sub"
                  disabled={busy}
                  onClick={() => void act(current, "clear")}
                >
                  撤销归类
                </button>
              )}
            </div>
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
              <div className="inbox-classify">
                <p className="inbox-help">
                  {current.reference
                    ? "已留作参考，未创建任务。"
                    : "尚未确定归属，可归入已有任务作为资料。确认前不会派工或发送回复。"}
                </p>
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
                  {!current.reference && (
                    <button
                      type="button"
                      className="inbox-sub"
                      disabled={busy}
                      onClick={() => void act(current, "reference")}
                    >
                      仅留作参考
                    </button>
                  )}
                </div>
              </div>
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
                  ["unread", "未读"],
                  ["pending", "待归类"],
                  ["notifications", "通知"],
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
            {(page.data.unread ?? 0) > 0 && (
              <button
                type="button"
                className="inbox-sub ml-auto"
                disabled={busy}
                onClick={() => void markAllRead()}
              >
                <Check size={14} /> 全部标为已读
              </button>
            )}
          </div>
          <small className="inbox-summary">
            {scope ? "当前任务" : "当前空间"} · {page.data.unread} 未读 · {page.data.pending} 待归类。已读不表示任务完成。
          </small>
          {!rows.length && <p className="inbox-empty">没有符合条件的消息。</p>}
          {rows.map((item) => {
            const isRead = localRead[item.id] ?? item.read;
            const linkedMatter = item.matter ? visible.find((m) => m.id === item.matter) : undefined;
            return (
              <button type="button" key={item.id} className="inbox-item" onClick={() => choose(item)}>
                <ChannelIcon channel={item.channel} />
                <span className="inbox-item-body">
                  <small>
                    {inboxChannel(item.channel)} · {item.sender || "外部来源"} · {compactTime(item.received)}
                    {item.masked ? " · 对外面具" : ""}
                  </small>
                  <strong>{item.subject || "无标题消息"}</strong>
                  {item.preview && item.preview !== item.subject && (
                    <small className="inbox-preview">{item.preview}</small>
                  )}
                  <small className={!item.matter && !item.reference ? "inbox-item-warn" : ""}>
                    {linkedMatter
                      ? "归入 " + linkedMatter.title
                      : item.matter
                        ? "已关联任务"
                        : item.reference
                          ? "仅留作参考"
                          : "待归类"}
                  </small>
                </span>
                {isRead ? (
                  <Check size={15} className="inbox-read-icon" aria-label="已读" />
                ) : (
                  <i className="inbox-dot" aria-label="未读" />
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
