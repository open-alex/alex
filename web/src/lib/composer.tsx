import { t } from "@lingui/core/macro";
import type { QueryClient } from "@tanstack/react-query";
import { useCallback, useSyncExternalStore, type KeyboardEvent, type SetStateAction } from "react";
import { api, type HubStatus } from "@/api/client";
import { subscribeToStream } from "@/api/useEvents";
import { unreached } from "@/api/webAccess";
import { Spinner } from "@/components/affect/spinner-clean";
import { WordsButton } from "@/components/chat/WaitingMessage";
import { forgetAllAttachments, forgetAttachments } from "./attachments";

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

// 在路上的那句的编号，和总台说的它在等哪台设备。同一时间只有一句在路上。
const onItsWay = { number: "", waits: "" };
const watchers = new Set<() => void>();
function waitsFor(number: string, waits = "") {
  Object.assign(onItsWay, { number, waits });
  for (const notify of watchers) notify();
}
subscribeToStream((type, payload) => {
  if (type === "send.waiting" && payload.message === onItsWay.number) waitsFor(onItsWay.number, String(payload.text));
});
/** 总台收下了这句，正在等一台刚断开的设备。没在等就是空的。 */
export const useWaitsFor = () => useSyncExternalStore((notify) => { watchers.add(notify); return () => { watchers.delete(notify); }; }, () => onItsWay.waits);

/** 发出去还没着落的一句。设备没连上时先留在这一页，能拿回去。 */
export function Going({ words, waiting, doing, onTakeBack }: { words: string; waiting: boolean; doing: string; onTakeBack: () => void }) {
  const waits = useWaitsFor();
  return (
    <div role="status" data-sending className="alex-fade-in flex min-w-0 items-center gap-2 px-1 text-[12.5px] text-[var(--ink-2)] max-md:flex-wrap">
      <Spinner size={12} />
      <span className="shrink-0">{waiting ? t`设备没连上，连上就发，这一页先别关` : waits || doing}</span>
      <span className="min-w-0 truncate text-[var(--ink-3)]">「{words}」</span>
      {waiting && <span className="ml-auto shrink-0 text-[11.5px] text-[var(--ink-3)]"><WordsButton onClick={onTakeBack}>{t`放回输入框`}</WordsButton></span>}
    </div>
  );
}

const pause = (ms: number) => new Promise<undefined>((done) => window.setTimeout(done, ms));

/**
 * 这句话用哪个档位。页面刚打开就发，档位还没读到，等它几秒再带上默认的：不带档位，
 * 总台就挑第一个能用的执行器，不是本人设的那个。读不到也照常发，话不能丢。
 */
export async function tierToSend(qc: QueryClient, chosen: string): Promise<string | undefined> {
  if (chosen) return chosen;
  let late = false;
  const read = async () => {
    // 断开又恢复时，正在读的那次会被取消，要再读。
    for (; !late; await pause(300)) {
      const got = await qc.ensureQueryData({ queryKey: ["tiers"], queryFn: api.tiers }).catch(() => undefined);
      if (got) return got.tiers;
    }
  };
  const tiers = await Promise.race([read(), pause(5000)]);
  late = true;
  return (tiers?.find((t) => t.is_default) ?? tiers?.[0])?.id;
}

/** 本人把还没交出去的一句拿了回来，不是没发成。 */
export class TakenBack extends Error {}
const holding = new Map<string, () => void>();
export const takeBack = (id: string) => holding.get(id)?.();

/** 一台设备都没连上时，总台不收新的活，也不替人留着。所以这句先留在这一页，有设备连上再交出去。 */
export async function deviceBack(qc: QueryClient, id: string) {
  let dropped = false;
  holding.set(id, () => { dropped = true; });
  for (; qc.getQueryData<HubStatus>(["status"])?.nodes_online === 0; await pause(200)) if (dropped) throw new TakenBack();
}

