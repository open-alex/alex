import { useState, useMemo } from "react";
import { diffLines } from "diff";
import { CheckCircle, Circle, GitCompare, MessagesSquare, X } from "lucide-react";
import { type WorkspaceReview, type RunDTO } from "../../api/client";
import { type Desk, type Source, runSource, useRead, Delta, Pending, totals } from "./session";
import { Readable } from "./Viewer";

function reviewScope(source: Source, data: WorkspaceReview) {
  return JSON.stringify([source.runId, source.branch, source.base, data.base, data.head]);
}

export function RunFiles({ desk, run }: { desk: Desk; run: RunDTO }) {
  const source = runSource(run);
  const result = useRead(run.id + source.checkpoint, (signal) => desk.read(source, "changes", signal));
  const data = result.data;
  return (
    <div className="ws-assets">
      <button onClick={() => desk.open({ kind: "changes", source })}>
        <GitCompare />
        本轮变更{" "}
        {data && (
          <>
            <Delta {...totals(data)} />
            <span className="ml-auto">审查 {data.entries.length} 个文件</span>
          </>
        )}
        {result.error && " · 暂不可用"}
      </button>
      {data?.entries.slice(0, 5).map((item) => (
        <button
          key={item.name}
          onClick={() => {
            desk.review(reviewScope(source, data), { path: item.name });
            desk.open(
              item.binary || !item.added
                ? { kind: "changes", source }
                : { kind: "file", source: { ...source, revision: data.head }, path: item.name },
            );
          }}
        >
          <span className="truncate">{item.name}</span>
          {item.binary ? "二进制" : <Delta {...item} />}
        </button>
      ))}
    </div>
  );
}

type Cell = { line: number; text: string; side: "old" | "new" | "same" };
type Row = { left?: Cell; right?: Cell };
function diffRows(oldText: string, newText: string) {
  const parts = diffLines(oldText, newText, { timeout: 450, maxEditLength: 5000 });
  if (!parts) return null;
  const rows: Row[] = [];
  let old = 0,
    next = 0,
    deleted: Cell[] = [];
  const flush = () => {
    for (const left of deleted) rows.push({ left });
    deleted = [];
  };
  for (const part of parts) {
    const lines = part.value.split("\n");
    if (lines.at(-1) === "") lines.pop();
    for (const text of lines) {
      if (part.removed) deleted.push({ line: ++old, text, side: "old" });
      else if (part.added) rows.push({ left: deleted.shift(), right: { line: ++next, text, side: "new" } });
      else {
        flush();
        rows.push({ left: { line: ++old, text, side: "same" }, right: { line: ++next, text, side: "same" } });
      }
    }
  }
  flush();
  return rows;
}

function Changes({
  texts,
  layout,
  path,
  select,
}: {
  texts: string[];
  layout: string;
  path: string;
  select: (line: string) => void;
}) {
  const rows = useMemo(() => diffRows(texts[0], texts[1]), [texts]);
  if (layout === "content")
    return (
      <div className="ws-pair">
        {texts.map((text, i) => (
          <section key={i}>
            <strong>{i ? "新版" : "原稿"}</strong>
            {text ? <Readable name={path} text={text} /> : <p>无内容</p>}
          </section>
        ))}
      </div>
    );
  if (!rows || rows.length > 6000)
    return <p className="ws-empty">差异较大，请切换到内容对照或在节点本地查看。</p>;
  const cell = (c?: Cell) =>
    c ? (
      <button
        className={"ws-cell " + c.side}
        onClick={() => select((c.side === "old" ? "原稿" : "新版") + " L" + c.line)}
      >
        <span>{c.line}</span>
        <span>{c.side === "same" ? " " : c.side === "old" ? "−" : "+"}</span>
        <code>{c.text || " "}</code>
      </button>
    ) : (
      <span />
    );
  return (
    <div className={"ws-lines " + layout}>
      {rows.map(({ left, right }, idx) => (
        <div key={idx} className={"ws-row " + (left?.side === "same" ? "unchanged" : "")}>
          {cell(left)}
          {cell(right)}
        </div>
      ))}
    </div>
  );
}

