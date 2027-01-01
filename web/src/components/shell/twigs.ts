import { t } from "@lingui/core/macro";
import type { ProgressSnapshot, ThreadInfo, Topic } from "@/api/client";
import type { Activity } from "@/components/chat/threadActivity";
import { locale } from "@/i18n";
import { brokeOff, forOwner } from "@/lib/workStatus";

/** 一条对话眼下怎么样。held 是没有停也没在跑：等条件、排着队、设备不在。 */
export type Mark = "wait" | "failed" | "running" | "held" | "";
export type Filter = "recent" | "all" | "wait" | "run";
export type By = "project" | "device" | "state" | "time" | "folder";

export interface Talk {
  id: string;
  title: string;
  mark: Mark;
  /** 眼下怎么样，写全了的那一句 */
  note: string;
  /** 这条对话里有几件等他，一次要批两样就是 2 */
  waits: number;
  /** 只在总台把无须决策的失败从等你筛选中分开。 */
  passive?: boolean;
  /** A word or two at the end of the row; the whole sentence is the note. Different from the badge for action required. */
  status: string;
  unread: boolean;
  spoken?: ReturnType<typeof updated>;
  result?: State;
  /** 提醒已读不改变执行结果。 */
  failed: boolean;
  /** 已读的普通回复只显示回复符号和更新时间。 */
  replied?: boolean;
  at: number;
  subMs: number;
  harness?: string;
  project?: ThreadInfo["project"];
  /** 归在哪个事项下，没有是空的 */
  mission: string;
  topic?: Topic;
  no_matter?: boolean;
  device: string;
  /** 在哪个目录里做，没有绑的是空的 */
  folder: string;
  /** 群里问的：哪个群，哪个机器人答的 */
  group?: string;
  /** 能转到终端里接着说 */
  handover: boolean;
  /** 什么时候置顶的，没有置顶是 0 */
  pinned: number;
  /** 不经过 Alex、在别的编程工具里聊的，写的是它自己那一页的地址。置顶、归到一件事、归档都没有 */
  outside?: string;
  /** 本人什么时候把它归进项目的，只有 outside 的才记 */
  filed?: number;
}
/** 树上的一枝：一条对话，或者一件事里的好几条。 */
export type Twig = { key: string; talks: [Talk]; topic?: undefined } | { key: string; talks: Talk[]; topic: Topic };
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

export const deviceOf = ({ latest_session: at }: ThreadInfo) => (at?.node_name || at?.node_id || "").trim();
const folderOf = ({ latest_session: at }: ThreadInfo) => at?.cwd?.trim().replace(/^\.$/, "") ?? "";
const groupOf = ({ group }: ThreadInfo) => group && [group.name ? t`群「${group.name}」` : t`群里`, group.by].filter(Boolean).join(" · ");

/** Hub 给的是 RFC3339Nano，Date.parse 只保留到毫秒。 */
export function updated(stamp: string) {
  const at = Date.parse(stamp);
  const fraction = /\.(\d+)/.exec(stamp)?.[1] ?? "";
  return { at: at || 0, subMs: Number.isFinite(at) ? Number(fraction.slice(3, 9).padEnd(6, "0")) : 0 };
}

