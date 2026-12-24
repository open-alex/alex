import { t } from "@lingui/core/macro";
import { useCallback, useLayoutEffect, useRef, useSyncExternalStore, type KeyboardEvent, type SetStateAction } from "react";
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

/**
 * 发出去、还没有下文的一句话。why 是 Alex 回话说没办的原因。refused 是说没办以前也没有过没回音的，那就肯定没送到。
 * boxed 只对没送到的有用：字还在输入框里，原因写在框下面，改过以后也不再单独列出来。
 */
export type Sent = { text: string; assets: string[]; number: string; why?: string; refused?: boolean; boxed?: boolean };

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

/**
 * 发出去、没有下文的话，刷新后也在。all 是不知道送到没有的，正在发的也算在里面。
 * here 是还在输入框里的那一句，others 是不在框里、要单独列出来的，这两样里也有肯定没送到的。
 */
export function useUnheard(id: string, assets: string[] = []) {
  const [text] = useTextDraft(id);
  const every = useSyncExternalStore(subscribe, () => readSent(id));
  const here = every.find((s) => same(s, text, assets) && (!s.refused || s.boxed !== false));
  const opened = useRef<string>(undefined);
  // 没送到的在不在输入框里，只在刚知道和刚打开这一页的时候认一次。框里的字一直在变，打到一半碰巧一样的不算。
  useLayoutEffect(() => {
    const opening = opened.current !== id;
    opened.current = id;
    // 附件离开这一页就没了，要重新认。
    const settled = every.map((s) => (s.refused && (s.boxed === undefined || (opening && s.assets.length)) ? { ...s, boxed: same(s, text, assets) } : s));
    if (settled.some((s, i) => s.boxed !== every[i].boxed)) writeSent(id, settled);
    // 光剩下的字再发就是另一句。这样的只留单独列着的那一行，附件还跟着它。
    if (opening && !here && every.some((s) => s.assets.length && s.text === text)) writeDraft(id, "");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id, every]);
  return { all: every.filter((s) => !s.refused), here, others: every.filter((s) => s !== here && !(s.refused && s.boxed)) };
}

/** 知道没送到的，再发就是新的一句。 */
export const forget = (id: string) => writeSent(id, []);

/** 知道送到了，或者本人不要了。输入框里还是那一句的，一起收掉。 */
export function settle(id: string, it: Sent) {
  writeSent(id, readSent(id).filter((s) => s.number !== it.number));
  if (readDraft(id) === it.text) writeDraft(id, "");
}

const newNumber = () => "web_" + Array.from(crypto.getRandomValues(new Uint32Array(4))).join("-");

/**
 * 把一句话发出去，send 拿到它的编号。没确认送到以前，字和编号都留着，刷新也在；
 * 同一句再发还是那个编号，Alex 不会做两遍。改过字或附件就是另一句。
 * 没发成时输入框要是空的，就把字放回去；框里有新打的字就不动它，光标和打到一半的拼音都还在，没发成的由 Unheard 单独列着。
 * number 是另有编号时给的，说没办的那一次用过的就不再用。
 */
export async function sendDraft<T>(id: string, assets: string[], send: (number: string) => Promise<T>, text = readDraft(id), number?: string) {
  const was = readSent(id).find((s) => same(s, text, assets));
  const it: Sent = { text, assets, number: was && !(number && was.refused) ? was.number : (number ?? newNumber()) };
  const others = () => readSent(id).filter((s) => s.number !== it.number);
  // 没送到、字还在输入框里的那句，已经改成了现在发的这一句。
  writeSent(id, [...others().filter((s) => s !== was && !(s.refused && s.boxed)), it]);
  try {
    const result = await send(it.number);
    writeSent(id, others());
    return result;
  } catch (e) {
    if (!assets.length && !readDraft(id)) writeDraft(id, text);
    // 前一次没有回音的，这一次就算回了话，那一次送到没有还是不知道。
    if (answered(e)) writeSent(id, [...others(), { ...it, why: (e as Error).message, refused: !was || was.refused }]);
    throw e;
  }
}

/** 退出登录时用，之后页面会整页重载。 */
export function forgetTextDrafts() {
  drafts.clear();
  sent.clear();
  for (const key of Object.keys(sessionStorage)) if (key.startsWith(PREFIX) || key.startsWith(SENT)) sessionStorage.removeItem(key);
}
