import type { TimelineWhole } from "@/api/client";
import { TurnOf } from "@/components/chat/DeviceFile";
import { turnParts } from "@/components/chat/LiveExecutionTimeline";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";

/** 一轮里 Alex 写的话：他补话之前的、边做边写的、最后的回答，按先后排。步骤不在这里，见 Steps。 */
export function Words({ whole, live = false }: { whole: Pick<TimelineWhole, "text" | "before" | "tool_runs" | "session_id" | "incomplete" | "truncated"> & { id?: string }; live?: boolean }) {
  const { before = [], tool_runs, text, session_id } = whole;
  const runs = tool_runs ?? [];
  const parts = [
    ...before.map((part) => ({ id: part.id, text: part.text, incomplete: part.incomplete, steps: runs.filter((r) => r.message_id === part.id), live: false })),
    { id: "last", text, incomplete: whole.incomplete ?? whole.truncated, steps: runs.filter((r) => !before.some((part) => part.id === r.message_id)), live },
  ];
  return (
    <TurnOf value={session_id ?? ""}>
      {parts.flatMap((part) => {
        const { groups, final } = turnParts(part.steps, part.text, part.live);
        const tableSource = part.incomplete ? "incomplete" : undefined;
        return [
          ...groups.filter((g) => g.text).map((g) => <div key={part.id + g.id} className="md" data-turn-progress><MarkdownMessage content={g.text} tableSource={tableSource} /></div>),
          final && <div key={part.id} className="md" data-turn-answer><MarkdownMessage content={final} tableSource={tableSource} live={part.live} answer={!part.live} /></div>,
        ];
      })}
    </TurnOf>
  );
}

/** 只要最后给他的结论。等结果时说的话、跑过的命令都在过程里。 */
export function Conclusion({ whole }: { whole: TimelineWhole }) {
  const text = whole.final ?? turnParts(whole.tool_runs ?? [], whole.text, false).final;
  return (
    <TurnOf value={whole.session_id ?? ""}>
      <div className="md" data-turn-answer><MarkdownMessage content={text} tableSource={(whole.incomplete ?? whole.truncated) ? "incomplete" : undefined} answer /></div>
    </TurnOf>
  );
}

/** 有没有写过一个字。 */
export const hasWords = ({ text, before = [], tool_runs }: Pick<TimelineWhole, "text" | "before" | "tool_runs">) =>
  !!text.trim() || before.some((b) => b.text.trim()) || !!tool_runs?.some((r) => r.progress_before?.trim());
