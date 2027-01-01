import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useMemo } from "react";
import { useLocation, useSearch } from "wouter";
import { api, reqJSON, webHeaders, type KnowledgeEntry, type PatrolReport, type PreferenceAction } from "@/api/client";
import { matches } from "@/lib/matches";

/** 从一句话或一项成果里写成的一条。字段名照接口来。 */
export interface Point {
  ID: string; Revision: string; State: string; Kind: string; Text: string; Quote: string; Words: string[] | null; Original: string; Local: boolean;
  Project: string; Scope: string; Title: string; Subject: string; At: string; Used: string; Previous: string; Message: string; Thread: string; Product: string;
}
export interface LearnConfig { Paused: boolean; Hide: boolean; Limit: number }
export interface LearnPreview { Project: string; Count: number; Characters: number; Samples?: string[] | null; Receipt: string }
export interface Learning extends LearnConfig {
  Shared: boolean; Model: string; Calls: number; Tokens: number; Pending: number; Failed: number; Done: number; Excluded: number;
  Points: Point[] | null; Projects?: { ID: string; Name: string }[]; Preview?: LearnPreview;
}

const ENTRIES = ["knowledge"], LEARNING = ["conversationKnowledge"], PATROL = ["knowledgePatrol"];
const learning = (body?: object) => reqJSON<Learning>("/api/v1/settings/knowledge/learning", {
  headers: webHeaders, cache: "no-store", method: body ? "POST" : "GET", body: body ? JSON.stringify(body) : undefined,
});
// 都是私人内容，离开这一页就不留在内存里。
const own = { gcTime: 0, retry: false, refetchOnWindowFocus: false } as const;

export const pointKinds: Record<string, string> = {
  requirement: t`项目要求`, decision: t`决策`, concept: t`概念`, practice: t`做法`, pitfall: t`经验`, fact: t`事实`, question: t`未决问题`, preference: t`全局偏好`,
};
export const pointStates: Record<string, string> = {
  active: t`已采用`, review: t`待确认`, conflict: t`有冲突`, replaced: t`已替代`, merged: t`已合并`, dismissed: t`已忽略`,
};
export const undecided = (p: Point) => p.State === "review" || p.State === "conflict";
/** 用在哪。归属不明时只留在原来那条对话。 */
export const reach = (p: Point) => p.Kind === "preference" ? t`你自己的所有对话` : p.Local || !p.Project ? t`只在原来那条对话` : t`「${p.Project}」里的对话`;
export const projectOf = (p: Point) => p.Local || p.Kind === "preference" ? undefined : /^project:(.+)$/.exec(p.Scope)?.[1];
export const saidAt = (p: Point) => `/c/${encodeURIComponent(p.Thread)}?reply=${encodeURIComponent(p.Message)}`;

export const kindOf = (d: KnowledgeEntry) => d.kind === "memory" ? t`记忆` : d.kind === "archive" ? t`归档` : t`文档`;
export const sourceOf = (d: KnowledgeEntry) => d.kind === "archive" ? t`做完的事` : d.source === "local-settings" ? t`本人录入` : d.source === "owner-confirmed" ? t`本人确认` : d.source || t`未记录来源`;
export const seenBy = (d: KnowledgeEntry) => [t`可对外`, t`内部`, t`私密`][d.visibility] ?? t`私密`;
/** 归档写自哪件事、哪句回复。只认本站的地址，不把来源当网址打开。 */
export function archivedFrom(d: KnowledgeEntry) {
  const at = d.kind === "archive" && /^mission:([\w-]+)#[\w-]+(?:\/([\w-]+)\/([\w-]+))?$/.exec(d.source);
  return at ? { mission: `/missions/${at[1]}`, reply: at[2] && at[3] ? `/c/${at[2]}?reply=${at[3]}` : "" } : undefined;
}
/** 改写时编号不变，旧文各有自己的编号，所以一条记录可以直接替代好几个旧版本。 */
export function versionsOf(now: KnowledgeEntry, all: KnowledgeEntry[]) {
  const found = new Map([[now.id, now]]);
  for (const id of found.keys()) for (const d of all) if (d.replaced_by === id && d.status === "superseded" && !found.has(d.id)) found.set(d.id, d);
  return [...found.values()].slice(1).sort((a, b) => Date.parse(b.updated) - Date.parse(a.updated));
}

