import { useState } from "react";
import { api, type ThreadDTO, type MatterDTO, type TopicEntryInput, type TopicEntry } from "../../api/client";
import { Pending, useRead } from "./session";

const noteTime = new Intl.DateTimeFormat("zh-CN", {
  year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23",
});

export function TopicNoteTime({ date }: { date: string }) {
  const time = Date.parse(date);
  return Number.isFinite(time) ? <time dateTime={date}>{noteTime.format(time)}</time> : <span>时间未知</span>;
}

export function TopicNotes(props: Parameters<typeof TopicPage>[0]) {
  return <TopicPage key={JSON.stringify([props.thread.space_id,props.thread.id,props.thread.topic])} {...props} />;
}

function TopicPage({
  thread,
  matters,
  select,
  cite,
}: {
  thread: ThreadDTO;
  matters: MatterDTO[];
  select: (id: string) => void;
  cite?: (s: string) => void;
}) {
  const [kind, setKind] = useState<TopicEntryInput["kind"]>("conclusion");
  const [body, edit] = useState("");
  const [error, fail] = useState("");
  const [busy, setBusy] = useState(false);
  const [expanded, expand] = useState(false);
  const [end, markEnd] = useState(false);
  const [older, setOlder] = useState<TopicEntry[]>([]);
  const result = useRead(thread.id + ":" + thread.topic, (signal) => api.topicEntries(thread.id, "", signal));
  const rows = [...new Map([...(result.data || []), ...older].map(row => [row.id,row])).values()];
  const targets = matters.filter((m) => m.space_id === thread.space_id);
  if (!result.data) return <Pending {...result} />;
  return (
    <section className="ws-share">
      <strong>话题记录</strong>
      <small className="ws-share-order">最近的在前 · 已显示 {rows.length} 条</small>
      {rows.map((entry) => {
        const linked = targets.find((m) => m.id === entry.matter_id);
        return (
          <article key={entry.id}>
            <small>
              {entry.kind === "matter" ? "关联事项" : entry.kind === "question" ? "问题" : "记录"} ·{" "}
              <TopicNoteTime date={entry.created_at} />
            </small>
            {Array.from(entry.body).length > 120 ? (
              <details>
                <summary><span>{Array.from(entry.body).slice(0, 120).join("")}… 展开全文</span><span>收起全文</span></summary>
                <p>{entry.body}</p>
              </details>
            ) : <p>{entry.body}</p>}
            <button className="ws-link" onClick={() => select(entry.thread_id)}>
              查看原对话
            </button>
            {linked?.thread_id && (
              <button className="ws-link" onClick={() => select(linked.thread_id!)}>
                查看事项 · {linked.state}
              </button>
            )}
            {cite && entry.kind !== "matter" && (
              <button
                className="ws-link"
                onClick={() =>
                  cite(
                    `[${thread.topic} · ${entry.kind === "question" ? "问题" : "记录"} · ${entry.created_at}]\n${entry.body}`,
                  )
                }
              >
                引用到输入框
              </button>
            )}
          </article>
        );
      })}
      {!end && rows.length >= 50 && (
        <button
          className="ws-link"
          disabled={busy}
          onClick={async () => {
            try {
              setBusy(true);
              const page = await api.topicEntries(thread.id, rows.at(-1)?.id);
              setOlder([...older, ...page]);
              markEnd(page.length < 50);
            } catch (e) {
              fail(e instanceof Error ? e.message : "加载失败");
            } finally {
              setBusy(false);
            }
          }}
        >
          更早记录
        </button>
      )}
      {thread.state === "open" && cite && !expanded && (
        <button className="ws-link" onClick={() => expand(true)}>
          添加话题记录
        </button>
      )}
      {expanded && (
        <form
          className="ws-form"
          onSubmit={async (e) => {
            e.preventDefault();
            if (busy || !thread.topic || !body.trim()) return;
            try {
              setBusy(true);
              await api.addTopicEntry(thread.id, { topic: thread.topic, kind, body });
              setOlder([]);
              markEnd(false);
              expand(false);
              edit("");
              fail("");
              result.retry();
            } catch (e) {
              fail(e instanceof Error ? e.message : "未保存");
            } finally {
              setBusy(false);
            }
          }}
        >
          <label>
            添加到「{thread.topic}」
            <select
              value={kind}
              onChange={(e) => {
                setKind(e.target.value as TopicEntryInput["kind"]);
                edit("");
              }}
            >
              <option value="conclusion">记录</option>
              <option value="question">待讨论问题</option>
              <option value="matter">关联已有事项</option>
            </select>
          </label>
          {kind === "matter" ? (
            <select aria-label="关联事项" required value={body} onChange={(e) => edit(e.target.value)}>
              <option value="">选择本空间的事项</option>
              {targets.map((m) => (
                <option value={m.id} key={m.id}>
                  {m.title}
                </option>
              ))}
            </select>
          ) : (
            <textarea
              aria-label="共享内容"
              placeholder="仅填写愿意在同话题会话中共享的内容"
              required
              maxLength={2000}
              value={body}
              onChange={(e) => edit(e.target.value)}
            />
          )}
          <small>同一话题里的对话都可以查看。保存后不会自动执行。</small>
          <div>
            <button disabled={busy || !body.trim()}>保存记录</button>
            <button type="button" onClick={() => expand(false)}>
              取消
            </button>
          </div>
        </form>
      )}
      {error && <p role="status">{error}</p>}
    </section>
  );
}
