import { Publishing, type Releases } from "./Publishing";
import { DeskSummary, EmptyWork } from "./DeskSummary";
import { Fold } from "@/components/look/Fold";
import "./now-rail.css";
import { t } from "@lingui/core/macro";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { Link } from "wouter";
import type { DeskMatter, ProgressItem } from "@/api/client";
import { DeleteMission } from "@/components/DeleteMission";
import { AgentInbox } from "@/components/affect/agent-inbox";
import { Icon } from "@/components/look/Icon";
import { goesOn } from "@/lib/workStatus";
import { deskNames } from "@/lib/desk";
import { DeskNote } from "./DeskNote";
import { useDeskActions } from "./DeskActions";
import type { useWork } from "./Side";

type Work = ReturnType<typeof useWork>;
type State = DeskMatter["state"];

/** The Hub groups by identity before we count or fold. All buttons still
 * belong to their original conversations, even when a topic holds several. */
export function DeskList({ work, items, actions = [], live, releases }: { releases?: Releases; work: Work; items: DeskMatter[]; actions?: ReactNode[]; live?: (controls: (item: ProgressItem) => ReactNode, remaining: ReactNode[]) => ReactNode }) {
  const running = releases?.active.length ?? 0;
  const [more, setMore] = useState<State[]>([]);
  const controls = new Map<string, ReactNode[]>();
  const scope = work.topic?.members;
  const only = !!work.topic && work.view === "list";
  const inInbox = new Set(live ? [...work.waits, ...work.owner.rows.map(row => row.item)].map(it => it.matter) : []);
  const scoped = only ? items.filter((it) => it.thread_id ? scope?.threads.includes(it.thread_id) : it.mission_id && scope?.missions?.includes(it.mission_id)) : items;
  const shown = live ? scoped.filter(it => it.state !== "doing" && !inInbox.has(it.id)) : scoped;
  const settle = useDeskActions(work, scoped);
  const alert = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (settle.errors.length) alert.current?.scrollIntoView({ block: "nearest" });
  }, [settle.errors]);
  const byId = new Map(scoped.map(it => [it.id, it]));
  if (!live) work.owner.rows.forEach(({ item }, i) => {
    if (!item.matter) return;
    const list = controls.get(item.matter) ?? [];
    list.push(actions[i]);
    controls.set(item.matter, list);
  });

  function row(it: DeskMatter) {
    if (it.remainder || it.classified) return <DeskNote rail key={it.id} item={it} actions={settle} />;
    const buttons = controls.get(it.id);
    const path = it.result_id ? "/missions/" + it.result_id : it.thread_id ? "/c/" + it.thread_id : "/missions";
    const label = <DeskSummary item={it} />;
    return (
      <div key={it.id} data-desk-matter={it.id} data-remainder={it.remainder} data-progress-card={it.state === "idle" || undefined} data-state={it.state} className="ax-task-row">
        {buttons?.length === 1 ? buttons[0] : buttons?.length ?
          <details open={it.state === "owner"}>
            <summary className="ax-task-label">{it.title}<span>{t`${buttons.length} 项操作`}</span></summary>
            {buttons}
          </details> : it.mission_id && !it.result_id ?
          <button className="ax-task-link" aria-label={t`查看任务：${it.title}`} onClick={() => work.pick({ id: it.mission_id!, thread: it.thread_id, fromList: only ? "list" : "all" })}>{label}</button> :
          <Link className="ax-task-link" href={path}>{label}</Link>}
        {settle.controls(it)}
        {it.state === "idle" && it.mission_id && <DeleteMission id={it.mission_id} title={it.title} icon="side" />}
      </div>
    );
  }

  function group(state: State, name: string, all: DeskMatter[], queue?: ReactNode) {
    const extra = state === "doing" ? running : 0;
    if (!all.length && !extra) return null;
    const expanded = more.includes(state);
    const limit = ["failed", "replied", "delivered"].includes(state) ? 3 : 5;
    const rest = all.length - limit;
    const show = () => setMore(open => open.includes(state) ? open : [...open, state]);
    const rows = <>
      {all.slice(0, limit).map(row)}
      {rest > 0 && <>
        <Fold open={expanded} part="desk-more">{all.slice(limit).map(row)}</Fold>
        <button type="button" className="hm-to ax-task-rest desk-more" aria-expanded={expanded}
          onClick={() => expanded ? setMore(more.filter(key => key !== state)) : show()}>
          {expanded ? t`收起` : t`另外 ${rest} 件`}<Icon name="chev" className="xs" />
        </button>
      </>}
    </>;
    if (state === "owner") return (
      <AgentInbox key={state} title={name} count={all.length} data-owner-card>
        {settle.whole(all, show)}
        <div className="ui-ai__cards">{rows}</div>
      </AgentInbox>
    );
    return (
      <details key={state} open={state !== "answer_only"} data-task-group={state} className="ax-task-other" data-doing-card={state === "doing" || undefined}>
        <summary className="ax-task-label"><Icon name="chev" className="xs" />{name}<span>{all.length + extra}</span>
          {state === "delivered" && settle.readAll(all)}
        </summary>
        {settle.whole(all, show)}
        {rows}
        {queue}
      </details>
    );
  }
  const names = deskNames();
  const review = shown.filter(it => it.state === "replied" || it.state === "unverified" || it.state === "delivered" && !it.released);
  const owner = shown.filter(it => it.state === "owner");
  const doing = shown.filter(it => it.state === "doing");
  const receipts = shown.filter(it => it.released);
  return (
    <div className="ax-tasks" data-task-view="list">
      <div className="ax-tasks-top">{work.data?.home ?
        <button className="hm-to ax-task-rest" onClick={() => work.pick("list")}>{t`任务清单`}</button> :
        <span>{t`任务清单`}</span>}{settle.batch}<Link href="/missions" className="hm-to">{t`打开事项页`}</Link></div>
      {settle.errors.length > 0 && <div role="alert" ref={alert}>{settle.errors.map((error, i) => <p key={i}>{error}</p>)}</div>}
      {work.topic && <div className="ax-task-scope">
        <div role="group" aria-label={t`任务范围`}>
          <button aria-pressed={only} onClick={() => work.pick("list")}>{t`当前话题`}</button>
          <button aria-pressed={!only} onClick={() => work.pick("all")}>{t`全部任务`}</button>
        </div>
        {only && <span>{work.topic.title}</span>}
      </div>}
      {only && !shown.length ? <><p role="status">{work.topic?.loading ? t`加载中…` : t`当前话题暂无任务`}</p><Publishing of={releases} /></> : <>
        {live?.(item => {
          const it = item.matter && byId.get(item.matter);
          return it && settle.controls(it, goesOn(item));
        }, shown.filter(it => it.state === "owner" && (it.remainder || it.classified)).map(row)) ?? <>
          {!owner.length && !doing.length && !running && <EmptyWork />}
          {group("owner", names.owner, owner)}
          <Publishing of={releases}>{queue => group("doing", names.doing, doing, queue)}</Publishing>
        </>}
        {group("waiting", names.waiting, shown.filter(it => it.state === "waiting"))}
        {group("failed", t`没做完`, shown.filter(it => ["failed", "idle", "undelivered"].includes(it.state)))}
        {group("replied", t`待你看`, review)}
        {group("delivered", names.delivered, receipts)}
        {group("answer_only", names.answer_only, shown.filter(it => it.state === "answer_only"))}
      </>}
    </div>
  );
}
