import { useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  FileText,
  Files,
  FolderOpen,
  GitBranch,
  GitCompare,
  History,
  Laptop,
  Maximize2,
  Minimize2,
  PanelRightClose,
  Plus,
  X,
} from "lucide-react";
import { type Page, type Desk, type Source, tabKey, runSource, useRead, Pending } from "./session";
import { Review } from "./Review";
import { Viewer } from "./Viewer";
import { maxBytes } from "./documents";

type GitTab = Extract<Page, { source: Source }>;
function Browser({ desk, tab }: { desk: Desk; tab: GitTab }) {
  const { source, kind } = tab;
  const result = useRead(tabKey(tab), (s) => desk.read(source, kind, s, tab.path));
  const [query, setQuery] = useState("");
  const [target, choose] = useState("");
  const [base, setBase] = useState("");
  if (!result.data) return <Pending {...result} />;
  const { entries, branch, more, head } = result.data;
  const current = target || branch || entries[0]?.name;
  const from =
    base ||
    entries.find((e) => e.name === "main" && e.name !== current)?.name ||
    entries.find((e) => e.name !== current)?.name;
  const root = runSource(desk.runs.find((r) => r.id === source.runId)!);
  const browse = (src: Source) =>
    desk.open(tab.path ? { kind: "file", source: src, path: tab.path } : { kind: "tree", source: src });
  const openRevision = (revision: string) => browse({ ...source, revision });
  return (
    <>
      {kind === "branches" && (
        <>
          <div className="ws-bar">
            <b>本地分支</b>
            <span>只读 · 不切换节点工作树</span>
          </div>
          <div className="ws-bar">
            <select aria-label="基准分支" value={from} onChange={(e) => setBase(e.target.value)}>
              {entries.map((e) => (
                <option key={e.name}>{e.name}</option>
              ))}
            </select>
            →
            <select aria-label="目标分支" value={current} onChange={(e) => choose(e.target.value)}>
              {entries.map((e) => (
                <option key={e.name}>{e.name}</option>
              ))}
            </select>
            <button
              disabled={!from || !current || from === current}
              onClick={() => desk.open({ kind: "changes", source: { ...root, base: from, branch: current } })}
            >
              比较变更
            </button>
          </div>
        </>
      )}
      <div className="ws-bar">
        <input
          type="search"
          value={query}
          placeholder={kind === "tree" ? "筛选文件路径" : kind === "history" ? "筛选提交" : "筛选分支"}
          onChange={(e) => setQuery(e.target.value)}
        />
        <small>{head.slice(0, 8)}</small>
      </div>
      <div className="ws-scroll ws-list">
        {entries
          .filter((e) => (e.name + e.revision).toLowerCase().includes(query.toLowerCase()))
          .map((e) =>
            kind === "branches" ? (
              <div key={e.name} className="ws-bar">
                <button aria-pressed={current === e.name} onClick={() => choose(e.name)}>
                  <GitBranch />
                  <span className="truncate">{e.name}</span>
                </button>
                <small>{e.revision.slice(0, 8)}</small>
                <button
                  onClick={() =>
                    desk.open({ kind: "history", source: { ...root, branch: e.name, revision: e.revision } })
                  }
                >
                  历史
                </button>
                <button onClick={() => browse({ ...root, branch: e.name, revision: e.revision })}>
                  文件
                </button>
              </div>
            ) : (
              <button
                key={e.revision || e.name}
                onClick={() =>
                  kind === "tree"
                    ? desk.open({ kind: "file", path: e.name, source: { ...source, revision: head } })
                    : openRevision(e.revision)
                }
              >
                {kind === "tree" ? <FileText /> : <History />}
                {e.name} <small>{e.revision.slice(0, 8)}</small>
              </button>
            ),
          )}
        {!entries.length && <p className="ws-empty">此版本没有可展示的记录</p>}
        {more && <small>仅展示可安全读取的部分结果</small>}
      </div>
    </>
  );
}

function label(t: Page) {
  switch (t.kind) {
    case "home":
      return "会话文件";
    case "local":
      return t.file.name;
    case "attachment":
      return t.doc.name;
    case "file":
      return t.path.split("/").at(-1);
    case "history":
      return "提交历史";
    case "changes":
      return t.source.branch ? "分支比较" : "变更";
    case "branches":
      return "Git 分支";
    case "tree":
      return "仓库文件";
  }
}

function Home({ desk, local }: { desk: Desk; local: () => void }) {
  return (
    <div className="ws-scroll ws-list">
      <h3>本会话文件</h3>
      {desk.error && <p>{desk.error}</p>}
      {desk.docs.map((doc) => (
        <button key={doc.id} onClick={() => desk.open({ kind: "attachment", doc })}>
          <FileText />
          {doc.name}
        </button>
      ))}
      {!desk.runs.length && <p className="ws-empty">本会话没有可审查的 Git 快照</p>}
      {desk.runs.map((run) => (
        <div className="ws-run" key={run.id}>
          <small>
            {run.created_at && new Date(run.created_at).toLocaleString()} · {run.id.slice(-8)} ·{" "}
            {run.harness_instance_id}
          </small>
          <p className="line-clamp-2">{run.summary || run.prompt || run.state}</p>
          <div className="ws-bar">
            {(["changes", "tree", "branches"] as const).map((kind, i) => (
              <button key={kind} onClick={() => desk.open({ kind, source: runSource(run) })}>
                {["本轮变更", "浏览文件", "Git 分支"][i]}
              </button>
            ))}
          </div>
        </div>
      ))}
      <button onClick={local}>
        <Laptop />
        本地预览 · 不上传
      </button>
    </div>
  );
}

