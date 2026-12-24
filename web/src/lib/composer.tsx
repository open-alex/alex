import { t } from "@lingui/core/macro";
import { useCallback, useLayoutEffect, useSyncExternalStore, type KeyboardEvent, type SetStateAction } from "react";
import { answered } from "@/api/webAccess";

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
const SENT = "alex.sent.";
const drafts = new Map<string, string>();
const sent = new Map<string, Sent[]>();
const listeners = new Set<() => void>();

/** 发出去、还没有下文的一句话。refused 是 Alex 回过话说没办，那就肯定没送到。 */
export type Sent = { text: string; assets: string[]; number: string; refused?: boolean };

function store(key: string, value: string) {
  try {
    if (value) sessionStorage.setItem(key, value);
    else sessionStorage.removeItem(key);
  } catch {
    // 存储写满时不能挡住打字和发送，内存里还有，只是刷新后不在。
  }
  for (const notify of listeners) notify();
}

function readDraft(id: string): string {
  let text = drafts.get(id);
  if (text === undefined) drafts.set(id, (text = sessionStorage.getItem(PREFIX + id) ?? ""));
  return text;
}

function writeDraft(id: string, text: string) {
  drafts.set(id, text);
  store(PREFIX + id, text);
}

function readSent(id: string): Sent[] {
  let all = sent.get(id);
  if (!all) sent.set(id, (all = JSON.parse(sessionStorage.getItem(SENT + id) ?? "[]") as Sent[]));
  return all;
}

function writeSent(id: string, all: Sent[]) {
  sent.set(id, all);
  store(SENT + id, all.length ? JSON.stringify(all) : "");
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

const same = (s: Sent, text: string, assets: string[]) => s.text === text && s.assets.join() === assets.join();

/** 发出去、不知道送到没有的话，刷新后也在。here 是还在输入框里的那一句。正在发的也算在里面。 */
export function useUnheard(id: string, assets: string[] = []) {
  const [text] = useTextDraft(id);
  const all = useSyncExternalStore(subscribe, () => readSent(id)).filter((s) => !s.refused);
  const here = all.find((s) => same(s, text, assets));
  // 附件离开这一页就没了，光剩下的字再发就是另一句。这样的只留单独列着的那一行，附件还跟着它。
  useLayoutEffect(() => {
    if (!here && all.some((s) => s.assets.length && s.text === text)) writeDraft(id, "");
    // 只看刚打开的时候，本人后来自己拿掉附件的不算。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id]);
  return { all, here, others: all.filter((s) => s !== here) };
}

/** 知道没送到的，再发就是新的一句。 */
export const forget = (id: string) => writeSent(id, []);

/** 知道送到了，或者本人不要了。输入框里还是那一句的，一起收掉。 */
export function settle(id: string, it: Sent) {
  writeSent(id, readSent(id).filter((s) => s.number !== it.number));
  if (readDraft(id) === it.text) writeDraft(id, "");
}

/** 没发成的放回输入框。框里已经有新打的字，两份都留：不知道送到没有的单独列着，没送到的接在新打的前面。 */
export function putBack(id: string, text: string) {
  const now = readDraft(id);
  if (!now) writeDraft(id, text);
  else if (!readSent(id).some((s) => !s.refused && s.text === text)) writeDraft(id, text + "\n" + now);
}

const newNumber = () => "web_" + Array.from(crypto.getRandomValues(new Uint32Array(4))).join("-");

/**
 * 把一句话发出去，send 拿到它的编号。没确认送到以前，字和编号都留着，刷新也在；
 * 同一句再发还是那个编号，Alex 不会做两遍。改过字或附件就是另一句。
 * number 是另有编号时给的，说没办的那一次用过的就不再用。
 */
export async function sendDraft<T>(id: string, assets: string[], send: (number: string) => Promise<T>, text = readDraft(id), number?: string) {
  const was = readSent(id).find((s) => same(s, text, assets));
  const it: Sent = { text, assets, number: was && !(number && was.refused) ? was.number : (number ?? newNumber()) };
  const others = () => readSent(id).filter((s) => s.number !== it.number);
  writeSent(id, [...others().filter((s) => s !== was && !s.refused), it]);
  try {
    const result = await send(it.number);
    writeSent(id, others());
    return result;
  } catch (e) {
    // 前一次没有回音的，这一次就算回了话，那一次送到没有还是不知道。
    if (answered(e) && (!was || was.refused)) writeSent(id, [...others(), { ...it, refused: true }]);
    throw e;
  }
}

/** 退出登录时用，之后页面会整页重载。 */
export function forgetTextDrafts() {
  drafts.clear();
  sent.clear();
  for (const key of Object.keys(sessionStorage)) if (key.startsWith(PREFIX) || key.startsWith(SENT)) sessionStorage.removeItem(key);
}
