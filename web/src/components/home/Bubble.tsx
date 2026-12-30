import { t } from "@lingui/core/macro";
import { useMemo, useState, type ReactNode } from "react";
import { api, type MessageAttachment } from "@/api/client";
import { extractDeltaBlock } from "@/components/chat/chatUtils";
import { FoldedText } from "@/components/chat/FoldedText";
import { isAudioMime, isPdfMime, isSafeInlineImage, isVideoMime, MessageAttachments } from "@/components/chat/MediaAttachments";
import { Fold } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import type { Quoted } from "@/lib/choice";

/** 图片、声音、视频在原处就能看能听，别的是一小片，点了下载。 */
export function Files({ files, mine }: { files?: MessageAttachment[] | null; mine?: boolean }) {
  const all = files ?? [];
  const plays = (f: MessageAttachment) => isSafeInlineImage(f.content_type) || isAudioMime(f.content_type) || isVideoMime(f.content_type);
  const rest = all.filter((f) => !plays(f));
  return (
    <>
      <MessageAttachments attachments={all.filter(plays)} align={mine ? "end" : "start"} />
      {rest.length > 0 && (
        <div className={"hm-files" + (mine ? "" : " is-draft")} data-message-attachments>
          {rest.map((f) => (
            <span key={f.id} className="hm-file">
              <Icon name="file" className="xs" />
              {isPdfMime(f.content_type)
                ? <a className="ell" href={api.assetInlineUrl(f.id)} target="_blank" rel="noreferrer" aria-label={t`预览 ${f.name}`}>{f.name}</a>
                : <span className="ell">{f.name}</span>}
              <a href={api.assetDownloadUrl(f.id)} download={f.name} aria-label={t`下载 ${f.name}`}><Icon name="down" className="xs" /></a>
            </span>
          ))}
        </div>
      )}
    </>
  );
}

export function Tool({ icon, label, onClick }: { icon: "copy" | "edit" | "reply" | "check" | "branch"; label: string; onClick: () => void }) {
  return <button type="button" className="companion-msg-icon-btn" aria-label={label} title={label} onClick={onClick}><Icon name={icon} className="xs" /></button>;
}
export function Copy({ text, label = t`复制回复内容` }: { text: string; label?: string }) {
  const [done, setDone] = useState(false);
  return <Tool icon={done ? "check" : "copy"} label={label} onClick={() => void navigator.clipboard?.writeText(text).then(() => {
    setDone(true);
    window.setTimeout(() => setDone(false), 1400);
  })} />;
}

/** 本人说的一句。排着的、没送到的也是这个样子，下面那一行由各处自己写。 */
export function SaidBubble({ text, files, pending, tools, at, quote, onQuote, found = false, children }: {
  text: string;
  files?: MessageAttachment[] | null;
  pending?: "queued_offline" | "sending" | "unconfirmed" | "rejected";
  tools?: ReactNode;
  at?: string;
  quote?: Pick<Quoted, "who" | "text">;
  /** 点一下引用的那句，回到它那里。 */
  onQuote?: () => void;
  /** 就是要找的这一句，长的也不收起来。 */
  found?: boolean;
  children?: ReactNode;
}) {
  const { clean, delta } = useMemo(() => extractDeltaBlock(text), [text]);
  const [open, setOpen] = useState(false);
  return (
    <article className="companion-msg is-user" data-companion-role="user" aria-label={at ? t`你，${at}` : t`你`}>
      <div className="companion-msg-user-group">
        {quote && (
          <button type="button" data-quoted className="companion-msg-quote-chip is-user" title={t`回到这句话`} disabled={!onQuote} onClick={onQuote}>
            <span className="companion-msg-quote-bar" /><span className="companion-msg-quote-copy"><b>{quote.who}</b><span className="ell">{quote.text}</span></span>
          </button>
        )}
        {(clean || delta) && (
          <div className="companion-msg-row is-user">
            {tools && <div className="companion-msg-side-tools is-user">{tools}</div>}
            <div data-user-message className={"companion-msg-user-bubble" + (pending ? " is-pending" : "")} data-state={pending} data-has-quote={quote ? true : undefined}>
              {clean && <div className="user-msg-clip"><FoldedText text={clean} jumpedTo={found} /></div>}
              {delta && (
                <>
                  <button type="button" className="companion-msg-foot-btn" aria-expanded={open} onClick={() => setOpen(!open)}>{t`系统上下文`}<Icon name="chev" className="xs" /></button>
                  <Fold open={open} part="context"><pre className="tool-in">{delta}</pre></Fold>
                </>
              )}
            </div>
          </div>
        )}
        <Files files={files} mine />
        {children}
      </div>
    </article>
  );
}
