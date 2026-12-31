import { t } from "@lingui/core/macro";
import type { QueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useSyncExternalStore, type KeyboardEvent, type SetStateAction } from "react";
import { api, type HubStatus, type SendChatResult } from "@/api/client";
import { subscribeToStream } from "@/api/useEvents";
import { answered, HubError, onLoggedIn } from "@/api/webAccess";
import type { PendingAttachment } from "@/components/chat/MediaAttachments";
import type { Choice } from "./choice";
import { forgetAllAttachments, isReady, keep, readFiles, release, revive, useAttachments, writeFiles, type Kept } from "./attachments";

/** 首页和对话页共用：回车发送；Shift+回车，或触屏上的回车换行；⌘/Ctrl+回车总是发送。 */
export function sendOnEnter(send: () => void, restore?: () => void) {
  return (e: KeyboardEvent<HTMLTextAreaElement>) => {
    // 选字的回车不是发送。Safari 先结束组字才发出这个键，isComposing 已经是 false，只剩键码 229。
    if (e.nativeEvent.isComposing || e.keyCode === 229) return;
    if (e.key === "ArrowUp") {
      const el = e.currentTarget;
      if (!restore || e.defaultPrevented || e.repeat || e.shiftKey || e.altKey || e.metaKey || e.ctrlKey ||
        el.disabled || el.readOnly || el.value !== "" || el !== document.activeElement) return;
      e.preventDefault();
      restore();
      return;
    }
    if (e.key !== "Enter") return;
    const newline = e.shiftKey || e.altKey || window.matchMedia("(pointer: coarse)").matches;
    if (newline && !e.metaKey && !e.ctrlKey) return;
    e.preventDefault();
    send();
  };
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
  const main = tiers?.find((t) => t.is_default) ?? tiers?.[0];
  return main?.daily ? "default" : main?.id;
}

/** 一台设备都没连上。总台这时不收新的活，也不替人留着，所以话先留在这一页，有设备连上再交出去。 */
export const noDevice = (qc: QueryClient) => qc.getQueryData<HubStatus>(["status"])?.nodes_online === 0;

/** 还没开出对话的那一页，用的输入框。 */
export const NEW = "new";
/** 从某条回答分出来、还没说第一句的那一页，也有自己的输入框。 */
const BRANCH = "branch:";
export const branchBox = (answer: string) => BRANCH + answer;
export const branchOfBox = (id: string) => (id.startsWith(BRANCH) ? id.slice(BRANCH.length) : "");
/** 这个输入框还没有自己的对话，说了第一句才开出来。 */
export const unopened = (id: string) => id === NEW || !!branchOfBox(id);

/**
 * 发出去、还没有着落的一句，连同它的附件和当时选好的项。一按发送它就不在输入框里了，框里的都是后面写的；
 * 送到了就不再记着，肯定没送到才回到框里，框里又有了字就单独列在上面。从来不拿框里的字去认它。
 */
export type Sent = {
  text: string;
  files: PendingAttachment[];
  /** 再发还是这个编号，Alex 不会做两遍。 */
  number: string;
  /**
   * queue 等前一句，device 等设备，out 交出去了，unheard 没等到回音，还不知道送到没有，
   * lost 肯定没送到，box 也没送到，回到了输入框里，可以再改。
   */
  at: "queue" | "device" | "out" | "unheard" | "lost" | "box";
  /** 总台收下了，正在等一台刚断开的设备，写明是哪台。 */
  waits?: string;
  /** 没送到的原因。 */
  why?: string;
  hostChoice?: HubError["hostChoice"];
  /** 没送到是因为前一句没送到，那一句的编号。 */
  after?: string;
  /** 按下的时候选着什么。再发还是照这个，不看那时候框旁边选着什么。 */
  picked?: Choice;
  /** 点过“新建对话”，它和框里的不是一件事。同一件事的几句记着同一个编号，照旧进同一条。 */
  apart?: string;
  /** 同一件事的前一句已经开出了这条对话，它没送到，还留在原来那一页。再发就去那里。 */
  to?: string;
};

/** 送到了。断开过、后来才问到的，只知道在哪条对话里；还在问归哪条时，thread_id 是空的。 */
export type Arrived = Partial<SendChatResult> & { thread_id: string; late?: boolean };

