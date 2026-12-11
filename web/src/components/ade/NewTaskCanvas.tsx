import { useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowLeft,
  ArrowUp,
  Coins,
  FolderGit2,
  Lock,
  Sparkles,
  X,
} from "lucide-react";
import { api, type MatterDTO, type NodeDTO } from "../../api/client";
import { isImeComposing } from "../../lib/keyboard";
import { Button } from "../beautifui/Button";
import { ValuePill } from "../beautifui/ValuePill";
import { AgentControlBar, type AgentSelection } from "./AgentControlBar";
import { resolveHarnessCatalog } from "./HarnessIcons";

interface NewTaskCanvasProps {
  nodes: NodeDTO[];
  canClose?: boolean;
  onCancel?: () => void;
  onLaunched: (matter: MatterDTO) => void;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

export function NewTaskCanvas({
  nodes,
  canClose = false,
  onCancel,
  onLaunched,
  onNotify,
}: NewTaskCanvasProps) {
  const catalog = useMemo(() => resolveHarnessCatalog(nodes), [nodes]);
  const onlineNodeCount = useMemo(
    () => nodes.filter((n) => n.state === "online").length,
    [nodes],
  );

  const [prompt, setPrompt] = useState("");
  const [agent, setAgent] = useState<AgentSelection>({
    harnessId: "",
    model: "",
    effort: "",
  });
  const [showRepo, setShowRepo] = useState(false);
  const [repoDir, setRepoDir] = useState("");
  const [baseRef, setBaseRef] = useState("main");
  const [readOnly, setReadOnly] = useState(false);
  const [showBudget, setShowBudget] = useState(false);
  const [maxBudget, setMaxBudget] = useState("");
  const [submitting, setSubmitting] = useState(false);

  const textareaRef = useRef<HTMLTextAreaElement>(null);

  useEffect(() => {
    textareaRef.current?.focus();
  }, []);

  const effectiveAgent = useMemo<AgentSelection>(() => {
    const id = agent.harnessId || catalog[0]?.id || "mock";
    return { ...agent, harnessId: id };
  }, [agent, catalog]);

  const handleLaunch = async () => {
    const text = prompt.trim();
    if (!text || submitting) return;
    setSubmitting(true);
    try {
      const firstLine = text.split("\n")[0].trim();
      const title = firstLine.length > 76 ? `${firstLine.slice(0, 75)}…` : firstLine;
      const parsedBudget = Number(maxBudget);

      const matter = await api.createMatter({
        title,
        kind: "general",
        mode: "auto",
        intent: text,
        max_budget_usd:
          Number.isFinite(parsedBudget) && parsedBudget > 0 ? parsedBudget : undefined,
      });

      if (matter.thread_id) {
        await api.sendThreadTurn(matter.thread_id, {
          harness_instance_id: effectiveAgent.harnessId,
          model: effectiveAgent.model || undefined,
          reasoning_effort: effectiveAgent.effort || undefined,
          prompt: text,
          repo_dir: repoDir.trim() || undefined,
          base_ref: repoDir.trim() ? baseRef.trim() || "main" : undefined,
          readonly: readOnly,
          origin: "web",
          source_channel: "web",
        });
      } else {
        await api.dispatchRun(matter.id, {
          step_name: "initial",
          harness_instance_id: effectiveAgent.harnessId,
          model: effectiveAgent.model || undefined,
          reasoning_effort: effectiveAgent.effort || undefined,
          prompt: text,
          repo_dir: repoDir.trim() || undefined,
          base_ref: repoDir.trim() ? baseRef.trim() || "main" : undefined,
          readonly: readOnly,
        });
      }
      onNotify("success", `Delegated to ${effectiveAgent.harnessId}`);

      setPrompt("");
      onLaunched(matter);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "Failed to launch task");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="flex h-full flex-col bg-surface dark:bg-canvas">
      {/* Fixed h-12 Header Rail aligned with Inbox & Workbench */}
      <div className="flex h-12 shrink-0 items-center justify-between border-b border-line px-6">
        <div className="flex items-center gap-2">
          {canClose && onCancel && (
            <button
              type="button"
              onClick={onCancel}
              className="inline-flex items-center gap-1 rounded-[7px] px-2 py-1 text-[12px] font-medium text-ink-2 transition-colors hover:bg-hover hover:text-ink"
            >
              <ArrowLeft className="size-3.5" />
              Back
            </button>
          )}
          <span className="text-[13.5px] font-semibold text-ink">New Task</span>
        </div>
        <ValuePill tone={onlineNodeCount > 0 ? "green" : "orange"}>
          {onlineNodeCount > 0
            ? `${onlineNodeCount} node${onlineNodeCount > 1 ? "s" : ""} ready`
            : "No online node"}
        </ValuePill>
      </div>

      {/* Centered, spacious Lindy-style freeform delegation canvas with ambient depth */}
      <div className="ade-ambient-hero flex flex-1 flex-col items-center justify-center overflow-y-auto px-4 py-8 sm:px-8">
        <div className="ade-view-enter w-full max-w-[760px] space-y-5">
          <div className="space-y-1.5 text-center">
            <div className="ade-emblem-glow mx-auto mb-2.5 inline-flex size-10 items-center justify-center rounded-[12px] bg-surface text-ink shadow-card dark:shadow-[inset_0_1px_0_rgba(255,255,255,0.1),var(--shadow-card)]">
              <Sparkles className="relative z-10 size-4.5 text-accent" />
            </div>
            <h1 className="text-[21px] font-semibold tracking-tight text-ink">
              What should Alex work on?
            </h1>
            <p className="text-[13px] text-ink-3">
              Describe the goal in your own words. Pick your agent, model, and thinking depth below.
            </p>
          </div>

          {/* Main Natural-Language Composer Card */}
          <div className="ade-composer overflow-visible">
            <div className="p-4 pb-3">
              <textarea
                ref={textareaRef}
                rows={4}
                value={prompt}
                disabled={submitting}
                onChange={(e) => setPrompt(e.target.value)}
                onKeyDown={(e) => {
                  if (isImeComposing(e)) return;
                  if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
                    e.preventDefault();
                    void handleLaunch();
                  }
                }}
                placeholder="Tell your agent what outcome you want — investigate a bug, refactor a module, write an RFC, audit logs, or automate a workflow…"
                className="w-full resize-none bg-transparent text-[14px] leading-relaxed text-ink placeholder:text-ink-3 focus:outline-none"
              />
            </div>

            {/* Optional inline attachment panels (only revealed when toggled!) */}
            {(showRepo || showBudget) && (
              <div className="ade-drawer-in space-y-2 border-t border-line bg-inset/40 px-4 py-3">
                {showRepo && (
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_140px_auto]">
                    <input
                      type="text"
                      value={repoDir}
                      onChange={(e) => setRepoDir(e.target.value)}
                      placeholder="Git repo or workspace path (e.g. /path/to/repo)"
                      className="ade-input font-mono text-[12px]"
                    />
                    <input
                      type="text"
                      value={baseRef}
                      onChange={(e) => setBaseRef(e.target.value)}
                      placeholder="Base branch (main)"
                      className="ade-input font-mono text-[12px]"
                    />
                    <button
                      type="button"
                      aria-label="Hide repository path"
                      onClick={() => {
                        setShowRepo(false);
                        setRepoDir("");
                      }}
                      className="inline-flex size-8 items-center justify-center rounded-control text-ink-3 hover:bg-hover hover:text-ink"
                    >
                      <X className="size-3.5" />
                    </button>
                  </div>
                )}

                {showBudget && (
                  <div className="flex items-center gap-2">
                    <span className="text-[12px] text-ink-2">Budget cap (USD):</span>
                    <input
                      type="number"
                      min="0"
                      step="1"
                      value={maxBudget}
                      onChange={(e) => setMaxBudget(e.target.value)}
                      placeholder="e.g. 10"
                      className="ade-input w-28 font-mono text-[12px]"
                    />
                    <button
                      type="button"
                      aria-label="Clear budget cap"
                      onClick={() => {
                        setShowBudget(false);
                        setMaxBudget("");
                      }}
                      className="inline-flex size-7 items-center justify-center rounded-control text-ink-3 hover:bg-hover hover:text-ink"
                    >
                      <X className="size-3.5" />
                    </button>
                  </div>
                )}
              </div>
            )}

