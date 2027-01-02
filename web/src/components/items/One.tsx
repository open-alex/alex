import { t } from "@lingui/core/macro";
import { useQueries, useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { api, type MilestoneView, type MissionDetail, type Product, type ProgressItem, type ProgressSnapshot, type WaitInfo, type WorkResult } from "@/api/client";
import { runDesk } from "@/components/home/DeskActions";
import { Jump } from "@/components/kit/button";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Detail, Pager, Tabs } from "@/components/kit/page";
import { Facts, Menu } from "@/components/kit/parts";
import { NewMission } from "@/components/MissionActions";
import type { useToApprove } from "@/components/OwnerList";
import { toast } from "@/components/shell/Toast";
import { isUnread, Reading } from "@/components/Unread";
import type { Item } from "@/lib/items";
import { waitOf } from "@/lib/itemWords";
import type { useGoOn } from "@/lib/useGoOn";
import { can, useSettle, type ItemActs } from "@/components/items/useItemActs";
import type { OwnerRows } from "@/lib/useOwnerRows";
import { useReview, type Review } from "@/components/items/useReview";
import { clockTime, liveWord, useWorkStatusOf, waitTime } from "@/lib/workStatus";
import { Belong, Link, Raw, Rename, Revise, Run, Say, Versions, Wait } from "./Dialogs";
import { StateTag } from "./ItemList";
import { past } from "./kinds";
import { NextBlock } from "./Next";
import { Out, Progress, Talk, Verify } from "./Tabs";

export type Dialogs = "say" | "run" | "repair" | "wait" | "revise" | "versions" | "link" | "belong" | "new" | "rename" | "raw";

/** All that is known about the open item, put together once for its parts. */
export interface One {
  data?: ProgressSnapshot;
  /** He may act on it, and not only look. */
  mine: boolean;
  mission?: MissionDetail;
  results: WorkResult[];
  /** What was made, in the order it was made, what was replaced last. */
  products: Product[];
  standards?: MilestoneView;
  wait?: WaitInfo;
  /** What is still on its way here, or could not be read. */
  reading?: Pick<UseQueryResult, "data" | "isLoading" | "isFetching">;
  /** Something he asked for is being done. */
  busy: boolean;
  /** Handed over, and then the connection was lost. */
  uncertain?: NonNullable<MissionDetail["mailbox"]>[number];
  project?: string; projectID?: string;
  device?: { id: string; name: string };
  directory?: string;
  threadTitle?: string;
  renew: () => Promise<unknown>;
}

export function useOne(item: Item, all: ProgressSnapshot | undefined, filed: { project?: string; projectID?: string }, renew: () => Promise<unknown>): One {
  const goal = item.id.startsWith("mis_") ? item.id : item.ids.find((id) => id.startsWith("mis_"));
  const detail = useQuery({
    queryKey: ["mission", goal], queryFn: () => api.missionDetail(goal!), enabled: !!goal,
    // A goal that is pursued says itself when it turns. Its whole record is not downloaded again and again in between.
    refetchInterval: (q) => q.state.data?.mailbox?.some((m) => !m.goal_round && ["in_flight", "pending", "needs_review"].includes(m.status)) ? 2000 : false,
  });
  const made = useQuery({ queryKey: ["results", { mission: goal }], queryFn: () => api.results({ mission: goal }), enabled: !!goal });
  const numbers = [...new Set([...item.results.map((r) => r.id), ...item.ids.filter((id) => id.startsWith("res_")), ...made.data?.results.map((r) => r.id) ?? []])];
  const read = useQueries({ queries: numbers.map((id) => ({ queryKey: ["result", id], queryFn: () => api.result(id) })) });
  const threads = useQuery({ queryKey: ["threads"], queryFn: api.threads }).data, nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, staleTime: 60_000 }).data;
  const data = useWorkStatusOf(goal ? { mission: goal } : { thread: item.thread }) ?? all;

  const mission = detail.data, results = read.flatMap((q) => q.data ?? []), his = mission?.mailbox?.filter((m) => !m.others) ?? [];
  const thread = threads?.find((th) => th.ID === item.thread), at = thread?.latest_session, node = at?.node_id || thread?.TargetNodeID;
  const projectID = mission?.workspace.project_id || filed.projectID, projects = useQuery({ queryKey: ["projects"], queryFn: api.projects }).data;
  return {
    data, mine: !!data?.can_answer, mission, results, renew,
    products: results.flatMap((r) => r.products).sort((a, b) => Number(past(a)) - Number(past(b)) || Date.parse(a.at) - Date.parse(b.at) || (a.id < b.id ? -1 : 1)),
    standards: mission?.standards ?? results.find((r) => r.standards)?.standards ?? item.desk?.standards ?? item.ops.find((op) => op.item.standards)?.item.standards,
    wait: waitOf(item, data) ?? data?.conditions?.filter((w) => goal && w.mission_id === goal).at(-1),
    reading: [...goal ? [detail, made] : [], ...read].find((q) => isUnread(q)) ?? [...goal ? [detail, made] : [], ...read].find((q) => q.data === undefined),
    busy: his.some((m) => ["pending", "in_flight"].includes(m.status)), uncertain: his.find((m) => m.status === "needs_review"),
    project: projects?.find((p) => p.id === projectID)?.name ?? filed.project, projectID,
    device: node ? { id: node, name: nodes?.find((n) => n.ID === node)?.Name || at?.node_name || t`原设备` } : undefined,
    directory: [at?.worktree_path, at?.cwd].find((x) => x && x !== "."), threadTitle: thread?.Title,
  };
}

