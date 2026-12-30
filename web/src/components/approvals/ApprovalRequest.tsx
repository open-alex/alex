import { t } from "@lingui/core/macro";
import { useState, type ReactNode } from "react";
import type { ApprovalInfo } from "@/api/client";
import { ApprovalCard } from "@/components/affect/approval-card";
import { ApprovalContent, approvalDeadline, canApprove, rawRequest } from "@/components/approvals/ApprovalContent";
import type { RowProps } from "@/components/OwnerList";
import { answerApproval, isOver, useAnswered, useOver } from "@/lib/approvalAnswer";

/** 等他批的一步。总台右栏、事项页和对话里都是这一张，按钮什么时候能按也只在这里定。 */
export function ApprovalRequest<T>({ own, id, info, gone, readAt, title, fallback, from, meta, plain, bare, name, fold, raw, unread, children, ...rest }: {
  own: RowProps<T>;
  id: string;
  /** 还没读到就两样都不能按。 */
  info?: ApprovalInfo;
  /** 已经不在待批的清单里了。 */
  gone?: boolean;
  readAt: number;
  title?: (words: string) => ReactNode;
  /** 还没读到时先写这一句。 */
  fallback?: string;
  from?: ReactNode;
  meta?: ReactNode;
  /** 外面的清单已经有框，卡自己不再画。 */
  plain?: boolean;
  /** 摊开在收件卡里：标题、类型和设备那张卡已经写了，只要内容和按钮。 */
  bare?: boolean;
  /** 办好以后写在清单下面的是哪件事。 */
  name?: string;
  fold: number;
  /** 能看执行器发来的原样。 */
  raw?: boolean;
  unread?: ReactNode;
  children?: ReactNode;
  "data-row"?: string;
  "data-said"?: string;
  "data-approval-card"?: boolean;
  "data-approval-row"?: boolean;
  "data-progress-card"?: boolean;
  tabIndex?: number;
}) {
  const { row, still, early, run } = own;
  const { over, look } = useOver(info?.ExpiresAt);
  const elsewhere = useAnswered(id, readAt) && !row.doing && !row.said;
  const yes = t`已批准`, no = t`已拒绝`;
  const words = info?.Shown.title ?? fallback ?? "";
  const shut = gone && !row.doing && !row.said;
  const action = (approved: boolean) => {
    const said = approved ? yes : no;
    return {
      label: approved ? t`批准` : t`拒绝`,
      busy: !!row.doing && row.doing === said,
      locked: !still || !!row.doing || !!row.said || elsewhere,
      disabled: !info || shut || (approved && (over || !canApprove(info.Shown))),
      onClick: () => {
        // 电脑睡过一觉，定时器会晚到。
        if (approved && isOver(info?.ExpiresAt)) return look();
        run(row, said, () => answerApproval(id, approved).then((saved) => saved || (!name ? "" : approved ? t`已批准「${name}」` : t`已拒绝「${name}」`)));
      },
    };
  };
  return (
    <ApprovalCard
      {...rest}
      aria-label={t`等你批准：${words}`}
      title={title ? title(words) : words}
      description={from}
      kind={bare ? undefined : info?.Shown.kind ?? t`审批`}
      flags={info?.Shown.flags}
      meta={meta}
      plain={plain}
      bare={bare}
      note={info && <span data-approval-deadline>{shut ? t`这一步已经处理过了` : over ? t`已过期，不能再批准` : approvalDeadline(info)}</span>}
      approve={action(true)}
      deny={action(false)}
      hint={early && !row.doing && t`清单刚变过，这一下没算，请再按一次`}
      settled={row.said ? { status: row.said === yes ? "approved" : "denied", label: row.said } : undefined}
    >
      {info ? <ApprovalContent shown={info.Shown} fold={fold} /> : unread}
      {raw && info && <Raw payload={info.Payload} />}
      {children}
    </ApprovalCard>
  );
}

function Raw({ payload }: { payload: string }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="text-[12px]">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="text-[var(--ink-2)] underline underline-offset-2 hover:text-[var(--ink)]">{t`查看原始请求数据`}</button>
      {open && <pre tabIndex={0} className="m-0 mt-2 max-h-[200px] overflow-auto rounded-md bg-[var(--sunken)] px-2.5 py-1.5 font-mono whitespace-pre-wrap text-[var(--ink)] [overflow-wrap:anywhere]">{rawRequest(payload)}</pre>}
    </div>
  );
}
