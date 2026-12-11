import { useState } from "react";
import { ArrowUpRight, Check, GitMerge, ShieldAlert, Sparkles, Wallet } from "lucide-react";
import type { GateDTO, GateOptionDTO } from "../../api/client";
import { formatRelativeTime } from "../../lib/format";
import { isImeComposing } from "../../lib/keyboard";
import { ApprovalCard, type ApprovalDetail, type ApprovalRisk } from "../affect/ApprovalCard";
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
  code_merge: "代码合并",
  design_confirm: "方案确认",
  budget_cap: "预算上限",
  mitigation_approval: "止损审批",
  high_risk_tool: "高危操作",
  human_question: "需你决策",
  outbound_send: "对外发送",
  secret_grant: "密钥授权",
  external_inquiry: "外部问询",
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

function gateRisk(gate: GateDTO): ApprovalRisk {
  if (gate.priority === "urgent" || gate.kind === "high_risk_tool" || gate.kind === "secret_grant") {
    return "high";
  }
  if (gate.kind === "code_merge" || gate.kind === "outbound_send" || gate.kind === "budget_cap") {
    return "medium";
  }
  return "low";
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
      if (parts[1]) badges.push({ label: "目标分支", value: parts[1] });
    } else if (r.startsWith("node_id:")) {
      badges.push({ label: "执行节点", value: r.slice("node_id:".length) });
    }
  }
  return badges;
}

function isBinaryApproveDeny(options: GateOptionDTO[]): { approve: GateOptionDTO; deny: GateOptionDTO } | null {
  if (options.length !== 2) return null;
  const approve = options.find((o) => o.style === "primary" || /approve|allow|confirm|merge|yes|ok/i.test(o.id)) ?? options[0];
  const deny = options.find((o) => o.id !== approve.id);
  if (!approve || !deny) return null;
  return { approve, deny };
}

export function GateCard({ gate, matterTitle, onOpenMatter, onResolve }: GateCardProps) {
  const options: GateOptionDTO[] =
    gate.options && gate.options.length > 0
      ? gate.options
      : [
          { id: "approve", label: "批准", style: "primary" },
          { id: "reject", label: "拒绝", style: "danger" },
        ];

  const [selectedId, setSelectedId] = useState<string>(options[0].id);
  const [note, setNote] = useState("");
  const [submitting, setSubmitting] = useState(false);

  const evidence = parseEvidenceBadges(gate.evidence_refs);
  const binary = isBinaryApproveDeny(options);

  // Use affectUI Pro ApprovalCard for crisp binary approve/deny gates (code_merge, budget_cap, etc.).
  if (binary) {
    const details: ApprovalDetail[] = evidence.map((e) => ({
      label: e.label,
      value: <span className="font-mono text-[12px]">{e.value}</span>,
    }));
    if (gate.matter_id && onOpenMatter) {
      details.push({
        label: "关联事项",
        value: (
          <button
            type="button"
            onClick={() => onOpenMatter(gate.matter_id!)}
            className="inline-flex items-center gap-1 text-[12px] font-medium text-accent hover:underline"
          >
            <span>{matterTitle || "打开工作台"}</span>
            <ArrowUpRight className="size-3" />
          </button>
        ),
      });
    }

    const kindLabel = GATE_KIND_LABEL[gate.kind] ?? gate.kind;

    return (
      <div className="ade-view-enter w-full">
        <ApprovalCard
          title={gate.title}
          description={gate.summary || `${kindLabel} · ${formatRelativeTime(gate.created_at)}`}
          risk={gateRisk(gate)}
          icon={gateIcon(gate.kind)}
          details={details.length > 0 ? details : undefined}
          allowAlways={false}
          approveLabel={binary.approve.label}
          denyLabel={binary.deny.label}
          shortcuts={true}
          actions="card"
          onApprove={async () => {
            await onResolve(gate.id, binary.approve.id, note.trim());
          }}
          onDeny={() => {
            void onResolve(gate.id, binary.deny.id, note.trim());
          }}
          preview={
            <input
              type="text"
              value={note}
              onChange={(e) => setNote(e.target.value)}
              placeholder="可选：补充给 Agent 的备注或指令…"
              className="ade-input text-[12.5px]"
            />
          }
          className="w-full"
        />
      </div>
    );
  }

  const selectedOpt = options.find((o) => o.id === selectedId) ?? options[0];

  const handleSubmit = async () => {
    if (!selectedOpt || submitting) return;
    setSubmitting(true);
    try {
      await onResolve(gate.id, selectedOpt.id, note.trim());
    } finally {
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
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-3">
        <div className="flex min-w-0 items-center gap-2">
          {gateIcon(gate.kind)}
          <span className="text-[12px] font-medium text-ink-2">
            {GATE_KIND_LABEL[gate.kind] ?? gate.kind}
          </span>
          {gate.priority === "urgent" && <ValuePill tone="red">紧急</ValuePill>}
          <span className="text-[11.5px] text-ink-3">· {formatRelativeTime(gate.created_at)}</span>
        </div>
        {gate.matter_id && onOpenMatter && (
          <button
            type="button"
            onClick={() => onOpenMatter(gate.matter_id!)}
            className="inline-flex items-center gap-1 rounded-control px-2 py-1 text-[12px] font-medium text-ink-2 transition-colors hover:bg-hover hover:text-ink"
          >
            <span className="max-w-44 truncate">{matterTitle || "打开工作台"}</span>
            <ArrowUpRight className="size-3.5 shrink-0" />
          </button>
        )}
      </div>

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
                {opt.style === "primary" && <ValuePill tone="accent">推荐</ValuePill>}
                {opt.style === "danger" && <ValuePill tone="red">高危</ValuePill>}
              </button>
            );
          })}
        </GlideMenu>

        <input
          type="text"
          value={note}
          disabled={submitting}
          onChange={(e) => setNote(e.target.value)}
          onKeyDown={(e) => {
            if (isImeComposing(e)) return;
            if (e.key === "Enter" && !e.shiftKey) {
              e.preventDefault();
              void handleSubmit();
            }
          }}
          placeholder="可选：补充给 Agent 的备注或指令…"
          className="ade-input"
        />
      </div>

      <div className="flex flex-col gap-2.5 border-t border-line bg-inset/40 px-4 py-2.5 sm:flex-row sm:items-center sm:justify-between">
        <span className="truncate text-[12px] text-ink-3">
          已选：<strong className="font-medium text-ink">{selectedOpt.label}</strong>
        </span>
        <Button
          variant="primary"
          size="sm"
          disabled={submitting}
          className={selectedOpt.style === "danger" ? "!bg-red !text-white" : undefined}
          onClick={() => void handleSubmit()}
        >
          {submitting ? "提交中…" : "确认决定"}
        </Button>
      </div>
    </div>
  );
}