/** 一条能再用的知识，不管是记下来的还是从对话里写成的。 */
export interface Item { id: string; title: string; text: string; kind: string; group: string; at: string; words: string[]; find: string[]; entry?: KnowledgeEntry; point?: Point }
const fromEntry = (d: KnowledgeEntry): Item => ({
  id: d.id, title: d.title, text: d.content, kind: d.shared ? t`共享` : kindOf(d), group: d.shared ? "shared" : d.kind === "memory" || d.kind === "archive" ? d.kind : "doc", at: d.updated, words: d.words ?? [],
  find: [d.title, d.content, sourceOf(d), ...(d.words ?? [])], entry: d,
});
const fromPoint = (p: Point): Item => ({
  id: p.ID, title: p.Subject || p.Text, text: p.Text, kind: pointKinds[p.Kind] ?? p.Kind, group: "talk", at: p.At, words: p.Words ?? [],
  find: [p.Text, p.Quote, p.Subject, p.Title, p.Project, pointKinds[p.Kind] ?? "", ...(p.Words ?? [])], point: p,
});
export const finds = (word: string, it: Item) => matches(word, it.find);

/** 要本人定的一件。id 写进地址。 */
export type Wish = { id: string; title: string; from: string; at: string } & (
  | { kind: "point"; point: Point } | { kind: "public"; entry: KnowledgeEntry } | { kind: "profile"; entry: KnowledgeEntry } | { kind: "old"; entry: KnowledgeEntry } | { kind: "same"; entry: KnowledgeEntry; older: KnowledgeEntry[] });
export const toCorrect = (w: Wish) => w.kind === "same" || w.kind === "old" || (w.kind === "point" && w.point.State === "conflict");

/** 同名不同内容的记忆。现在用的是最新的一条，所以它排第一。 */
function sameNamed(all: KnowledgeEntry[]) {
  const by = new Map<string, KnowledgeEntry[]>();
  for (const d of all) if (d.kind === "memory" && d.editable && d.status === "active") by.set(d.title.trim().toLowerCase(), [...by.get(d.title.trim().toLowerCase()) ?? [], d]);
  return [...by.values()].filter((list) => new Set(list.map((d) => d.content)).size > 1).map((list) => list.sort((a, b) => Date.parse(b.updated) - Date.parse(a.updated)));
}
/** 放进画像的决定跟着那一版走，改写过就重新来。 */
export function reviewOf(d: KnowledgeEntry, patrol?: PatrolReport) {
  const last = patrol?.reviews?.[d.id], on = last?.revision === d.revision ? last : undefined;
  const due = !!on?.next && Date.parse(on.next) <= Date.now();
  return { action: on?.action, next: on?.next, due, suggested: !!patrol?.suggestions?.includes(d.id) };
}
export const canJoinProfile = (d: KnowledgeEntry) => d.editable && !d.shared && d.source === "local-settings" && d.kind === "memory" && d.status === "active" && d.visibility === 2;

export function useKnowledge() {
  const entries = useQuery({ queryKey: ENTRIES, queryFn: api.knowledge, ...own });
  const points = useQuery({ queryKey: LEARNING, queryFn: () => learning(), ...own, refetchInterval: 15_000 });
  const patrol = useQuery({ queryKey: PATROL, queryFn: api.knowledgePatrol, ...own });
  const read = useMemo(() => {
    const all = entries.data ?? [], said = points.data?.Points ?? [];
    const used = all.filter((d) => d.status === "active" || d.status === "expired"), newest = (a: { at: string }, b: { at: string }) => Date.parse(b.at) - Date.parse(a.at);
    const items = [...used.map(fromEntry), ...said.filter((p) => p.State === "active").map(fromPoint)].sort(newest);
    const wishes: Wish[] = [
      ...said.filter(undecided).map((p): Wish => ({ kind: "point", id: p.ID, title: p.Subject || p.Text, from: p.Product ? t`从成果提取` : t`从对话提取`, at: p.At, point: p })),
      ...used.filter((d) => d.asks_public).map((d): Wish => ({ kind: "public", id: "public:" + d.id, title: d.title, from: t`想设为可对外`, at: d.updated, entry: d })),
      ...used.filter((d) => {
        const r = reviewOf(d, patrol.data);
        return r.suggested && d.status === "active" && d.editable && (r.due || !r.action);
      }).map((d): Wish => ({ kind: "profile", id: "profile:" + d.id, title: d.title, from: t`画像候选`, at: d.updated, entry: d })),
      ...sameNamed(all).map(([now, ...older]): Wish => ({ kind: "same", id: "same:" + now.id, title: now.title, from: t`同名内容冲突`, at: now.updated, entry: now, older })),
      ...used.filter((d) => d.status === "expired").map((d): Wish => ({ kind: "old", id: "old:" + d.id, title: d.title, from: t`有效期已过`, at: d.valid_until ?? d.updated, entry: d })),
    ];
    wishes.sort((a, b) => Number(toCorrect(a)) - Number(toCorrect(b)) || newest(a, b));
    return { all, said, items, wishes, gone: all.filter((d) => d.status === "forgotten"), noSource: used.filter((d) => !d.source && !d.shared) };
  }, [entries.data, points.data, patrol.data]);
  return { entries, points, patrol, ...read };
}
export type Knowledge = ReturnType<typeof useKnowledge>;
/** 只在一个项目里用的那几条。 */
export function useProjectKnowledge(project: string) {
  const read = useQuery({ queryKey: LEARNING, queryFn: () => learning(), ...own });
  const items = useMemo(() => (read.data?.Points ?? []).filter((p) => p.State === "active" && projectOf(p) === project).map(fromPoint).sort((a, b) => Date.parse(b.at) - Date.parse(a.at)), [read.data, project]);
  return { read, items };
}

