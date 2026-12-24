import { t } from "@lingui/core/macro";
import { X } from "lucide-react";
import { IconButton } from "@/components/affect/icon-button-clean";
import { linkClass } from "@/components/OwnerList";
import { settle, type Sent } from "@/lib/composer";

/** 发出去、没等到回音，输入框里又写了别的，那几句单独列在输入框上面，字不会丢。再发还是原来的编号。 */
export function Unheard({ id, lost, again }: { id: string; lost: Sent[]; again?: (text: string) => void }) {
  return lost.map((it) => (
    <div key={it.number} role="status" data-unheard className="alex-fade-in flex min-w-0 items-center gap-x-2 px-1 max-md:flex-wrap text-[12.5px] text-[var(--ink-2)]">
      <span className="min-w-0 truncate max-md:w-full">「{it.text || t`请查看附件内容并给出分析。`}」</span>
      <span className="shrink-0 text-[var(--attention-fg)]">{t`没等到回音，不知道送到没有`}</span>
      {again && <button className={linkClass + " shrink-0"} onClick={() => again(it.text)}>{t`再发一次`}</button>}
      <IconButton size="sm" className="ml-auto" label={t`不管它了`} onClick={() => settle(id, it)} icon={<X className="size-3.5" strokeWidth={1.75} />} />
    </div>
  ));
}
