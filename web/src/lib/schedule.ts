import { t } from "@lingui/core/macro";
import type { TriggerInfo } from "@/api/client";

/** 一个定时任务的时间，按页面上的几个选择拆开。Hub 只认 kind 和 expr，两边在这里换算。 */
export interface Plan {
  every: "day" | "workday" | "week" | "span" | "once" | "own";
  time: string;
  /** 0 是周日。 */
  days: number[];
  amount: string;
  unit: "m" | "h" | "d";
  date: string;
  /** 自己写的表达式，原样交给 Hub。 */
  kind: string;
  expr: string;
}

const WORKDAYS = [1, 2, 3, 4, 5];

/** 从周一排起。 */
export const WEEK = [1, 2, 3, 4, 5, 6, 0];
export const dayName = (day: number) => [t`日`, t`一`, t`二`, t`三`, t`四`, t`五`, t`六`][day];

const two = (n: number) => String(n).padStart(2, "0");

export function newPlan(): Plan {
  const d = new Date(Date.now() + 864e5);
  return { every: "day", time: "09:00", days: [1], amount: "30", unit: "m", date: `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}`, kind: "cron", expr: "0 9 * * *" };
}

/** 页面上选不出来的写法一律当“自己写”，不改动它。 */
export function readPlan(tr: TriggerInfo): Plan {
  const plan: Plan = { ...newPlan(), every: "own", kind: tr.kind, expr: tr.schedule_expr };
  if (tr.kind === "once") {
    return { ...plan, every: "once", date: tr.next_run_at.slice(0, 10), time: tr.next_run_at.slice(11, 16) };
  }
  const span = /^(?:@every )?([1-9]\d{0,4})([mh])$/.exec(tr.schedule_expr.trim());
  if (span) {
    const days = span[2] === "h" && Number(span[1]) % 24 === 0;
    return { ...plan, every: "span", amount: days ? String(Number(span[1]) / 24) : span[1], unit: days ? "d" : (span[2] as "m" | "h") };
  }
  const daily = /^(\d{1,2}) (\d{1,2}) \* \* (\*|1-5|[0-6](?:,[0-6])*)$/.exec(tr.schedule_expr.trim());
  if (tr.kind !== "cron" || !daily || Number(daily[1]) > 59 || Number(daily[2]) > 23) return plan;
  plan.time = `${two(Number(daily[2]))}:${two(Number(daily[1]))}`;
  if (daily[3] === "*") return { ...plan, every: "day" };
  if (daily[3] === "1-5") return { ...plan, every: "workday", days: WORKDAYS };
  return { ...plan, every: "week", days: daily[3].split(",").map(Number) };
}

/** 还没填完时没有 expr。 */
export function writePlan(p: Plan): { kind: string; expr: string } {
  if (p.every === "own") return { kind: p.kind, expr: p.expr.trim() };
  if (p.every === "span") {
    const n = /^[1-9]\d{0,4}$/.test(p.amount.trim()) ? Number(p.amount) : 0;
    return { kind: "interval", expr: n ? (p.unit === "d" ? `${n * 24}h` : `${n}${p.unit}`) : "" };
  }
  if (p.every === "once") return { kind: "once", expr: p.date && p.time ? `${p.date} ${p.time}` : "" };
  const days = p.every === "day" ? "*" : p.every === "workday" ? "1-5" : WEEK.filter((d) => p.days.includes(d)).join(",");
  const [hour, minute] = p.time.split(":").map(Number);
  return { kind: "cron", expr: p.time && days ? `${minute} ${hour} * * ${days}` : "" };
}

/** 列表里的一行字，比如“工作日 09:00”。 */
export function sayPlan(tr: TriggerInfo): string {
  const p = readPlan(tr);
  switch (p.every) {
    case "day":
      return t`每天 ${p.time}`;
    case "workday":
      return t`工作日 ${p.time}`;
    case "week":
      return t`每周${WEEK.filter((d) => p.days.includes(d)).map(dayName).join(t`、`)} ${p.time}`;
    case "span":
      return p.unit === "m" ? t`每隔 ${p.amount} 分钟` : p.unit === "h" ? t`每隔 ${p.amount} 小时` : t`每隔 ${p.amount} 天`;
    case "once":
      return t`只跑一次`;
  }
  return tr.schedule_expr;
}
