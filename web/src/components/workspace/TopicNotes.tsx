import { useState } from "react";
import { api, type ThreadDTO, type MatterDTO, type TopicEntryInput, type TopicEntry } from "../../api/client";
import { Pending, useRead } from "./session";

export function TopicNotes({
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
  const rows = [...(result.data || []), ...older];
  const targets = matters.filter((m) => m.space_id === thread.space_id);
  if (!result.data) return <Pending {...result} />;
  return (
    <section className="ws-share">
      <strong>话题共享 · {rows.length}</strong>
      {rows.map((entry) => {
        const linked = targets.find((m) => m.id === entry.matter_id);
        return (
          <article key={entry.id}>
            <small>
              {entry.kind === "matter" ? "关联事项" : entry.kind === "question" ? "待讨论" : "已确认结论"} ·{" "}
              {new Date(entry.created_at).toLocaleDateString()}
            </small>
            <p>{entry.body}</p>
            <button className="ws-link" onClick={() => select(entry.thread_id)}>
              来源会话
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
                    `[${thread.topic} · ${entry.kind === "question" ? "待讨论" : "共享结论"} · ${entry.thread_id.slice(-8)}]\n${entry.body}`,
                  )
                }
              >
                引用到草稿
              </button>
            )}
          </article>
        );
      })}
      {!end && rows.length > 0 && rows.length % 50 === 0 && (
        <button
          className="ws-link"
          disabled={busy}
          onClick={async () => {
            try {
              setBusy(true);
              const page = await api.topicEntries(thread.id, rows.at(-1)?.id);
              setOlder([...older, ...page]);
              if (!page.length) markEnd(true);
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
          添加结论、问题或关联事项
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
            共享到「{thread.topic}」
            <select
              value={kind}
              onChange={(e) => {
                setKind(e.target.value as TopicEntryInput["kind"]);
                edit("");
              }}
            >
              <option value="conclusion">确认结论</option>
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
          <small>保留来源。其他会话可手动引用，不会自动发送或执行。</small>
          <div>
            <button disabled={busy || !body.trim()}>确认共享</button>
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
