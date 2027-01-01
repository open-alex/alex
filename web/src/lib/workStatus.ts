import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, type MissionDetail, type MissionInfo, type ProgressItem, type ProgressSnapshot, type WaitInfo } from "@/api/client";
import { endedWaits, joinWaits, readProgress } from "@/api/waits";

export const stateName = (status: string) =>
  (
    ({
      active: t`进行中`,
      completed: t`已完成`,
      paused: t`已暂停`,
      archived: t`已归档`,
      failed: t`没做完`,
      blocked: t`有阻塞`,
      queued: t`排队中`,
      running: t`执行中`,
      waiting_approval: t`等待审批`,
      interrupted: t`已停止`,
      pending: t`待执行`,
      in_flight: t`执行中`,
      needs_review: t`待核对`,
      reviewed: t`已核对`,
      done: t`已完成`,
      open: t`已创建`,
      paused_quota: t`额度不足`,
      outcome_unknown: t`待核对`,
      detached_external: t`终端接管`,
    }) as Record<string, string>
  )[status] || status;

export const useWorkStatus = (enabled = true) =>
  useQuery({
    queryKey: ["progress"],
    enabled,
    queryFn: readProgress,
  });

/** 同一份进度，再加上一件事或一条对话早先等过的。只有最近那一页里没有时才去读。 */
export function useWorkStatusOf(of: { mission?: string } | { thread?: string }, need = true) {
  const { data } = useWorkStatus();
  const older = useQuery({
    queryKey: ["waits", of],
    queryFn: () => endedWaits({ ...of, limit: "200" }),
    enabled: need && !!data?.older_waits && Object.values(of).some(Boolean),
    staleTime: 60_000,
  }).data;
  return useMemo(() => data && older ? { ...data, conditions: joinWaits(data.conditions, older.waits) } : data, [data, older]);
}

/** Only the Hub knows how long this execution has gone without progress. */
export function useTurnDelay(thread: string, active: boolean) {
  const { data } = useWorkStatus(active);
  if (!active || !data) return "";
  return [...data.doing, ...data.owner].find(it => it.thread_id === thread && it.delay)?.delay?.text ?? "";
}

/** 等他的有哪几件，没做完、他还没说怎么办的也在里面。哪一处写「等你」几件，都数这一份。 */
export const forOwner = (data?: ProgressSnapshot) => [...(data?.owner ?? []), ...(data?.interrupted ?? [])];
/** 总台只数确实要本人操作的事项。中断仍有重试入口，单列在失败里。 */
export const ownerNotes = (data?: ProgressSnapshot) => (data?.desk ?? data?.home ?? []).filter(it => it.state === "owner" && (it.remainder || it.classified));
export const decisions = (data?: ProgressSnapshot) => data?.desk?.filter((it) => it.state === "owner") ?? [...forOwner(data), ...ownerNotes(data)];
/** 没做完的。做到一半断了、不知道结果的也是。 */
export const brokeOff = (item: ProgressItem) => item.phase === "failed" || item.phase === "outcome_unknown";

/** 断了的这一件，在它那条对话里说一声「继续」就行。归了事项的用「直接干预」接着说。 */
export const goesOn = (item: ProgressItem) => brokeOff(item) && !!item.thread_id && !item.mission_id;

/** 在等什么，写成一句。 */
export const waitLine = (wait: WaitInfo) =>
  wait.plain || (wait.kind === "time" ? t`到 ${wait.target} 接着做` : t`在等${wait.target}`);

/** 一件事现在怎么样，只写一句。正在做的写执行器最近说的，没说过就只写正在做，从不写它在跑哪条命令。 */
export function stateLine(item: ProgressItem, wait?: WaitInfo) {
  if (item.delay) return item.delay.text;
  if (wait?.state === "waiting" && !wait.broke && item.phase === "waiting") return waitLine(wait);
  if (item.outcome) return item.outcome;
  if (item.phase === "replied" && item.mission_id) return t`已回复，没有独立核对过`;
  return item.step || (item.phase === "running" ? "" : item.detail) || t`正在做`;
}

/** 做完的那处改动上线没有。没有登记过等上线的，只说没有记录，不说没上。 */
export const liveWord = ({ live }: ProgressItem) => (live ? { live: t`已上线`, queued: t`排队上线`, none: t`没有上线记录` }[live] : "");

export type WorkLane = "owner" | "interrupted" | "doing" | "waiting" | "done" | "replied" | "idle";
export interface WorkRow {
  item: ProgressItem;
  lane: WorkLane;
  /** 同一个项目里同名的另外几条。 */
  same: WorkRow[];
  /** 这一组里别的项目也有同名的，写上是哪个项目的才分得开。 */
  project?: string;
}
const RECENT = 24 * 3600_000;

