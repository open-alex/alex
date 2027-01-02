import { t } from "@lingui/core/macro";
import { useState } from "react";
import { api, type DeskMatter, type ProgressSnapshot } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Flex } from "@/components/kit/layout";
import { useRefreshWork } from "@/components/MissionActions";
import type { useGoOn } from "@/lib/useGoOn";

interface Work { data?: ProgressSnapshot; onGoOn: ReturnType<typeof useGoOn> }

export type Action = "complete" | "shelve" | "continue" | "split";
/** What can be settled from a list. What waits for him or runs is answered where it says what it is about. */
export const eligible = (it: DeskMatter) => !!it.remainder || !!it.classified || !["owner", "doing"].includes(it.state) && !!(it.revision || it.input || it.result_id);
/** Exactly the version that was on the screen. */
export const deskKey = (it: DeskMatter): string => [it.id, it.version, it.input, it.revision, it.since, ...it.same?.map(deskKey) ?? []].join("/");

/** One of them, as it was on the screen: what changed in between is refused by the Hub. */
export async function runDesk(work: Work, it: DeskMatter, action: Action) {
  const id = it.mission_id;
  if (action === "continue") {
    if (it.thread_id) return it.remainder ? work.onGoOn(it.thread_id, t`继续处理「${it.title}」`, true) : work.onGoOn(it.thread_id);
    if (id) await api.instructMission(id, { instruction: t`继续`, request_id: crypto.randomUUID(), resume: true });
  } else if (it.remainder && it.thread_id) {
    await api.changeThread(it.thread_id, { settle: action, remainder_id: it.id, remainder_version: it.version, same: it.same?.map((one) => ({ thread_id: one.thread_id!, remainder_id: one.id, remainder_version: one.version! })) });
  } else if (action === "split") {
    return;
  } else if (id && it.revision) {
    // Never confirm criteria unseen. The existing review pane handles those.
    const wait = work.data?.waiting.find(w => w.matter === it.id);
    await api.changeMission(id, it.revision, {
      action, checked: action === "complete" ? [] : undefined, expected_input: it.input ?? "", expected_wait: wait?.wait_id,
    });
  } else if (it.result_id) {
    await api.changeResult(it.result_id, { closed: action === "complete" ? "done" : "dropped" });
  } else if (it.thread_id && it.input) {
    await api.changeThread(it.thread_id, { settle: action, input: it.input });
  }
}

export function useDeskActions(work: Work, items: DeskMatter[]) {
  const [selection, select] = useState<string[] | null>(null);
  const [busy, pending] = useState(false);
  const [errors, report] = useState<string[]>([]);
  const refresh = useRefreshWork();
  // Keep a selection attached to exactly the version that was on screen.
  const selected = items.filter(it => eligible(it) && selection?.includes(deskKey(it)));

  async function apply(rows: DeskMatter[], action: Action) {
    if (busy || !rows.length) return;
    pending(true);
    report([]);
    const failed: string[] = [];
    const retry: string[] = [];
    try {
      for (const it of rows) {
        try { await runDesk(work, it, action); }
        catch (error) {
          failed.push(it.title + " · " + (error as Error).message);
          retry.push(deskKey(it));
        }
      }
      await refresh();
      report(failed);
      select(selection && retry.length ? retry : null);
    } finally { pending(false); }
  }

  const act = (rows: DeskMatter[], action: Action, name: string, variant?: "ghost") =>
    <Button size="xs" variant={variant} disabled={busy || !rows.length} onClick={() => void apply(rows, action)}>{name}</Button>;
  const batch = items.some(eligible) && (selection ?
    <Flex wrap className="text-xs" data-desk-batch>
      <span>{t`已选 ${selected.length} 件`}</span>{act(selected, "complete", t`完成`)}{act(selected, "shelve", t`放下`, "ghost")}
      <Button size="xs" variant="ghost" disabled={busy} onClick={() => select(null)}>{t`取消`}</Button>
    </Flex> :
    <button type="button" className="hm-to ax-task-rest" disabled={busy} onClick={() => select([])}>{t`批量处理`}</button>);
  function controls(it: DeskMatter, hasContinue = false) {
    if (!eligible(it)) return null;
    const id = deskKey(it);
    return <Flex wrap className="gap-1.5 px-2 pt-1 pb-2 text-xs" data-desk-acts>
      {selection ? <label>
        <input type="checkbox" aria-label={it.title} checked={selection.includes(id)} disabled={busy}
          onChange={e => select(e.target.checked ? [...selection, id] : selection.filter(k => k !== id))} />
        {t`选择`}
      </label> : <>
        {act([it], "complete", t`完成`)}
        {/* Which of several conversations is to go on, he says there. */}
        {!hasContinue && !it.same && (it.thread_id || it.revision) && act([it], "continue", t`继续`)}
        {act([it], "shelve", t`放下`, "ghost")}
      </>}
    </Flex>;
  }
  const split = (it: DeskMatter) => <button type="button" disabled={busy} onClick={() => void apply([it], "split")}>{t`拆开`}</button>;
  /** In a batch: a whole group at once, also what is folded away. The count says how many. */
  function whole(rows: DeskMatter[], onAll: () => void) {
    const keys = rows.filter(eligible).map(deskKey);
    if (!selection || keys.length < 2) return null;
    const all = keys.every(k => selection.includes(k));
    return <button type="button" className="hm-to ax-task-rest" data-desk-whole disabled={busy} onClick={() => {
      const others = selection.filter(k => !keys.includes(k));
      select(all ? others : [...others, ...keys]);
      if (!all) onAll(); // he sees what he has ticked
    }}>{all ? t`取消全选` : t`全选 ${keys.length} 件`}</button>;
  }
  const readAll = (rows: DeskMatter[]) => !selection && rows.some(eligible) &&
    <button type="button" className="hm-to ax-task-rest" disabled={busy} onClick={() => void apply(rows, "complete")}>{t`都看过了`}</button>;
  return { batch, controls, errors, split, whole, readAll };
}
