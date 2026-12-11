import { useEffect, useState } from "react";
import { Check, Pencil, Plus, X } from "lucide-react";
import type { ContextPackDTO, UpdateContextPackRequest } from "../../api/client";
import { isImeComposing } from "../../lib/keyboard";
import { mapContextPackToChunks } from "../../lib/ui-mappers";
import { Button } from "../beautifui/Button";
import ContextCards from "../beautifui/ContextCards";
import { ValuePill } from "../beautifui/ValuePill";

interface ContextPackPanelProps {
  pack?: ContextPackDTO;
  onUpdatePack: (patch: UpdateContextPackRequest) => Promise<void>;
}

export function ContextPackPanel({ pack, onUpdatePack }: ContextPackPanelProps) {
  const [editing, setEditing] = useState(false);
  const [intent, setIntent] = useState(pack?.intent ?? "");
  const [acList, setAcList] = useState<string[]>(pack?.acceptance_criteria ?? []);
  const [ngList, setNgList] = useState<string[]>(pack?.non_goals ?? []);
  const [newAc, setNewAc] = useState("");
  const [newNg, setNewNg] = useState("");
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setIntent(pack?.intent ?? "");
    setAcList(pack?.acceptance_criteria ?? []);
    setNgList(pack?.non_goals ?? []);
  }, [pack?.version, pack?.intent, pack?.acceptance_criteria, pack?.non_goals]);

  const chunks = mapContextPackToChunks(pack);

  const handleSave = async () => {
    setSaving(true);
    try {
      const finalAc = newAc.trim() ? [...acList, newAc.trim()] : acList;
      const finalNg = newNg.trim() ? [...ngList, newNg.trim()] : ngList;
      await onUpdatePack({
        intent: intent.trim(),
        acceptance_criteria: finalAc,
        non_goals: finalNg,
      });
      setNewAc("");
      setNewNg("");
      setEditing(false);
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-4">
      {/* Header */}
      <div className="flex items-center justify-between gap-2">
        <div>
          <div className="flex items-center gap-1.5">
            <h3 className="text-[13px] font-semibold text-ink">Shared Agent Memory</h3>
            <ValuePill tone="neutral">v{pack?.version ?? 1}</ValuePill>
          </div>
          <p className="text-[11.5px] text-ink-3">
            Injected deterministically into every Run and Harness handoff.
          </p>
        </div>
        {!editing ? (
          <Button variant="secondary" size="xs" onClick={() => setEditing(true)}>
            <Pencil className="size-3" />
            Edit
          </Button>
        ) : (
          <div className="flex items-center gap-1.5">
            <Button variant="ghost" size="xs" onClick={() => setEditing(false)}>
              Cancel
            </Button>
            <Button variant="primary" size="xs" disabled={saving} onClick={() => void handleSave()}>
              <Check className="size-3" />
              {saving ? "Saving…" : "Save"}
            </Button>
          </div>
        )}
      </div>

      {/* Editable Intent / Acceptance Criteria / Non-Goals */}
      {editing ? (
        <div className="ade-card space-y-4 p-4">
          <label className="block space-y-1">
            <span className="text-[11.5px] font-medium text-ink-2">Locked Goal (Intent)</span>
            <textarea
              rows={3}
              value={intent}
              onChange={(e) => setIntent(e.target.value)}
              placeholder="What outcome defines success for this Matter?"
              className="ade-input resize-none"
            />
          </label>

          {/* Acceptance Criteria */}
          <div className="space-y-1.5">
            <span className="text-[11.5px] font-medium text-ink-2">Acceptance Criteria</span>
            {acList.map((item, idx) => (
              <div key={idx} className="flex items-center gap-1.5 rounded-control bg-inset px-2.5 py-1.5 text-[12.5px] text-ink">
                <span className="flex-1">{item}</span>
                <button
                  type="button"
                  onClick={() => setAcList((cur) => cur.filter((_, i) => i !== idx))}
                  className="text-ink-3 hover:text-red"
                >
                  <X className="size-3.5" />
                </button>
              </div>
            ))}
            <div className="flex gap-1.5">
              <input
                type="text"
                value={newAc}
                onChange={(e) => setNewAc(e.target.value)}
                onKeyDown={(e) => {
                  if (isImeComposing(e)) return;
                  if (e.key === "Enter" && newAc.trim()) {
                    e.preventDefault();
                    setAcList((cur) => [...cur, newAc.trim()]);
                    setNewAc("");
                  }
                }}
                placeholder="Add verifiable acceptance criterion…"
                className="ade-input"
              />
              <Button
                variant="secondary"
                size="sm"
                type="button"
                onClick={() => {
                  if (!newAc.trim()) return;
                  setAcList((cur) => [...cur, newAc.trim()]);
                  setNewAc("");
                }}
              >
                <Plus className="size-3.5" />
              </Button>
            </div>
          </div>

          {/* Non-Goals */}
          <div className="space-y-1.5">
            <span className="text-[11.5px] font-medium text-ink-2">Non-Goals (Out of Scope)</span>
            {ngList.map((item, idx) => (
              <div key={idx} className="flex items-center gap-1.5 rounded-control bg-inset px-2.5 py-1.5 text-[12.5px] text-ink">
                <span className="flex-1">{item}</span>
                <button
                  type="button"
                  onClick={() => setNgList((cur) => cur.filter((_, i) => i !== idx))}
                  className="text-ink-3 hover:text-red"
                >
                  <X className="size-3.5" />
                </button>
              </div>
            ))}
            <div className="flex gap-1.5">
              <input
                type="text"
                value={newNg}
                onChange={(e) => setNewNg(e.target.value)}
                onKeyDown={(e) => {
                  if (isImeComposing(e)) return;
                  if (e.key === "Enter" && newNg.trim()) {
                    e.preventDefault();
                    setNgList((cur) => [...cur, newNg.trim()]);
                    setNewNg("");
                  }
                }}
                placeholder="Add explicit non-goal…"
                className="ade-input"
              />
              <Button
                variant="secondary"
                size="sm"
                type="button"
                onClick={() => {
                  if (!newNg.trim()) return;
                  setNgList((cur) => [...cur, newNg.trim()]);
                  setNewNg("");
                }}
              >
                <Plus className="size-3.5" />
              </Button>
            </div>
          </div>
        </div>
      ) : (
        <div className="space-y-3">
          {/* Acceptance Criteria & Non-Goals summary */}
          {((pack?.acceptance_criteria?.length ?? 0) > 0 || (pack?.non_goals?.length ?? 0) > 0) && (
            <div className="ade-card space-y-3 p-3.5 text-[12.5px]">
              {(pack?.acceptance_criteria?.length ?? 0) > 0 && (
                <div>
                  <p className="mb-1 text-[11px] font-medium uppercase tracking-wide text-ink-3">
                    Acceptance Criteria
                  </p>
                  <ul className="space-y-1 text-ink">
                    {pack!.acceptance_criteria!.map((ac, i) => (
                      <li key={i} className="flex items-start gap-2">
                        <span className="mt-1.5 size-1.5 shrink-0 rounded-full bg-green" />
                        <span>{ac}</span>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              {(pack?.non_goals?.length ?? 0) > 0 && (
                <div>
                  <p className="mb-1 text-[11px] font-medium uppercase tracking-wide text-ink-3">
                    Non-Goals
                  </p>
                  <ul className="space-y-1 text-ink-2">
                    {pack!.non_goals!.map((ng, i) => (
                      <li key={i} className="flex items-start gap-2">
                        <span className="mt-1.5 size-1.5 shrink-0 rounded-full bg-ink-3" />
                        <span>{ng}</span>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
            </div>
          )}

          {/* Beautiful UI ContextCards for Intent, Pinned Directives, Pitfalls */}
          {chunks.length > 0 ? (
            <ContextCards
              chunks={chunks}
              labels={{
                header: "Locked context",
                count: String(chunks.length),
              }}
            />
          ) : (
            <div className="ade-card p-4 text-[12.5px] text-ink-3">
              No intent, directives, or pitfalls pinned yet. Use the steering bar below or click Edit.
            </div>
          )}
        </div>
      )}
    </div>
  );
}