const PREFIX = "alex.draft.";
const SENT = "alex.sent.";
/** 框旁边选好的项也是一份草稿，见 choice.ts。 */
export const CHOICE = "choice.";
const drafts = new Map<string, string>();
// The visible sender name alone cannot prove that a person typed this
// request. Keep just the last acknowledged composer id per conversation
// for this sign-in. Never keep another copy of the words or attachments.
let typed = new Map<string, string>();
export const typedHere = (thread: string, number?: string) => !!number && typed.get(thread) === number;
const forgetTyped = () => { typed = new Map(); };
onLoggedIn(forgetTyped);
const sent = new Map<string, Sent[]>();
/** 这一页正在管的编号。刷新以后就没有了。 */
const live = new Set<string>();
/** 每个输入框排在最后的那句。按下的先后就是交出去的先后。没送到的话是哪一句没送到。 */
const line = new Map<string, Promise<string | undefined>>();
const listeners = new Set<() => void>();

function store(key: string, value: string) {
  try {
    if (value) sessionStorage.setItem(key, value);
    else sessionStorage.removeItem(key);
  } catch {
    // 存储写满时不能挡住打字和发送，内存里还有，只是刷新后不在。
  }
  for (const notify of listeners) notify();
}

export function readDraft(id: string): string {
  let text = drafts.get(id);
  if (text === undefined) drafts.set(id, (text = sessionStorage.getItem(PREFIX + id) ?? ""));
  return text;
}

function writeDraft(id: string, text: string, kept = text) {
  if (text === readDraft(id)) return;
  drafts.set(id, text);
  store(PREFIX + id, kept);
}

export const readChoice = (id: string) => JSON.parse(readDraft(CHOICE + id) || "{}") as Choice;

const packed = (choice: Choice) => (Object.keys(choice).length ? JSON.stringify(choice) : "");

/** 离开或者刷新以后还算数的：完全放行不在里面。 */
export const lasting = ({ permission, ...rest }: Choice): Choice => (permission && permission !== "bypass" ? { ...rest, permission } : rest);

export const writeChoice = (id: string, choice: Choice) => writeDraft(CHOICE + id, packed(choice), packed(lasting(choice)));

/** 按下以后又动过的那几项。 */
const changed = (was: Choice | undefined, now: Choice) =>
  // 点名跟着字走，发出去时就清了。还在的都是给后面写的那句的，和上一句点了同一个也要留着。
  Object.fromEntries(Object.entries(now).filter(([k, v]) => k === "mentions" || JSON.stringify(v) !== JSON.stringify(was?.[k as keyof Choice]))) as Choice;

/** 两处写的字接到一起，选好的项以后一份为准，点名的两边都留。 */
const joined = (a: Choice | undefined, b: Choice): Choice => {
  const mentions = [...(a?.mentions ?? []), ...(b.mentions ?? [])];
  return { ...a, ...b, ...(mentions.length && { mentions }) };
};

export function readSent(id: string): Sent[] {
  let all = sent.get(id);
  if (!all) {
    const kept = JSON.parse(sessionStorage.getItem(SENT + id) ?? "[]") as (Sent & { files: Kept[] })[];
    sent.set(id, (all = kept.map((it) => ({ ...it, files: revive(it.files) }))));
  }
  return all;
}

export function writeSent(id: string, all: Sent[]) {
  sent.set(id, all);
  store(SENT + id, all.length ? JSON.stringify(all.map((it) => ({ ...it, files: keep(it.files), picked: it.picked && lasting(it.picked) }))) : "");
}

function subscribe(notify: () => void) {
  listeners.add(notify);
  return () => {
    listeners.delete(notify);
  };
}

/**
 * 每个输入框的文字草稿，留在当前标签页，离开和刷新都在。附件见 attachments.ts。
 * 存在组件外面：发送还没返回就离开这一页，后来没送到的，字照样回得来。
 */
export function useTextDraft(id: string) {
  const text = useSyncExternalStore(subscribe, () => readDraft(id));
  return [text, useSetTextDraft(id)] as const;
}

/**
 * 只往框里写，不跟着字重画。整页只用这个：订阅全文的话，每敲一个字整页重画一遍。
 * 事件里要看框里现在写着什么，用 readDraft。
 */
