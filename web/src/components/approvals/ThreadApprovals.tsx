import { t } from "@lingui/core/macro";
import { Stamp } from "lucide-react";
import { useState } from "react";
import { api, type ApprovalInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Card } from "@/components/affect/card-clean";
import { Button } from "@/components/affect/button-clean";
import { ApprovalContent, ApprovalFlags, approvalDeadline, rawRequest } from "@/components/approvals/ApprovalContent";
import { WrappableCodeBlock } from "@/components/chat/MarkdownMessage";
import { act, Choices, OwnerReceipt, rowProps, Rows, type RowProps } from "@/components/OwnerList";
import { useKeptRows } from "@/lib/useOwnerRows";

/** 这条对话里等你批的几步，跟“等你”的各行一样：办好的先留在原地，刚挪过来的先不收点击。 */
export function ThreadApprovals({ approvals, readAt, nodeName }: { approvals: ApprovalInfo[]; readAt: number; nodeName: (id: string) => string }) {
  const rows = useKeptRows(approvals, (a) => a.ID, readAt);
  if (!rows.rows.length && !rows.problem && !rows.receipt) return null;
  return (
    <div>
      <Rows rows={rows} className="flex flex-col gap-6">
        {(own) => <ApprovalCard key={own.row.key} own={own} nodeName={nodeName} />}
      </Rows>
      <OwnerReceipt owner={rows} />
    </div>
  );
}

function ApprovalCard({ own, nodeName }: { own: RowProps<ApprovalInfo>; nodeName: (id: string) => string }) {
  const a = own.row.item;
  const [whole, setWhole] = useState(false);
  const [raw, setRaw] = useState(false);
  const button = (approved: boolean) => {
    const said = approved ? t`已批准` : t`已拒绝`;
    return (
      <Button
        {...act(own, said)}
        variant={approved ? "primary" : "secondary"}
        data-approve={approved || undefined}
        // 没看全要批准什么，不让按。
        disabled={approved && !whole}
        onClick={() => own.run(own.row, said, () => api.resolveApproval(a.ID, approved).then(({ saved }) => saved))}
      >
        {approved ? t`批准` : t`拒绝`}
      </Button>
    );
  };
  return (
    <Card {...rowProps(own)} className="p-4 outline-none" data-approval-card>
      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2 text-[13.5px] font-semibold">
            <Stamp className="size-3.5 text-[var(--ink-2)]" strokeWidth={1.75} />
            <span>{t`等待审批`}</span>
            <Badge size="sm" tone="warning" dot>{a.Shown.kind}</Badge>
            <ApprovalFlags shown={a.Shown} />
          </div>
          {nodeName(a.NodeID) && <Badge size="sm">{nodeName(a.NodeID)}</Badge>}
        </div>
        <div className="text-[13.5px] font-medium leading-snug text-[var(--ink)] [overflow-wrap:anywhere]">{a.Shown.title}</div>
        <ApprovalContent shown={a.Shown} fold={280} onWhole={() => setWhole(true)} />
        <details className="text-[12px] text-[var(--ink-3)]" onToggle={(e) => setRaw(e.currentTarget.open)}>
          <summary className="cursor-pointer select-none hover:text-[var(--ink-2)]">{t`查看原始请求数据`}</summary>
          <div className="mt-2">
            {raw && <WrappableCodeBlock code={rawRequest(a.Payload)} language="json" filename="approval.json" defaultWrap maxHeight={200} />}
          </div>
        </details>
        <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
          <span className="text-[11.5px] text-[var(--ink-3)]" data-approval-deadline>{approvalDeadline(a)}</span>
          <Choices own={own}>
            {button(false)}
            {button(true)}
          </Choices>
        </div>
      </div>
    </Card>
  );
}