function ReviewFile({ desk, source, data }: { desk: Desk; source: Source; data: WorkspaceReview }) {
  const scope = reviewScope(source, data);
  const r = desk.state.reviews[scope] ?? { notes: [], seen: [] };
  const entry = data.entries.find((e) => e.name === r.path) ?? data.entries[0];
  const path = entry.name;
  const seen = r.seen.includes(path);
  const [line, setLine] = useState("");
  const [notesOpen, setNotesOpen] = useState(false);
  const [comment, setComment] = useState("");
  const layout = r.layout ?? (matchMedia("(max-width:940px)").matches ? "single" : "split");
  const version = { ...source, revision: data.head };
  const result = useRead(scope + path, async (signal) => {
    if (entry.binary) throw new Error("二进制内容不支持逐行审查");
    const sides = await Promise.all(
      [true, false].map(async (before) => {
        const res = await desk.read(version, "file", signal, path, before);
        if (res.head !== data.head || res.base !== data.base)
          throw new Error("比较版本已变化，请重新打开变更");
        if (res.content.split("\n").length > 5000) throw new Error("超过 5000 行，请在节点本地审查");
        return res;
      }),
    );
    return { texts: sides.map((s) => s.content), deleted: sides[1].missing };
  });
  const unseen = r.seen.filter((f) => f !== path);
  return (
    <>
      <div className="ws-bar">
        <b>{source.branch ? "分支比较 · 不计入会话" : "本会话变更"}</b>
        <span>
          已看 {r.seen.length} / {data.entries.length}
        </span>
        <Delta {...totals(data)} />
        <button className="ml-auto" onClick={() => setNotesOpen(!notesOpen)}>
          <MessagesSquare />
          审查意见 {r.notes.length}
        </button>
      </div>
      <div className="ws-bar">
        <span>
          {data.base.slice(0, 8)} → {data.head.slice(0, 8)}
        </span>
        <span className="truncate">{data.branch}</span>
        {source.branch ? (
          <button
            onClick={() =>
              desk.open({ kind: "changes", source: runSource(desk.runs.find((x) => x.id === source.runId)!) })
            }
          >
            回到本会话
          </button>
        ) : (
          <button onClick={() => desk.open({ kind: "branches", source })}>比较其他分支</button>
        )}
      </div>
      <div className="ws-bar">
        <select
          aria-label="变更文件"
          value={path}
          onChange={(e) => {
            desk.review(scope, { path: e.target.value });
            setLine("");
            setComment("");
          }}
        >
          {data.entries.map((f) => (
            <option key={f.name} value={f.name}>
              {r.seen.includes(f.name) ? "✓ " : ""}
              {f.name}
            </option>
          ))}
        </select>
        <button onClick={() => desk.review(scope, { seen: seen ? unseen : [...r.seen, path] })}>
          {seen ? <CheckCircle /> : <Circle />}
          {seen ? "已看过" : "标为已看"}
        </button>
      </div>
      <div className="ws-bar">
        {(["single", "split", "content"] as const).map((v, i) => (
          <button key={v} aria-pressed={layout === v} onClick={() => desk.review(scope, { layout: v })}>
            {["单栏", "并排", "内容对照"][i]}
          </button>
        ))}
        <button
          className="ml-auto"
          disabled={result.data?.deleted || entry.binary}
          onClick={() => desk.open({ kind: "file", source: version, path })}
        >
          {result.data?.deleted ? "已删除" : "打开文件"}
        </button>
      </div>
      {notesOpen && (
        <section className="ws-notes">
          {r.notes.length
            ? r.notes.map((n, i) => (
                <div key={i}>
                  <button onClick={() => desk.review(scope, { path: n.path })}>
                    {n.path} · {n.line}
                  </button>{" "}
                  {n.text}
                  <button
                    aria-label="删除意见"
                    onClick={() => desk.review(scope, { notes: r.notes.filter((_, j) => i !== j) })}
                  >
                    <X />
                  </button>
                </div>
              ))
            : "点击差异中的任意行添加意见。已看仅记录审查进度。"}
          {!!r.notes.length && (
            <button
              disabled={desk.locked}
              onClick={() =>
                desk.cite(
                  `[${source.branch ? "分支比较" : "本轮变更"} · ${data.base.slice(0, 8)} → ${data.head.slice(0, 8)}]\n` +
                    r.notes.map((n) => n.path + " · " + n.line + " " + n.text).join("\n"),
                )
              }
            >
              加入当前草稿
            </button>
          )}
        </section>
      )}
      {line && (
        <form
          className="ws-notes"
          onSubmit={(e) => {
            e.preventDefault();
            if (comment.trim()) {
              desk.review(scope, { notes: [...r.notes, { path, line, text: comment.trim() }], seen: unseen });
              setComment("");
              setLine("");
              setNotesOpen(true);
            }
          }}
        >
          <label>
            {line}
            <textarea
              autoFocus
              aria-label="行内意见"
              value={comment}
              onChange={(e) => setComment(e.target.value)}
            />
          </label>
          <button type="submit" disabled={!comment.trim()}>
            保存意见
          </button>
          <button type="button" onClick={() => setLine("")}>
            取消
          </button>
        </form>
      )}
      <div className="ws-scroll" key={path}>
        {result.data ? (
          <Changes texts={result.data.texts} layout={layout} path={path} select={setLine} />
        ) : (
          <Pending {...result} />
        )}
      </div>
      {data.more && <small>仅展示可安全读取的部分文件</small>}
    </>
  );
}

export function Review({ desk, source }: { desk: Desk; source: Source }) {
  const result = useRead(JSON.stringify(source), (s) => desk.read(source, "changes", s));
  if (!result.data) return <Pending {...result} />;
  if (!result.data.entries.length)
    return (
      <p className="ws-empty">{result.data.more ? "变更中没有可安全展示的文件" : "这个版本没有文件变更"}</p>
    );
  return <ReviewFile desk={desk} source={source} data={result.data} />;
}
