import { t } from "@lingui/core/macro";
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type MouseEvent, type RefObject } from "react";
import { flushSync } from "react-dom";
import type { ProgressItem } from "@/api/client";
import { noReply } from "@/api/webAccess";
import { useRefreshWork } from "@/components/MissionActions";
import { reducedMotion } from "@/lib/motion";

const SHOWN_MS = 2500;
const STILL_MS = 700;
const NOTE_MS = 4000;

type Kept<T> = { key: string; item: T; index: number; said: string; at?: number };
export type KeptRow<T> = {
  key: string;
  item: T;
  /** 正在办的是哪一样。 */
  doing?: string;
  /** 办好了，写在按钮的位置上。 */
  said?: string;
};
export type KeptRows<T> = ReturnType<typeof useKeptRows<T>>;
/** 再等多久、说下一步、取消等待、回群里的一问，都要先写点什么或者再确认一次。 */
export type Ask = "extend" | "instruction" | "cancel-wait" | "reply";
export type OwnerRows = ReturnType<typeof useOwnerRows>;

/** 同一件事换了版本，或者又失败了一次，要看的就不是刚才那一条了。 */
export const ownerKey = (i: ProgressItem) =>
  i.approval_id ?? i.choice?.id ?? [i.group_ask?.id ?? i.trigger_id ?? i.mission_id ?? i.thread_id, i.phase, i.message_id ?? (i.group_ask && i.since), i.revision].join(" ");

/** “等你”的各行，和从一行里打开的那个对话框，见 OwnerAsk。 */
export function useOwnerRows(items: ProgressItem[], readAt: number) {
  const [asking, setAsking] = useState<{ item: ProgressItem; mode: Ask; open: boolean; at: number }>();
  return {
    ...useKeptRows(items, ownerKey, readAt),
    asking,
    ask: (item: ProgressItem, mode: Ask) => setAsking({ item, mode, open: true, at: Date.now() }),
    // 关上的那一会儿还要写着原来的字。
    asked: () => setAsking((was) => was && { ...was, open: false }),
  };
}

/**
 * 一按就生效的几行。处理完的那一行先原地留着写明结果，不让下一行顶到鼠标底下。
 * readAt 是这份清单什么时候读到的。
 */
export function useKeptRows<T>(items: T[], keyOf: (item: T) => string, readAt: number) {
  const qc = useQueryClient();
  const refresh = useRefreshWork();
  const [kept, setKept] = useState<Kept<T>[]>([]);
  const [told, tell] = useState({ text: "", key: "" }), receipt = told.text;
  const setReceipt = useCallback((text: string) => tell({ text, key: "" }), []);
  const [problem, setProblem] = useState<{ key: string; text: string; at: number }>();
  const box = useRef<HTMLDivElement>(null);
  const note = useRef<HTMLDivElement>(null);
  const touched = useRef(0);

  const row = ({ key, item }: Pick<Kept<T>, "key" | "item">): KeptRow<T> => {
    const mine = kept.find((k) => k.key === key);
    return { key, item, doing: mine && !mine.at ? mine.said : undefined, said: mine?.at ? mine.said : undefined };
  };
  const rows = items.map((item) => row({ key: keyOf(item), item }));
  const listed = useRef(new Set<string>());
  listed.current = new Set(rows.map((r) => r.key));
  for (const k of [...kept].sort((a, b) => a.index - b.index)) if (!rows.some((r) => r.key === k.key)) rows.splice(k.index, 0, row(k));

  /** said 写在这一行上，work 返回的那句写在清单下面。 */
  const run = ({ key, item }: KeptRow<T>, said: string, work: () => Promise<string>) => {
    setKept((all) => [...all, { key, item, said, index: rows.findIndex((r) => r.key === key) }]);
    void work()
      .then(
        (text) => {
          touched.current = Date.now();
          setKept((all) => all.map((k) => (k.key === key ? { ...k, at: Date.now() } : k)));
          tell({ text, key });
          setProblem((old) => (old?.key === key ? undefined : old));
        },
        (e: Error) => {
          setKept((all) => all.filter((k) => k.key !== key));
          setProblem({ key, text: noReply(e) ? t`没收到回音，以下面的清单为准` : e.message, at: Date.now() });
        },
      )
      // 没办成也说明这份清单可能旧了，一样要重读。
      .then(() => {
        for (const name of ["approvals", "status"]) void qc.invalidateQueries({ queryKey: [name] });
        return refresh();
      });
  };

  // 清单重读过、手也停下来了才收走，还在动鼠标就再等等。又回到清单里的不收，把按钮还给它。
  useEffect(() => {
    const over = kept.filter((k) => k.at && k.at < readAt);
    if (!over.length) return;
    const id = window.setInterval(() => {
      if (Date.now() - touched.current < SHOWN_MS) return;
      window.clearInterval(id);
      const gone = over.filter((k) => !listed.current.has(k.key));
      const folded = [...(box.current?.querySelectorAll<HTMLElement>("[data-row]") ?? [])].filter((el) => gone.some((k) => k.key === el.dataset.row)).map(fold);
      void Promise.all(folded.map((f) => f.done)).then(() => {
        const at = document.activeElement?.closest<HTMLElement>("[data-row]")?.dataset.row, held = gone.some((k) => k.key === at);
        // 上面少了几行，还留着的就往上数几行。
        flushSync(() =>
          setKept((all) => all.filter((k) => !over.includes(k)).map((k) => ({ ...k, index: k.index - gone.filter((o) => o.index < k.index).length }))),
        );
        // 整份清单都收走了，焦点到写着刚办好什么的那一句，不掉回页面开头。
        if (held && document.activeElement === document.body) note.current?.focus({ preventScroll: true });
        // 正收着又回到清单里的，还是原来那一行，不能一直收着。
        for (const f of folded) f.undo();
      });
    }, 100);
    return () => window.clearInterval(id);
  }, [kept, readAt]);

  // 清单重读过，没办成的那句就过时了，留到够看清为止。
  useEffect(() => {
    if (!problem || readAt < problem.at) return;
    const id = window.setTimeout(() => setProblem(undefined), problem.at + NOTE_MS - Date.now());
    return () => window.clearTimeout(id);
  }, [problem, readAt]);

  return {
    rows, run, receipt, setReceipt, problem: problem?.text, box, note,
    /** Which row the last word, and the last trouble, is about. */
    about: { receipt: told.key, problem: problem?.key },
    touch: () => { touched.current = Date.now(); },
    /** 鼠标离开了，看一眼的工夫就收。 */
    leave: () => { touched.current = Date.now() - SHOWN_MS + 800; },
  };
}

