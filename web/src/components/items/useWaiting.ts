import { useQuery } from "@tanstack/react-query";
import { useMemo, useRef } from "react";
import { api, type ProgressItem, type ProgressSnapshot } from "@/api/client";
import { useItemActs } from "@/components/items/useItemActs";
import { useToApprove } from "@/components/OwnerList";
import { find, VIEWS, type Item, type ItemState } from "@/lib/items";
import { useGoOn } from "@/lib/useGoOn";
import { ownerKey, useOwnerRows } from "@/lib/useOwnerRows";

/** Where each item belongs, as far as anything says it. */
export function useProjects() {
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects }).data, threads = useQuery({ queryKey: ["threads"], queryFn: api.threads }).data;
  return useMemo(() => {
    const byGoal = new Map(projects?.flatMap((p) => p.mission_ids?.map((id) => [id, p.id] as const) ?? [])), byThread = new Map(threads?.map((th) => [th.ID, th.project]));
    const id = (it: Item) => it.results[0]?.project_id || (it.mission && byGoal.get(it.mission.ID)) || (it.thread && byThread.get(it.thread)?.id) || "";
    const names = new Map([...[...byThread.values()].flatMap((p) => p ? [[p.id, p.name] as const] : []), ...projects?.map((p) => [p.id, p.name] as const) ?? []]);
    return { all: projects ?? [], id, name: (it: Item) => names.get(id(it)) ?? it.ops.find((op) => op.item.project)?.item.project };
  }, [projects, threads]);
}

/** What waits for him, of all items. A row that was dealt with stays a while to say so, also when its item is gone from every list. */
export function useWaiting(items: Item[], data: ProgressSnapshot | undefined, readAt: number, /** The desk puts what is said into its own line at once */ go?: ReturnType<typeof useGoOn>) {
  const whose = useRef(new Map<string, string>()), own = useGoOn(), goOn = go ?? own, acts = useItemActs(data, goOn);
  const rows = useMemo(() => items.filter((it) => (VIEWS.mine as readonly ItemState[]).includes(it.state)).flatMap((it) => it.ops.filter((op) => op.lane === "owner" || op.lane === "interrupted").map((op) => ({ id: it.id, op: { ...op.item, title: it.title } }))), [items]);
  for (const { id, op } of rows) whose.current.set(ownerKey(op), id);
  const owner = useOwnerRows(rows.map((r) => r.op), readAt), approve = useToApprove(owner);
  const of = (row: ProgressItem) => whose.current.get(ownerKey(row)), asking = owner.asking?.item;
  for (const r of owner.rows) if (r.said) acts.dealt.current.add(of(r.item)!);
  return { owner, approve, acts, goOn, of, busy: (id: string) => owner.rows.some((r) => (r.said || r.doing) && of(r.item) === id), 
    /** Whose row it was. What is said without a row is about the one he was last asked about in the dialog. */
    whose: (key?: string) => key ? whose.current.get(key) : asking && (of(asking) ?? find(items, asking.mission_id ?? asking.thread_id)?.id) };
}
export type Waiting = ReturnType<typeof useWaiting>;