export default function Dock({ desk }: { desk: Desk }) {
  const { active: tab, state } = desk;
  const dock = useRef<HTMLElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const [error, setError] = useState("");
  const key = state.active;
  const local = () => input.current?.click();
  const source = tab && "source" in tab ? tab.source : desk.runs[0] && runSource(desk.runs[0]);
  const run = desk.runs.find((r) => r.id === source?.runId);
  const root = run && runSource(run);
  const width = (n: number) => desk.patch({ width: Math.min(70, Math.max(34, n)) });
  const offsets = useRef({ ...state.offsets });
  useLayoutEffect(() => {
    const node = dock.current!;
    node.querySelector('[aria-current="page"]')?.scrollIntoView({ inline: "nearest", block: "nearest" });
    const restore = () => {
      const el = node.querySelector(".ws-scroll");
      if (el && offsets.current[key]) el.scrollTop = offsets.current[key];
    };
    restore();
    const obs = new MutationObserver(restore);
    obs.observe(node, { childList: true, subtree: true });
    return () => {
      obs.disconnect();
      desk.patch({ offsets: offsets.current });
    };
  }, [key]);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !document.querySelector("dialog[open],[role=dialog]")) {
        if (state.wide) desk.patch({ wide: false });
        else desk.hide();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [desk, state.wide]);
  return (
    <section
      ref={dock}
      className={"ws-dock " + (state.wide ? "ws-wide" : "")}
      style={{ flexBasis: state.width + "%" }}
      aria-label="当前会话的右侧标签页"
      onScrollCapture={(e) => {
        const target = e.target as HTMLElement;
        if (target.classList.contains("ws-scroll")) {
          offsets.current = { ...offsets.current, [key]: target.scrollTop };
        }
      }}
    >
      <div
        role="separator"
        tabIndex={0}
        aria-label="调整右侧宽度"
        aria-orientation="vertical"
        aria-valuenow={state.width}
        aria-valuemin={34}
        aria-valuemax={70}
        className="ws-resize"
        onPointerDown={(e) => e.currentTarget.setPointerCapture(e.pointerId)}
        onPointerMove={(e) => {
          if (e.currentTarget.hasPointerCapture(e.pointerId)) {
            const rect = dock.current!.parentElement!.getBoundingClientRect();
            width(Math.round((100 * (rect.right - e.clientX)) / rect.width));
          }
        }}
        onDoubleClick={() => width(55)}
        onKeyDown={(e) => {
          if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
            e.preventDefault();
            width(state.width + (e.key === "ArrowLeft" ? 3 : -3));
          }
        }}
      />
      <div className="ws-tabs">
        <div className="ws-flow">
          {state.tabs.map((t) => {
            const id = tabKey(t);
            return (
              <div key={id} className="ws-tab" aria-current={id === key ? "page" : undefined}>
                <button
                  title={
                    "source" in t
                      ? [t.path || label(t), t.source.runId, t.source.revision].filter(Boolean).join(" · ")
                      : label(t)
                  }
                  onClick={() => desk.open(t)}
                >
                  {t.kind === "changes" ? (
                    <GitCompare />
                  ) : t.kind === "branches" ? (
                    <GitBranch />
                  ) : (
                    <FileText />
                  )}
                  <span className="truncate">{label(t)}</span>
                </button>
                <button aria-label={"关闭 " + label(t)} onClick={() => desk.close(t)}>
                  <X />
                </button>
              </div>
            );
          })}
        </div>
        <button title="打开会话文件" onClick={() => desk.open({ kind: "home" })}>
          <Plus />
        </button>
        <button
          className="ws-expand"
          title={state.wide ? "恢复分栏" : "放大右侧"}
          onClick={() => desk.patch({ wide: !state.wide })}
        >
          {state.wide ? <Minimize2 /> : <Maximize2 />}
        </button>
        <button title="收起右侧" onClick={desk.hide}>
          <PanelRightClose />
        </button>
      </div>
      <div className="ws-bar">
        <button title="会话文件与运行快照" onClick={() => desk.open({ kind: "home" })}>
          <Files />
          文件
        </button>
        {root && (
          <>
            <button title="浏览仓库文件" onClick={() => desk.open({ kind: "tree", source: source! })}>
              <FolderOpen />
            </button>
            <button title="Git 分支" onClick={() => desk.open({ kind: "branches", source: root })}>
              <GitBranch />
              <span className="truncate">{source?.branch || "Git 分支"}</span>
            </button>
            <button onClick={() => desk.open({ kind: "changes", source: root })}>
              <GitCompare />
              变更
            </button>
          </>
        )}
        <button className="ml-auto" title="本地预览" onClick={local}>
          <Laptop />
        </button>
        <input
          ref={input}
          hidden
          type="file"
          onChange={(e) => {
            const file = e.target.files?.[0];
            e.target.value = "";
            if (!file) return;
            if (file.size > maxBytes) {
              setError("请选择 5 MB 以内的文件");
              return;
            }
            setError("");
            desk.open({ kind: "local", file, version: String(performance.now()) });
          }}
        />
      </div>
      {error && <small role="alert">{error}</small>}
      {!tab || tab.kind === "home" ? (
        <Home desk={desk} local={local} />
      ) : "source" in tab && !run ? (
        <p className="ws-empty">此运行快照已不可用</p>
      ) : tab.kind === "changes" ? (
        <Review key={key} source={tab.source} desk={desk} />
      ) : tab.kind === "attachment" || tab.kind === "file" || tab.kind === "local" ? (
        <Viewer key={tab.kind === "local" ? tab.version : key} desk={desk} tab={tab} />
      ) : (
        <Browser key={key} tab={tab} desk={desk} />
      )}
    </section>
  );
}
