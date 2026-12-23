import { t } from "@lingui/core/macro";
import { AlertTriangle, Check, ChevronDown, ChevronRight, Copy, X } from "lucide-react";
import { useState } from "react";
import type { ToolRunSummary } from "@/api/client";

function formatDuration(ms?: number): string {
  if (!ms || ms <= 0) return "";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  return `${(ms / 1000).toFixed(1)}s`;
}

function isCallFailed(status: string): boolean {
  const s = status.toLowerCase();
  return s === "fail" || s === "failed" || s === "error";
}

function buildSummaryText(run: ToolRunSummary): string {
  if (run.summary) return run.summary;
  const calls = run.calls ?? [];
  const total = run.tool_count ?? calls.length;
  const failed = run.failed_count ?? calls.filter((c) => isCallFailed(c.status)).length;
  const parts = [t`已执行 ${total} 次工具`];
  if (failed > 0) parts.push(t`${failed} 次失败`);
  return parts.join(" · ");
}

export function ToolRunSummaryBar({ run }: { run: ToolRunSummary }) {
  const [expanded, setExpanded] = useState(false);
  const [openOutputs, setOpenOutputs] = useState<Record<string, boolean>>({});
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  const calls = run.calls ?? [];
  const failedCount = run.failed_count ?? calls.filter((c) => isCallFailed(c.status)).length;
  const hasFail = failedCount > 0 || run.status === "failed" || run.status === "error";
  const summaryText = buildSummaryText(run);
  const totalDur = formatDuration(run.duration_ms);

  const copyText = (key: string, text: string) => {
    void navigator.clipboard?.writeText(text).then(() => {
      setCopiedKey(key);
      window.setTimeout(() => setCopiedKey((prev) => (prev === key ? null : prev)), 1500);
    });
  };

  return (
    <div
      data-tool-run-summary
      className={`min-w-0 overflow-hidden rounded-[9px] border bg-[var(--card)] ${
        hasFail ? "border-[var(--attention)]/35" : "border-[var(--border)]"
      }`}
    >
      <button
        type="button"
        aria-expanded={expanded}
        onClick={() => setExpanded((v) => !v)}
        className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-[12px] text-[var(--ink-2)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink)]"
      >
        <span className="flex min-w-0 flex-1 items-center gap-2">
          <span
            className={`inline-flex size-4 shrink-0 items-center justify-center rounded-full ${
              hasFail
                ? "bg-[var(--danger-soft)] text-[var(--danger-fg)]"
                : "bg-[var(--success-soft)] text-[var(--success-fg)]"
            }`}
          >
            {hasFail ? (
              <AlertTriangle className="size-3" strokeWidth={1.75} />
            ) : (
              <Check className="size-3" strokeWidth={1.75} />
            )}
          </span>
          <span className="min-w-0 break-words leading-snug sm:truncate">{summaryText}</span>
        </span>
        <span className="flex shrink-0 items-center gap-1.5 font-mono text-[11px] tabular-nums text-[var(--ink-3)]">
          {totalDur && <span>{totalDur}</span>}
          {expanded ? (
            <ChevronDown className="size-3.5" strokeWidth={1.75} />
          ) : (
            <ChevronRight className="size-3.5" strokeWidth={1.75} />
          )}
        </span>
      </button>

      {expanded && (
        <div className="border-t border-[var(--hairline)] bg-[var(--surface)]">
          {calls.length === 0 ? (
            <div className="px-3 py-2 text-[11.5px] text-[var(--ink-3)]">{t`暂无工具调用明细。`}</div>
          ) : (
            calls.map((c, idx) => {
              const key = c.id ?? `${run.id ?? "run"}-${idx}`;
              const failed = isCallFailed(c.status);
              const rawText = c.output || c.error || "";
              const outOpen = !!openOutputs[key];
              const dur = formatDuration(c.duration_ms);
              const target = c.target || c.path || "";

              return (
                <div key={key} className="border-b border-[var(--hairline)] last:border-b-0">
                  <button
                    type="button"
                    disabled={!rawText}
                    onClick={() =>
                      setOpenOutputs((prev) => ({ ...prev, [key]: !prev[key] }))
                    }
                    className={`flex w-full items-center gap-2 px-3 py-2 text-left text-[12px] transition-colors ${
                      rawText ? "hover:bg-[var(--fill)]" : "cursor-default"
                    }`}
                  >
                    <span
                      className={`inline-flex size-4 shrink-0 items-center justify-center rounded-full ${
                        failed
                          ? "bg-[var(--danger-soft)] text-[var(--danger-fg)]"
                          : "bg-[var(--success-soft)] text-[var(--success-fg)]"
                      }`}
                    >
                      {failed ? (
                        <X className="size-3" strokeWidth={1.75} />
                      ) : (
                        <Check className="size-3" strokeWidth={1.75} />
                      )}
                    </span>
                    <span className="shrink-0 font-mono text-[11.5px] font-medium text-[var(--ink)]">
                      {c.name}
                    </span>
                    {target && (
                      <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-[var(--ink-3)]">
                        {target}
                      </span>
                    )}
                    {dur && (
                      <span className="shrink-0 font-mono text-[11px] tabular-nums text-[var(--ink-3)]">
                        {dur}
                      </span>
                    )}
                    {rawText &&
                      (outOpen ? (
                        <ChevronDown className="size-3 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                      ) : (
                        <ChevronRight className="size-3 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                      ))}
                  </button>

                  {rawText && outOpen && (
                    <div className="mx-3 mb-2.5 overflow-hidden rounded-[7px] border border-[var(--border)] bg-[var(--sunken)] sm:ml-9">
                      <div className="flex items-center justify-between border-b border-[var(--hairline)] px-2.5 py-1 font-mono text-[10.5px] text-[var(--ink-3)]">
                        <span>raw output · {failed ? "error" : "ok"}</span>
                        <button
                          type="button"
                          onClick={() => copyText(key, rawText)}
                          className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[10.5px] text-[var(--ink-2)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
                        >
                          <Copy className="size-3" strokeWidth={1.75} />
                          <span>{copiedKey === key ? t`已复制` : t`复制`}</span>
                        </button>
                      </div>
                      <pre className="m-0 max-h-[190px] overflow-auto px-2.5 py-2 font-mono text-[11px] leading-relaxed text-[var(--ink)]">
                        {rawText}
                      </pre>
                    </div>
                  )}
                </div>
              );
            })
          )}
        </div>
      )}
    </div>
  );
}