export function useSetTextDraft(id: string) {
  return useCallback(
    (next: SetStateAction<string>) => writeDraft(id, typeof next === "function" ? next(readDraft(id)) : next),
    [id],
  );
}

export const isEmpty = (id: string) => !readDraft(id).trim() && !readFiles(id).length;

/** 框里没写着什么，也没有给下一句选好什么，也没有话还没着落。 */
export const isIdle = (id: string) => isEmpty(id) && !readDraft(CHOICE + id) && !readSent(id).length;

/** 一个输入框发出去、还没有着落的话。box 是回到了框里的那句，others 是不在框里、要列在上面的。 */
export function useSent(id: string) {
  const all = useSyncExternalStore(subscribe, () => readSent(id));
  // 只订阅“空没空”：调它的是整页。
  const blank = useSyncExternalStore(subscribe, () => !readDraft(id).trim());
  const empty = useAttachments(id).items.length === 0 && blank;
  // 框清空了，回来的那句就是不要了，再写的是新的一句。
  useEffect(() => {
    if (empty && readSent(id).some((it) => it.at === "box")) writeSent(id, readSent(id).filter((it) => it.at !== "box"));
  }, [id, empty]);
  return { all, box: all.find((it) => it.at === "box"), others: all.filter((it) => it.at !== "box") };
}

export const newNumber = () => "web_" + Array.from(crypto.getRandomValues(new Uint32Array(4))).join("-");

/** 不是在输入框里写的一句，比如按了“继续”。 */
export const sentence = (text: string): Sent => ({ text, files: [], number: newNumber(), at: "queue" });

/** 交给总台的字和附件。 */
export function contents({ text, files }: Sent) {
  const asset_ids = files.flatMap((f) => f.assetId ?? []);
  return { prompt: text.trim() || t`请查看附件内容并给出分析。`, asset_ids: asset_ids.length ? asset_ids : undefined };
}

/** 把输入框里的字和附件整个拿出来发。没写字，或者附件还没传好，就什么都不拿。连按两下时，第二下已经没有东西了。 */
export function take(id: string): Sent | undefined {
  const it: Sent = { ...sentence(readDraft(id)), files: readFiles(id) };
  if (isEmpty(id) || !it.files.every(isReady)) return;
  const names = (files: PendingAttachment[]) => files.map((f) => f.assetId).join();
  const was = readSent(id).find((s) => s.at === "box");
  // 没送到、回来以后一个字都没改的，还是同一句。
  if (was && was.text === it.text && names(was.files) === names(it.files)) it.number = was.number;
  writeSent(id, readSent(id).filter((s) => s !== was));
  writeDraft(id, "");
  writeFiles(id, []);
  return it;
}

function find(number: string) {
  for (const [id, all] of sent) {
    const it = all.find((s) => s.number === number);
    if (it) return { id, it };
  }
}

const change = (number: string, how: Partial<Sent>) => {
  const { id } = find(number) ?? {};
  if (id) writeSent(id, readSent(id).map((s) => (s.number === number ? { ...s, ...how } : s)));
};

subscribeToStream((type, { message, text }) => {
  if (type === "send.waiting") change(String(message), { waits: String(text) });
});

/** 不管它了。它要是还没交出去，就不交了。 */
export function drop(number: string) {
  const { id } = find(number) ?? {};
  if (id) writeSent(id, readSent(id).filter((s) => s.number !== number));
}

/** 没送到，而原因写在按下的那个地方，还能在那里再按：这一句就不留着，也不占着框。回来的是原因，送到了就没有。 */
export function giveUp(number: string) {
  const { id, it } = find(number) ?? {};
  if (!id || !it) return;
  drop(number);
  if (it.at === "box" && readDraft(id) === it.text) writeDraft(id, "");
  return it.why;
}

/** 本人要它回输入框，框里已经写着的接在它下面。没送到、原样回去的还是同一句。 */
export function takeBack({ number }: Sent) {
  const { id, it } = find(number) ?? {};
  if (!id || !it) return;
  if (it.at === "lost" && isEmpty(id)) change(number, { at: "box" });
  else drop(number);
  writeChoice(id, joined(it.picked, readChoice(id)));
  writeDraft(id, [it.text, readDraft(id)].filter(Boolean).join("\n"));
  writeFiles(id, [...it.files, ...readFiles(id)]);
}

