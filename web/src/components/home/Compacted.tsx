import { t } from "@lingui/core/macro";
import { useState } from "react";
import { Link } from "wouter";
import { Reading } from "@/components/Unread";
import { Icon } from "@/components/look/Icon";
import { locale } from "@/i18n";
import { Line } from "./Line";
import { hourOf } from "./SaidRow";
import { useWhole } from "./useTimeline";

/** 两页都用同一条记录。没有详情的旧通知只标出位置和时间。 */
export function Compacted({ id, title, thread, at, text, details }: {
  id: string; title: string; thread?: string; at: string; text: string; details?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const whole = useWhole(id, open);
  const record = whole.data?.compaction;
  const name = title || t`未命名对话`;
  return (
    <Line long icon="collapseAll" data-summed-up={id}>
      <div>
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          {thread
            ? <Link className="hm-to" title={t`打开《${name}》`} href={`/c/${thread}?reply=${encodeURIComponent(id)}`}><span className="ell">{name}</span></Link>
            : <span className="ell max-w-[15em]" title={name}>{name}</span>}
          <time dateTime={at} title={new Date(at).toLocaleString(locale)}>{hourOf(at)}</time>
          {details ? (
            <button type="button" className="companion-msg-system-link" aria-expanded={open} onClick={() => setOpen(!open)}>
              {text}<Icon name={open ? "up" : "down"} className="xs" />
            </button>
          ) : <span>{text}</span>}
        </div>
        {open && (!whole.data ? <Reading of={whole} /> : record && (
          <div className="mt-2 max-w-prose text-[var(--text)]">
            <div className="flex flex-wrap gap-x-4">
              {record.pre_tokens != null && <span>{t`压缩前 ${record.pre_tokens.toLocaleString(locale)} token`}</span>}
              {record.post_tokens != null && <span>{t`压缩后 ${record.post_tokens.toLocaleString(locale)} token`}</span>}
            </div>
            {record.summary && <div className="mt-2">
              <div className="text-[var(--secondary)]">{t`执行器带回的摘要`}</div>
              <div className="mt-1 max-h-[35dvh] overflow-y-auto whitespace-pre-wrap">{record.summary}</div>
            </div>}
          </div>
        ))}
      </div>
    </Line>
  );
}