            {/* Bottom Controls inside Composer: Agent + Model + Effort + Optional Context + Send */}
            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line px-3 py-2">
              <div className="flex flex-wrap items-center gap-1">
                <AgentControlBar
                  nodes={nodes}
                  value={effectiveAgent}
                  onChange={setAgent}
                  menuDirection="down"
                  disabled={submitting}
                />

                <span className="mx-0.5 hidden h-4 w-px bg-line sm:inline-block" />

                <button
                  type="button"
                  onClick={() => setShowRepo((v) => !v)}
                  className={`ade-press inline-flex h-7 items-center gap-1 rounded-full px-2 text-[11.5px] font-medium ${
                    showRepo || repoDir.trim()
                      ? "bg-accent-tint text-accent"
                      : "text-ink-3 hover:bg-hover hover:text-ink"
                  }`}
                >
                  <FolderGit2 className="size-3.5" />
                  <span>{repoDir.trim() ? "Repo set" : "Repo"}</span>
                </button>

                <button
                  type="button"
                  onClick={() => setReadOnly((v) => !v)}
                  className={`ade-press inline-flex h-7 items-center gap-1 rounded-full px-2 text-[11.5px] font-medium ${
                    readOnly
                      ? "bg-orange-tint text-orange"
                      : "text-ink-3 hover:bg-hover hover:text-ink"
                  }`}
                >
                  <Lock className="size-3" />
                  <span>Read-only</span>
                </button>

                <button
                  type="button"
                  onClick={() => setShowBudget((v) => !v)}
                  className={`ade-press inline-flex h-7 items-center gap-1 rounded-full px-2 text-[11.5px] font-medium ${
                    showBudget || maxBudget
                      ? "bg-inset text-ink shadow-hairline"
                      : "text-ink-3 hover:bg-hover hover:text-ink"
                  }`}
                >
                  <Coins className="size-3.5" />
                  <span>{maxBudget ? `$${maxBudget}` : "Budget"}</span>
                </button>
              </div>

              <div className="ml-auto flex items-center gap-1.5">
                <Button
                  variant="primary"
                  size="xs"
                  className="group"
                  disabled={!prompt.trim() || submitting}
                  onClick={() => void handleLaunch()}
                >
                  <ArrowUp className="size-3.5 transition-transform duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] group-hover:-translate-y-0.5" />
                  {submitting ? "Starting…" : "Delegate"}
                </Button>
              </div>
            </div>
          </div>

          <p className="text-center text-[11.5px] text-ink-3">
            Press <kbd className="rounded bg-inset px-1.5 py-0.5 font-mono text-[10.5px] text-ink-2">⌘↵</kbd>{" "}
            to delegate immediately · Attached Git repos automatically run in isolated worktrees
          </p>
        </div>
      </div>
    </div>
  );
}
