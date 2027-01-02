import type { TimelineRow } from "@/api/client";

/** 两次对话之间的一件事，只占一格：写最新的进展，之前的收在里面。 */
export interface Matter {
  key: string;
  rows: TimelineRow[];
  head: TimelineRow;
  earlier: TimelineRow[];
  /** 有要本人定的，单独放在外面，不收起。 */
  asks: boolean;
}
/** 他的一句话和跟着的回答，后面是到他下一句为止别处的动静。 */
export interface Section {
  talk: TimelineRow[];
  matters: Matter[];
  /** 总台正在跟进别处的结果，排在最后。 */
  tail: TimelineRow[];
}

const ends = (r: TimelineRow) => r.kind === "answer" || r.kind === "failed";
const choosing = (r: TimelineRow) => r.choice?.state === "open";
/** 收进里面也得看得见的：还没处理的失败，还没答的选择。 */
export const standsOut = (r: TimelineRow) => !!r.open || choosing(r);

/** 一件要他办的事写在最新的那一行上，同一件不在上面的旧行里再写一遍。 */
export function needsOf(rows: TimelineRow[]) {
  const at = new Map<string, string>();
  for (const r of rows) for (const { id = "" } of r.needs ?? []) at.set(id || "approval " + r.thread.id, r.id);
  return (r: TimelineRow) => r.needs?.filter(({ id = "" }) => at.get(id || "approval " + r.thread.id) === r.id) ?? [];
}

/** 把他和总台的对话，同别的事的动静分开。一件事都不挪到他后来说的话下面去，看过的不在上面动。 */
export function sectionsOf(rows: TimelineRow[], needs: ReturnType<typeof needsOf>): Section[] {
  const out: (Section & { of: Map<string, TimelineRow[]> })[] = [];
  let said: TimelineRow | undefined, before: TimelineRow | undefined, now = out[0];
  for (const r of rows) {
    if (!now || r.kind === "said") out.push(now = { talk: [], matters: [], tail: [], of: new Map() });
    if (r.kind === "said") said = r;
    const answers = ends(r) && !r.desk_work && !!said && (r.at_desk || r.turn === said.turn && (before === said || !r.report));
    if (r.kind === "said" || r.kind === "compacted" || answers || r.kind === "receipt" && r.thread.id === said?.thread.id) now.talk.push(r);
    else if (r.kind === "news" && r.state) now.tail.push(r);
    else now.of.set(r.thread.id, [...now.of.get(r.thread.id) ?? [], r]);
    before = r;
  }
  for (const section of out) {
    section.matters = [...section.of].map(([thread, all]) => {
      const head = all.filter(ends).at(-1) ?? all.filter((r) => r.kind === "news").at(-1) ?? all.at(-1)!;
      return { key: `${section.talk.find((r) => r.kind === "said")?.id ?? ""} ${thread}`, rows: all, head, earlier: all.filter((r) => r !== head), asks: all.some((r) => choosing(r) || needs(r).length > 0) };
    }).sort((a, b) => Date.parse(a.head.at) - Date.parse(b.head.at));
  }
  return out;
}
