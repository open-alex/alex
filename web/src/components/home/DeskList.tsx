import { t } from "@lingui/core/macro";
import { useState, type ReactNode } from "react";
import { Link } from "wouter";
import type { DeskMatter } from "@/api/client";
import { AgentInbox } from "@/components/affect/agent-inbox";
import { Icon } from "@/components/look/Icon";
import { clockTime, waitTime } from "@/lib/workStatus";
import { deskDetail, deskGroups } from "@/lib/desk";
import type { useWork } from "./Side";

type Work = ReturnType<typeof useWork>;
type State = DeskMatter["state"];

/** The Hub groups by identity before we count or fold. All buttons still
 * belong to their original conversations, even when a topic holds several. */
export function DeskList({ work, items, actions }: { work: Work; items: DeskMatter[]; actions: ReactNode[] }) {
  const [more, setMore] = useState<State[]>([]);
  const controls = new Map<string, ReactNode[]>();
  const scope = work.topic?.members;
  const only = !!work.topic && work.view === "list";
  const shown = only ? items.filter((it) => it.thread_id ? scope?.threads.includes(it.thread_id) : it.mission_id && scope?.missions?.includes(it.mission_id)) : items;
  work.owner.rows.forEach(({ item }, i) => {
    if (!item.matter) return;
    const list = controls.get(item.matter) ?? [];
    list.push(actions[i]);
    controls.set(item.matter, list);
  });

  function row(it: DeskMatter) {
    const buttons = controls.get(it.id);
    const path = it.result_id ? "/results/" + it.result_id : it.thread_id ? "/c/" + it.thread_id : "/progress";
    const detail = deskDetail(it);
    const label = <>
      <span title={it.title}>{it.title}</span>
      <time dateTime={it.since} title={waitTime(it.since)}>{clockTime(it.since)}</time>
      {detail && <small title={detail} data-before-live={detail !== it.detail || undefined}>{detail}</small>}
      <Icon name="chev" className="xs" />
    </>;
    return (
      <div key={it.id} data-desk-matter={it.id} data-state={it.state} className="ax-task-row">
        {buttons?.length === 1 ? buttons[0] : buttons?.length ?
          <details open={it.state === "owner"}>
            <summary className="ax-task-label">{it.title}<span>{t`${buttons.length} 项操作`}</span></summary>
            {buttons}
          </details> : it.mission_id && !it.result_id ?
          <button className="ax-task-link" onClick={() => work.pick({ id: it.mission_id!, thread: it.thread_id })}>{label}</button> :
          <Link className="ax-task-link" href={path}>{label}</Link>}
      </div>
    );
  }

  function group({ state, name, items: all }: ReturnType<typeof deskGroups>[number]) {
    if (state === "owner") return (
      <AgentInbox key={state} title={name} count={all.length} data-owner-card>
        <div className="ui-ai__cards">{all.map(row)}</div>
        {!all.length && <p className="companion-quiet-note">{t`没有要你定的`}</p>}
      </AgentInbox>
    );
    if (!all.length) return null;
    const visible = more.includes(state) || state === "doing" ? all : all.slice(0, 5);
    const rows = <>
      {visible.map(row)}
      {visible.length < all.length && <button type="button" className="hm-to ax-task-rest" onClick={() => setMore([...more, state])}>{t`查看全部 · ${all.length}`}</button>}
    </>;
    if (state === "unverified") return (
      <details key={state} data-task-group={state} className="ax-task-other">
        <summary className="ax-task-label"><Icon name="chev" className="xs" />{name}<span>{all.length}</span></summary>
        {rows}
      </details>
    );
    return (
      <section key={state} data-task-group={state} data-doing-card={state === "doing" || undefined} aria-label={name}>
        <div className="ax-task-label"><i aria-hidden="true" />{name}<span>{all.length}</span></div>
        {rows}
      </section>
    );
  }
  return (
    <div className="ax-tasks" data-task-view="list">
      <div className="ax-tasks-top"><span>{t`任务清单`}</span><Link href="/progress" className="hm-to">{t`打开事项页`}</Link></div>
      {work.topic && <div className="ax-task-scope">
        <div role="group" aria-label={t`任务范围`}>
          <button aria-pressed={only} onClick={() => work.pick("list")}>{t`当前话题`}</button>
          <button aria-pressed={!only} onClick={() => work.pick("all")}>{t`全部任务`}</button>
        </div>
        {only && <span>{work.topic.title}</span>}
      </div>}
      {only && !shown.length ? <p role="status">{work.topic?.loading ? t`加载中…` : t`当前话题暂无任务`}</p> : deskGroups(shown).map(group)}
    </div>
  );
}
