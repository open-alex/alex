import { useRef, useState } from "react";
import { MessageSquare, PanelLeftClose, PanelLeftOpen, Search, X, ChevronDown, Archive } from "lucide-react";
import type { ThreadDTO, MatterDTO, FrontDeskStreamItemDTO } from "../../api/client";
import { activeStates, needsDecision, running } from "../../lib/workStatus";
import { matterStatus, streamStatus } from "../../lib/decisions";
import { formatRelativeTime } from "../../lib/format";

export type MenuData = {
  threads: ThreadDTO[];
  matters: MatterDTO[];
  streams: FrontDeskStreamItemDTO[];
  space: string;
  drafts: Record<string, string>;
  select: (id: string) => void;
};
import "./sessions.css";

export function SessionMenu({
  current,
  select,
  drafts,
  docked,
  space,
  threads,
  matters,
  streams,
}: MenuData & { current: string; docked: boolean }) {
  const [fold, setFold] = useState(() => sessionStorage.getItem("alex.session-menu." + space) === "1");
  const [query, search] = useState("");
  const dialog = useRef<HTMLDialogElement>(null);
  const here = threads.find((t) => t.id === current && t.space_id === space);
  const live = new Map(streams.filter((s) => s.space_id === space).map((s) => [s.id, s]));
  const tasks = new Map(
    matters.filter((m) => m.space_id === space && m.thread_id).map((m) => [m.thread_id, m]),
  );
  const rows = threads
    .filter((t) => t.space_id === space && t.kind !== "main")
    .flatMap((t) => {
      const m = tasks.get(t.id),
        s = live.get(t.id),
        selected = current === t.id;
      if (!selected && [m?.source_channel, t.source_channel].some((ch) => ch?.startsWith("system:")))
        return [];
      const label = m ? matterStatus(m) : s ? streamStatus(s) : "普通对话";
      if (![t.title, t.topic, m?.title, label].join(" ").toLowerCase().includes(query.trim().toLowerCase()))
        return [];
      return [
        {
          ...t,
          selected,
          label,
          archived: t.state === "archived",
          task: m?.title,
          running: s ? running(s) : !!m && activeStates(m).includes("running"),
          needs: s?.group === "needs_you" || (!!m && needsDecision(m)),
        },
      ];
    })
    .sort(
      (a, b) =>
        Number(b.running) - Number(a.running) ||
        Number(b.needs) - Number(a.needs) ||
        b.updated_at.localeCompare(a.updated_at),
    );
  const shown = (t: (typeof rows)[number]) => !t.archived || t.selected || t.needs || t.running;
  const same = (t: (typeof rows)[number]) => t.selected || (!!here?.topic && here.topic === t.topic);
  const groups = [
    { name: here?.topic || "当前会话", rows: rows.filter((t) => shown(t) && same(t)) },
    { name: "其他会话", rows: rows.filter((t) => shown(t) && !same(t)) },
    { name: "已归档", archive: true, rows: rows.filter((t) => !shown(t)) },
  ].filter((g) => g.rows.length);
  const toggle = () => {
    sessionStorage.setItem("alex.session-menu." + space, fold ? "0" : "1");
    setFold(!fold);
  };
  const choose = (id: string) => {
    dialog.current?.close();
    search("");
    if (current !== id) select(id);
  };
  const title = threads.find((t) => t.id === current)?.title;
  function panel(mobile: boolean) {
    return (
      <>
        <div className="quick-head">
          <strong>切换会话</strong>
          <button
            aria-label={mobile ? "关闭会话菜单" : "收起会话菜单"}
            onClick={mobile ? () => dialog.current?.close() : toggle}
          >
            {mobile ? <X /> : <PanelLeftClose />}
          </button>
        </div>
        <label className="quick-search">
          <Search />
          <input
            type="search"
            aria-label="搜索会话或话题"
            placeholder="搜索会话或话题"
            value={query}
            onChange={(e) => search(e.target.value)}
          />
        </label>
        <div className="quick-groups">
          {groups.map((group) => {
            const list = group.rows.map((t) => (
              <button
                key={t.id}
                className="quick-option"
                aria-current={t.selected ? "page" : undefined}
                title={t.title + (t.task ? " · " + t.task : "")}
                onClick={() => choose(t.id)}
              >
                <span className="quick-label">
                  {t.archived ? <Archive /> : <MessageSquare />}
                  <strong>{t.title}</strong>
                </span>
                <span className="quick-desc">
                  <span className={t.running ? "quick-running" : t.needs ? "quick-attention" : ""}>
                    {drafts[t.id]?.trim() ? "草稿 · " : ""}
                    {t.label}
                    {t.archived ? " · 归档" : ""}
                  </span>
                  <time>{formatRelativeTime(t.updated_at)}</time>
                </span>
              </button>
            ));
            return group.archive ? (
              <details key="archive" open={!!query.trim()}>
                <summary>
                  <ChevronDown />
                  已归档 · {group.rows.length}
                </summary>
                {list}
              </details>
            ) : (
              <section key={group.rows[0].id}>
                <h3>
                  {group.name} <span>{group.rows.length}</span>
                </h3>
                {list}
              </section>
            );
          })}
          {!groups.length && <p>没有匹配的会话</p>}
        </div>
      </>
    );
  }
  return (
    <div className={"quick-rail" + (fold ? " quick-fold" : "") + (docked ? " quick-docked" : "")}>
      <nav aria-label="会话快捷切换">{panel(false)}</nav>
      <button
        className="quick-expand"
        aria-label="展开会话菜单"
        title="展开会话菜单"
        onClick={() =>
          docked && matchMedia("(max-width:1530px)").matches ? dialog.current?.showModal() : toggle()
        }
      >
        <PanelLeftOpen />
      </button>
      <button className="quick-mobile" aria-label="切换当前会话" onClick={() => dialog.current?.showModal()}>
        <PanelLeftOpen />
        切换会话 <strong>{title}</strong>
        <ChevronDown />
      </button>
      <dialog ref={dialog} aria-label="会话快捷切换" onClose={() => search("")}>
        {panel(true)}
      </dialog>
    </div>
  );
}
