import { useSyncExternalStore } from "react";
import type { Sent } from "./composer";

/** 从哪条回答开旁支：of 是原对话，it 是 /side 后面跟着的那句，还没交出去。 */
interface Aside {
  of: string;
  it?: Sent;
}
const all = new Map<string, Aside>();
const listeners = new Set<() => void>();
const changed = () => listeners.forEach((tell) => tell());
const watch = (tell: () => void) => {
  listeners.add(tell);
  return () => void listeners.delete(tell);
};

export const beginAside = (answer: string, aside: Aside) => {
  all.set(answer, aside);
  changed();
};
export const asideFrom = (answer: string) => all.get(answer);
export const useAside = (answer: string) => useSyncExternalStore(watch, () => all.get(answer));
/** 那句话只交一次。 */
export function takeWords(answer: string) {
  const aside = all.get(answer);
  if (!aside?.it) return;
  all.set(answer, { of: aside.of });
  changed();
  return aside.it;
}

const COMMAND = /^\s*\/side(?:\s+|$)/i;
/** 「/side 问什么」里的那句话，只写了 /side 是空的；不是这个命令就没有。 */
export const asideIn = (text: string) => (COMMAND.test(text) ? text.replace(COMMAND, "") : undefined);
/** 正在打一个命令，还没打完。 */
export const typingCommand = (text: string, name: string) => /^\/[a-z]*$/i.test(text) && name.startsWith(text.toLowerCase()) && text.length < name.length;