/** work 是进度，还没读到时没有。 */
export function talkOf(th: ThreadInfo, act: Activity, work?: ProgressSnapshot): Talk {
  const all = forOwner(work).filter((item) => item.thread_id === th.ID);
  const desk = work?.desk;
  const own = desk ? all.filter((item) => desk.some((m) => m.id === item.matter && m.state === "owner")) : all;
  const mark = desk && !own.length && act.state === "owner" ? "failed" : markOf(act, work && all.some(brokeOff));
  const waits = desk ? new Set(own.map((it) => it.matter)).size : own.length;
  const attention = owed({ mark, waits });
  // 提醒可以被收起或过期。只凭进度里没有它，不能把一次失败算作交付。
  const result: State = th.Status === "outcome_unknown" ? "unknown"
    : th.Status === "failed" || th.Status === "paused_quota" || all.some((item) => item.phase === "failed") ? "failed"
    : th.Status === "interrupted" ? "stopped"
    : th.Status === "detached_external" ? "terminal"
    : act.complete ? "done" : th.Status === "completed" ? "replied" : "ended";
  const replied = !attention && !mark && !th.Unread && result === "replied";
  const status = attention === "failed" ? (result === "unknown" ? STATES.unknown : STATES.failed)
    : waits > 1 ? t`等你 ${waits}`
    : attention === "wait" ? (own.some((item) => item.approval_id) || th.Status === "waiting_approval" ? t({ message: "等你批准", context: "对话状态" }) : STATES.wait)
    : mark === "running" ? STATES.run
    : mark === "held" ? (act.state === "waiting" ? act.brief || t({ message: "等条件", context: "对话状态" }) : act.held === "offline" ? t`没连上` : t`排队中`)
    : result === "replied" && th.Unread ? STATES.fresh : result === "ended" ? act.note : STATES[result];
  return {
    id: th.ID, title: act.title, mark, note: act.note, waits, status, passive: !!desk && !waits && mark === "failed",
    // Agent 为别的对话开的、他没进去说过话的，由开它的那条交代，不算他没做完的。
    failed: result === "failed" && (!mark || mark === "failed") && (th.begun_by !== "other" || !!th.last_owner_at), result, replied,
    spoken: updated(th.last_owner_at ?? th.CreatedAt),
    unread: !!th.Unread, ...updated(th.UpdatedAt), harness: th.latest_session?.harness, project: th.project, mission: th.MissionID, topic: th.topic, no_matter: th.no_matter,
    device: deviceOf(th), folder: folderOf(th), group: groupOf(th), handover: !!th.latest_session?.session_id && ![th.latest_session.status, th.Status].includes("detached_external"),
    pinned: Date.parse(th.pinned_at ?? "") || 0,
  };
}

export const passes = (talk: Talk, filter: Filter) => {
  switch (filter) {
    case "all": return true;
    case "recent": return !!talk.spoken?.at || !!talk.pinned;
    case "wait": return !talk.passive && !!owed(talk);
    case "run": return !owed(talk) && !!talk.mark;
  }
};

/** 这些对话里一共有几件等他。 */
export const waiting = (talks: Talk[]) => talks.reduce((n, talk) => n + talk.waits, 0);

export const STATES = {
  wait: t({ message: "等你", context: "筛选" }), failed: t`没做完`, unknown: t`待核对`, run: t`进行中`,
  fresh: t`有新结果`, replied: t`已回复`, done: t`已完成`, stopped: t`已停止`, terminal: t`已转交终端`, outside: t`只读`, ended: t`本轮已结束`,
};
type State = keyof typeof STATES;
export function stateOf(talk: Talk): State {
  if (talk.mark === "failed" && talk.result === "unknown") return "unknown";
  const attention = owed(talk);
  if (attention) return attention;
  if (talk.mark) return "run";
  if (talk.outside) return "outside";
  if (talk.result === "replied" && talk.unread) return "fresh";
  return talk.result ?? "ended";
}

const newest = (a: Talk, b: Talk) => b.at - a.at || b.subMs - a.subMs || a.id.localeCompare(b.id);
const byOwner = (a: Talk, b: Talk) =>
  (b.spoken?.at ?? 0) - (a.spoken?.at ?? 0) || (b.spoken?.subMs ?? 0) - (a.spoken?.subMs ?? 0) || a.id.localeCompare(b.id);

/** 在按本人发言排好的序列里第一次看到哪个项目，就先列哪个。这里不复用项目树的手动顺序和事项折叠。 */
export function recentGroups(talks: Talk[], current: string, flat: boolean): Group[] {
  const groups = new Map<string, Group>();
  const recent = talks.filter((x) => passes(x, "recent") || x.id === current)
    .sort(byOwner);
  for (const x of recent) {
    const id = flat ? "" : x.project?.id ?? "";
    if (!groups.has(id)) groups.set(id, { key: "recent:" + id, id, name: x.project?.name ?? t`没归项目`, talks: [] });
    // 直接打开一条自动派发的对话时保留它的实际时间，但不借这个时间提前排序。
    groups.get(id)!.talks.push(x.spoken?.at ? { ...x, ...x.spoken } : x);
  }
  return [...groups.values()];
}