/** 肯定没送到。框空着就回到框里；框里有字，或者框已经是另一件事的了，就一个都不动，光标和打到一半的拼音都还在。 */
function lose(number: string, why: string) {
  const { id, it } = find(number) ?? {};
  if (!id || !it) return;
  const empty = isEmpty(id) && !it.apart;
  if (empty) {
    writeSent(id, readSent(id).filter((s) => s.at !== "box"));
    writeChoice(id, joined(it.picked, readChoice(id)));
    writeDraft(id, it.text);
    writeFiles(id, it.files);
  }
  change(number, { at: empty ? "box" : "lost", why, waits: undefined });
}

/**
 * 新对话开出来了，后面排着的、写的字、附件和选好的项都是接着它说的，整个跟过去；没再动过的项，这条对话已经在用了。
 * 点过“新建对话”的，跟过去的只有和它一起说、已经排着的那几句，框里的是另一件事；没送到的还列在原来那一页，人就在那里看着。
 */
function follow({ apart, picked }: Sent, to: string, from: string) {
  if (!apart) {
    writeDraft(to, [readDraft(to), readDraft(from)].filter(Boolean).join("\n"));
    writeDraft(from, "");
    writeFiles(to, [...readFiles(to), ...readFiles(from)]);
    writeFiles(from, []);
    writeChoice(to, joined(readChoice(to), readChoice(from)));
    writeChoice(from, {});
  }
  const all = readSent(from).map((it) => (it.apart === apart ? { ...it, to, picked: changed(picked, it.picked ?? {}) } : it));
  const goes = all.filter((it) => it.apart === apart && (!apart || isGoing(it)));
  writeSent(to, [...readSent(to), ...goes.map((it) => ({ ...it, apart: undefined, to: undefined }))]);
  writeSent(from, all.filter((it) => !goes.includes(it)));
  const last = line.get(apart ?? from);
  if (last) line.set(to, last);
  line.delete(apart ?? from);
}

/** 点了“新建对话”。还没有着落的那几句归它们自己那条，之后说的另开一条。框里的字不动。 */
export function setApart() {
  const mine = readSent(NEW).filter((it) => !it.apart && it.at !== "box");
  if (!mine.length) return;
  const apart = mine[0]!.number;
  writeSent(NEW, readSent(NEW).map((it) => (mine.includes(it) ? { ...it, apart } : it)));
  writeChoice(NEW, changed(mine.at(-1)!.picked, readChoice(NEW)));
  const last = line.get(NEW);
  if (last) line.set(apart, last);
  line.delete(NEW);
}

/** 过一秒再问，网一回来马上就问。 */
const nextTry = () =>
  new Promise<void>((done) => {
    const go = () => {
      window.clearTimeout(id);
      window.removeEventListener("online", go);
      done();
    };
    const id = window.setTimeout(go, 1000);
    window.addEventListener("online", go);
  });

/** 按编号问总台收到没有，问到为止。没收到是 null，本人说不管它了是 undefined。 */
async function ask(number: string) {
  for (let cut = false; ; await nextTry()) {
    if (find(number)?.it.at !== "unheard") return;
    if (cut) change(number, { waits: undefined });
    try {
      return await api.whereSaid(number);
    } catch (e) {
      if (e instanceof HubError && e.status === 404) return null;
      // 问得久是它还在等设备；连不上总台了，就不知道它还等不等。刷新也会掐断这一问，那不算，所以下一次再问时才改口。
      cut = e instanceof HubError;
    }
  }
}

type Way = {
  /** Direct typing in a personal conversation, not a generated command or retry. */
  typedInChat?: boolean;
  /** 现在能不能交出去，不能就先留在这一页。 */
  away?: () => boolean;
  /** 轮到它了，备好要交的东西。id 是它这时候在哪个输入框，前一句刚开出对话的，已经是那条对话。没有 post 就是交过了，只问送到没有。 */
  post?: (id: string, it: Sent) => Promise<(number: string) => Promise<Arrived>>;
  /** id 是它送到时在哪个输入框，和 res 同一刻，页面跟着换过去，中间没有一帧是空的。 */
  arrived: (res: Arrived, id: string, it: Sent) => void;
};

