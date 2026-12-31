import { ReviewLines } from "@/components/MilestoneEvidence";
import { t } from "@lingui/core/macro";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Link } from "wouter";
import type { DeskMatter, ProgressSnapshot, ListedResult } from "@/api/client";
import { OwnerAsk } from "@/components/OwnerAsk";
import { linkClass, OwnerList, OwnerReceipt, ProgressCard } from "@/components/OwnerList";
import { ResultRow } from "@/components/results/ResultRow";
import { deskDetail, deskGroups } from "@/lib/desk";
import { DeskNotes } from "@/components/home/DeskNote";
import { useGoOn } from "@/lib/useGoOn";
import { useOwnerRows } from "@/lib/useOwnerRows";
import { clockTime, forOwner, waitTime } from "@/lib/workStatus";

const aliases: Record<string, string> = { outcome_unknown: "failed", waiting: "doing", done: "delivered" };

/** A matter may have several operations or no progress item at all. Only
 * the desk decides which group it belongs to and how many to count. */
export function DeskProgress({ data, items, results, now, show }: {
  data: ProgressSnapshot; items: DeskMatter[]; results: ListedResult[]; now: number; show: string | null;
}) {
  const [opened, setOpened] = useState<string[]>([]);
  const target = useRef<HTMLElement>(null);
  const goOn = useGoOn();
  const byID = new Map(items.map((it) => [it.id, it]));
  const products = new Map(results.map((r) => [r.id, r]));
  const actions = forOwner(data).flatMap((it) => {
    const matter = it.matter && byID.get(it.matter);
    return matter ? [{ ...it, title: matter.title }] : [];
  });
  const owner = useOwnerRows(actions, now);
  const sought = show && (aliases[show] ?? show);
  useLayoutEffect(() => { target.current?.scrollIntoView({ block: "start" }); }, [sought]);

  function board(buttons: ReactNode[]) {
    const controls = new Map<string, ReactNode[]>();
    function add(id: string, node: ReactNode) {
      const rows = controls.get(id) ?? [];
      rows.push(node);
      controls.set(id, rows);
    }
    owner.rows.forEach(({ item }, i) => { if (item.matter) add(item.matter, buttons[i]); });
    for (const lane of ["doing", "waiting"] as const) {
      for (const item of data[lane]) {
        const matter = item.matter && byID.get(item.matter);
        if (!matter) continue;
        add(matter.id, <ProgressCard key={[lane, item.thread_id, item.wait_id, item.mission_id, item.limit].join(" ")}
          item={{ ...item, title: matter.title }} lane={lane} condition={data.conditions?.find((w) => w.id === item.wait_id)}
          canAnswer={data.can_answer} now={now} ask={owner.ask} onReceipt={owner.setReceipt} />);
      }
    }
    // Keep mission details and checklists on the specific conversation
    // selected by the desk, even if several conversations share its topic.
    for (const lane of ["replied", "done", "idle"] as const) {
      for (const item of data[lane] ?? []) {
        const matter = item.matter && byID.get(item.matter);
        if (!matter || matter.result_id || controls.has(matter.id) ||
            matter.thread_id !== item.thread_id || matter.mission_id !== item.mission_id) continue;
        add(matter.id, <ProgressCard key={matter.id} lane={lane}
          item={{ ...item, title: matter.title, outcome: deskDetail(matter), live: undefined }}
          canAnswer={data.can_answer} now={now} ask={owner.ask} />);
      }
    }
    function row(matter: DeskMatter) {
      if (matter.remainder || matter.classified) return <DeskNotes key={matter.id} data={data} items={[matter]} />;
      const cards = controls.get(matter.id);
      const result = matter.result_id && products.get(matter.result_id);
      const detail = deskDetail(matter);
      const path = matter.result_id ? "/results/" + matter.result_id : matter.mission_id ? "/missions/" + matter.mission_id : matter.thread_id ? "/c/" + matter.thread_id : "/c";
      return (
        <div key={matter.id} data-desk-matter={matter.id} data-state={matter.state}>
          {cards ?? (result ? <ResultRow result={result} matter={matter} /> : (
            <Link className="ws-row" href={path}>
              <div className="ws-row-main">
                <strong>{matter.title}</strong>
                {detail && <p title={detail}>{detail}</p>}
                <ReviewLines note={matter} />
              </div>
              <time className="ws-item-at" dateTime={matter.since} title={waitTime(matter.since)}>{clockTime(matter.since)}</time>
            </Link>
          ))}
        </div>
      );
    }
    return deskGroups(items).map(({ state, name, items: all }) => {
      if (!all.length) return state === "owner" && !items.length
        ? <p key={state} className="ws-none" data-owner-none>{t`没有等你的事，也没有在做的`}</p> : null;
      if (state === "answer_only") return <details key={state} className="ws-foot ws-lane" data-progress-group={state}>
        <summary>{name} · {all.length}</summary>{all.map(row)}
      </details>;
      const label = state === "replied" ? t`待你看` : state === "failed" ? t`没做完` : name;
      const visible = state === sought || opened.includes(state) || state === "doing" ? all : all.slice(0, 5);
      return (
        <section key={state} aria-label={label} data-progress-group={state} className="ws-lane min-w-0" ref={state === sought ? target : undefined}>
          <h2>{label}<span className="font-normal tabular-nums text-[var(--ink-3)]">{all.length}</span></h2>
          <div data-progress-lane={state}>{visible.map(row)}</div>
          {visible.length < all.length && <button type="button" className={linkClass + " mt-2 px-1"} onClick={() => setOpened([...opened, state])}>{t`查看全部 · ${all.length}`}</button>}
        </section>
      );
    });
  }
  return (
    <div data-progress-board className="min-w-0">
      <OwnerAsk owner={owner} data={data} />
      <OwnerList owner={owner} data={data} now={now} onGoOn={(item) => goOn(item.thread_id!)} arrange={board} />
      <OwnerReceipt owner={owner} />
    </div>
  );
}