/** 最近的分到今天、昨天、最近 7 天，再早的分到各月。 */
function dayOf(at: number): [id: string, name: string] {
  const day = new Date(at), now = new Date(), ago = (days: number) => new Date(now.getFullYear(), now.getMonth(), now.getDate() - days).getTime();
  if (at >= ago(0)) return ["0", t`今天`];
  if (at >= ago(1)) return ["1", t`昨天`];
  if (at >= ago(6)) return ["7", t`最近 7 天`];
  return [`${day.getFullYear()}-${day.getMonth() + 1}`, day.toLocaleDateString(locale, { month: "long", year: day.getFullYear() === now.getFullYear() ? undefined : "numeric" })];
}
/** 目录写最后两层，悬停看得到全的。 */
const shortOf = (path: string) => path.split(/[\\/]/).filter(Boolean).slice(-2).join("/") || path;

const KEYS: Record<By, string> = { project: "p", device: "d", state: "s", time: "w", folder: "f" };
/**
 * 分成几组。组里照最近动过的排。
 * 组的先后第一次看到时定下来就不动，免得边看边跳；seen 记着它，新冒出来的排最前，没归项目、没绑目录的排最后。按时间分的，先后就是时间。
 */
export function grouped(talks: Talk[], by: By, seen: string[]): Group[] {
  const groups = new Map<string, Group>();
  for (const talk of talks) {
    const [id, name] = by === "project" ? [talk.project?.id ?? "", talk.project?.name ?? t`没归项目`]
      : by === "device" ? [talk.device, talk.device || t`默认设备`] : by === "time" ? dayOf(talk.at) : by === "folder" ? [talk.folder, shortOf(talk.folder) || t`未绑定目录`] : [stateOf(talk), STATES[stateOf(talk)]];
    const key = `${KEYS[by]}:${id}`;
    if (!groups.has(key)) groups.set(key, { key, id, name, talks: [] });
    groups.get(key)!.talks.push(talk);
  }
  // 只排项目里的普通对话。先排再合并事项，整枝的位置和子行都按最近更新决定。
  if (by === "project") {
    for (const g of groups.values()) {
      if (g.id) g.talks.sort(newest);
    }
  }
  if (by === "state") return (Object.keys(STATES) as State[]).flatMap((id) => groups.get("s:" + id) ?? []);
  if (by === "time") return [...groups.values()];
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

/**
 * 左栏只给本人需要处理的状态加醒目标记；普通状态用文字，不计入「等你」。
 * 这和「等你」筛选、右栏、事项里的那个数是同一件事。
 */
export const owed = ({ mark, waits }: Pick<Talk, "mark" | "waits">): "wait" | "failed" | "" => (mark === "failed" ? "failed" : mark === "wait" || waits > 0 ? "wait" : "");
/** 一枝里要本人处理的那个样子，等他的比停在半路的要紧。 */
export const owedTogether = (talks: Talk[]): Mark => (["wait", "failed"] as const).find((m) => talks.some((x) => owed(x) === m)) ?? "";
export const active = (talk: Talk) => !!talk.mark || !!talk.waits || talk.unread;
/** 刚归好的，聊得再早也先露着，让他看得到归成了。 */
const JUST = 864e5;
export const justFiled = ({ filed }: Talk) => !!filed && Date.now() - filed < JUST;

/** 今天的写几点，昨天写昨天，再早写几月几日。 */
export function when(at: number) {
  const day = new Date(at), today = new Date();
  const days = Math.round((new Date(today.getFullYear(), today.getMonth(), today.getDate()).getTime() - new Date(day.getFullYear(), day.getMonth(), day.getDate()).getTime()) / 864e5);
  if (days <= 0) return day.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" });
  return days === 1 ? t`昨天` : day.toLocaleDateString(locale, { month: "short", day: "numeric" });
}

/** 一天以内写过了多久，再早写日子。 */
export function ago(at: number) {
  const minutes = Math.floor((Date.now() - at) / 6e4);
  return minutes < 1 ? t`刚刚` : minutes < 60 ? t`${minutes} 分` : minutes < 1440 ? t`${Math.floor(minutes / 60)} 时` : when(at);
}
