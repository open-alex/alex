import { useState } from "react";
import {
  CheckCircle2,
  FileCode2,
  GitMerge,
  Sparkles,
  Check,
  ChevronDown,
  ChevronUp,
} from "lucide-react";
import type { MatterDTO, RunDTO } from "../../api/client";
import { Button } from "../beautifui/Button";
import { ValuePill } from "../beautifui/ValuePill";

interface DeliverablesPanelProps {
  matter: MatterDTO;
  runs: RunDTO[];
  onPrepareMerge: (targetBranch: string, upstreamIntent: string, push: boolean) => Promise<void>;
  onRequestDesignConfirm: (title: string, summary: string) => Promise<void>;
  onCompleteMatter: (summary: string) => Promise<void>;
}

export function DeliverablesPanel({
  matter,
  runs,
  onPrepareMerge,
  onRequestDesignConfirm,
  onCompleteMatter,
}: DeliverablesPanelProps) {
  const latestWorktreeRun = [...runs].reverse().find((r) => r.worktree_path || r.repo_dir);
  const isManagedRepo = Boolean(latestWorktreeRun?.repo_dir?.startsWith("managed:"));
  const [targetBranch, setTargetBranch] = useState(latestWorktreeRun?.base_ref || "main");
  const [upstreamIntent, setUpstreamIntent] = useState("");
  const [pushAfterMerge, setPushAfterMerge] = useState(isManagedRepo);
  const [showSignoff, setShowSignoff] = useState(false);
  const [designTitle, setDesignTitle] = useState(matter.title);
  const [designSummary, setDesignSummary] = useState(matter.context_pack?.intent ?? "");
  const [completeNote, setCompleteNote] = useState("");
  const [busy, setBusy] = useState<"merge" | "design" | "complete" | null>(null);

  const changedFiles = matter.context_pack?.progress?.changed_files ?? [];
  const completedItems = matter.context_pack?.progress?.completed ?? [];
  const artifacts = matter.context_pack?.progress?.artifacts ?? [];
  const isTerminal = matter.state === "done" || matter.state === "canceled";
  const hasWorktree = Boolean(latestWorktreeRun?.worktree_path);

  const runMerge = async () => {
    setBusy("merge");
    try {
      await onPrepareMerge(targetBranch.trim() || "main", upstreamIntent.trim(), pushAfterMerge);
    } finally {
      setBusy(null);
    }
  };

  const runDesign = async () => {
    if (!designTitle.trim()) return;
    setBusy("design");
    try {
      await onRequestDesignConfirm(designTitle.trim(), designSummary.trim());
      setShowSignoff(false);
    } finally {
      setBusy(null);
    }
  };

  const runComplete = async () => {
    setBusy("complete");
    try {
      await onCompleteMatter(completeNote.trim());
      setCompleteNote("");
    } finally {
      setBusy(null);
    }
  };

  return (
    <div className="space-y-4">
      {/* Changed Files */}
      <section className="ade-card overflow-hidden">
        <div className="flex items-center justify-between border-b border-line px-4 py-2.5">
          <span className="inline-flex items-center gap-1.5 text-[12.5px] font-semibold text-ink">
            <FileCode2 className="size-3.5 text-ink-3" />
            Changed Files
          </span>
          <ValuePill tone={changedFiles.length > 0 ? "accent" : "neutral"}>
            {changedFiles.length}
          </ValuePill>
        </div>
        {changedFiles.length === 0 ? (
          <p className="px-4 py-3.5 text-[12.5px] text-ink-3">
            No modified workspace files reported yet.
          </p>
        ) : (
          <ul className="max-h-56 divide-y divide-line overflow-y-auto">
            {changedFiles.map((f) => (
              <li
                key={f}
                className="flex items-center gap-2 px-4 py-2 font-mono text-[12px] text-ink"
              >
                <span className="size-1.5 shrink-0 rounded-full bg-accent" />
                <span className="truncate">{f}</span>
              </li>
            ))}
          </ul>
        )}
      </section>

      {/* Verified Progress & Outputs */}
      {(completedItems.length > 0 || artifacts.length > 0) && (
        <section className="ade-card overflow-hidden">
          <div className="flex items-center justify-between border-b border-line px-4 py-2.5">
            <span className="inline-flex items-center gap-1.5 text-[12.5px] font-semibold text-ink">
              <CheckCircle2 className="size-3.5 text-green" />
              Verified Progress
            </span>
            <ValuePill tone="green">{completedItems.length + artifacts.length}</ValuePill>
          </div>
          <ul className="space-y-2 p-4 text-[12.5px] text-ink-2">
            {completedItems.map((item, idx) => (
              <li key={idx} className="flex items-start gap-2">
                <span className="mt-1.5 size-1.5 shrink-0 rounded-full bg-green" />
                <span className="leading-snug">{item}</span>
              </li>
            ))}
            {artifacts.map((art, idx) => (
              <li key={`art-${idx}`} className="flex items-start gap-2 font-mono text-[11.5px]">
                <span className="mt-1.5 size-1.5 shrink-0 rounded-full bg-accent" />
                <a
                  href={art}
                  target="_blank"
                  rel="noreferrer"
                  className="truncate text-accent underline-offset-2 hover:underline"
                >
                  {art}
                </a>
              </li>
            ))}
          </ul>
        </section>
      )}

      {/* Ship & Deliver (Driven by real execution state — zero hardcoded MatterKind enum!) */}
      <section className="ade-card space-y-3 p-4">
        <div className="flex items-center justify-between">
          <h3 className="text-[12.5px] font-semibold text-ink">Ship & Deliver</h3>
          {matter.state === "done" ? (
            <ValuePill tone="green">Delivered</ValuePill>
          ) : matter.state === "verifying" ? (
            <ValuePill tone="green">Ready</ValuePill>
          ) : (
            <ValuePill tone="neutral">{matter.state}</ValuePill>
          )}
        </div>

        {isTerminal ? (
          <p className="text-[12.5px] text-ink-3">
            This task is {matter.state}. Review its timeline or ContextPack anytime.
          </p>
        ) : (
          <div className="space-y-3">
            {/* Git Worktree Merge (automatically shown whenever a worktree exists!) */}
            {hasWorktree && (
              <div className="space-y-2 rounded-control bg-inset p-3 shadow-hairline">
                <div className="flex items-center gap-1.5 text-[12px] font-semibold text-ink">
                  <GitMerge className="size-3.5 text-accent" />
                  Merge Worktree to Branch
                </div>
                <p className="truncate font-mono text-[11px] text-ink-3">
                  {latestWorktreeRun?.worktree_path}
                </p>
                <input
                  type="text"
                  value={targetBranch}
                  onChange={(e) => setTargetBranch(e.target.value)}
                  placeholder="Target branch (e.g. main)"
                  className="ade-input font-mono text-[12px]"
                />
                <input
                  type="text"
                  value={upstreamIntent}
                  onChange={(e) => setUpstreamIntent(e.target.value)}
                  placeholder="Optional upstream intent for conflict resolution…"
                  className="ade-input text-[12px]"
                />
                <label className="flex cursor-pointer items-center gap-2 text-[12px] text-ink-2 select-none">
                  <input
                    type="checkbox"
                    checked={pushAfterMerge}
                    onChange={(e) => setPushAfterMerge(e.target.checked)}
                    className="size-3.5 rounded accent-[var(--accent)]"
                  />
                  <span>
                    合并批准后推送到远端（<code className="font-mono text-[11px]">git push</code>）
                  </span>
                </label>
                <Button
                  variant="accent"
                  size="sm"
                  className="w-full"
                  disabled={busy !== null}
                  onClick={() => void runMerge()}
                >
                  <GitMerge className="size-3.5" />
                  {busy === "merge"
                    ? "Rebasing & Checking…"
                    : `Rebase & Prepare Merge → ${targetBranch || "main"}`}
                </Button>
              </div>
            )}

            {/* Complete / Mark Done */}
            <div className="space-y-2">
              <input
                type="text"
                value={completeNote}
                onChange={(e) => setCompleteNote(e.target.value)}
                placeholder="Optional delivery summary…"
                className="ade-input text-[12px]"
              />
              <Button
                variant="success"
                size="sm"
                className="w-full"
                disabled={busy !== null}
                onClick={() => void runComplete()}
              >
                <Check className="size-3.5" />
                {busy === "complete" ? "Completing…" : "Mark Done"}
              </Button>
            </div>

            {/* Optional Review Sign-off / Publish HTML (available for ANY work, tucked neatly until needed) */}
            <div className="border-t border-line pt-2.5">
              <button
                type="button"
                onClick={() => setShowSignoff((v) => !v)}
                className="flex w-full items-center justify-between text-[12px] font-medium text-ink-2 transition-colors hover:text-ink"
              >
                <span className="inline-flex items-center gap-1.5">
                  <Sparkles className="size-3.5 text-ink-3" />
                  Request Review / Publish Shareable Summary
                </span>
                {showSignoff ? (
                  <ChevronUp className="size-3.5 text-ink-3" />
                ) : (
                  <ChevronDown className="size-3.5 text-ink-3" />
                )}
              </button>

              {showSignoff && (
                <div className="mt-2.5 space-y-2 rounded-control bg-inset p-3 shadow-hairline">
                  <input
                    type="text"
                    value={designTitle}
                    onChange={(e) => setDesignTitle(e.target.value)}
                    placeholder="Review title"
                    className="ade-input text-[12px]"
                  />
                  <textarea
                    rows={3}
                    value={designSummary}
                    onChange={(e) => setDesignSummary(e.target.value)}
                    placeholder="Summary or proposal to confirm & publish…"
                    className="ade-input resize-none text-[12px]"
                  />
                  <Button
                    variant="secondary"
                    size="sm"
                    className="w-full"
                    disabled={!designTitle.trim() || busy !== null}
                    onClick={() => void runDesign()}
                  >
                    {busy === "design" ? "Opening Gate…" : "Open Sign-off Gate"}
                  </Button>
                </div>
              )}
            </div>
          </div>
        )}
      </section>
    </div>
  );
}
