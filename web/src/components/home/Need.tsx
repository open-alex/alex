import { t } from "@lingui/core/macro";
import type { ApprovalInfo } from "@/api/client";
import { ApprovalRequest } from "@/components/approvals/ApprovalRequest";
import { rowProps, Rows, type OwnerAct, type RowProps } from "@/components/OwnerList";
import { Spin } from "@/components/look/Fold";
import { useKeptRows } from "@/lib/useOwnerRows";
import { elapsed } from "@/lib/workStatus";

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
