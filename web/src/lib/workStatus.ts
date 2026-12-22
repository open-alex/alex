import { useQuery } from "@tanstack/react-query";
import { api, type MissionInfo, type ProgressSnapshot } from "@/api/client";

export const stateName = (status: string) =>
  (
    ({
      active: "进行中",
      completed: "已完成",
      paused: "已暂停",
      archived: "已归档",
      failed: "失败",
      blocked: "有阻塞",
      queued: "排队中",
      running: "执行中",
      waiting_approval: "等待审批",
      interrupted: "已中断",
      pending: "待执行",
      in_flight: "执行中",
      needs_review: "待核对",
      reviewed: "已核对",
      done: "已完成",
      open: "已创建",
      paused_quota: "额度不足",
      outcome_unknown: "待核对",
      detached_external: "终端接管",
    }) as Record<string, string>
  )[status] || status;

export const useWorkStatus = (enabled = true) =>
  useQuery({
    queryKey: ["progress"],
    enabled,
    queryFn: api.progress,
  });

export function waitForMission(data: ProgressSnapshot | undefined, id: string) {
  const records = data?.conditions?.filter((w) => w.mission_id === id) ?? [];
  return records.find((w) => w.state === "waiting") ?? records[0];
}

export function missionDisplay(m: MissionInfo, status?: ProgressSnapshot) {
  const isIn = (key: "owner" | "waiting" | "doing" | "idle" | "replied") =>
    status?.[key]?.some((row) => row.mission_id === m.ID);
  const wait = waitForMission(status, m.ID);
  const title =
    wait?.title && m.CurrentRevisionNo === 1
      ? wait.title
      : originalInstruction(m.Title);
  const label = isIn("owner")
    ? "等你"
    : isIn("waiting")
      ? "等条件"
      : isIn("doing")
        ? "正在做"
        : isIn("replied")
          ? "已回复"
          : isIn("idle")
            ? "待开始"
            : stateName(m.Status);
  return { title, label, wait };
}

export function originalInstruction(raw: string) {
  return raw.replace(
    /^登记的等待条件已满足。按原要求继续未完成的工作，不再重复登记同一个等待。原要求为「([\s\S]+)」。$/,
    "$1",
  );
}

export const waitTime = (v?: string) =>
  v
    ? new Date(v).toLocaleString("zh-CN", {
        month: "numeric",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
      })
    : "";

export const clockTime = (v: string) =>
  new Date(v).toDateString() === new Date().toDateString()
    ? new Date(v).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" })
    : waitTime(v);

export const workCode = (id: string) => "#" + id.slice(-7).toUpperCase();
export const workSummary = (detail: string) => {
  if (
    detail.includes("同一事项的独立检查") ||
    detail.includes("根据失败证据修复原因")
  )
    return "上次独立检查未通过。请核对修复结果和最新验收记录。";
  return originalInstruction(detail);
};
