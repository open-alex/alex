import { t } from "@lingui/core/macro";
import { useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { api, type ProgressSnapshot } from "@/api/client";
import { deskKey, eligible, runDesk } from "@/components/home/DeskActions";
import { useRefreshWork } from "@/components/MissionActions";
import { toast } from "@/components/shell/Toast";
import type { Item } from "@/lib/items";
import { useGoOn } from "@/lib/useGoOn";
import { goesOn } from "@/lib/workStatus";

export type ItemAct = "complete" | "continue" | "shelve" | "archive" | "reopen";
const seen = (it: Item) => it.ops.find((op) => (op.lane === "owner" || op.lane === "interrupted") && goesOn(op.item) && op.item.message_id)?.item;
const ended = (it: Item) => !!it.mission && ["completed", "archived"].includes(it.mission.Status);

/** What his word can do to an item as it is. Where the Hub has to be told which version he saw, that version is sent along. */
export function can(it: Item, act: ItemAct): boolean {
  if (act === "archive") return !!it.mission && it.mission.Status !== "archived" && it.state !== "doing";
  if (act === "reopen") return ended(it) || !it.mission && !it.desk && it.results.length > 0 && it.results.every((r) => r.closed);
  if (it.broke) return act === "continue";
  if (it.state === "off" || ended(it)) return false;
  // What was sorted out of a reply for him to settle can also go on as it is.
  if (act === "continue" && it.state === "you") return !!it.desk?.remainder && !it.desk.same && !it.ops.length && eligible(it.desk);
  if (act === "continue") return !["you", "doing", "done", "todo"].includes(it.state) && !it.ops.some((op) => op.item.wait_id) && !!(it.desk ? it.desk.thread_id || it.desk.revision : it.mission ? it.mission.Status === "paused" || it.state === "stuck" || it.state === "review" : seen(it));
  if (it.desk) return eligible(it.desk) || act === "shelve" && !!seen(it);
  if (["you", "doing"].includes(it.state)) return false;
  if (act === "shelve" && seen(it)) return true;
  return !!it.mission || it.results.some((r) => !r.closed);
}
/** Ticked as it stood on the screen. Once it has changed, it is no longer ticked. */
export const itemKey = (it: Item) => [it.id, it.state, it.desk ? deskKey(it.desk) : it.mission?.CurrentRevisionNo ?? "", it.ops.map((op) => op.item.generation ?? op.item.message_id).join()].join("|");

export function useItemActs(data?: ProgressSnapshot, go?: ReturnType<typeof useGoOn>) {
  const qc = useQueryClient(), refresh = useRefreshWork(), own = useGoOn(), onGoOn = go ?? own;
  const [busy, setBusy] = useState(false);
  /** What his word was given on here. */
  const dealt = useRef(new Set<string>());
  async function one(it: Item, act: ItemAct) {
    const { mission, desk } = it;
    if (act === "archive") return void await api.changeMission(mission!.ID, mission!.CurrentRevisionNo, { action: "delete" });
    if (act === "reopen") {
      if (ended(it)) return void await api.changeMission(mission!.ID, mission!.CurrentRevisionNo, { action: mission!.Status === "archived" ? "restore" : "reopen" });
      for (const r of it.results) await api.changeResult(r.id, { closed: "" });
      return;
    }
    const failed = seen(it);
    if (desk && (act === "continue" || eligible(desk))) return runDesk({ data, onGoOn }, desk, act);
    if (act === "continue") {
      if (!mission) return onGoOn((failed ?? it.broke)!.thread_id!);
      return void await api.instructMission(mission.ID, { instruction: t`继续`, request_id: crypto.randomUUID(), resume: true });
    }
    if (act === "shelve" && failed) return void await api.seen(failed.message_id!);
    // Never confirm criteria unseen: with any left the Hub refuses, and says so.
    if (mission) return void await api.changeMission(mission.ID, mission.CurrentRevisionNo, {
      action: act, checked: act === "complete" ? [] : undefined, expected_wait: act === "shelve" ? it.ops.find((op) => op.item.wait_id)?.item.wait_id : undefined, // put away with the wake he saw
    });
    for (const r of it.results) if (!r.closed) await api.changeResult(r.id, { closed: act === "complete" ? "done" : "dropped" });
  }
  const renew = () => Promise.all([refresh(), ...["results", "result", "item"].map((key) => qc.invalidateQueries({ queryKey: [key] }))]);
  /** One after the other. What failed comes back with the reason, the rest is done. */
  async function run(items: Item[], act: ItemAct) {
    const failed: { it: Item; why: string }[] = [];
    setBusy(true);
    try {
      for (const it of items) try { await one(it, act); dealt.current.add(it.id); } catch (e) { failed.push({ it, why: (e as Error).message }); }
      await renew();
    } finally { setBusy(false); }
    return failed;
  }
  /** What takes it back, for what can be taken back. It is told of the item as it was before. */
  function undo(it: Item, act: ItemAct): (() => Promise<unknown>) | undefined {
    const { mission } = it, goal = mission?.ID ?? it.desk?.mission_id, revision = mission?.CurrentRevisionNo ?? it.desk?.revision;
    if (act === "continue" || act === "reopen" || it.desk?.remainder) return;
    if (goal && revision) return () => api.changeMission(goal, revision, { action: act === "complete" ? "reopen" : "restore" }).then(renew);
    const results = it.results.filter((r) => !r.closed);
    if (results.length && !(it.desk && !it.desk.result_id)) return () => Promise.all(results.map((r) => api.changeResult(r.id, { closed: "" }))).then(renew);
  }
  return { busy, dealt, run, renew, undo };
}
export type ItemActs = ReturnType<typeof useItemActs>;
export const didAct = (act: ItemAct, n: number, title: string) => n === 1
  ? { complete: t`「${title}」完成`, continue: t`「${title}」接着做`, shelve: t`「${title}」放下了`, archive: t`「${title}」归档了，可以恢复`, reopen: t`「${title}」重新打开了` }[act]
  : { complete: t`${n} 件完成`, continue: t`${n} 件接着做`, shelve: t`${n} 件放下了`, archive: t`${n} 件归档了，可以恢复`, reopen: t`${n} 件重新打开了` }[act];

/** One item, settled from its own page. It says what became of it, and can be taken back right there. */
export function useSettle(it: Item, acts: ItemActs) {
  const [doing, setDoing] = useState<ItemAct>(), [problem, setProblem] = useState("");
  return {
    doing, problem,
    run: async (act: ItemAct) => {
      const back = acts.undo(it, act);
      setDoing(act); setProblem("");
      const [failed] = await acts.run([it], act);
      setDoing(undefined);
      if (failed) return setProblem(failed.why);
      toast(didAct(act, 1, it.title), back && { act: { name: t`撤销`, run: () => void back().catch((e: Error) => toast(e.message, { bad: true })) } });
    },
  };
}
export type Settle = ReturnType<typeof useSettle>;
