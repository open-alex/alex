import { t } from "@lingui/core/macro";
import { useLocation } from "wouter";
import type { TimelineRow } from "@/api/client";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Line } from "./Line";

/** 改动检查完以后怎么样了：提交到哪儿，或者为什么还没有。和那条对话里写的是同一行。 */
export function ResultRow({ row }: { row: TimelineRow }) {
  const [, navigate] = useLocation();
  const { thread } = row;
  return (
    <Line long icon="spec" data-result={row.id}>
      <div>
        <button type="button" className="hm-to hm-soft" title={t`打开《${thread.title}》`} onClick={() => navigate(`/c/${thread.id}`)}><span className="ell">{thread.title}</span></button>
        <MarkdownMessage evidence content={row.text} tableSource={row.incomplete ? "incomplete" : row.more ? "preview" : undefined} />
      </div>
    </Line>
  );
}
