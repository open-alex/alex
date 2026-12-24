import { t } from "@lingui/core/macro";
import { X } from "lucide-react";
import { IconButton } from "@/components/affect/icon-button-clean";
import { linkClass } from "@/components/OwnerList";
import { settle, type Sent } from "@/lib/composer";

/** 没送到、没等到回音，又不在输入框里的，那几句单独列出来，字不会丢。再发还是原来的编号，附件也还跟着。 */
export function Unheard({ id, lost, again }: { id: string; lost: Sent[]; again?: (it: Sent) => void }) {
  return lost.map((it) => (
    // 原因可能很长，另起一行写全。
    <div key={it.number} role="status" data-unheard className={"alex-fade-in flex min-w-0 items-center gap-x-2 px-1 text-[12.5px] text-[var(--ink-2)] " + (it.why ? "flex-wrap" : "max-md:flex-wrap")}>
      <span className={"min-w-0 truncate " + (it.why ? "w-full" : "max-md:w-full")}>「{it.text || t`请查看附件内容并给出分析。`}」</span>
      <span className={it.why ? "min-w-0 flex-1 [overflow-wrap:anywhere]" : "shrink-0"}>
        <span className="mr-2 text-[var(--attention-fg)]">
          {!it.why ? t`没等到回音，不知道送到没有` : it.refused ? t`没送到：${it.why}` : t`没等到回音，不知道送到没有。再发时没办成：${it.why}`}
        </span>
        {again && <button className={linkClass} onClick={() => again(it)}>{t`再发一次`}</button>}
      </span>
      <IconButton size="sm" className="ml-auto" label={t`不管它了`} onClick={() => settle(id, it)} icon={<X className="size-3.5" strokeWidth={1.75} />} />
    </div>
  ));
}