/**
 * 把一句话交出去，一直管到有着落。同一个输入框里按先后一句一句交，前一句没送到，后面的就先停下，免得没头没尾地送过去。
 * 没等到回音的不当成没送到，按编号问清楚了再说。
 */
export async function send(id: string, it: Sent, { away, post, arrived, typedInChat }: Way) {
  const { number } = it;
  if (live.has(number)) return;
  // A response from before a login change writes only to the old map.
  const receipts = typedInChat ? typed : undefined;
  live.add(number);
  let over!: (failed?: string) => void;
  const queue = it.to ?? it.apart ?? id;
  const before = line.get(queue);
  const mine = new Promise<string | undefined>((done) => (over = done));
  line.set(queue, mine);
  writeSent(id, [
    ...readSent(id).filter((s) => s.number !== number),
    { ...it, at: post ? "queue" : "unheard", why: undefined, after: undefined, picked: it.picked ?? readChoice(id) },
  ]);
  let failed: string | undefined;
  try {
    const ahead = await before;
    let res: Arrived | undefined;
    if (post) {
      if (ahead) {
        change(number, { after: ahead });
        throw new Error(t`前一句没送到，先停在这里`);
      }
      const waits = () => ["queue", "device"].includes(find(number)?.it.at ?? "");
      if (waits() && away?.()) change(number, { at: "device" });
      while (waits() && away?.()) await pause(200);
      if (!waits()) return;
      const here = find(number)!;
      const go = await post(here.it.to ?? here.id, here.it);
      if (!waits()) return;
      change(number, { at: "out" });
      res = await go(number).catch((e: unknown) => {
        if (answered(e)) throw e;
        change(number, { at: "unheard" });
        return undefined;
      });
    }
    if (!res) {
      const said = await ask(number);
      if (said === undefined) return;
      if (!said) throw new Error(t`刚才断开了一会儿`);
      res = { ...said, late: true };
    }
    const got = find(number);
    if (!got) return; // 退出登录了
    drop(number);
    release(got.it.files);
    if (!got.it.apart) writeChoice(got.id, changed(got.it.picked, readChoice(got.id)));
    if (unopened(got.id) && res.thread_id) follow(got.it, res.thread_id, got.id);
    if (res.thread_id) receipts?.set(res.thread_id, number);
    arrived(res, got.id, got.it);
  } catch (e) {
    failed = number;
    if (e instanceof HubError && e.hostChoice) change(number, { hostChoice: e.hostChoice });
    lose(number, (e as Error).message);
  } finally {
    live.delete(number);
    for (const [box, last] of line) if (last === mine) line.delete(box);
    over(failed);
  }
}

/** 打开这一页时，把刷新以前没有着落的接着管：交出去过的问送到没有，还没交的就是没交。 */
export function useLeftOver(id: string, arrived: Way["arrived"]) {
  useEffect(() => {
    for (const it of readSent(id)) {
      if (live.has(it.number)) continue;
      if (it.at === "out" || it.at === "unheard") void send(id, it, { arrived });
      else if (it.at === "queue" || it.at === "device") lose(it.number, t`刷新页面时还没发出去`);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id]);
}

/** 因为前一句没送到停下的，前一句后来有了着落，就不能再那么说了。 */
export const whyNot = ({ why = "", after }: Sent) => (after && !find(after) ? t`先停下了，还没发` : why);

/** 框旁边现在选的，和它当时选的不一样。再发用不上现在选的，要先说一声。 */
export const repicked = ({ number, picked }: Sent) => {
  const box = find(number)?.id;
  return !!box && Object.keys(changed(picked, readChoice(box))).some((k) => k !== "mentions");
};

/** 这个输入框里还有话在路上，或者排着。 */
export const isGoing = (it: Sent) => it.at !== "lost" && it.at !== "box";

/** 退出登录时用，之后页面会整页重载。 */
export function forgetTextDrafts() {
  forgetTyped();
  drafts.clear();
  sent.clear();
  forgetAllAttachments();
  for (const key of Object.keys(sessionStorage)) if (key.startsWith(PREFIX) || key.startsWith(SENT)) sessionStorage.removeItem(key);
}
