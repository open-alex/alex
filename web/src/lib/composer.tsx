import { useCallback, useSyncExternalStore, type KeyboardEvent, type SetStateAction } from "react";

/** 首页和对话页共用：回车发送；Shift+回车，或触屏上的回车换行；⌘/Ctrl+回车总是发送。 */
export function sendOnEnter(canSend: boolean, send: () => void) {
  return (e: KeyboardEvent<HTMLTextAreaElement>) => {
    // 选字的回车不是发送。Safari 先结束组字才发出这个键，isComposing 已经是 false，只剩键码 229。
    if (e.key !== "Enter" || e.nativeEvent.isComposing || e.keyCode === 229) return;
    const newline = e.shiftKey || e.altKey || window.matchMedia("(pointer: coarse)").matches;
    if (newline && !e.metaKey && !e.ctrlKey) return;
    e.preventDefault();
    if (canSend) send();
  };
}

/** 只占按钮行剩下的宽度，不把按钮挤到下一行；触屏上回车是换行，不显示。 */
export function SendHint() {
  return (
    <span className="pointer-coarse:hidden max-md:hidden min-w-0 flex-1 truncate text-right text-[11px] text-[var(--ink-3)]">
      回车发送，Shift+回车换行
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

/** 退出登录时用，之后页面会整页重载。 */
export function forgetTextDrafts() {
  for (const key of Object.keys(sessionStorage)) if (key.startsWith(PREFIX)) sessionStorage.removeItem(key);
}