/** 没发成的一句回到框里，等的时候又写的接在它下面。 */
export const withSent = (words: string) => (now: string) => (now === words ? now : [words, now].filter(Boolean).join("\n"));
/** 送到了就从框里拿掉，只留后来写的。 */
export const withoutSent = (words: string) => (now: string) => (now === words ? "" : now.startsWith(words + "\n") ? now.slice(words.length + 1) : now);

const PREFIX = "alex.draft.";
const NUMBER = "alex.draft-number.";
const drafts = new Map<string, string>();
const listeners = new Set<() => void>();

function readDraft(id: string): string {
  let text = drafts.get(id);
  if (text === undefined) drafts.set(id, (text = sessionStorage.getItem(PREFIX + id) ?? ""));
  return text;
}

function writeDraft(id: string, text: string) {
  if (text === readDraft(id)) return; // 离开这一页时从存储里拿掉的，不能又写回去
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
 * 每个输入框的文字草稿，留在当前标签页，离开和刷新都在。附件见 attachments.ts。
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

// 没等到结果的一句话留着编号，刷新后再发也还是同一句，Alex 不会做两遍。改过字或附件就是另一句。
function numberOf(id: string, words: string): string {
  const [was, kept] = JSON.parse(sessionStorage.getItem(NUMBER + id) ?? "[]") as string[];
  if (was === words && kept) return kept;
  const next = "web_" + Array.from(crypto.getRandomValues(new Uint32Array(4))).join("-");
  try {
    sessionStorage.setItem(NUMBER + id, JSON.stringify([words, next]));
  } catch {
    // 存储写满时照样发，只是失败后再发会是一个新编号。
  }
  return next;
}

/** 发到一半断开的那句，连上以后按编号问总台收到没有。没收到的留在输入框里，由本人再发。 */
async function askWhereSaid(id: string, number: string, onSaid: (at: { thread_id: string }) => void) {
  for (;;) {
    await pause(1000);
    if (!sessionStorage.getItem(NUMBER + id)?.includes(number)) return; // 又发过，已经有了回音
    try {
      const at = await api.whereSaid(number);
      sessionStorage.removeItem(NUMBER + id);
      return onSaid(at);
    } catch (e) {
      if (!unreached(e)) return;
    }
  }
}

/**
 * 把一个输入框里的话发出去，send 拿到这句话的编号。没等到结果就刷新的，话多半已经送到，
 * 不再留着，免得又发一遍；没发成的、发送之后又改过的，照旧留着。
 * first 是发之前要等的，等的时候还没发，刷新了字照旧留着。
 * 断开了照没发成算，后来发现其实送到了，再叫一次 onSaid。
 * 用 beforeunload，因为浏览器会在 pagehide 之前掐断请求，看着像发送失败。手机 Safari 没有这个事件，刷新后字还在。
 */
export async function sendDraft<T>(id: string, assets: string[], send: (number: string) => Promise<T>, onSaid: (at: { thread_id: string }) => void, first?: Promise<unknown>) {
  const sent = readDraft(id);
  const number = numberOf(id, JSON.stringify([sent, ...assets]));
  await first;
  const leave = () => {
    if (onItsWay.waits) return; // 还没交到设备手里，等不到就没发成。真送到了再发也还是同一句
    if ((sessionStorage.getItem(PREFIX + id) ?? "") !== sent) return;
    sessionStorage.removeItem(PREFIX + id);
    forgetAttachments(id);
  };
  window.addEventListener("beforeunload", leave);
  waitsFor(number);
  try {
    const result = await send(number);
    sessionStorage.removeItem(NUMBER + id);
    return result;
  } catch (e) {
    if (unreached(e)) void askWhereSaid(id, number, onSaid);
    throw e;
  } finally {
    window.removeEventListener("beforeunload", leave);
    waitsFor("");
  }
}

/** 退出登录时用，之后页面会整页重载。 */
export function forgetTextDrafts() {
  drafts.clear();
  forgetAllAttachments();
  for (const key of Object.keys(sessionStorage)) if (key.startsWith(PREFIX) || key.startsWith(NUMBER)) sessionStorage.removeItem(key);
}