/** 同名的并成一条，留排在最前面的。不同项目里的同名不是一回事。 */
function merged(rows: WorkRow[]) {
  const first = new Map<string, WorkRow>();
  for (const row of rows) {
    const key = JSON.stringify([row.item.project, row.item.title.trim()]);
    const kept = first.get(key);
    if (kept) kept.same.push(row);
    else first.set(key, row);
  }
  const list = [...first.values()], names = list.map((row) => row.item.title.trim());
  for (const [i, row] of list.entries()) if (names.indexOf(names[i]!) !== names.lastIndexOf(names[i]!)) row.project = row.item.project;
  return list;
}

/** 事项页和右栏的任务清单都照这几组列。等他的每一条都要他单独拿主意，同名也不并。 */
export function workGroups(data: ProgressSnapshot, now: number, titleOf: (item: ProgressItem) => string) {
  const rows = (lane: WorkLane, items: ProgressItem[] = []) => items.map((item): WorkRow => ({ item: { ...item, title: titleOf(item) }, lane, same: [] }));
  const at = ({ item }: WorkRow) => Date.parse(item.since) || 0;
  const recent = (row: WorkRow) => now - at(row) < RECENT;
  const replied = rows("replied", data.replied);
  return {
    owner: [...rows("owner", data.owner), ...rows("interrupted", data.interrupted)],
    doing: merged([...rows("doing", data.doing), ...rows("waiting", data.waiting)]),
    done: merged([...rows("done", data.done), ...replied.filter(recent)].sort((a, b) => at(b) - at(a))),
    other: merged([...rows("idle", data.idle), ...replied.filter((row) => !recent(row))]),
  };
}

export function waitForMission(data: ProgressSnapshot | undefined, id: string) {
  const records = data?.conditions?.filter((w) => w.mission_id === id) ?? [];
  return records.find((w) => w.state === "waiting") ?? records[0];
}

/** 同时在几栏里的，排在前面的算。 */
const LANES = { owner: t`等你`, waiting: t`等条件`, doing: t`正在做`, replied: t`有结果，可以看了`, idle: t`待开始`, interrupted: t`已中断` };
type Lane = keyof typeof LANES;
const laneOf = (id: string, status?: ProgressSnapshot) =>
  (Object.keys(LANES) as Lane[]).find((lane) => status?.[lane]?.some((row) => row.mission_id === id));

// Resolve the live lane before falling back to the lifecycle state.
// A newly saved mission can be active without a single dispatch.
export function missionLane(id: string, status?: ProgressSnapshot) {
  const lane = laneOf(id, status);
  return lane && LANES[lane];
}

export function missionDisplay(m: MissionInfo, status?: ProgressSnapshot) {
  const wait = waitForMission(status, m.ID);
  const title =
    wait?.title && m.CurrentRevisionNo === 1
      ? wait.title
      : originalInstruction(m.Title);
  // state 是给样式认的，不随界面语言变；label 是写给人看的。
  const state = laneOf(m.ID, status) ?? m.Status;
  const label = missionLane(m.ID, status) ?? stateName(m.Status);
  return { title, label, state, wait };
}

/** 事项写它本来的目标，每一处都一样。 */
export function useWorkTitle() {
  const progress = useWorkStatus().data;
  const missions = useQuery({ queryKey: ["missions"], queryFn: api.missions }).data;
  return (item: ProgressItem) => {
    const m = item.mission_id && missions?.find((m) => m.ID === item.mission_id);
    return m ? missionDisplay(m, progress).title : item.title;
  };
}

// The Hub hands a met condition to the assistant with these fixed words, whatever
// language the page is in. Older versions also made titles from them.
export const isWakePrompt = (text: string) => text.startsWith("登记的等待条件已满足。");

export function originalInstruction(raw: string) {
  return raw.replace(
    /^登记的等待条件已满足。按原要求继续未完成的工作，不再重复登记同一个等待。原要求为「([\s\S]+)」。$/,
    "$1",
  );
}

export const waitTime = (v?: string) =>
  v
    ? new Date(v).toLocaleString(locale, {
        month: "numeric",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
      })
    : "";

export const clockTime = (v: string) =>
  new Date(v).toDateString() === new Date().toDateString()
    ? new Date(v).toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" })
    : waitTime(v);

/** 从那时到现在多久。只写到看得出快慢的程度。 */
export function elapsed(since: string, now: number) {
  const minutes = Math.floor((now - Date.parse(since)) / 60_000);
  if (!(minutes >= 1)) return t`不到 1 分钟`;
  if (minutes < 60) return t`${minutes} 分钟`;
  const hours = Math.floor(minutes / 60);
  if (hours >= 24) return t`${Math.floor(hours / 24)} 天`;
  return minutes % 60 ? t`${hours} 小时 ${minutes % 60} 分钟` : t`${hours} 小时`;
}

export const workCode = (id: string) => "#" + id.slice(-7).toUpperCase();
type MailboxItem = NonNullable<MissionDetail["mailbox"]>[number];

/** Sent back by the Hub because the independent check did not pass. */
export const isRepair = (item?: MailboxItem) =>
  item?.author_id === "coordinator" && !item.advance;

export const instructionSummary = (item: MailboxItem) =>
  isRepair(item)
    ? t`上次独立检查未通过。请核对修复结果和最新验收记录。`
    : originalInstruction(item.instruction);