/** 选中的那一条、看哪一类都在地址里。 */
export function useAt() {
  const search = useSearch(), [path, navigate] = useLocation(), q = useMemo(() => new URLSearchParams(search), [search]);
  const id = decodeURIComponent(path.split("/")[2] ?? "");
  const go = (to: string, params: Record<string, string | null | undefined> = {}, replace = false) => {
    const next = new URLSearchParams(Object.entries(params).filter((it): it is [string, string] => !!it[1]));
    navigate("/knowledge" + (to && "/" + encodeURIComponent(to)) + (next.size ? "?" + next : ""), { replace });
  };
  return { q, id, go };
}

/** 改知识的几种动作。成了就换上接口给回来的最新一份，没成就说原因并重读。 */
export function useKeep() {
  const qc = useQueryClient();
  const change = async (d: KnowledgeEntry, action: string, more: { content?: string; confirm?: string; valid_until?: string } = {}) => {
    try {
      const rows = await api.changeKnowledge({ id: d.id, revision: d.revision, content: "", action, ...more });
      qc.setQueryData(ENTRIES, rows);
      return rows;
    } catch (e) {
      void qc.invalidateQueries({ queryKey: ENTRIES });
      throw e;
    }
  };
  const learn = async (body: object) => {
    try {
      const next = await learning(body);
      qc.setQueryData(LEARNING, next);
      return next;
    } catch (e) {
      void qc.invalidateQueries({ queryKey: LEARNING });
      throw e;
    }
  };
  const patrol = async (ask: Promise<PatrolReport>) => {
    try {
      const next = await ask;
      qc.setQueryData(PATROL, next);
      return next;
    } catch (e) {
      void qc.invalidateQueries({ queryKey: PATROL });
      throw e;
    }
  };
  return {
    change,
    learn,
    point: (p: Point, Action: "accept" | "dismiss" | "forget") => learn({ Action, ID: p.ID, Revision: p.Revision }),
    /** 只有采用了的才能改，所以还没定的先采用再改。 */
    correctPoint: async (p: Point, Text: string, Local: boolean) => {
      const now = undecided(p) ? (await learn({ Action: "accept", ID: p.ID, Revision: p.Revision })).Points?.find((it) => it.ID === p.ID) : p;
      if (!now) throw new Error(t`这一条刚变过，请再看一眼`);
      return learn({ Action: "correct", ID: now.ID, Revision: now.Revision, Text, Local });
    },
    review: (d: KnowledgeEntry, action: PreferenceAction, expected = 0) => patrol(api.reviewPreference({ id: d.id, revision: d.revision, expected, action })),
    budget: (daily_calls: number, pin: string) => patrol(api.setPreferenceBudget({ daily_calls, pin })),
    /** null 是现在检查一遍，其余是开关归档。 */
    check: async (on: boolean | null) => {
      const next = await patrol(api.runKnowledgePatrol(on));
      void qc.invalidateQueries({ queryKey: ENTRIES });
      return next;
    },
    /** 新接口只收标题和正文，有效期随后补上。 */
    add: async (title: string, content: string, until: string) => {
      const before = new Set((qc.getQueryData<KnowledgeEntry[]>(ENTRIES) ?? []).map((d) => d.id));
      await api.addMemory(title, content);
      const rows = await api.knowledge(), made = rows.find((d) => !before.has(d.id) && d.title === title);
      qc.setQueryData(ENTRIES, rows);
      if (!made || !until) return made?.id;
      const again = await change(made, "correct", { content: made.content, valid_until: until });
      return again.find((d) => d.id === made.id)?.replaced_by ?? made.id;
    },
  };
}
export type Keep = ReturnType<typeof useKeep>;

/** 接口里的有效期是当天最后一秒，界面只写到哪一天。 */
export const dayOf = (iso?: string) => {
  if (!iso) return "";
  const at = new Date(iso);
  return new Date(at.getTime() - at.getTimezoneOffset() * 60_000).toISOString().slice(0, 10);
};
export const endOf = (day: string) => day ? new Date(day + "T23:59:59").toISOString() : "";
