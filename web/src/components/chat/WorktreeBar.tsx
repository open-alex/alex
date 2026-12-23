import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { FileDiff, GitBranch, Undo2 } from "lucide-react";
import type { WorktreeStatus } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";

interface Props {
  worktree: WorktreeStatus;
  nodeName?: string;
  hasUndo?: boolean;
  undoPending?: boolean;
  onOpenDiff: () => void;
  onQuickClean: () => void;
  onUndo?: () => void;
}

export function WorktreeBar({
  worktree,
  nodeName,
  hasUndo = false,
  undoPending = false,
  onOpenDiff,
  onQuickClean,
  onUndo,
}: Props) {
  const dirty = worktree.dirty_count ?? 0;
  const ahead = worktree.ahead_count ?? 0;
  const nodeLabel = nodeName || worktree.node_id || "";

  return (
    <div
      data-worktree-bar
      className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--hairline)] bg-[var(--card)] px-4 py-1.5 text-[11.5px] max-md:px-3"
    >
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        <span className="inline-flex min-w-0 items-center gap-1.5 font-mono font-semibold text-[var(--ink)]">
          <GitBranch className="size-3.5 shrink-0 text-[var(--ink-2)]" strokeWidth={1.75} />
          <span className="truncate">{worktree.branch}</span>
        </span>
        {nodeLabel && <Badge size="sm">{nodeLabel}</Badge>}
        {dirty > 0 ? (
          <span className="inline-flex items-center gap-1 whitespace-nowrap font-medium text-[var(--attention-fg)] tabular-nums"><Trans>
            <span className="size-1.5 rounded-full bg-[var(--attention)]" />
            {dirty} 未提交
          </Trans></span>
        ) : (
          <span className="inline-flex items-center gap-1 whitespace-nowrap text-[var(--success-fg)]"><Trans>
            <span className="size-1.5 rounded-full bg-[var(--success)]" />
            工作区干净
          </Trans></span>
        )}
        <span className="whitespace-nowrap text-[var(--ink-2)] tabular-nums">ahead {ahead}</span>
      </div>

      <div className="flex shrink-0 items-center gap-1.5">
        {hasUndo && onUndo && (
          <Button
            variant="ghost"
            size="sm"
            disabled={undoPending}
            icon={<Undo2 className="size-3" strokeWidth={1.75} />}
            onClick={onUndo}
          >{t`撤销上轮`}</Button>
        )}
        <Button
          variant="secondary"
          size="sm"
          icon={<FileDiff className="size-3" strokeWidth={1.75} />}
          onClick={onOpenDiff}
        >{t`Diff / 合并`}</Button>
        <Button
          variant="ghost"
          size="sm"
          className="hidden sm:inline-flex"
          onClick={onQuickClean}
        >{t`清理`}</Button>
      </div>
    </div>
  );
}
