import { t } from "@lingui/core/macro";
import { ChevronDown, ChevronUp } from "lucide-react";
import { useMemo, useState } from "react";
import { extractDeltaBlock } from "@/components/chat/chatUtils";
import { FoldedText } from "@/components/chat/FoldedText";
import { WrappableCodeBlock } from "@/components/chat/MarkdownMessage";

/** 本人说的一句，首页和对话页一样。 */
export function UserMessageBubble({ content, jumpedTo }: { content: string; jumpedTo: boolean }) {
  const [showDelta, setShowDelta] = useState(false);
  const { clean, delta } = useMemo(() => extractDeltaBlock(content), [content]);

  if (!clean && !delta) return null;

  return (
    <div data-user-message className="flex max-w-[82%] flex-col items-end gap-1 max-md:max-w-[92%]">
      {clean && (
        <div className="min-w-0 max-w-full rounded-[16px] bg-[var(--fill-strong)] px-3.5 py-2.5 text-[13.5px] leading-[1.6] text-[var(--ink)]">
          <FoldedText text={clean} jumpedTo={jumpedTo} />
        </div>
      )}
      {delta && (
        <div className="flex w-full flex-col items-end gap-1">
          <button
            type="button"
            onClick={() => setShowDelta((v) => !v)}
            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--ink-3)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink-2)]"
          >
            <span>{t`系统上下文`}</span>
            {showDelta ? (
              <ChevronUp className="size-3" strokeWidth={1.75} />
            ) : (
              <ChevronDown className="size-3" strokeWidth={1.75} />
            )}
          </button>
          {showDelta && (
            <div className="w-full min-w-0 text-left">
              <WrappableCodeBlock code={delta} language="json" filename="context" defaultWrap maxHeight={180} />
            </div>
          )}
        </div>
      )}
    </div>
  );
}
