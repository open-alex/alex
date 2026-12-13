import { runUsage, sessionUsage } from "../../lib/cacheUsage";
import { useEffect, useState } from "react";
import { Check, Copy, History, RotateCcw, Terminal, X } from "lucide-react";
import type {
  ChannelBindingDTO,
  EventDTO,
  MatterDTO,
  RunDTO,
  ThreadDTO,
  UpdateContextPackRequest,
} from "../../api/client";
import { formatClock, formatUSD } from "../../lib/format";
import { Button } from "../beautifui/Button";
import { ValuePill } from "../beautifui/ValuePill";
import { ContextPackPanel } from "./ContextPackPanel";
import { DeliverablesPanel } from "./DeliverablesPanel";
import { HarnessIcon, harnessDisplayName } from "./HarnessIcons";
import { SlidingTabs } from "./SlidingTabs";
import { SourceGlyph, getSourceVisual, isOpaqueActorId, normalizeSourceChannel } from "./SourceBadge";

export type InspectorTab = "session" | "files" | "memory" | "logs";

interface SessionInspectorDrawerProps {
  open: boolean;
  tab: InspectorTab;
  onTabChange: (tab: InspectorTab) => void;
  onClose: () => void;
  thread?: ThreadDTO;
  matter?: MatterDTO;
  bindings?: ChannelBindingDTO[];
  runs: RunDTO[];
  events: EventDTO[];
  selectedRunId: string;
  onSelectRun: (runId: string) => void;
  transcript: string;
  onReloadTranscript: (runId: string) => void;
  onRollback: (runId: string, ref: string) => Promise<void>;
  onPrepareMerge: (targetBranch: string, upstreamIntent: string, push: boolean) => Promise<void>;
  onRequestDesignConfirm: (title: string, summary: string) => Promise<void>;
  onCompleteMatter: (summary: string) => Promise<void>;
  onUpdatePack: (patch: UpdateContextPackRequest) => Promise<void>;
  onCopyResume: (cmd: string) => void;
}

