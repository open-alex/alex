import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useEffect, useRef, useState } from "react";
import type { ApprovalInfo, ApprovalShown } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { waitTime } from "@/lib/workStatus";

/** 绕开沙箱、后台运行这类要单独留意的。 */
export function ApprovalFlags({ shown }: { shown: ApprovalShown }) {
  return shown.flags?.map((flag) => <Badge key={flag} size="sm" tone="warning">{flag}</Badge>);
}

const LINE = 18;

/** 每段折到一样高，展开就是全部。全部露出来过，就叫一次 onWhole；Alex 自己也没留全的，怎么展开都不算。 */
export function useFolded(shown: ApprovalShown, onWhole: () => void) {
  const box = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [left, setLeft] = useState<number>();
  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const observer = new ResizeObserver(() =>
      setLeft([...el.querySelectorAll("pre")].reduce((n, p) => n + (p.scrollHeight > p.clientHeight + 1 ? Math.max(1, Math.round((p.scrollHeight - p.clientHeight) / LINE)) : 0), 0)));
    observer.observe(el);
    return () => observer.disconnect();
  }, []);
  useEffect(() => {
    if (left === 0 && !shown.parts?.some((part) => part.hidden)) onWhole();
  }, [left]);
  return { box, open, setOpen, left };
}

/** 批准前要看的内容，每段折到 fold 这么高。 */
export function ApprovalContent({ shown, fold, onWhole }: { shown: ApprovalShown; fold: number; onWhole: () => void }) {
  const { box, open, setOpen, left } = useFolded(shown, onWhole);
  return (
    <div ref={box} data-approval-content className="flex min-w-0 flex-col gap-1.5 text-[11.5px] text-[var(--ink-3)]">
      {shown.parts?.map((part) => {
        const boxed = part.form === "bash" || part.form === "code";
        return (
          <div key={part.label ?? part.form} className={part.form === "line" ? "flex min-w-0 gap-2" : "min-w-0"}>
            {part.label && <span className="shrink-0">{part.label}</span>}
            <pre
              style={{ maxHeight: open ? undefined : fold }}
              className={"m-0 min-w-0 overflow-hidden whitespace-pre-wrap [overflow-wrap:anywhere] text-[12px] leading-[18px] text-[var(--ink)] " +
                (part.form === "text" ? "font-sans" : "font-mono") +
                (boxed ? " rounded-md border border-[var(--hairline)] bg-[var(--sunken)] px-2.5 py-1" : "")}
            >
              {part.form === "bash" && <span className="select-none text-[var(--ink-3)]">$ </span>}
              {part.text}
            </pre>
            {!!part.hidden && (
              <div className="text-[var(--attention-fg)]">{t`还有 ${part.hidden} 字没显示。内容太长，Alex 只留了前面这些，看不全，不能在这里批准。可以拒绝，让它分几次来。`}</div>
            )}
          </div>
        );
      })}
      {(!!left || open) && (
        <div className="flex gap-2 text-[12px]">
          {!!left && <span className="text-[var(--attention-fg)]">{t`还有 ${left} 行没显示`}</span>}
          <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="text-[var(--ink-2)] underline underline-offset-2 hover:text-[var(--ink)]">
            {open ? t`收起` : t`展开`}
          </button>
        </div>
      )}
      {shown.dir && <div className="[overflow-wrap:anywhere]">{shown.dir}</div>}
      {shown.says && <div className="[overflow-wrap:anywhere]">{shown.says}</div>}
    </div>
  );
}

/** 到几点作废，以及它挡着几件事。 */
export function approvalDeadline(a: ApprovalInfo): string {
  const at = new Date(a.ExpiresAt);
  const sameDay = (offset: number) => at.toDateString() === new Date(Date.now() + offset).toDateString();
  const day = sameDay(0) ? t`今天` : sameDay(86_400_000) ? t`明天` : "";
  const time = at.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" });
  const deadline = t`有效到${day ? `${day} ${time}` : ` ${waitTime(a.ExpiresAt)}`}`;
  return a.Behind ? t`${deadline} · 同一目录还有 ${a.Behind} 件任务在等它` : deadline;
}

export function rawRequest(payload: string): string {
  try {
    return JSON.stringify(JSON.parse(payload), null, 2);
  } catch {
    return payload;
  }
}
