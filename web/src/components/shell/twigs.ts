import { t } from "@lingui/core/macro";
import type { ProgressSnapshot, ThreadInfo } from "@/api/client";
import { deviceOf } from "@/components/chat/ThreadRow";
import type { Activity } from "@/components/chat/threadActivity";
import { locale } from "@/i18n";
import { needsOwner } from "@/lib/workStatus";

/** 一条对话眼下怎么样。held 是没有停也没在跑：等条件、排着队、设备不在。 */
export type Mark = "wait" | "failed" | "running" | "held" | "";
export type Filter = "all" | "wait" | "run" | "done";
export type By = "project" | "device" | "state";

export interface Talk {
  id: string;
  title: string;
  mark: Mark;
  /** 眼下怎么样，写全了的那一句 */
  note: string;
  /** 这条对话里有几件等他，一次要批两样就是 2 */
  waits: number;
  /** 没停也没在跑的，为什么 */
  held?: string;
  unread: boolean;
  at: number;
  harness?: string;
  project?: { id: string; name: string };
  topic?: { id: string; title: string; n: number };
  device: string;
}
/** 树上的一枝：一条对话，或者一件事里的好几条。 */
export type Twig = { key: string; talks: [Talk]; topic?: undefined } | { key: string; talks: Talk[]; topic: NonNullable<Talk["topic"]> };
export interface Group {
  key: string;
  /** 项目的编号；按别的分时是设备名、状态 */
  id: string;
  name: string;
  talks: Talk[];
}

/** broken 是进度里没做完、还等他发话的。他说过先放着的不在里面，也就不再算；进度还没读到时看对话自己的状态。 */
function markOf({ state, held }: Activity, broken?: boolean): Mark {
  if (state === "owner") return broken ? "failed" : "wait";
  if (state === "doing") return held ? "held" : "running";
  if (state === "waiting") return "held";
  return broken ?? state === "interrupted" ? "failed" : "";
}

/** work 是进度，还没读到时没有。 */
export function talkOf(th: ThreadInfo, act: Activity, work?: ProgressSnapshot): Talk {
  const own = needsOwner(work).filter((item) => item.thread_id === th.ID);
  const mark = markOf(act, work && own.some((item) => item.phase === "failed" || work.interrupted?.includes(item)));
  return {
    id: th.ID, title: act.title, mark, note: act.note, waits: own.length, held: mark === "held" ? (act.state === "waiting" ? t`等条件` : t`排队中`) : undefined,
    unread: !!th.Unread, at: Date.parse(th.UpdatedAt) || 0, harness: th.latest_session?.harness, project: th.project, topic: th.topic, device: deviceOf(th),
  };
}

/** 停在半路的也要他来看，和等他的算在一起，和总台右边一样。 */
export const passes = ({ mark, waits }: Talk, filter: Filter) =>
  filter === "all" || filter === (waits || mark === "wait" || mark === "failed" ? "wait" : mark ? "run" : "done");

/** 这些对话里一共有几件等他。 */
export const waiting = (talks: Talk[]) => talks.reduce((n, talk) => n + talk.waits, 0);

export const STATES = { wait: t`等你`, failed: t`没做完`, run: t`进行中`, fresh: t`有新结果`, done: t`已完成` };
type State = keyof typeof STATES;
const stateOf = ({ mark, unread }: Talk): State => (mark === "wait" || mark === "failed" ? mark : mark ? "run" : unread ? "fresh" : "done");

/**
 * 分成几组。组里照最近动过的排。
 * 组的先后第一次看到时定下来就不动，免得边看边跳；seen 记着它，新冒出来的排最前，没归项目的排最后。
 */
export function grouped(talks: Talk[], by: By, seen: string[]): Group[] {
  const groups = new Map<string, Group>();
  for (const talk of talks) {
    const [id, name] = by === "project" ? [talk.project?.id ?? "", talk.project?.name ?? t`没归项目`]
      : by === "device" ? [talk.device, talk.device || t`默认设备`] : [stateOf(talk), STATES[stateOf(talk)]];
    const key = `${by[0]}:${id}`;
    if (!groups.has(key)) groups.set(key, { key, id, name, talks: [] });
    groups.get(key)!.talks.push(talk);
  }
  if (by === "state") return (Object.keys(STATES) as State[]).flatMap((id) => groups.get("s:" + id) ?? []);
  seen.unshift(...[...groups.keys()].filter((key) => !seen.includes(key)));
  return seen.flatMap((key) => groups.get(key) ?? []).sort((a, b) => Number(!a.id) - Number(!b.id));
}

/** 一件事不止一条的收成一枝，放在最近动过的那条的位置。只有一条的就是那条对话，不多一层。 */
export function twigs(talks: Talk[]): Twig[] {
  const count = new Map<string, Talk[]>();
  for (const talk of talks) if (talk.topic) count.set(talk.topic.id, [...(count.get(talk.topic.id) ?? []), talk]);
  const done = new Set<string>();
  return talks.flatMap<Twig>((talk) => {
    const together = talk.topic && count.get(talk.topic.id)!;
    if (!together || together.length < 2) return { key: talk.id, talks: [talk] };
    if (done.has(talk.topic!.id)) return [];
    done.add(talk.topic!.id);
    return { key: "t:" + talk.topic!.id, talks: together, topic: talk.topic! };
  });
}

/** 一枝里最要紧的那个样子。 */
export const together = (talks: Talk[]): Mark => (["wait", "failed", "running", "held"] as const).find((m) => talks.some((x) => x.mark === m)) ?? "";
export const active = (talk: Talk) => !!talk.mark || talk.unread;

/** 今天的写几点，昨天写昨天，再早写几月几日。 */
export function when(at: number) {
  const day = new Date(at), today = new Date();
  const days = Math.round((new Date(today.getFullYear(), today.getMonth(), today.getDate()).getTime() - new Date(day.getFullYear(), day.getMonth(), day.getDate()).getTime()) / 864e5);
  if (days <= 0) return day.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" });
  return days === 1 ? t`昨天` : day.toLocaleDateString(locale, { month: "short", day: "numeric" });
}
