import { t } from "@lingui/core/macro";
import { useLayoutEffect, useRef, type ReactNode } from "react";
import type { ApprovalInfo } from "@/api/client";
import { ApprovalRequest } from "@/components/approvals/ApprovalRequest";
import { rowProps, Rows, type OwnerAct, type RowProps } from "@/components/OwnerList";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { useKeptRows } from "@/lib/useOwnerRows";
import { elapsed } from "@/lib/workStatus";

/** 一行的按钮。办好以后按钮还占着地方，只写结果，上下的行都不动。刚动过的那一会儿、正在办和办好以后都不收点击。 */
export function Acts({ own: { row, still, early }, acts, tail }: { own: Pick<RowProps<unknown>, "row" | "still" | "early">; acts: OwnerAct[]; /** 排在最右边 */ tail?: ReactNode }) {
  const { said, doing } = row;
  const result = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    if (said && result.current?.parentElement?.contains(document.activeElement)) result.current.focus({ preventScroll: true });
  }, [said]);
  return (
    <div data-choices className={"hm-acts hm-sw-acts" + (acts.some((a) => a.result) ? " hm-ways" : "")} data-said={said ? "" : undefined}>
      {acts.map((a) => a.result ? (
        <Way key={a.label} {...a} busy={!!doing && doing === a.said} off={!still || !!doing || !!said} />
      ) : (
        <button key={a.label} type="button" className={"btn xs" + (a.primary ? " primary" : "")} disabled={a.off}
          aria-disabled={!still || !!doing || !!said || undefined} aria-busy={!!doing && doing === a.said} onClick={a.run}>
          {!!doing && doing === a.said && <Spin />}{a.label}
        </button>
      ))}
      {early && !said && !doing && <span role="status" data-early className="hm-early">{t`清单刚变过，这一下没算，请再按一次`}</span>}
      {said && <span ref={result} tabIndex={-1} className="hm-said"><Icon name="check" className="xs" />{said}</span>}
      {tail}
    </div>
  );
}

/** 几样做法里的一样：叫什么，选了会怎样。 */
export function Way({ label, result, recommended, busy, off, run }: OwnerAct & { busy: boolean }) {
  return (
    <button type="button" className="btn hm-way" aria-disabled={off || undefined} aria-busy={busy} onClick={() => !off && run()}>
      <span>{busy && <Spin />}<b>{label}</b>{recommended && <span className="hm-tag">{t`推荐`}</span>}</span>
      <small>{result}</small>
    </button>
  );
}

/** 这一轮里等他批的几步，就排在对话里。 */
export function Needs({ approvals, readAt, nodeName, raw }: { approvals: ApprovalInfo[]; readAt: number; nodeName: (id: string) => string; /** 能看执行器发来的原样。 */ raw?: boolean }) {
  const rows = useKeptRows(approvals, (a) => a.ID, readAt);
  if (!rows.rows.length && !rows.problem && !rows.receipt) return null;
  return (
    <article className="companion-msg is-companion">
      <div className="companion-msg-companion-col"><div className="companion-msg-companion-lead hm-needs">
        <Rows rows={rows}>{(own) => <NeedCard key={own.row.key} own={own} readAt={readAt} node={nodeName(own.row.item.NodeID)} raw={raw} />}</Rows>
        {rows.receipt && <div ref={rows.note} tabIndex={-1} role="status" className="hm-note">{rows.receipt}</div>}
      </div></div>
    </article>
  );
}

function NeedCard({ own, readAt, node, raw }: { own: RowProps<ApprovalInfo>; readAt: number; node: string; raw?: boolean }) {
  const a = own.row.item;
  return (
    <ApprovalRequest {...rowProps(own)} data-approval-card own={own} id={a.ID} info={a} readAt={readAt} fold={280} raw={raw}
      meta={[node, t`已等 ${elapsed(a.CreatedAt, Date.now())}`].filter(Boolean).join(" · ")} />
  );
}
