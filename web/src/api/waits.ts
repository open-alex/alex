import { api, reqJSON, webHeaders, type ProgressSnapshot, type WaitInfo } from "./client";

/** 结束了的等待，新的在前，一页一页给。next 是再往前一页从哪里起，没有了就是空的。 */
export interface WaitPage {
  waits: WaitInfo[];
  next: string;
}
export const endedWaits = (of: { mission?: string; thread?: string; before?: string; limit?: string } = {}) =>
  reqJSON<WaitPage>("/api/v1/waits?" + new URLSearchParams(of), { headers: webHeaders, cache: "no-store" });

/** 两处来的合成一份，新的在前。两处都有的用前一份。 */
export function joinWaits(now: WaitInfo[] = [], more: WaitInfo[] = []) {
  const known = new Set(now.map((w) => w.id));
  return [...now, ...more.filter((w) => !known.has(w.id))].sort((a, b) => (a.id < b.id ? 1 : -1));
}

let recent: (WaitPage & { as: string }) | undefined;
let recalls = 0;
/** 原话撤回了，留着的那一页就不能再用，正在读的那一页也是。 */
export function forgetWaits() {
  recent = undefined;
  recalls++;
}

/**
 * 进度只带还没结束的等待，页面上标题、回执和搜索还用得到刚结束的。
 * 最近的一页只在又有一条结束时重读，合进进度里，看进度的地方都不用分两处找。没读到就先用进度里的。
 */
export async function readProgress(): Promise<ProgressSnapshot> {
  const before = recalls;
  const [p, first] = await Promise.all([api.progress(), recent ? undefined : endedWaits().catch(() => undefined)]);
  const as = `${p.ended_waits ?? 0} ${p.can_answer}`;
  const fresh = first ?? (recent && recent.as === as ? undefined : await endedWaits().catch(() => undefined));
  // 没读到的不记成读过，下次进度来时再读一次。
  const page = fresh ?? recent;
  if (fresh && before === recalls) recent = { ...fresh, as };
  return { ...p, conditions: joinWaits(p.conditions, page?.waits), older_waits: !!page?.next };
}
