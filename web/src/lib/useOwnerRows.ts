import { t } from "@lingui/core/macro";
import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useLayoutEffect, useRef, useState, type MouseEvent, type RefObject } from "react";
import type { ProgressItem } from "@/api/client";
import { noReply } from "@/api/webAccess";
import { useRefreshWork } from "@/components/MissionActions";
import { reducedMotion } from "@/lib/motion";

const SHOWN_MS = 2500;
const STILL_MS = 700;
const NOTE_MS = 4000;

type Kept = { key: string; item: ProgressItem; index: number; said: string; at?: number };
export type OwnerRow = {
  key: string;
  item: ProgressItem;
  /** 正在办的是哪一样。 */
  doing?: string;
  /** 办好了，写在按钮的位置上。 */
  said?: string;
};
export type OwnerRows = ReturnType<typeof useOwnerRows>;

/** 同一件事换了版本，或者又失败了一次，要看的就不是刚才那一条了。 */
const keyOf = (i: ProgressItem) =>
  i.approval_id ?? [i.trigger_id ?? i.mission_id ?? i.thread_id, i.phase, i.message_id, i.revision].join(" ");

/**
 * “等你”的各行。这里一按就生效，所以处理完的那一行先原地留着写明结果，不让下一行顶到鼠标底下。
 * readAt 是这份清单什么时候读到的。
 */
export function useOwnerRows(items: ProgressItem[], readAt: number) {
  const qc = useQueryClient();
  const refresh = useRefreshWork();
  const [kept, setKept] = useState<Kept[]>([]);
  const [receipt, setReceipt] = useState("");
  const [problem, setProblem] = useState<{ key: string; text: string; at: number }>();
  const box = useRef<HTMLDivElement>(null);
  const note = useRef<HTMLDivElement>(null);
  const touched = useRef(0);

  const row = ({ key, item }: Pick<Kept, "key" | "item">): OwnerRow => {
    const mine = kept.find((k) => k.key === key);
    return { key, item, doing: mine && !mine.at ? mine.said : undefined, said: mine?.at ? mine.said : undefined };
  };
  const rows = items.map((item) => row({ key: keyOf(item), item }));
  for (const k of [...kept].sort((a, b) => a.index - b.index)) if (!rows.some((r) => r.key === k.key)) rows.splice(k.index, 0, row(k));

  /** said 写在这一行上，work 返回的那句写在清单下面。 */
  const run = ({ key, item }: OwnerRow, said: string, work: () => Promise<string>) => {
    if (kept.some((k) => k.key === key)) return;
    setKept((all) => [...all, { key, item, said, index: rows.findIndex((r) => r.key === key) }]);
    void work()
      .then(
        (text) => {
          touched.current = Date.now();
          setKept((all) => all.map((k) => (k.key === key ? { ...k, at: Date.now() } : k)));
          setReceipt(text);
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

  // 清单重读过、手也停下来了才收走，还在动鼠标就再等等。
  useEffect(() => {
    const over = kept.filter((k) => k.at && k.at < readAt);
    if (!over.length) return;
    const id = window.setInterval(() => {
      if (Date.now() - touched.current < SHOWN_MS) return;
      window.clearInterval(id);
      const gone = [...(box.current?.querySelectorAll<HTMLElement>("[data-row]") ?? [])].filter((el) => over.some((k) => k.key === el.dataset.row));
      // 上面少了几行，还留着的就往上数几行。
      void Promise.all(gone.map(fold)).then(() =>
        setKept((all) => all.filter((k) => !over.includes(k)).map((k) => ({ ...k, index: k.index - over.filter((o) => o.index < k.index).length }))),
      );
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
    touch: () => { touched.current = Date.now(); },
    /** 鼠标离开了，看一眼的工夫就收。 */
    leave: () => { touched.current = Date.now() - SHOWN_MS + 800; },
  };
}

async function fold(row: HTMLElement) {
  if (reducedMotion()) return;
  row.style.overflow = "hidden";
  await row.animate(
    [{ height: row.offsetHeight + "px" }, { height: 0, paddingBlock: 0, marginBlock: 0, borderWidth: 0, opacity: 0 }],
    { duration: 200, easing: "cubic-bezier(0.22, 1, 0.36, 1)", fill: "forwards" },
  ).finished.catch(() => {});
}

/**
 * 哪一行刚动过或者刚出来，它的按钮就先不收点击，免得按到的不是看着的那一行。
 * 有一行挪了位置，整份清单都先不收。
 */
export function useStill(box: RefObject<HTMLDivElement | null>) {
  const [moving, setMoving] = useState<ReadonlySet<string>>(new Set());
  const tops = useRef(new Map<string, number>());
  const lock = useRef<{ keys: ReadonlySet<string>; till: number }>({ keys: new Set(), till: 0 });
  const timer = useRef(0);

  const look = () => {
    const pane = box.current?.closest(".overflow-y-auto");
    if (!box.current || !pane) return;
    const from = pane.getBoundingClientRect().top - pane.scrollTop;
    const now = new Map([...box.current.querySelectorAll<HTMLElement>("[data-row]")].map((el) => [el.dataset.row!, el.getBoundingClientRect().top - from]));
    const was = tops.current;
    tops.current = now;
    const moved = [...now].some(([key, top]) => Math.abs(top - (was.get(key) ?? top)) > 2);
    const fresh = [...now.keys()].filter((key) => moved || !was.has(key));
    if (!fresh.length) return;
    const at = performance.now();
    lock.current = { keys: new Set([...(at < lock.current.till ? lock.current.keys : []), ...fresh]), till: at + STILL_MS };
    setMoving(lock.current.keys);
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setMoving(new Set()), STILL_MS);
  };
  useLayoutEffect(look);
  // 不只是清单自己：上面多出一条提示，也会把各行往下推。
  useEffect(() => {
    const seen = new ResizeObserver(look);
    for (let el: HTMLElement | null = box.current; el && !el.matches(".overflow-y-auto"); el = el.parentElement) seen.observe(el);
    return () => {
      seen.disconnect();
      window.clearTimeout(timer.current);
    };
  }, [box]);

  const guard = (e: MouseEvent) => {
    look();
    // 只管一按就生效的那几个按钮，打开详情、展开内容照常。
    const button = (e.target as Element).closest("[data-choices] button");
    if (!button) return;
    const key = button.closest<HTMLElement>("[data-row]")!.dataset.row!;
    const locked = lock.current.keys.has(key) && performance.now() < lock.current.till;
    if (!locked && button.getAttribute("aria-disabled") !== "true") return;
    e.preventDefault();
    e.stopPropagation();
  };
  return { moving, guard };
}