/** His words about it go to the conversation that does it. What is not under way any more is told what the words are about. */
export const sayTo = (item: Item, goOn: ReturnType<typeof useGoOn>, renew: () => Promise<unknown>) => (words: string, p?: Product) =>
  goOn(p?.thread_id || item.thread!, item.state === "doing" && !p ? words : p && p.title !== item.title ? t`「${item.title}」里的「${p.title}」要改：${words}` : t`「${item.title}」要改：${words}`).then(renew);

/** What he has ticked off is asked about only when there is a goal. */
export function Reviewed({ of, disabled, children }: { of?: MissionDetail; disabled: boolean; children: (review?: Review) => ReactNode }) {
  return of ? <WithReview key={of.mission.ID} of={of} disabled={disabled}>{children}</WithReview> : children();
}
function WithReview({ of, disabled, children }: { of: MissionDetail; disabled: boolean; children: (review: Review) => ReactNode }) {
  return children(useReview(of, { disabled }));
}

export const TABS = ["out", "check", "run", "talk"] as const;
export type Tab = (typeof TABS)[number];

export function One({ item, data, project, projectID, at, of, onPrev, onNext, tab, onTab, now, owner, approve, whose, mineOf, acts, goOn, focus }: {
  item: Item; data?: ProgressSnapshot; project?: string; projectID?: string;
  at: number; of: number; onPrev?: () => void; onNext?: () => void;
  tab?: Tab; onTab: (tab: Tab) => void; now: number;
  owner: OwnerRows; approve: ReturnType<typeof useToApprove>; whose: (key?: string) => string | undefined; mineOf: (row: ProgressItem) => boolean; acts: ItemActs; goOn: ReturnType<typeof useGoOn>; /** It came in the place of one that was dealt with: the cursor goes on from here. */ focus?: boolean;
}) {
  const it = useOne(item, data, { project, projectID }, acts.renew), settle = useSettle(item, acts), { mission, mine, results } = it, m = mission?.mission;
  const [picked, pick] = useState<string>(), [dialog, open] = useState<Dialogs>(), [receipt, registered] = useState(""), shut = () => open(undefined), threads = useQuery({ queryKey: ["threads"], queryFn: api.threads }).data;
  const root = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => { if (focus && document.activeElement === document.body) root.current?.focus({ preventScroll: true }); }, [focus]);
  // Where it opens is settled once. It does not turn to another part under his eyes when more is known.
  const first = useRef<Tab>(undefined), has = item.results.some((r) => r.products.length) || it.products.length > 0 || !!mission?.latest_result;
  // A goal with criteria opens on them: that is what tells how far it is, and everything made for it is one step away.
  const aimed = (mission?.revisions?.at(-1)?.Milestones?.length ?? 0) > 0, aims = item.id.startsWith("mis_") && !mission && !!it.reading;
  if (!first.current && !aims && (has || !it.reading)) first.current = aimed ? "check" : has ? "out" : mission || item.state === "doing" || item.state === "wait" ? "run" : results.some((r) => r.summary) ? "out" : "talk";
  const part = tab ?? first.current, doing = item.state === "doing", thread = item.thread;
  const say = sayTo(item, goOn, acts.renew);
  // Only what could go live says that it has not.
  const live = item.ops.map((op) => op.item).find((op) => op.live && (op.live !== "none" || it.products.some((p) => p.kind === "code")));
  // A release that only its product knows of counts as well.
  const shipped = it.products.find((p) => !past(p) && p.state === "live");
  const closed = !!m && ["completed", "archived"].includes(m.Status), standards = it.standards, checks = mission?.revisions?.at(-1)?.Milestones?.length ?? standards?.total ?? 0;
  const split = (item.desk?.same || item.desk?.history?.length) && mine ? () => void runDesk({ data: it.data, onGoOn: goOn }, item.desk!, "split").then(acts.renew).then(() => toast(item.desk?.same ? t`拆开了，以后也各列各的` : t`拆开了，之前的说法各归各的`), (e: Error) => toast(e.message, { bad: true })) : undefined;
  const settling = (act: "complete" | "shelve" | "reopen" | "archive", label: string, more = {}) => mine && can(item, act) && { label, disabled: !!settle.doing, onSelect: () => void settle.run(act), ...more };
  const menu = [
    mine && results.length === 1 && !item.desk?.remainder && { label: t`改名`, onSelect: () => open("rename") },
    mine && mission && !closed && { label: t`调整目标`, onSelect: () => open("revise") },
    !!mission && (mission.revisions?.length ?? 0) > 1 && { label: t`历史版本`, onSelect: () => open("versions") },
    mine && mission && { label: projectName(it), onSelect: () => open("belong") },
    mine && mission && !closed && { label: t`关联对话`, onSelect: () => open("link") },
    mine && mission && !closed && !it.busy && !it.uncertain && item.state !== "wait" && { label: t`等条件再开始`, onSelect: () => open("wait") },
    mine && !mission && !!thread && !item.desk?.remainder && { label: t`转为事项`, onSelect: () => open("new") },
    settling("complete", t`算做完`, { divider: true }), settling("shelve", item.results.length && !item.mission ? t`不要了` : t`放下`),
    item.state !== "off" && settling("reopen", t`重新打开`, { divider: true }), item.state === "off" && settling("reopen", t`恢复`), settling("archive", t`归档`, { note: t`从清单里拿走，可以恢复` }),
    !!mission && { label: t`原始状态 JSON`, divider: true, onSelect: () => open("raw") },
  ];
  const part_ = { it, item, open, say, go: (to: string) => onTab(to as Tab), picked, pick };
  const made = { id: "out", name: t`成果`, n: it.products.filter((p) => !past(p)).length };
  const criteria = (ticked = 0) => ({ id: "check", name: m ? t`目标与验收` : t`验收`, n: checks ? `${standards?.count ?? ticked}/${checks}` : undefined });
  return (
    <Stack ref={root} tabIndex={-1} className="shrink-0 outline-none" data-item-page={item.id} data-state={item.state}>
      <Detail title={item.title} nav={<><Pager at={at} of={of} onPrev={onPrev} onNext={onNext} /><Menu items={menu} label={t`这件事，更多操作`} /></>}
        facts={<Flex wrap className="gap-x-3 gap-y-1 text-xs"><StateTag state={item.state} /><Facts of={[
          [t`项目`, it.project && (it.projectID ? <Jump to={"/projects/" + it.projectID}>{it.project}</Jump> : it.project)], [t`设备`, it.device?.name],
          [t`更新`, item.at && <Text size="xs" title={waitTime(item.at)}>{clockTime(item.at)}</Text>], [t`标准`, standards && standards.total > 0 && t`${standards.count}/${standards.total}`],
          [t`上线`, live ? liveWord(live) : shipped && [t`已上线`, shipped.version].filter(Boolean).join(" ")],
        ]} /></Flex>}>
        <Reviewed of={mission} disabled={!!it.uncertain || it.busy}>{(review) => (
          <>
            <NextBlock item={item} it={it} now={now} owner={owner} approve={approve} whose={whose} mineOf={mineOf} settle={settle} goOn={goOn} review={review} open={open} go={part_.go} receipt={receipt} />
            {part ? (
              <Tabs name={t`事项内容`} value={part} onChange={(to) => onTab(to as Tab)} of={[
                ...(aimed ? [criteria(review?.checked.length), made] : [made, criteria(review?.checked.length)]),
                { id: "run", name: t`进展` }, { id: "talk", name: t`对话与来源` },
              ]}>
                {part === "out" ? <Out {...part_} /> : part === "check" ? <Verify {...part_} review={review} /> : part === "run" ? <Progress {...part_} /> : <Talk {...part_} split={split} />}
              </Tabs>
            ) : it.reading && <Reading of={it.reading} />}
          </>
        )}</Reviewed>
      </Detail>
      {dialog === "say" && thread && <Say id={item.id} title={doing ? t`补一句话` : t`退回修改`} name={doing ? t`要补的话` : t`哪里要改`} note={doing ? t`会送到正在做它的那条对话，它接着照新的做。` : t`会送到做它的那条对话，接着改。`} send={(words) => say(words)} onClose={shut} />}
      {dialog === "rename" && results[0] && <Rename id={results[0].id} title={item.title} onClose={shut} onDone={acts.renew} />}
      {dialog === "new" && <NewMission source={threads?.find((th) => th.ID === thread)} onClose={shut} />}
      {mission && <>
        {(dialog === "run" || dialog === "repair") && <Run data={mission} disabled={it.busy || !!it.uncertain} repair={dialog === "repair"} onClose={shut} />}
        {dialog === "wait" && <Wait id={mission.mission.ID} thread={mission.threads[0]?.ID} onClose={shut} onDone={registered} />}
        {dialog === "revise" && <Revise data={mission} onClose={shut} />}
        {dialog === "versions" && <Versions data={mission} first={it.wait?.commit && mission.revisions?.[0]?.Goal.includes(it.wait.commit) ? it.wait.title : undefined} onClose={shut} />}
        {dialog === "belong" && <Belong data={mission} onClose={shut} />}
        {dialog === "link" && <Link data={mission} onClose={shut} />}
        {dialog === "raw" && <Raw data={mission} onClose={shut} />}
      </>}
    </Stack>
  );
}
const projectName = (it: One) => it.projectID ? t`换项目` : t`放进项目`;
