import { t } from "@lingui/core/macro";
import type { DeskMatter, ListedProduct, ListedResult, MissionInfo, ProgressItem, ProgressSnapshot } from "@/api/client";

/* One thing the owner asked for is one row, whoever keeps the record of it. Three of them do: the progress (what runs and
   what waits for him), the results (what was made) and the missions (what he set up as a goal). They are put together by
   the numbers they name each other with, never by the conversation or the title: two requests in one conversation are two
   items. The state of an item is worked out here and nowhere else. */

export type ItemState = "you" | "stuck" | "review" | "doing" | "wait" | "todo" | "done" | "off";
/** In the order he reads them. */
export const STATES: readonly ItemState[] = ["you", "stuck", "review", "doing", "wait", "todo", "done", "off"];
export const VIEWS = { mine: ["you", "stuck", "review"], going: ["doing", "wait", "todo"], done: ["done"], all: STATES } as const satisfies Record<string, readonly ItemState[]>;
export type ItemView = keyof typeof VIEWS;

export const stateName = (state: ItemState) => ({
  you: t`等你`, stuck: t`没做完`, review: t`有结果`, doing: t`在做`, wait: t`等条件`, todo: t`待开始`, done: t`完成`, off: t`已收起`,
})[state];
export const stateMeans = (state: ItemState) => ({
  you: t`要你批准、选择或拿主意`, stuck: t`失败、断了，或者结果没核对`, review: t`做完或者答复了，有空再看，不看也行`, doing: t`正在做、检查或排队上线`,
  wait: t`等时间、等别的事，或者先停着`, todo: t`还没派出去`, done: t`你确认过的，和没再提起的`, off: t`不要了的和归档的，可以恢复`,
})[state];
/** Whether he has to do something about it. The same rule as decisions() in workStatus, so that every place says one number:
    what broke off can be taken up again, and what is made can be looked at, but neither asks for anything. */
export const needsHim = (it: Item) => it.state === "you" || it.state === "stuck" && !it.desk && it.ops.some((op) => op.lane === "owner" || op.lane === "interrupted");
/** The conversation it comes from, at the reply it was said in. The front desk's own is the home page. */
export const talkOf = (it: Item, desk?: string) => it.thread && (it.thread === desk ? "/" : "/c/" + it.thread) + (it.desk?.reply ? "?reply=" + encodeURIComponent(it.desk.reply) : "");
/** How it is drawn, see Mark in components/kit/parts. */
export const MARKS: Record<ItemState, { tone: "warn" | "bad" | "info" | "live" | "calm" | "good" | "faint"; dashed?: boolean; value?: number }> = {
  you: { tone: "warn" }, stuck: { tone: "bad" }, review: { tone: "info" }, doing: { tone: "live" },
  wait: { tone: "calm", dashed: true }, todo: { tone: "calm", dashed: true }, done: { tone: "good", value: 1 }, off: { tone: "faint", dashed: true },
};

export const LANES = ["owner", "interrupted", "doing", "waiting", "replied", "idle", "done"] as const;
export type Lane = (typeof LANES)[number];
/** Something that is going on with it, with what can be done about it. */
export interface Op { lane: Lane; item: ProgressItem }

export interface Item {
  /** What its page is called: the goal, else the result, else what it is known by. */
  id: string;
  /** All the numbers it has, so an old link finds it. */
  ids: string[];
  title: string;
  state: ItemState;
  at: string;
  /** Only a question that was answered. It was never work. */
  quiet?: boolean;
  /** It came to an end, and he has not said that it is done. */
  unsaid?: boolean;
  /** A conversation that broke off and was put aside. It can go on from there. */
  broke?: ProgressItem;
  /** Only here because its address was opened. No list has it, so it is not counted in one. */
  apart?: boolean;
  thread?: string;
  desk?: DeskMatter;
  results: ListedResult[];
  mission?: MissionInfo;
  ops: Op[];
}

export interface Sources {
  progress?: ProgressSnapshot;
  results?: ListedResult[];
  missions?: MissionInfo[];
  /** The goal in his own words, when its title was made by Alex. */
  missionTitle?: (m: MissionInfo) => string;
}

const broke = ["failed", "outcome_unknown", "paused", "paused_quota"];
export function laneState({ lane, item }: Op): ItemState {
  switch (lane) {
    case "owner": return broke.includes(item.phase) ? "stuck" : "you";
    case "interrupted": return "stuck";
    case "doing": return "doing";
    case "waiting": return "wait";
    case "replied": return "review";
    case "idle": return "todo";
    case "done": return "done";
  }
}
/** With several things going on at once, the one that counts. */
const FIRST: readonly ItemState[] = ["you", "stuck", "doing", "wait", "review", "todo", "done", "off"];
const pressing = (ops: Op[]) => FIRST.find((state) => ops.some((op) => laneState(op) === state));

