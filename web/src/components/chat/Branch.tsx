import { t } from "@lingui/core/macro";
import { Link } from "wouter";
import type { BranchView } from "@/api/client";
import { extractDeltaBlock } from "@/components/chat/chatUtils";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Files, SaidBubble } from "@/components/home/Bubble";
import { Line } from "@/components/home/Line";
import { hourOf } from "@/components/home/SaidRow";
import { Day } from "@/components/home/Stream";
import { Reply } from "@/components/home/Reply";

/** 分支前面的内容：原对话里说过的，到分出来的那条回答为止，再画一道线。只给人看，改不了。 */
export function BeforeBranch({ of }: { of: BranchView }) {
  const at = (id: string) => `/c/${of.from.id}?reply=${encodeURIComponent(id)}`;
  return (
    <>
      {of.older_messages && of.messages[0] && (
        <div className="companion-stream-pager" data-state="end">
          <div className="companion-stream-pager-rail"><Link href={at(of.messages[0].ID)} className="companion-stream-pager-pill">{t`更早的在原对话里看`}</Link></div>
        </div>
      )}
      {of.messages.map((m, i) => (
        <div key={m.ID} data-line={"was " + m.ID} data-before-branch className="companion-vrow">
          <Day at={m.CreatedAt} before={of.messages[i - 1]?.CreatedAt} />
          {m.SenderType === "user" ? (
            <SaidBubble text={extractDeltaBlock(m.Content).clean} files={m.Attachments} at={hourOf(m.CreatedAt)} />
          ) : (
            <Reply at={hourOf(m.CreatedAt)} copy={m.Content} below={<Files files={m.Attachments} />}>
              <div className="md hm-c"><MarkdownMessage content={m.Content} tableSource={m.Truncated || m.Unfinished ? "incomplete" : undefined} /></div>
            </Reply>
          )}
        </div>
      ))}
      <div data-line="branch" className="companion-vrow">
        <Line icon="branch"><Link href={at(of.message)} data-branched-from className="companion-msg-system-link">{t`从「${of.from.title}」的这里分出来`}</Link></Line>
      </div>
    </>
  );
}
