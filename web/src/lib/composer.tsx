import { t } from "@lingui/core/macro";
import { useCallback, useSyncExternalStore, type KeyboardEvent, type SetStateAction } from "react";

/** 首页和对话页共用：回车发送；Shift+回车，或触屏上的回车换行；⌘/Ctrl+回车总是发送。 */
export function sendOnEnter(send: () => void) {
  return (e: KeyboardEvent<HTMLTextAreaElement>) => {
    // 选字的回车不是发送。Safari 先结束组字才发出这个键，isComposing 已经是 false，只剩键码 229。
    if (e.key !== "Enter" || e.nativeEvent.isComposing || e.keyCode === 229) return;
    const newline = e.shiftKey || e.altKey || window.matchMedia("(pointer: coarse)").matches;
    if (newline && !e.metaKey && !e.ctrlKey) return;
    e.preventDefault();
    send();
  };
}

/** 只占按钮行剩下的宽度，不把按钮挤到下一行；放不下就折到看不见的第二行。触屏上回车是换行，不显示。 */
export function SendHint() {
  return (
    <span className="pointer-coarse:hidden max-md:hidden flex h-4 min-w-0 flex-1 flex-wrap justify-end overflow-hidden text-[11px] leading-4 text-[var(--ink-3)]">
      <i className="h-4 w-px" />
      <span className="whitespace-nowrap">{t`回车发送，Shift+回车换行`}</span>
    </span>
  );
}

const PREFIX = "alex.draft.";
const drafts = new Map<string, string>();
const listeners = new Set<() => void>();

function readDraft(id: string): string {
  let text = drafts.get(id);
  if (text === undefined) drafts.set(id, (text = sessionStorage.getItem(PREFIX + id) ?? ""));
  return text;
}

function writeDraft(id: string, text: string) {
  drafts.set(id, text);
  try {
    if (text) sessionStorage.setItem(PREFIX + id, text);
    else sessionStorage.removeItem(PREFIX + id);
  } catch {
    // 存储写满时不能挡住打字，草稿仍在内存里，只是刷新后不在。
  }
  for (const notify of listeners) notify();
}

function subscribe(notify: () => void) {
  listeners.add(notify);
  return () => {
    listeners.delete(notify);
  };
}

/**
 * 每个输入框的文字草稿，留在当前标签页，离开和刷新都在，不含附件。
 * 存在组件外面：发送还没返回就离开这一页时，成功后仍要清掉，否则回来会以为没发出去。
 */
export function useTextDraft(id: string) {
  const text = useSyncExternalStore(subscribe, () => readDraft(id));
  const setText = useCallback(
    (next: SetStateAction<string>) => writeDraft(id, typeof next === "function" ? next(readDraft(id)) : next),
    [id],
  );
  return [text, setText] as const;
}

/**
 * 把一个输入框里的话发出去，request 是已经发出的请求。没等到结果就刷新的，话多半已经送到，
 * 不再留着，免得又发一遍；没发成的、发送之后又改过的，照旧留着。
 * 用 beforeunload，因为浏览器会在 pagehide 之前掐断请求，看着像发送失败。手机 Safari 没有这个事件，刷新后字还在。
 */
export async function sendDraft<T>(id: string, request: Promise<T>) {
  const sent = readDraft(id);
  const leave = () => {
    if (sessionStorage.getItem(PREFIX + id) === sent) sessionStorage.removeItem(PREFIX + id);
  };
  window.addEventListener("beforeunload", leave);
  try {
    return await request;
  } finally {
    window.removeEventListener("beforeunload", leave);
  }
}

/** 退出登录时用，之后页面会整页重载。 */
export function forgetTextDrafts() {
  drafts.clear();
  for (const key of Object.keys(sessionStorage)) if (key.startsWith(PREFIX)) sessionStorage.removeItem(key);
}
