import { t } from "@lingui/core/macro";
import { Link } from "wouter";
import type { DeskMatter, ProgressSnapshot } from "@/api/client";
import { plain } from "@/lib/plain";
import { useGoOn } from "@/lib/useGoOn";
import { clockTime, waitTime } from "@/lib/workStatus";
import { useDeskActions } from "./DeskActions";
import { DeskSources } from "./DeskSources";
import { DeskSummary } from "./DeskSummary";
import "./desk-note.css";

type Actions = ReturnType<typeof useDeskActions>;

/** A title of more than two lines here says what is asked by itself. The line of the answer that is nearest to it only says so again. */
const SAYS_IT = 40;

export function DeskNote({ item, actions, rail }: { item: DeskMatter; actions: Actions; rail?: boolean }) {
  const path = (reply?: string) => "/c/" + item.thread_id + (reply ? "?reply=" + encodeURIComponent(reply) : "");
  return (
    <div data-desk-matter={item.id} data-remainder={item.remainder} data-state={item.state} className="ax-task-row desk-note">
      <Link className="ax-task-link" href={path(item.reply)}>
        {rail && item.state === "replied" ? <DeskSummary item={item} /> : <>
          <span title={item.title}>{item.title}</span>
          <time dateTime={item.since} title={waitTime(item.since)}>{clockTime(item.since)}</time>
          {item.source && item.source !== item.title && !item.same && <small className="desk-source" title={item.source}>{item.source}</small>}
          {item.quote && item.quote !== item.title && item.title.length <= SAYS_IT && <q title={item.quote}>{plain(item.quote)}</q>}
          {!item.classified && item.detail && <small title={item.detail}>{item.detail}</small>}
        </>}
      </Link>
      {item.same && <div className="px-2 pb-1"><DeskSources item={item} /></div>}
      {actions.controls(item)}
      {!!item.history?.length && <details>
        <summary>{t`之前的说法`} · {item.history.length}</summary>
        {item.history.map(old => <Link key={old.id} href={path(old.reply)}>{old.title}</Link>)}
        {!item.same && actions.split(item)}
      </details>}
    </div>
  );
}

export function DeskNotes({ data, items }: { data: ProgressSnapshot; items: DeskMatter[] }) {
  const actions = useDeskActions({ data, onGoOn: useGoOn() }, items);
  return <>
    {actions.errors.map((error, i) => <p role="alert" key={i}>{error}</p>)}
    {items.map(item => <DeskNote key={item.id} item={item} actions={actions} />)}
  </>;
}
