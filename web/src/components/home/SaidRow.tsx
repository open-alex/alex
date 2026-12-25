import { t } from "@lingui/core/macro";
import { Globe, House } from "lucide-react";
import { memo, type ReactNode } from "react";
import { Link } from "wouter";
import type { TimelineRow } from "@/api/client";
import { ChannelLogo } from "@/components/brand/ProductLogo";
import { extractDeltaBlock } from "@/components/chat/chatUtils";
import { CopyButton } from "@/components/chat/CopyButton";
import { MessageAttachments } from "@/components/chat/MediaAttachments";
import { MoveMessage } from "@/components/chat/MoveMessage";
import { UserMessageBubble } from "@/components/chat/UserMessageBubble";
import { WaitingMessage, WordsButton } from "@/components/chat/WaitingMessage";
import { locale } from "@/i18n";
import { routedBy } from "@/lib/routes";

/** 日子写在分隔的那一行上，每一行只写钟点。 */
export const hourOf = (at: string) => new Date(at).toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" });

export const threadLink = "min-w-0 truncate font-medium text-[var(--ink-2)] no-underline underline-offset-2 hover:text-[var(--ink)] hover:underline pointer-coarse:py-2";

/** 从哪儿说的。 */
function From({ from }: { from: TimelineRow["from"] }) {
  const entry = from?.entry ?? "web";
  const name = entry === "feishu" ? (from?.bot ? t`飞书 · ${from.bot}` : t`飞书`) : entry === "domain" ? t`域名` : t`网页`;
  const icon = entry === "feishu" ? <ChannelLogo channel="feishu" size="xs" variant="glyph" />
    : entry === "domain" ? <Globe className="size-3 shrink-0" strokeWidth={1.75} /> : <House className="size-3 shrink-0" strokeWidth={1.75} />;
  return <span data-from={entry} className="inline-flex shrink-0 items-center gap-1">{icon}{name}</span>;
}

/** 本人说的一句，下面写着从哪儿说的、归到了哪件事。 */
export const SaidRow = memo(function SaidRow({ row, latest, stopped, onPutBack }: {
  row: TimelineRow;
  /** 这件事他最后说的就是这句，点开就是对话现在的样子；更早的点开停在那一句。 */
  latest: boolean;
  /** 他停下或接到终端去的，后面没有别的行说这件事。 */
  stopped: boolean;
  onPutBack: (row: TimelineRow) => void;
}) {
  const { route, thread } = row;
  const clean = extractDeltaBlock(row.text).clean;
  const bubble = row.text && <UserMessageBubble content={row.text} jumpedTo={false} />;
  const kept = row.words && (row.state === "queued" || row.state === "unsent");
  const by = route && routedBy(route.picked ? "owner" : route.by);
  return (
    <div data-mine={row.id} data-state={row.state} className="group flex min-w-0 flex-col items-end gap-1.5">
      {kept ? (
        <WaitingMessage words={{ id: row.words!, status: row.state === "unsent" ? "unsent" : "held", note: row.note ?? "", text: row.text, attachments: row.attachments, at: row.at }} onDropped={() => onPutBack(row)}>
          {bubble}
        </WaitingMessage>
      ) : (
        <>
          <MessageAttachments attachments={row.attachments} align="end" />
          {bubble}
        </>
      )}
      <div className="flex max-w-full flex-wrap items-center justify-end gap-x-1.5 text-[11.5px] text-[var(--ink-3)]">
        {clean && (
          <span className="inline-flex items-center opacity-0 transition-opacity group-hover:opacity-100 focus-within:opacity-100 pointer-coarse:order-last pointer-coarse:basis-full pointer-coarse:justify-end pointer-coarse:opacity-100">
            <WordsButton onClick={() => onPutBack(row)}>{t`改了重发`}</WordsButton>
            <CopyButton text={clean} label={t`复制这句话`} />
          </span>
        )}
        <From from={row.from} />
        <time dateTime={row.at} className="shrink-0 tabular-nums">{hourOf(row.at)}</time>
        <Dot />
        <span data-goes-to className="inline-flex min-w-0 max-w-[260px] items-center gap-1 max-md:max-w-[46vw]" title={[route?.why, by].filter(Boolean).join(" · ") || undefined}>
          <span className="shrink-0">{!route ? t`说在` : (route.picked || route.choice) === "say_new" ? t`新开` : t`归到`}</span>
          <Link href={`/c/${thread.id}${latest ? "" : `?reply=${encodeURIComponent(row.id)}`}`} className={threadLink}>{thread.title}</Link>
        </span>
        {route?.movable && <MoveMessage route={route} threadId={thread.id} short />}
        {!kept && row.state === "queued" && row.note && <><Dot /><span role="status">{row.note}</span></>}
        {stopped && <><Dot /><span>{row.note || t`你停下了`}</span></>}
      </div>
    </div>
  );
});

export const Dot = ({ children = "·" }: { children?: ReactNode }) => <span aria-hidden className="shrink-0 text-[var(--ink-3)] opacity-70">{children}</span>;
