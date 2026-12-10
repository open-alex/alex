import { useState } from "react";
import { ArrowUpRight, Check, GitMerge, ShieldAlert, Sparkles, Wallet } from "lucide-react";
import type { GateDTO, GateOptionDTO } from "../../api/client";
import { formatRelativeTime } from "../../lib/format";
import { Button } from "../beautifui/Button";
import GlideMenu from "../beautifui/GlideMenu";
import { ValuePill } from "../beautifui/ValuePill";

interface GateCardProps {
  gate: GateDTO;
  matterTitle?: string;
  onOpenMatter?: (matterId: string) => void;
  onResolve: (gateId: string, chosenOption: string, note: string) => Promise<void>;
}

const GATE_KIND_LABEL: Record<string, string> = {
  code_merge: "Code Merge",
  design_confirm: "Design Review",
  budget_cap: "Budget Cap",
  mitigation_approval: "Mitigation",
  high_risk_tool: "High-Risk Tool",
  human_question: "Agent Question",
  outbound_send: "Outbound Send",
  secret_grant: "Secret Access",
  external_inquiry: "External Inquiry",
};

function gateIcon(kind: string) {
  switch (kind) {
    case "code_merge":
      return <GitMerge className="size-4 text-accent" />;
    case "design_confirm":
      return <Sparkles className="size-4 text-accent" />;
    case "budget_cap":
      return <Wallet className="size-4 text-orange" />;
    default:
      return <ShieldAlert className="size-4 text-orange" />;
  }
}

function parseEvidenceBadges(refs?: string[]): Array<{ label: string; value: string }> {
  if (!refs || refs.length === 0) return [];
  const badges: Array<{ label: string; value: string }> = [];
  for (const r of refs) {
    if (r.startsWith("head_sha:")) {
      const sha = r.slice("head_sha:".length);
      if (sha) badges.push({ label: "HEAD", value: sha.slice(0, 10) });
    } else if (r.startsWith("merge_lease:")) {
      const rest = r.slice("merge_lease:".length);
      const parts = rest.split("|");
      if (parts[1]) badges.push({ label: "Target", value: parts[1] });
    } else if (r.startsWith("node_id:")) {
      badges.push({ label: "Node", value: r.slice("node_id:".length) });
    }
  }
  return badges;
}

