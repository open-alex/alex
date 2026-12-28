import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { api, type MissionDetail, type MissionInfo, type ProgressItem, type ProgressSnapshot } from "@/api/client";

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
    queryFn: api.progress,
  });

/** 等他的有哪几件，没做完、他还没说怎么办的也在里面。哪一处写「等你」几件，都数这一份。 */
export const forOwner = (data?: ProgressSnapshot) => [...(data?.owner ?? []), ...(data?.interrupted ?? [])];
/** 没做完的。做到一半断了、不知道结果的也是。 */
export const brokeOff = (item: ProgressItem) => item.phase === "failed" || item.phase === "outcome_unknown";

export function waitForMission(data: ProgressSnapshot | undefined, id: string) {
  const records = data?.conditions?.filter((w) => w.mission_id === id) ?? [];
  return records.find((w) => w.state === "waiting") ?? records[0];
}

// Resolve the live lane before falling back to the lifecycle state.
// A newly saved mission can be active without a single dispatch.
export function missionLane(id: string, status?: ProgressSnapshot) {
  const isIn = (key: "owner" | "waiting" | "doing" | "idle" | "replied" | "interrupted") =>
    status?.[key]?.some((row) => row.mission_id === id);
  return isIn("owner")
    ? t`等你`
    : isIn("waiting")
      ? t`等条件`
      : isIn("doing")
        ? t`正在做`
        : isIn("replied")
          ? t`有结果，可以看了`
          : isIn("idle")
            ? t`待开始`
            : isIn("interrupted")
              ? t`已中断`
              : undefined;
}

export function missionDisplay(m: MissionInfo, status?: ProgressSnapshot) {
  const wait = waitForMission(status, m.ID);
  const title =
    wait?.title && m.CurrentRevisionNo === 1
      ? wait.title
      : originalInstruction(m.Title);
  const label = missionLane(m.ID, status) ?? stateName(m.Status);
  return { title, label, wait };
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