function fold(row: HTMLElement) {
  if (reducedMotion()) return { done: undefined, undo: () => {} };
  row.style.overflow = "hidden";
  const folding = row.animate(
    [{ height: row.offsetHeight + "px" }, { height: 0, paddingBlock: 0, marginBlock: 0, borderWidth: 0, opacity: 0 }],
    { duration: 200, easing: "cubic-bezier(0.22, 1, 0.36, 1)", fill: "forwards" },
  );
  return {
    done: folding.finished.catch(() => {}),
    undo: () => {
      folding.cancel();
      row.style.overflow = "";
    },
  };
}

/** 在本人眼前停满这么久才算数，页面在后台时不算。从真正画出来的那一帧算起，机器忙时画得晚，不能算在里面。 */
export function onceShown(then: () => void) {
  let id = 0, frame = 0;
  const start = () => {
    window.clearTimeout(id);
    cancelAnimationFrame(frame);
    if (!document.hidden) frame = requestAnimationFrame(() => { id = window.setTimeout(then, STILL_MS); });
  };
  start();
  document.addEventListener("visibilitychange", start);
  return () => {
    window.clearTimeout(id);
    cancelAnimationFrame(frame);
    document.removeEventListener("visibilitychange", start);
  };
}

/** 清单在哪一块里滚。后面几个是新界面里的：右栏、对话、抽屉，和事项页的详情。抽屉先不长高的时候，里面那一层也能滚。 */
const PANE = ".overflow-y-auto, .hm-capped, .companion-activity, .companion-stream-scroll, .rsheet-body, .k-detail, .k-scroll-pane";
/** 外面每一层，一层套一层。 */
function* above(el: HTMLElement | null) {
  for (; el && el !== document.body; el = el.parentElement) yield el;
}
/** row 是这一行的上沿，top 是它的按钮。 */
type Place = { row: number; top: number; said: boolean; /** 按钮还收着，看不见。 */ shut: boolean };

/**
 * 哪一行的按钮刚在屏幕上挪过、刚出来或者刚拿回来，就先不收点击，免得按到的不是看着的那一样。
 * 有一行挪了，整份清单都先不收；只是自己变高的那一行，比如刚来的一件读到了要批准什么，只管它自己。
 * 看的是排好以后的位置：对话页内容变长、随后自己滚到底，按钮在屏幕上没动，不算；
 * 滚到底时页面变短，浏览器自己往回滚，行在内容里没动，在手指底下却换了一条，算。本人自己滚的不算。
 */
