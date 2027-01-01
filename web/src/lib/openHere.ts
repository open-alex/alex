import { useSyncExternalStore } from "react";

/** 接着原来的会话，还是只开一个命令行。 */
export type TerminalView = "term" | "shell";
interface Ask { thread: string; view: TerminalView }
let asked: Ask | undefined;
const listeners = new Set<() => void>();
const ask = (next?: Ask) => {
  asked = next;
  listeners.forEach((changed) => changed());
};
const watch = (changed: () => void) => {
  listeners.add(changed);
  return () => listeners.delete(changed);
};

/** 在哪条对话里打开终端。只算一次，刷新网页不会又开一个。 */
export const openHere = (thread: string, view: TerminalView) => ask({ thread, view });
export const useOpenHere = () => [useSyncExternalStore(watch, () => asked), () => ask()] as const;
