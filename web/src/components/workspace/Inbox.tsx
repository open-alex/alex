import { useEffect, useRef, useState } from "react";
import { ArrowLeft, ArrowUpRight, Check, Inbox as Tray, X } from "lucide-react";
import { api, type InboxChoice, type InboxMessage, type MatterDTO } from "../../api/client";
import { inboxChannel } from "../ade/SourceBadge";
import { compactTime } from "../../lib/topics";
import { systemMatter, unfinished } from "../../lib/workStatus";
import { Pending, useRead } from "./session";
import "./inbox.css";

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
    <button className="inbox-entry" onClick={show}>
      <Tray size={15} />
      收件箱
      {counts && counts.unread > 0 && <span>{counts.unread} 未读</span>}
      {counts && counts.pending > 0 && <b>{counts.pending} 待归类</b>}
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
          <button aria-label="返回消息列表" onClick={() => choose("")}>
            <ArrowLeft size={18} />
          </button>
        )}
        <h2>{message ? "消息原文" : scope ? "任务来源" : "收件箱"}</h2>
        <button aria-label="关闭收件箱" onClick={close}>
          <X size={17} />
        </button>
      </header>
      {error && <p role="alert">{error}</p>}
      {notice && <p role="status">{notice}</p>}
      {!rows || !page.data ? (
        <Pending {...page} />
      ) : message ? (
        current ? (
          <section>
            <h3>{current.subject}</h3>
            <small>
              {inboxChannel(current.channel)} · {current.sender || "外部来源"} ·{" "}
              {new Date(current.received).toLocaleString()}
            </small>
            {current.masked && (
              <p role="note" className="inbox-mask-note">
                该会话绑定了对外身份面具，进入会话发送的内容可能对外部发件人可见，请勿发送私密信息。
              </p>
            )}
            <blockquote>{current.body}</blockquote>
            <div className="inbox-actions">
              <button onClick={() => go(current.thread)}>
                原始会话 <ArrowUpRight size={14} />
              </button>
              <button disabled={busy} onClick={() => void act(current, current.read ? "unread" : "read")}>
                <Check size={14} />
                {current.read ? "标为未读" : "标为已读"}
              </button>
              {(current.manual || current.reference) && (
                <button disabled={busy} onClick={() => void act(current, "clear")}>
                  撤销归类
                </button>
              )}
            </div>
            {current.matter ? (
              linked?.thread_id ? (
                <button className="inbox-item" onClick={() => go(linked.thread_id!)}>
                  关联任务 · {linked.title}
                  <ArrowUpRight size={15} />
                </button>
              ) : (
                <p>已关联，当前无法打开任务。</p>
              )
            ) : (
              <>
                <p>{current.reference ? "已留作参考。" : "可作为任务资料保存。归类不会派工或发送消息。"}</p>
                <div className="inbox-actions">
                  <select aria-label="归入已有任务" value={target} onChange={(e) => link(e.target.value)}>
                    <option value="">选择本空间未结束的任务</option>
                    {targets.map((m) => (
                      <option value={m.id} key={m.id}>
                        {m.title}
                      </option>
                    ))}
                  </select>
                  <button disabled={busy || !target} onClick={() => void act(current, "link")}>
                    确认关联
                  </button>
                  {!current.reference && (
                    <button disabled={busy} onClick={() => void act(current, "reference")}>
                      仅作参考
                    </button>
                  )}
                </div>
              </>
            )}
          </section>
        ) : (
          <p>消息已不可用</p>
        )
      ) : (
        <>
          <div className="inbox-actions">
            {(
              [
                ["", "全部"],
                ["unread", "未读"],
                ["pending", "待归类"],
                ["notifications", "通知"],
              ] as const
            ).map(([k, title]) => (
              <button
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
              <button disabled={busy} onClick={() => void markAllRead()}>
                <Check size={14} /> 全部标为已读
              </button>
            )}
          </div>
          <small>
            {scope ? "当前任务" : "当前空间"} · {page.data.unread} 未读 · {page.data.pending} 待归类。已读不表示任务完成。
          </small>
          {!rows.length && <p>没有符合条件的消息</p>}
          {rows.map((item) => {
            const isRead = localRead[item.id] ?? item.read;
            return (
              <button key={item.id} className="inbox-item" onClick={() => choose(item)}>
                <span>
                  <small>
                    {!isRead ? "● 未读 · " : ""}
                    {inboxChannel(item.channel)} · {item.sender || "外部来源"}
                    {item.masked ? " · 对外面具" : ""}
                    {item.matter ? " · 已关联" : item.reference ? " · 参考" : ""}
                  </small>
                  <strong>{item.subject || "无标题消息"}</strong>
                  {item.preview && item.preview !== item.subject && <small>{item.preview}</small>}
                </span>
                <time>{compactTime(item.received)}</time>
              </button>
            );
          })}
          <div className="inbox-actions">
            {stack.length > 0 && <button onClick={() => history(stack.slice(0, -1))}>上一页</button>}
            {page.data.next && <button onClick={() => history([...stack, page.data!.next])}>下一页</button>}
          </div>
        </>
      )}
    </dialog>
  );
}
