import { t } from "@lingui/core/macro";
import { ArrowDown, ChevronDown, ChevronUp } from "lucide-react";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Link } from "wouter";
import type { ProgressItem, ProgressSnapshot } from "@/api/client";
import { linkClass, OwnerList, OwnerReceipt, pace, ProgressCard, Rows } from "@/components/OwnerList";
import { ownerKey, type KeptRows, type OwnerRows } from "@/lib/useOwnerRows";

export const SHORT = 5;
const heading = "m-0 mb-2.5 flex items-center gap-1.5 text-[12px] font-semibold text-[var(--ink)]";
const list = "flex flex-col divide-y divide-[var(--hairline)]";

/** 这一段清单的抬头。 */
function Heading({ dot, name, count }: { dot: string; name: string; count: number }) {
  return <h2 className={heading}><span className={"size-1.5 rounded-full " + dot} />{name}<span className="font-normal tabular-nums text-[var(--ink-3)]">{count}</span></h2>;
}
const dots = { owner: "bg-[var(--attention)]", broken: "border border-[var(--ink-3)]", doing: "bg-[var(--working)]" };

/** 输入框上面的一行：等你几件，没做完几件，正在做几件。点开就在原处办。 */
export function WorkBar({ owner, waits, undone, broken, doing, data, now, open, onOpen, onGoOn }: {
  owner: OwnerRows;
  /** 等他的全部，清单里只列前几件。 */
  waits: ProgressItem[];
  /** 做到一半断了、他还没说怎么办的，同样只列前几件。 */
  undone: KeptRows<ProgressItem>;
  broken: ProgressItem[];
  doing: ProgressItem[];
  onGoOn: (item: ProgressItem) => void;
  data: ProgressSnapshot;
  now: number;
  open: boolean;
  onOpen: (open: boolean) => void;
}) {
  // 刚办好的还留在清单里一会儿，办好的、没办成的那句也要看得到。
  const stays = (list: KeptRows<ProgressItem>) => open && (list.rows.length > 0 || !!list.receipt || !!list.problem);
  const asks = waits.length > 0 || stays(owner);
  const halts = broken.length > 0 || stays(undone);
  const count = waits.length + broken.length + doing.length;
  const panel = useRef<HTMLDivElement>(null);
  /** 清单停在底部，长高就把每一条往上顶。摊开以后来了新的、刚按过哪一条，都先不长高，正要按的那一条还在原处。新来的点了才让它长。 */
  const [cap, setCap] = useState<number>();
  const tall = useRef(0);
  const ids = [...waits.map(ownerKey), ...broken.map(ownerKey), ...doing.map((i) => "doing " + (i.mission_id ?? i.thread_id))];
  const known = useRef(ids);
  const came = ids.filter((id) => !known.current.includes(id)).length;
  const pressed = [owner, undone].some((list) => !!list.receipt || !!list.problem || list.rows.some((r) => r.doing || r.said));
  useLayoutEffect(() => {
    if (!panel.current) known.current = ids;
    if (!panel.current || (!came && !pressed)) setCap(undefined);
    else if (cap === undefined && tall.current) setCap(tall.current);
  });
  useLayoutEffect(() => {
    if (!open || !panel.current) return;
    tall.current = panel.current.getBoundingClientRect().height;
    const seen = new ResizeObserver(([it]) => { tall.current = it!.target.getBoundingClientRect().height; });
    seen.observe(panel.current);
    return () => seen.disconnect();
  }, [open]);
  const grow = () => {
    known.current = ids;
    setCap(undefined);
  };
  // 都办完了，办好的那句看得清了就自己收起来。
  const over = open && !count && ![owner, undone].some((list) => list.rows.length || list.problem);
  const told = owner.receipt || undone.receipt;
  const close = useRef(() => {});
  close.current = () => {
    onOpen(false);
    owner.setReceipt("");
    undone.setReceipt("");
  };
  useEffect(() => {
    if (!over) return;
    const id = window.setTimeout(() => close.current(), told ? 4000 : 0);
    return () => window.clearTimeout(id);
  }, [over, told]);
  if (!count && !asks && !halts) return null;
  const Icon = open ? ChevronDown : ChevronUp;
  const lead = waits.length ? "owner" : broken.length ? "broken" : "doing";
  const next = lead === "owner" ? owner.rows.find((r) => !r.said)?.item : lead === "broken" ? undone.rows.find((r) => !r.said)?.item : doing[0];
  const what = <span className="min-w-0 flex-1 truncate text-[var(--ink-3)]">{!open && next && [next.title, lead === "doing" && pace(next, now)].filter(Boolean).join(" · ")}</span>;
  const apart = " mt-4 border-t border-[var(--border)] pt-3.5";
  return (
    <div data-work-bar data-now className="alex-fade-in flex min-w-0 flex-col gap-1.5">
      {open && (
        <div className="relative min-w-0">
        <div ref={panel} data-work-panel style={{ maxHeight: cap }} onClickCapture={(e) => (e.target as Element).closest("[aria-expanded], summary") && grow()}
          className="alex-fade-in max-h-[min(46dvh,440px)] overflow-y-auto overscroll-contain rounded-[14px] border border-[var(--border)] bg-[var(--card)] px-4 py-3.5 max-md:px-3.5">
          {asks && (
            <section aria-label={t`等你`} data-owner-card>
              <Heading dot={dots.owner} name={t`等你`} count={waits.length} />
              <OwnerList owner={owner} data={data} now={now} className={list} />
              {waits.length > SHORT && <Link href="/progress?show=owner" className={linkClass + " mt-3"}>{t`查看全部 · ${waits.length}`}</Link>}
              <OwnerReceipt owner={owner} />
            </section>
          )}
          {halts && (
            <section aria-label={t`没做完`} data-broken-card className={asks ? apart : ""}>
              <Heading dot={dots.broken} name={t`没做完`} count={broken.length} />
              <Rows rows={undone} className={list}>
                {(own) => <ProgressCard key={own.row.key} item={own.row.item} now={now} own={own} lane="broken" canAnswer={data.can_answer} ask={owner.ask} onGoOn={onGoOn} />}
              </Rows>
              {broken.length > SHORT && <Link href="/progress?show=outcome_unknown" className={linkClass + " mt-3"}>{t`查看全部 · ${broken.length}`}</Link>}
              <OwnerReceipt owner={undone} />
            </section>
          )}
          {doing.length > 0 && (
            <section aria-label={t`正在做`} data-doing-card className={asks || halts ? apart : ""}>
              <Heading dot={dots.doing} name={t`正在做`} count={doing.length} />
              <div className={list}>
                {doing.slice(0, SHORT).map((item) => <ProgressCard key={item.mission_id ?? item.thread_id ?? item.title} item={item} now={now} lane="doing" canAnswer={data.can_answer} ask={owner.ask} onReceipt={owner.setReceipt} />)}
              </div>
              {doing.length > SHORT && <Link href="/progress?show=doing" className={linkClass + " mt-3"}>{t`查看全部 · ${doing.length}`}</Link>}
            </section>
          )}
        </div>
        {cap !== undefined && came > 0 && (
          <button type="button" data-more-came onClick={grow}
            className="alex-float-down alex-fade-in absolute bottom-2 left-1/2 inline-flex h-7 -translate-x-1/2 items-center gap-1.5 rounded-full bg-[var(--card)] px-3 text-[12px] font-medium text-[var(--ink-2)] transition-colors hover:text-[var(--ink)] pointer-coarse:h-10">
            {t`又来了 ${came} 件`}<ArrowDown className="size-3.5" strokeWidth={1.75} />
          </button>
        )}
        </div>
      )}
      <button type="button" aria-expanded={open} onClick={() => onOpen(!open)}
        className="flex min-h-7 w-full min-w-0 items-center gap-2 rounded-[8px] px-2 py-0.5 text-left text-[12px] text-[var(--ink-2)] transition-colors hover:bg-[var(--fill)] pointer-coarse:min-h-10">
        {waits.length > 0 && <span data-bar="owner" className="inline-flex shrink-0 items-center gap-1.5 font-medium text-[var(--ink)]"><span className={"size-1.5 rounded-full " + dots.owner} />{t`等你 ${waits.length}`}</span>}
        {lead === "owner" && what}
        {broken.length > 0 && <span data-bar="broken" className="inline-flex shrink-0 items-center gap-1.5"><span className={"size-1.5 rounded-full " + dots.broken} />{t`没做完 ${broken.length}`}</span>}
        {lead === "broken" && what}
        {doing.length > 0 && <span data-bar="doing" className="inline-flex shrink-0 items-center gap-1.5"><span className={"size-1.5 rounded-full " + dots.doing} />{t`正在做 ${doing.length}`}</span>}
        {lead === "doing" && what}
        <Icon className="size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
      </button>
    </div>
  );
}