export function GateCard({ gate, matterTitle, onOpenMatter, onResolve }: GateCardProps) {
  const options: GateOptionDTO[] =
    gate.options && gate.options.length > 0
      ? gate.options
      : [
          { id: "approve", label: "Approve", style: "primary" },
          { id: "reject", label: "Reject", style: "danger" },
        ];

  const [selectedId, setSelectedId] = useState<string>(options[0].id);
  const [note, setNote] = useState("");
  const [submitting, setSubmitting] = useState(false);

  const selectedOpt = options.find((o) => o.id === selectedId) ?? options[0];
  const evidence = parseEvidenceBadges(gate.evidence_refs);

  const handleSubmit = async () => {
    if (!selectedOpt || submitting) return;
    setSubmitting(true);
    try {
      await onResolve(gate.id, selectedOpt.id, note.trim());
    } finally {
      // Never optimistically hide on failure; parent reloads gates on success.
      setSubmitting(false);
    }
  };

  return (
    <div className="ade-card ade-view-enter relative overflow-hidden">
      <div
        aria-hidden
        className={`h-[2px] w-full ${
          gate.priority === "urgent"
            ? "bg-gradient-to-r from-red/80 via-orange/80 to-transparent"
            : "bg-gradient-to-r from-accent/70 via-accent/30 to-transparent"
        }`}
      />
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-3">
        <div className="flex min-w-0 items-center gap-2">
          {gateIcon(gate.kind)}
          <span className="text-[12px] font-medium text-ink-2">
            {GATE_KIND_LABEL[gate.kind] ?? gate.kind}
          </span>
          {gate.priority === "urgent" && <ValuePill tone="red">Urgent</ValuePill>}
          <span className="text-[11.5px] text-ink-3">· {formatRelativeTime(gate.created_at)}</span>
        </div>
        {gate.matter_id && onOpenMatter && (
          <button
            type="button"
            onClick={() => onOpenMatter(gate.matter_id!)}
            className="inline-flex items-center gap-1 rounded-control px-2 py-1 text-[12px] font-medium text-ink-2 transition-colors hover:bg-hover hover:text-ink"
          >
            <span className="max-w-44 truncate">{matterTitle || "Open workbench"}</span>
            <ArrowUpRight className="size-3.5 shrink-0" />
          </button>
        )}
      </div>

      {/* Body */}
      <div className="space-y-3 p-4">
        <div>
          <h3 className="text-[14px] font-semibold leading-snug text-ink">{gate.title}</h3>
          {gate.summary && (
            <p className="mt-1 whitespace-pre-wrap text-[13px] leading-relaxed text-ink-2">
              {gate.summary}
            </p>
          )}
        </div>

        {evidence.length > 0 && (
          <div className="flex flex-wrap items-center gap-1.5">
            {evidence.map((e) => (
              <span
                key={`${e.label}-${e.value}`}
                className="inline-flex items-center gap-1 rounded-control bg-inset px-2 py-0.5 font-mono text-[11.5px] text-ink-2 shadow-hairline"
              >
                <span className="text-ink-3">{e.label}</span>
                <span className="text-ink">{e.value}</span>
              </span>
            ))}
          </div>
        )}

        {/* Option picker with Beautiful UI GlideMenu — lets user pick ANY option + add note */}
        <GlideMenu
          className="flex flex-col gap-1"
          highlightClassName="inset-x-0 rounded-[8px] bg-hover"
        >
          {options.map((opt) => {
            const active = opt.id === selectedId;
            return (
              <button
                key={opt.id}
                type="button"
                data-menu-row
                disabled={submitting}
                onClick={() => setSelectedId(opt.id)}
                className={`relative z-10 flex w-full items-center gap-2.5 rounded-[8px] px-2.5 py-2 text-left text-[13px] transition-colors ${
                  active ? "bg-inset font-medium text-ink shadow-hairline" : "text-ink-2"
                }`}
              >
                <span
                  className={`flex size-4 shrink-0 items-center justify-center rounded-full border transition-colors ${
                    active
                      ? opt.style === "danger"
                        ? "border-red bg-red text-white"
                        : "border-accent bg-accent text-white"
                      : "border-line-strong bg-surface"
                  }`}
                >
                  {active && <Check className="ade-check-pop size-2.5 stroke-[3]" />}
                </span>
                <span className="flex-1">{opt.label}</span>
                {opt.style === "primary" && <ValuePill tone="accent">Recommended</ValuePill>}
                {opt.style === "danger" && <ValuePill tone="red">Destructive</ValuePill>}
              </button>
            );
          })}
        </GlideMenu>

        {/* Optional decision note (independent of chosen option!) */}
        <input
          type="text"
          value={note}
          disabled={submitting}
          onChange={(e) => setNote(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey) {
              e.preventDefault();
              void handleSubmit();
            }
          }}
          placeholder="Optional note or feedback for the agent…"
          className="ade-input"
        />
      </div>

      {/* Footer */}
      <div className="flex flex-col gap-2.5 border-t border-line bg-inset/40 px-4 py-2.5 sm:flex-row sm:items-center sm:justify-between">
        <span className="truncate text-[12px] text-ink-3">
          Selected: <strong className="font-medium text-ink">{selectedOpt.label}</strong>
        </span>
        <Button
          variant={selectedOpt.style === "danger" ? "secondary" : "accent"}
          size="sm"
          disabled={submitting}
          onClick={() => void handleSubmit()}
          className={`w-full shrink-0 whitespace-nowrap sm:w-auto ${
            selectedOpt.style === "danger" ? "text-red" : ""
          }`}
        >
          {submitting ? "Applying…" : selectedOpt.label}
        </Button>
      </div>
    </div>
  );
}
