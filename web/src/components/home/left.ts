import type { TimelineWhole } from "@/api/client";

/** 眼前的一行在哪儿。part 是哪一轮；block 是行里正读到的那一段，整行换成了回答，还照它对。 */
export type Place = { id: string; part?: string; top: number; block?: Block };
export type Block = { text: string; nth: number; top: number };

/** 一条线看到哪儿了。 */
export interface Kept {
  /** 看过这一页了。第一次打开和后来又回来不一样。 */
  been: boolean;
  follow: boolean;
  places: Place[];
  /** 那几行的位置是从屏幕上哪儿量起的。这一次上面多一条、少一条，看着的那一行也还在原来的地方。 */
  edge?: number;
  /** 看到哪一行为止，后面的是新来的。 */
  read?: string;
  /** 哪一段离开已经带他看过了，记的是从什么时候离开的。 */
  away: string;
}
const fresh = (places: Place[] = []): Kept => ({ been: false, follow: !places.length, places, away: "" });

/** 离开首页时的样子。点进一条对话再回来还在原处，摊开的也还摊开着；刷新就从头来。 */
export const left = {
  ...fresh(),
  /** 哪一轮的全文摊开着，哪一轮他自己收起来了。 */
  opened: new Map<string, boolean>(),
  /** 在首页摊开着写的那几轮。他又说了一句，主会话换了一条，原来那一轮也照样摊开着写完。 */
  spread: new Set<string>(),
  /** 那一轮眼前写着的全文。正在写的换成回答、回答又换了一份，新的读到之前还照这份显示。 */
  shown: new Map<string, TimelineWhole>(),
  /** 只记本人选过的过程范围。总台不列过程，从那儿点过来的，对话里摊开着。 */
  steps: new Map<string, "" | "some" | "all">(),
  /** 对话页里点开了输出的步骤。正在做的换成回答、几步合成一行以后还摊开着。 */
  unfolded: new Set<string>(),
};

/** 只看一件事的时候，看到哪儿了各记各的。没有写是哪件，就是整条线。 */
const only = new Map<string, Kept>();
export function keptOf(topic: string): Kept {
  if (!topic) return left;
  if (!only.has(topic)) only.set(topic, fresh());
  return only.get(topic)!;
}
/** 要去只看这件事了。是从一行上点过去的，那一行还留在眼前；不是就从最下面看起。 */
export function lookFrom(topic: string, el?: Element) {
  const row = el?.closest<HTMLElement>("[data-line]"), pane = row?.closest("[data-timeline]");
  if (!row || !pane) return void only.set(topic, fresh());
  const edge = pane.getBoundingClientRect().top;
  only.set(topic, { ...fresh([{ id: row.dataset.line!, part: row.dataset.part, top: row.getBoundingClientRect().top - edge }]), edge });
}
