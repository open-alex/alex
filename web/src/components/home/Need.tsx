import { t } from "@lingui/core/macro";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { api, type ApprovalInfo, type ApprovalShown } from "@/api/client";
import { approvalDeadline, rawRequest, useFolded } from "@/components/approvals/ApprovalContent";
import { rowProps, Rows, type OwnerAct, type RowProps } from "@/components/OwnerList";
import { Fold, Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { useKeptRows } from "@/lib/useOwnerRows";
import { elapsed } from "@/lib/workStatus";

/** 一行的按钮。办好以后按钮还占着地方，只写结果，上下的行都不动。刚动过的那一会儿、正在办和办好以后都不收点击。 */
export function Acts({ own: { row, still, early }, acts, card, tail }: { own: Pick<RowProps<unknown>, "row" | "still" | "early">; acts: OwnerAct[]; /** 对话里的卡片用大一号的 */ card?: boolean; /** 排在最右边 */ tail?: ReactNode }) {
  const { said, doing } = row;
  const result = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    if (said && result.current?.parentElement?.contains(document.activeElement)) result.current.focus({ preventScroll: true });
  }, [said]);
  return (
    <div data-choices className={"hm-acts " + (card ? "acts approval-acts" : "hm-sw-acts") + (acts.some((a) => a.result) ? " hm-ways" : "")} data-said={said ? "" : undefined}>
      {acts.map((a) => a.result ? (
        <Way key={a.label} {...a} busy={!!doing && doing === a.said} off={!still || !!doing || !!said} />
      ) : (
        <button key={a.label} type="button" className={`btn ${card ? "sm" : "xs"} ${a.primary ? "primary" : card ? "approval-reject-btn" : ""}`} disabled={a.off}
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

/** 要批准的是什么。没全部露出来以前不能批准，见 onWhole。 */
export function Asked({ shown, fold, onWhole }: { shown: ApprovalShown; fold: number; onWhole: () => void }) {
  const { box, open, setOpen, left } = useFolded(shown, onWhole);
  return (
    <div ref={box} className="approval-meta" data-approval-content>
      {shown.parts?.map((part) => {
        const boxed = part.form === "bash" || part.form === "code";
        const text = <pre className={boxed ? "approval-cmd-code" : "hm-hit"} style={{ maxHeight: open ? undefined : fold }}>{part.form === "bash" && <span className="hm-sub">$ </span>}{part.text}</pre>;
        return (
          <div key={part.label ?? part.form} className={"approval-meta-row" + (part.form === "line" ? "" : " is-cmd")}>
            {part.label && <span className="approval-meta-lbl">{part.label}</span>}
            {boxed ? <div className="approval-cmd-box">{text}</div> : text}
            {!!part.hidden && <span className="hm-warn">{t`还有 ${part.hidden} 字没显示。内容太长，Alex 只留了前面这些，看不全，不能在这里批准。可以拒绝，让它分几次来。`}</span>}
          </div>
        );
      })}
      {(!!left || open) && (
        <div className="approval-meta-row">
          {!!left && <span className="hm-warn">{t`还有 ${left} 行没显示`}</span>}
          <button type="button" className="companion-msg-foot-btn is-trace" aria-expanded={open} onClick={() => setOpen(!open)}>{open ? t`收起` : t`展开`}</button>
        </div>
      )}
      {shown.dir && <div className="approval-meta-row"><span className="hm-hit" data-dir>{shown.dir}</span></div>}
      {shown.says && <div className="approval-meta-row"><span className="hm-hit">{shown.says}</span></div>}
    </div>
  );
}

/** 这一轮里等他批的几步，就排在对话里。 */
export function Needs({ approvals, readAt, nodeName, raw }: { approvals: ApprovalInfo[]; readAt: number; nodeName: (id: string) => string; /** 能看执行器发来的原样。 */ raw?: boolean }) {
  const rows = useKeptRows(approvals, (a) => a.ID, readAt);
  if (!rows.rows.length && !rows.problem && !rows.receipt) return null;
  return (
    <article className="companion-msg is-companion">
      <div className="companion-msg-companion-col"><div className="companion-msg-companion-lead hm-needs">
        <Rows rows={rows}>{(own) => <NeedCard key={own.row.key} own={own} node={nodeName(own.row.item.NodeID)} raw={raw} />}</Rows>
        {rows.receipt && <div ref={rows.note} tabIndex={-1} role="status" className="hm-note">{rows.receipt}</div>}
      </div></div>
    </article>
  );
}

function NeedCard({ own, node, raw }: { own: RowProps<ApprovalInfo>; node: string; raw?: boolean }) {
  const { ID, Shown, CreatedAt, Payload } = own.row.item;
  const [whole, setWhole] = useState(false);
  const [sent, setSent] = useState(false);
  const say = (approved: boolean, said: string) => () => own.run(own.row, said, () => api.resolveApproval(ID, approved).then(({ saved }) => saved));
  const acts: OwnerAct[] = [
    { label: t`批准`, said: t`已批准`, primary: true, off: !whole, run: say(true, t`已批准`) },
    { label: t`拒绝`, said: t`已拒绝`, run: say(false, t`已拒绝`) },
  ];
  return (
    <section {...rowProps(own)} data-approval-card className="card ask approval-card is-compact" data-risk="execute" aria-label={t`等你批准：${Shown.title}`}>
      <div className="approval-head">
        <span className="approval-ic"><Icon name="shield" /></span>
        <div className="approval-copy">
          <p className="approval-summary">{Shown.title}</p>
          <div className="approval-eyebrow">
            <span className="approval-risk-badge">{Shown.kind}</span>
            {Shown.flags?.map((flag) => <span key={flag} className="approval-risk-badge">{flag}</span>)}
            <span className="hm-sub">{[node, t`已等 ${elapsed(CreatedAt, Date.now())}`].filter(Boolean).join(" · ")}</span>
          </div>
        </div>
      </div>
      <Asked shown={Shown} fold={280} onWhole={() => setWhole(true)} />
      {raw && (
        <div className="hm-raw">
          <button type="button" className="companion-msg-foot-btn is-trace" aria-expanded={sent} onClick={() => setSent(!sent)}><Icon name="code" className="xs" /><span>{t`查看原始请求数据`}</span></button>
          <Fold open={sent} part="raw"><pre className="tool-in">{rawRequest(Payload)}</pre></Fold>
        </div>
      )}
      <Acts own={own} acts={acts} card />
      <div className="hm-sub hm-until" data-approval-deadline>{approvalDeadline(own.row.item)}</div>
    </section>
  );
}