const current = (p: ListedProduct) => p.state !== "replaced" && p.state !== "dropped";
function deskState(m: DeskMatter, ops: Op[], results: ListedResult[]): ItemState {
  switch (m.state) {
    case "owner": return ops.length && ops.every((op) => laneState(op) === "review") ? "review" : "you";
    case "failed": return "stuck";
    // Checked and waiting for its turn is under way. Without that it has not arrived.
    case "undelivered": return ops.some((op) => op.item.live === "queued") || results.some((r) => r.products.some((p) => current(p) && (p.state === "queued" || p.state === "checking"))) ? "doing" : "stuck";
    case "doing": return "doing";
    case "waiting": return "wait";
    case "idle": return "todo";
    case "answer_only": return "done";
    default: return "review";
  }
}
function resultState(r: ListedResult): ItemState {
  if (r.closed) return r.closed === "dropped" ? "off" : "done";
  return ({ owner: "you", doing: "doing", failed: "stuck", idle: "todo" } as Record<string, ItemState>)[r.state] ?? "done";
}
function stateOf(it: Item): ItemState {
  const ended = it.mission?.Status === "completed" ? "done" : it.mission?.Status === "archived" ? "off" : undefined;
  const now = it.desk ? deskState(it.desk, it.ops, it.results) : pressing(it.ops);
  // What runs or asks after the end of it still counts. That something was made, or is missing, does not.
  if (ended) return now && now !== "review" && now !== "todo" && !(it.desk && now === "stuck") ? now : ended;
  if (now) return now;
  if (it.broke) return "off";
  const made = it.results.map(resultState);
  return FIRST.find((state) => made.includes(state)) ?? (it.mission?.Status === "paused" ? "wait" : "todo");
}

/** How far what was made has got on its way out. It is asked for next to the state: what is live may still wait to be looked at. */
export const SHIPS = ["undelivered", "queued", "unverified", "delivered", "live"] as const;
export type Ship = (typeof SHIPS)[number];
export const shipName = (ship: Ship) => ({ undelivered: t`未交付`, queued: t`排队上线`, unverified: t`未核实上线`, delivered: t`已交付`, live: t`已上线` })[ship];
export function shipOf(it: Item): Ship | undefined {
  const made = it.results.flatMap((r) => r.products.filter(current).map((p) => p.state)), said = it.ops.map((op) => op.item.live), desk = it.desk?.state;
  if (said.includes("queued") || made.includes("queued") || made.includes("checking")) return "queued";
  if (desk === "undelivered" || desk === "unverified") return desk;
  if (said.includes("live") || made.includes("live") || it.desk?.released && it.desk.live_at) return "live";
  return desk === "delivered" ? "delivered" : undefined;
}

const time = (at?: string) => (at && Date.parse(at)) || 0;
const latest = (...at: (string | undefined)[]) => at.reduce<string>((a, b) => (time(b) > time(a) ? b! : a), "");
/** What a thing without a goal and a result is known by. */
const own = (it: ProgressItem) => it.approval_id && !it.thread_id ? it.approval_id : it.group_ask?.id ?? it.thread_id ?? it.trigger_id ?? it.approval_id ?? it.wait_id ?? it.title;

/** Names and lines come out of replies, which are written in Markdown. In a list only their words are wanted, without what marked them there: its stars, its number, or the sign that it did not go well. */
export const bare = (words = "") => words.replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1").replace(/^\s*(?:(?:#{1,6}|>|[-*+]|\d+[.)]|\[[ xX!]\]|[!！✓✗?？])\s+)+/, "").replace(/\*\*|`/g, "").replace(/\s+/g, " ").trim() || words.trim();