export function SessionInspectorDrawer({
  open,
  tab,
  onTabChange,
  onClose,
  thread,
  matter,
  bindings = [],
  runs,
  events,
  selectedRunId,
  onSelectRun,
  transcript,
  onReloadTranscript,
  onRollback,
  onPrepareMerge,
  onRequestDesignConfirm,
  onCompleteMatter,
  onUpdatePack,
  onCopyResume,
}: SessionInspectorDrawerProps) {
  const [logMode, setLogMode] = useState<"events" | "transcript">("events");
  const [copiedCmd, setCopiedCmd] = useState(false);

  const selectedRun = runs.find((r) => r.id === selectedRunId) ?? runs[runs.length - 1];
  const latestWithResume = [...runs].reverse().find((r) => r.resume_command);
  const checkpointRuns = [...runs].reverse().filter((r) => r.last_checkpoint_ref);
  const sourceChannel = matter?.source_channel ?? thread?.source_channel ?? "web";
  const sourceActor = matter?.source_actor ?? thread?.source_actor;
  const activeTab: InspectorTab =
    !matter && (tab === "files" || tab === "memory") ? "session" : tab;

  // Deduplicate latest parked native session per (node, harness, workspace) tuple for quick audit.
  const parkedSessions: Array<{ key: string; nodeId: string; harnessId: string; scope: string; sessionId: string }> = [];
  const seenTuples = new Set<string>();
  for (let i = runs.length - 1; i >= 0; i--) {
    const r = runs[i];
    if (!r.parked_session_id) continue;
    const scope = r.repo_dir ? `repo:${r.repo_dir}` : "default";
    const key = `${r.node_id}|${r.harness_instance_id}|${scope}`;
    if (seenTuples.has(key)) continue;
    seenTuples.add(key);
    parkedSessions.push({
      key,
      nodeId: r.node_id,
      harnessId: r.harness_instance_id,
      scope,
      sessionId: r.parked_session_id,
    });
  }

  useEffect(() => {
    if (open && activeTab === "logs" && logMode === "transcript" && selectedRun) {
      onReloadTranscript(selectedRun.id);
    }
  }, [open, activeTab, logMode, selectedRun, onReloadTranscript]);

  if (!open) return null;

  const runEvents = selectedRun
    ? events.filter((e) => !e.run_id || e.run_id === selectedRun.id)
    : events;

  const tabItems: Array<{ id: InspectorTab; label: string }> = matter
    ? [
        { id: "session", label: "会话" },
        { id: "files", label: "交付物" },
        { id: "memory", label: `记忆 v${matter.context_pack?.version ?? 1}` },
        { id: "logs", label: "日志" },
      ]
    : [
        { id: "session", label: "会话" },
        { id: "logs", label: "日志" },
      ];

  return (
    <aside
      aria-label="Session Inspector"
      className="ade-drawer-in flex h-full w-full shrink-0 flex-col border-l border-line bg-inset/40 dark:bg-page/40 sm:w-[360px] xl:w-[388px]"
    >
      {/* Inspector Header */}
      <div className="flex h-11 shrink-0 items-center justify-between gap-2 border-b border-line px-3">
        <SlidingTabs
          ariaLabel="Inspector sections"
          variant="pill"
          value={activeTab}
          onChange={onTabChange}
          items={tabItems}
        />
        <button
          type="button"
          aria-label="Close Inspector"
          onClick={onClose}
          className="ade-press inline-flex size-7 shrink-0 items-center justify-center rounded-[7px] text-ink-3 hover:bg-hover hover:text-ink"
        >
          <X className="size-3.5" />
        </button>
      </div>

      {/* Inspector Body */}
      <div className="min-h-0 flex-1 overflow-y-auto p-3.5">
        {activeTab === "session" && (
          <div key="insp-session" className="ade-tab-enter space-y-4 text-[12px]">
            {/* Active Runtime Summary */}
            <div className="space-y-1.5">
              <div className="text-[10.5px] font-semibold uppercase tracking-wider text-ink-3">
                Runtime Summary
              </div>
              <div className="ade-card space-y-2 p-3">
                {thread && (
                  <div className="flex items-center justify-between gap-2">
                    <span className="shrink-0 text-ink-3">Thread</span>
                    <span className="truncate font-mono text-[11px] text-ink-2" title={thread.id}>
                      {thread.kind} · {thread.id.slice(0, 8)}
                    </span>
                  </div>
                )}
                <div className="flex items-center justify-between gap-2">
                  <span className="shrink-0 text-ink-3">Source</span>
                  <span className="truncate font-mono text-ink" title={normalizeSourceChannel(sourceChannel)}>
                    {normalizeSourceChannel(sourceChannel)}
                  </span>
                </div>
                {sourceActor && sourceActor.trim() !== "" && (
                  <div className="flex items-center justify-between gap-2">
                    <span className="shrink-0 text-ink-3">
                      {isOpaqueActorId(sourceActor) ? "Sender ID" : "Sender"}
                    </span>
                    <span
                      title={sourceActor}
                      className={`truncate select-all text-ink ${
                        isOpaqueActorId(sourceActor) ? "font-mono text-[11px] text-ink-2" : ""
                      }`}
                    >
                      {sourceActor}
                    </span>
                  </div>
                )}
                <div className="flex items-center justify-between gap-2">
                  <span className="text-ink-3">Active Agent</span>
                  <span className="inline-flex items-center gap-1.5 font-medium text-ink">
                    {selectedRun ? (
                      <>
                        <HarnessIcon id={selectedRun.harness_instance_id} className="size-4" />
                        {harnessDisplayName(selectedRun.harness_instance_id)}
                      </>
                    ) : (
                      "—"
                    )}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-ink-3">Model</span>
                  <span className="truncate font-mono text-ink">
                    {selectedRun?.model || "Auto"}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-ink-3">Node</span>
                  <span className="font-mono text-ink">
                    {selectedRun?.node_id ? `@${selectedRun.node_id}` : "—"}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-ink-3">Total Runs</span>
                  <span className="font-mono tabular-nums text-ink">{runs.length}</span>
                </div>
                {matter && (
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-ink-3">Spend / Cap</span>
                    <span className="font-mono tabular-nums text-ink">
                      {formatUSD(matter.spent_usd)}
                      {matter.max_budget_usd ? ` / ${formatUSD(matter.max_budget_usd)}` : ""}
                    </span>
                  </div>
                )}
                <p>会话合计 · {sessionUsage(runs)}</p>
                {selectedRun && ((selectedRun.tokens_in ?? 0) > 0 || (selectedRun.tokens_out ?? 0) > 0) && (
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-ink-3">最近运行</span>
                    <span className="font-mono tabular-nums text-ink-2">
                      {runUsage(selectedRun)}
                    </span>
                  </div>
                )}
              </div>
            </div>

            {/* Native Parked CLI Sessions (4-tuple continuity) */}
            {parkedSessions.length > 0 && (
              <div className="space-y-1.5">
                <div className="text-[10.5px] font-semibold uppercase tracking-wider text-ink-3">
                  原生停泊会话 ({parkedSessions.length})
                </div>
                <div className="ade-card divide-y divide-line p-3">
                  {parkedSessions.map((ps) => (
                    <div key={ps.key} className="space-y-1 py-2 first:pt-0 last:pb-0">
                      <div className="flex items-center justify-between gap-2">
                        <span className="inline-flex items-center gap-1.5 font-medium text-ink">
                          <HarnessIcon id={ps.harnessId} className="size-3.5" />
                          {harnessDisplayName(ps.harnessId)}
                        </span>
                        <span className="truncate font-mono text-[10.5px] text-ink-3" title={ps.scope}>
                          {ps.scope}
                        </span>
                      </div>
                      <div className="flex items-center justify-between gap-2 font-mono text-[10.5px]">
                        <span className="text-ink-3">@{ps.nodeId}</span>
                        <span className="truncate select-all text-green" title={ps.sessionId}>
                          {ps.sessionId}
                        </span>
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            )}

            {/* Channel Bindings stored in Hub SQLite */}
            {bindings.length > 0 && (
              <div className="space-y-1.5">
                <div className="text-[10.5px] font-semibold uppercase tracking-wider text-ink-3">
                  已绑定渠道 ({bindings.length})
                </div>
                <div className="ade-card divide-y divide-line p-3">
                  {bindings.map((b) => {
                    const vis = getSourceVisual(b.channel);
                    return (
                      <div key={`${b.channel}:${b.session_key}`} className="space-y-1 py-2 first:pt-0 last:pb-0">
                        <div className="flex items-center justify-between gap-2">
                          <span className="inline-flex min-w-0 items-center gap-1.5 font-medium text-ink">
                            <SourceGlyph channel={b.channel} className="size-3.5 shrink-0" />
                            <span className="truncate">{vis.label}</span>
                          </span>
                          <span className="shrink-0 rounded bg-inset px-1.5 py-0.5 font-mono text-[10px] text-ink-3">
                            {b.chat_type || "chat"}
                          </span>
                        </div>
                        <div className="truncate font-mono text-[10.5px] text-ink-3" title={b.session_key}>
                          {b.channel} · {b.session_key}
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>
            )}

            {/* Terminal Takeover (tucked cleanly in Inspector, never cluttering main canvas) */}
            {latestWithResume?.resume_command && (
              <div className="space-y-1.5">
                <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-ink-3">
                  <Terminal className="size-3" />
                  Terminal Takeover
                </div>
                <div className="ade-card space-y-2 p-3">
                  <pre className="overflow-x-auto whitespace-pre-wrap break-all rounded-control bg-inset p-2.5 font-mono text-[11px] leading-relaxed text-ink-2">
                    {latestWithResume.resume_command}
                  </pre>
                  <Button
                    variant="secondary"
                    size="xs"
                    className="w-full"
                    onClick={() => {
                      onCopyResume(latestWithResume.resume_command!);
                      setCopiedCmd(true);
                      window.setTimeout(() => setCopiedCmd(false), 1600);
                    }}
                  >
                    {copiedCmd ? <Check className="size-3 text-green" /> : <Copy className="size-3" />}
                    {copiedCmd ? "Copied to clipboard" : "Copy Resume Command"}
                  </Button>
                </div>
              </div>
            )}

            {/* Hidden Checkpoints & Rollback */}
            <div className="space-y-1.5">
              <div className="text-[10.5px] font-semibold uppercase tracking-wider text-ink-3">
                Worktree Checkpoints ({checkpointRuns.length})
              </div>
              {checkpointRuns.length === 0 ? (
                <p className="text-ink-3">No worktree checkpoints recorded yet.</p>
              ) : (
                <div className="space-y-1.5">
                  {checkpointRuns.map((cr) => (
                    <div
                      key={cr.id}
                      className="ade-card flex items-center justify-between gap-2 px-3 py-2"
                    >
                      <div className="min-w-0">
                        <div className="flex items-center gap-1.5 text-[12px] font-medium text-ink">
                          <HarnessIcon id={cr.harness_instance_id} className="size-3.5" />
                          <span className="truncate">{harnessDisplayName(cr.harness_instance_id)}</span>
                        </div>
                        <div className="truncate font-mono text-[10.5px] text-ink-3">
                          {cr.last_checkpoint_ref}
                        </div>
                      </div>
                      <Button
                        variant="secondary"
                        size="xs"
                        onClick={() => void onRollback(cr.id, cr.last_checkpoint_ref!)}
                      >
                        <RotateCcw className="size-3" />
                        Rollback
                      </Button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        )}

        {activeTab === "files" && matter && (
          <div key="insp-files" className="ade-tab-enter">
            <DeliverablesPanel
              matter={matter}
              runs={runs}
              onPrepareMerge={onPrepareMerge}
              onRequestDesignConfirm={onRequestDesignConfirm}
              onCompleteMatter={onCompleteMatter}
            />
          </div>
        )}

        {activeTab === "memory" && matter && (
          <div key="insp-memory" className="ade-tab-enter">
            <ContextPackPanel pack={matter.context_pack} onUpdatePack={onUpdatePack} />
          </div>
        )}

        {activeTab === "logs" && (
          <div key="insp-logs" className="ade-tab-enter space-y-3">
            {/* Run picker + Events/Transcript toggle */}
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-1">
                {runs.map((r, idx) => {
                  const active = selectedRun?.id === r.id;
                  return (
                    <button
                      key={r.id}
                      type="button"
                      onClick={() => onSelectRun(r.id)}
                      className={`inline-flex h-6 items-center gap-1 rounded-full px-2 text-[11px] font-medium transition-colors ${
                        active
                          ? "bg-hover text-ink shadow-hairline"
                          : "text-ink-3 hover:bg-hover/60 hover:text-ink"
                      }`}
                    >
                      <HarnessIcon id={r.harness_instance_id} className="size-3" />
                      <span>#{idx + 1}</span>
                    </button>
                  );
                })}
              </div>

              <SlidingTabs
                ariaLabel="Raw log format"
                variant="segmented"
                value={logMode}
                onChange={setLogMode}
                items={[
                  { id: "events", label: "Events" },
                  { id: "transcript", label: "NDJSON" },
                ]}
              />
            </div>

            {logMode === "events" ? (
              runEvents.length === 0 ? (
                <p className="py-6 text-center text-[12px] text-ink-3">No raw events recorded.</p>
              ) : (
                <ol className="space-y-1.5">
                  {runEvents.map((ev) => (
                    <li
                      key={ev.id}
                      className="rounded-control bg-surface px-2.5 py-2 text-[11.5px] shadow-hairline"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <ValuePill
                          tone={
                            ev.kind.includes("error") || ev.kind.includes("fail")
                              ? "red"
                              : ev.kind.includes("succeed") || ev.kind.includes("complete")
                                ? "green"
                                : ev.kind.includes("decision")
                                  ? "accent"
                                  : "neutral"
                          }
                        >
                          {ev.kind}
                        </ValuePill>
                        <span className="font-mono text-[10px] tabular-nums text-ink-3">
                          {formatClock(ev.occurred_at)}
                        </span>
                      </div>
                      <p className="mt-1 whitespace-pre-wrap break-words font-mono text-[11px] text-ink-2">
                        {ev.summary}
                      </p>
                    </li>
                  ))}
                </ol>
              )
            ) : (
              <div className="space-y-2">
                <div className="flex items-center justify-between text-[11px] text-ink-3">
                  <span>Cold NDJSON transcript</span>
                  {selectedRun && (
                    <button
                      type="button"
                      onClick={() => onReloadTranscript(selectedRun.id)}
                      className="inline-flex items-center gap-1 text-ink-2 hover:text-ink"
                    >
                      <History className="size-3" />
                      Reload
                    </button>
                  )}
                </div>
                <pre className="max-h-[520px] overflow-auto rounded-control bg-surface p-2.5 font-mono text-[11px] leading-relaxed text-ink shadow-hairline">
                  {transcript.trim() || "(no cold transcript lines recorded yet)"}
                </pre>
              </div>
            )}
          </div>
        )}
      </div>
    </aside>
  );
}