export function useStill(box: RefObject<HTMLDivElement | null>) {
  const [moving, setMoving] = useState<ReadonlySet<string>>(new Set());
  const [early, setEarly] = useState("");
  // 本人看着的位置。只差一两个像素的不更新，这样慢慢挪的也认得出来。
  const places = useRef(new Map<string, Place>());
  const layout = useRef<number[]>([]);
  const settling = useRef(0);
  const lock = useRef<{ keys: ReadonlySet<string>; till: number }>({ keys: new Set(), till: 0 });
  const timers = useRef({ look: 0, still: 0, early: 0 });

  const look = () => {
    const panes = [...above(box.current)].filter((el) => el.matches(PANE));
    // 在后台时变的没人看着，回到眼前再跟走之前比。
    if (!box.current || !panes.length || document.hidden) return;
    const was = places.current;
    const now = new Map([...(box.current.matches("[data-row]") ? [box.current] : []), ...box.current.querySelectorAll<HTMLElement>("[data-row]")].map((el) => {
      const choices = el.querySelector("[data-choices]") ?? el;
      return [el.dataset.row!, { row: el.getBoundingClientRect().top, top: choices.getBoundingClientRect().top, said: el.dataset.said !== undefined, shut: getComputedStyle(choices).visibility === "hidden" }];
    }));
    const scrolled = panes.reduce((sum, el) => sum + el.scrollTop, 0);
    const shape = [panes.at(-1)!.getBoundingClientRect().top, ...panes.flatMap((el) => [el.clientHeight, el.scrollHeight]), ...[...now.values()].map((p) => p.top + scrolled)];
    // 排版没变只是滚了，那是本人在滚。排版刚变过的一两帧不算，浏览器自己改滚动位置要晚一拍才报。
    if (shape.length !== layout.current.length || shape.some((n, i) => Math.abs(n - layout.current[i]) > 1)) settle();
    layout.current = shape;
    const off = (key: string, at: "row" | "top") => Math.abs(now.get(key)![at] - (was.get(key) ?? now.get(key)!)[at]) > 2;
    const shifted = settling.current ? [...now.keys()].filter((key) => off(key, "top")) : [];
    const moved = shifted.some((key) => off(key, "row"));
    const fresh = [...now].filter(([key, { said }]) => moved || shifted.includes(key) || !was.has(key) || (was.get(key)!.said && !said) || (was.get(key)!.shut && !now.get(key)!.shut)).map(([key]) => key);
    places.current = new Map([...now].map(([key, place]) => {
      const old = was.get(key) ?? place;
      return [key, { ...place, row: (off(key, "row") ? place : old).row, top: (off(key, "top") ? place : old).top }];
    }));
    if (!fresh.length) return;
    const at = performance.now();
    lock.current = { keys: new Set([...(at < lock.current.till ? lock.current.keys : []), ...fresh]), till: at + STILL_MS };
    setMoving(lock.current.keys);
    window.clearTimeout(timers.current.still);
    timers.current.still = window.setTimeout(() => setMoving(new Set()), STILL_MS);
  };
  const settle = () => {
    cancelAnimationFrame(settling.current);
    settling.current = requestAnimationFrame(() => {
      const last = (settling.current = requestAnimationFrame(() => {
        look();
        if (settling.current === last) settling.current = 0;
      }));
    });
  };
  // 到要画的那一刻再量。早了量到的是半路的样子：对话页还没滚到底，或者紧跟着还要重排一次。
  useLayoutEffect(() => {
    cancelAnimationFrame(timers.current.look);
    timers.current.look = requestAnimationFrame(look);
  });
  // 不只是清单自己：上面多出一条提示，也会把各行往下推；页面变短，会让浏览器往回滚。
  useEffect(() => {
    const seen = new ResizeObserver(look);
    // 滚的那一块外面也看：清单停在页面底部的，外面的输入框长高了，也会把它往上顶。
    const outer = [...above(box.current)];
    for (const el of outer) seen.observe(el);
    const panes = outer.filter((el) => el.matches(PANE));
    for (const el of panes) el.addEventListener("scroll", look, { passive: true });
    // 新到的一条是滑进来的，滑动不会惊动上面那两样。停下时量一次，不然要等到按下去才发现，好好的一下就不算了。
    for (const el of panes) el.addEventListener("animationend", look);
    // 手机上整张抽屉滑上来也一样：里面的排版没变，滑停了才量得到最后的位置。
    const landed = (e: TransitionEvent) => (e.target as Element).contains(box.current) && look();
    document.addEventListener("transitionend", landed);
    document.addEventListener("visibilitychange", look);
    return () => {
      document.removeEventListener("transitionend", landed);
      seen.disconnect();
      for (const el of panes) el.removeEventListener("scroll", look);
      for (const el of panes) el.removeEventListener("animationend", look);
      document.removeEventListener("visibilitychange", look);
      cancelAnimationFrame(settling.current);
      cancelAnimationFrame(timers.current.look);
      window.clearTimeout(timers.current.still);
      window.clearTimeout(timers.current.early);
    };
  }, [box]);

  const guard = (e: MouseEvent) => {
    look();
    // 只管一按就生效的那几个按钮，打开详情、展开内容、去别的页照常。
    const button = (e.target as Element).closest("[data-choices] button:not([data-goes], [aria-haspopup=menu])");
    if (!button) return;
    const key = button.closest<HTMLElement>("[data-row]")!.dataset.row!;
    const locked = lock.current.keys.has(key) && performance.now() < lock.current.till;
    window.clearTimeout(timers.current.early);
    setEarly(locked ? key : "");
    timers.current.early = window.setTimeout(() => setEarly(""), SHOWN_MS);
    if (!locked && button.getAttribute("aria-disabled") !== "true") return;
    e.preventDefault();
    e.stopPropagation();
  };
  // 刚画出来、还没量过位置的，也还不收点击，按钮从第一眼起就是这个样子。
  const still = (key: string) => places.current.has(key) && !moving.has(key);
  return { still, early, guard };
}