export function gather({ progress, results = [], missions = [], missionTitle = (m) => m.Title }: Sources): Item[] {
  const list: Item[] = [], by = new Map<string, Item>();
  const put = (title: string, ...ids: (string | undefined)[]) => {
    const it: Item = { id: "", ids: [], title, state: "todo", at: "", results: [], ops: [] };
    list.push(it);
    name(it, ...ids);
    return it;
  };
  const name = (it: Item, ...ids: (string | undefined)[]) => {
    for (const id of ids) if (id && !by.has(id)) { by.set(id, it); it.ids.push(id); }
  };

  // The desk has settled already which records are one matter. Without it, only what was sorted out of the replies is listed there.
  const desk = progress?.desk, matters = desk ?? progress?.home?.filter((m) => m.remainder || m.classified) ?? [];
  // A matter may know only what was made, and the result knows its goal. A matter that names the goal itself comes first.
  const goals = new Map(results.map((r) => [r.id, r.mission_id])), named = new Set(matters.map((m) => m.mission_id));
  for (const m of matters) {
    const goal = m.mission_id || (m.result_id && !named.has(goals.get(m.result_id)) ? goals.get(m.result_id) : undefined);
    const known = goal && by.get(goal) || m.result_id && by.get(m.result_id);
    const it = known && !known.desk ? known : put(m.title, m.id);
    it.desk = m;
    it.thread = m.thread_id;
    name(it, goal, m.result_id, m.id, ...m.same?.map((one) => one.id) ?? []);
  }
  for (const m of missions) {
    const it = by.get(m.ID) ?? put(missionTitle(m), m.ID);
    it.mission = m;
    it.title = missionTitle(m) || it.title;
  }
  for (const r of results) {
    if (by.get(r.id)?.results.some((x) => x.id === r.id)) continue;
    const it = by.get(r.id) ?? (r.mission_id ? by.get(r.mission_id) ?? put(r.title, r.mission_id) : put(r.title));
    name(it, r.id);
    it.results.push(r);
    it.thread ??= r.thread_id;
  }

  for (const item of progress?.shelved ?? []) {
    if (by.has(item.thread_id!)) continue;
    const it = put(item.title, item.thread_id);
    it.broke = item;
    it.thread = item.thread_id;
  }

  for (const lane of LANES) for (const item of progress?.[lane] ?? []) {
    const op = { lane, item };
    let it = item.mission_id ? by.get(item.mission_id) : undefined;
    // A note that was sorted out of the replies stands for the reply it came from.
    const matter = item.matter ? by.get(item.matter) : undefined;
    if (matter?.desk?.id === item.matter && (desk || lane === "done" || lane === "replied")) it = matter;
    if (!it && item.result_id) it = by.get(item.result_id);
    // The Hub says of a result that its conversation is at it, or waits for him. This is what it means.
    if (!it && !desk && item.thread_id && !item.mission_id && lane !== "done" && lane !== "replied") it = list.find((x) => x.results.some((r) => r.thread_id === item.thread_id && !r.closed && (r.state === "owner" || r.state === "doing")));
    if (!it) {
      if (desk) continue; // it has been dealt with, or belongs to a matter that is listed
      if (item.recorded) continue;
      if ((lane === "done" || lane === "replied" || lane === "idle") && !item.mission_id && by.get(item.thread_id!)?.broke) continue;
      // What was made says more than that there was a reply.
      if ((lane === "done" || lane === "replied") && !item.mission_id && results.some((r) => r.threads.some((x) => x.id === item.thread_id))) continue;
      it = by.get(item.mission_id || own(item)) ?? put(item.title, item.mission_id || own(item));
    }
    it.ops.push(op);
    it.thread ??= item.thread_id;
  }

  for (const it of list) {
    it.title = bare(it.title);
    it.id = it.mission?.ID ?? it.ids.find((id) => id.startsWith("mis_")) ?? it.results[0]?.id ?? it.desk?.result_id ?? it.ids[0]!;
    it.state = stateOf(it);
    it.quiet = it.desk?.state === "answer_only" || undefined;
    it.unsaid = it.state === "done" && !it.quiet && it.mission?.Status !== "completed" && !it.results.some((r) => r.closed === "done") || undefined;
    it.at = latest(it.desk?.since, it.broke?.since, ...it.ops.map((op) => op.item.since), ...it.results.map((r) => r.changed_at || r.at), it.desk || it.broke || it.ops.length || it.results.length ? undefined : it.mission?.UpdatedAt) || it.mission?.UpdatedAt || "";
  }
  return list.sort((a, b) => time(b.at) - time(a.at) || (a.id < b.id ? 1 : -1));
}

/** What he has to decide in it. Two approvals of one conversation are two. */
export const asks = (it: Item) => Math.max(1, it.ops.filter((op) => laneState(op) === "you").length);
export const find = (items: Item[], id?: string) => id ? items.find((it) => it.id === id) ?? items.find((it) => it.ids.includes(id)) : undefined;
/** Which view a link that only names a state, or a list of old, wants. */
export function viewOf(state?: ItemState): ItemView {
  return (Object.keys(VIEWS) as ItemView[]).find((view) => state && (VIEWS[view] as readonly ItemState[]).includes(state)) ?? "mine";
}
/** The words of ?show= and ?status= from before, which cards in Feishu and old messages still carry. */
const OLD: Record<string, ItemState> = {
  owner: "you", failed: "stuck", undelivered: "stuck", interrupted: "stuck", outcome_unknown: "stuck", needs_review: "stuck",
  replied: "review", delivered: "review", unverified: "review", confirm: "you", running: "doing", active: "doing", queued: "doing",
  waiting: "wait", paused: "wait", idle: "todo", completed: "done", answer_only: "done", archived: "off", dropped: "off",
};
export const OLD_WORDS = Object.keys(OLD);
export const oldState = (word?: string | null): ItemState | undefined => !word ? undefined : OLD[word] ?? STATES.find((state) => state === word);
