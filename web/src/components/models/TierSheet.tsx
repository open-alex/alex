import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowDown, ArrowUp, ChevronDown, ChevronUp, Plus, Search, Trash2, X } from "lucide-react";
import { useEffect, useState } from "react";
import { api, type ModelCandidate, type ModelTier, type NodeInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Checkbox } from "@/components/affect/checkbox-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { Select } from "@/components/affect/select-clean";
import { Switch } from "@/components/affect/switch-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { useAvailability } from "./availability";
import {
  effortLabel, inScope, supportText,
  effortsForSelection,
  harnessDisplayName,
  listedAs,
  namesOn,
  resolveCatalog,
} from "./modelUtils";
import { plainName } from "@/lib/modelNames";

interface Props {
  tier: ModelTier | null;
  onClose: () => void;
  nodes: NodeInfo[];
  onSaved?: () => void;
}

export function TierSheet({ tier, onClose, nodes: devices, onSaved }: Props) {
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [isDefault, setIsDefault] = useState(false);
  const [candidates, setCandidates] = useState<ModelCandidate[]>([]);
  const [expandedIdx, setExpandedIdx] = useState<number>(0);
  const [modelSearch, setModelSearch] = useState<Record<number, string>>({});
  const [errMsg, setErrMsg] = useState<string | null>(null);

  useEffect(() => {
    if (!tier) return;
    setName(tier.name);
    setDescription(tier.description);
    setIsDefault(tier.is_default);
    setCandidates(tier.candidates.map((c) => ({ ...c, allowed_node_ids: c.allowed_node_ids ? [...c.allowed_node_ids] : undefined })));
    setExpandedIdx(0);
    setModelSearch({});
    setErrMsg(null);
  }, [tier]);

  useEffect(() => {
    if (!tier) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [tier, onClose]);

  const { harnesses, nodes, blocked } = useAvailability(devices);

  const saveMut = useMutation({
    mutationFn: () =>
      api.updateTier(tier!.id, {
        id: tier!.id,
        name: name.trim() || tier!.name,
        description: description.trim(),
        is_default: isDefault,
        candidates,
      }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["tiers"] });
      void qc.invalidateQueries({ queryKey: ["status"] });
      onSaved?.();
      onClose();
    },
    onError: (e: Error) => setErrMsg(e.message),
  });

  if (!tier) return null;

  const updateCand = (idx: number, patch: Partial<ModelCandidate>) => {
    const reset = "model" in patch || "harness" in patch ? { follow: undefined, listed: undefined, inherited_node_ids: undefined } : {};
    setCandidates((prev) => prev.map((c, i) => (i === idx ? { ...c, ...reset, ...patch } : c)));
  };

  const moveCand = (idx: number, delta: -1 | 1) => {
    const nextIdx = idx + delta;
    if (nextIdx < 0 || nextIdx >= candidates.length) return;
    setCandidates((prev) => {
      const copy = [...prev];
      const [item] = copy.splice(idx, 1);
      copy.splice(nextIdx, 0, item!);
      return copy;
    });
    setExpandedIdx(nextIdx);
  };

  const removeCand = (idx: number) => {
    if (candidates.length <= 1) return;
    setCandidates((prev) => prev.filter((_, i) => i !== idx));
    setExpandedIdx(0);
  };

  /** 同一个模型为各设备分开写的两项合成前一项，能用它的设备是两项加起来的。 */
  const join = (first: number, second: number) => {
    const [a, b] = [candidates[first]!.allowed_node_ids, candidates[second]!.allowed_node_ids];
    const on = a?.length && b?.length ? [...new Set([...a, ...b])] : undefined;
    setCandidates((prev) => prev.flatMap((c, i) => (i === second ? [] : [i === first ? { ...c, allowed_node_ids: on } : c])));
    setExpandedIdx(first);
  };

  const addBackup = () => {
    const primaryH = candidates[0]?.harness;
    const altH = harnesses.find((h) => h !== primaryH) ?? harnesses[0];
    if (!altH) return;
    const nextIdx = candidates.length;
    setCandidates((prev) => [...prev, { harness: altH, model: "", effort: "medium" }]);
    setExpandedIdx(nextIdx);
  };

  const toggleAllowedNode = (idx: number, nodeId: string, checked: boolean) => {
    const cand = candidates[idx];
    if (!cand) return;
    const curr = cand.allowed_node_ids ?? [];
    const next = checked
      ? Array.from(new Set([...curr, nodeId]))
      : curr.filter((x) => x !== nodeId);
    updateCand(idx, { allowed_node_ids: next.length > 0 ? next : undefined });
  };

  return (
    <div
      className="fixed inset-0 z-40 flex justify-end bg-black/30"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <aside
        className="alex-sheet-panel flex h-full w-full max-w-[500px] flex-col border-l border-[var(--border)] bg-[var(--card)] shadow-[var(--elev-popover)]"
        aria-label={t`编辑档位 ${tier.name}`}
      >
        <div className="flex shrink-0 items-center justify-between gap-3 border-b border-[var(--hairline)] px-5 py-3.5">
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <h2 className="m-0 truncate text-[14.5px] font-semibold">{t`编辑档位：${tier.name}`}</h2>
              <span className="rounded bg-[var(--fill)] px-1.5 py-0.5 font-mono text-[10.5px] text-[var(--ink-3)]">{tier.id}</span>
            </div>
            <div className="text-[11.5px] text-[var(--ink-3)]">{t`按顺序配置主选与降级备用候选链，主选限流或离线时自动切换。`}</div>
          </div>
          <IconButton
            label={t`关闭抽屉`}
            size="sm"
            onClick={onClose}
            icon={<X className="size-4" strokeWidth={1.75} />}
          />
        </div>

        <div className="flex flex-1 flex-col gap-4 overflow-y-auto px-5 py-4">
          <div className="flex flex-col gap-3">
            <div className="flex flex-col gap-1">
              <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`档位名称`}</label>
              <TextField
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t`例如：日常主力`}
              />
            </div>

            <div className="flex flex-col gap-1">
              <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`用途说明`}</label>
              <TextArea
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                minRows={2}
                maxRows={4}
                placeholder={t`说明适合哪类任务`}
              />
            </div>

            <div className="rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 py-2.5">
              <Switch
                placement="end"
                size="sm"
                label={t`设为默认档位`}
                description={t`新发起对话未指定档位时默认使用此配置。`}
                checked={isDefault}
                onChange={(e) => {
                  setIsDefault(e.target.checked);
                  if (e.target.checked && candidates[0]?.follow === "default") updateCand(0, { follow: undefined, inherited_node_ids: undefined });
                }}
              />
            </div>
          </div>

          <section className="flex flex-col gap-2.5">
            <div className="flex items-center justify-between">
              <span className="text-[12px] font-semibold text-[var(--ink-2)]">{t`候选链（主选 → 备用）`}</span>
              <Button
                variant="secondary"
                size="sm"
                icon={<Plus className="size-3.5" strokeWidth={1.75} />}
                disabled={!harnesses.length}
                onClick={addBackup}
              >{t`添加备用`}</Button>
            </div>

            {tier.id === "fast" && (
              <div className={`text-[11.5px] ${candidates.some((c) => c.harness === "cc") ? "text-[var(--ink-3)]" : "text-[var(--attention-fg)]"}`}>
                {t`起标题和整理知识只问这一档里的 Claude Code。别的执行器每问一次都要多带上万字的说明，不划算。`}
              </div>
            )}

            {candidates.map((cand, idx) => {
              const expanded = expandedIdx === idx;
              const cat = resolveCatalog(inScope(nodes, cand), "", cand.harness);
              const allModels = cat?.models ?? [];
              const q = (modelSearch[idx] ?? "").trim().toLowerCase();
              const filteredModels = q
                ? allModels.filter(
                    (m) => [m.id, m.label, ...(m.names ?? [])].some((name) => name.toLowerCase().includes(q)),
                  )
                : allModels;
              const efforts = effortsForSelection(cat, cand.model ?? "");
              const picked = cand.model ? listedAs(allModels, cand.model)?.id : undefined;
              const names = namesOn(nodes, cand);
              const twin = cand.model && !cand.follow ? candidates.findIndex((c) => !c.follow && c.harness === cand.harness && !!c.model && plainName(c.model) === plainName(cand.model!)) : -1;
              const autoNode = !cand.allowed_node_ids || cand.allowed_node_ids.length === 0;
              const displayModel = cand.follow === "default" ? t`跟随默认模型` : cand.follow === "executor" ? t`跟随执行器默认型号` : cand.model || (cat?.default_model ? t`跟随 CLI 默认 (${cat.default_model})` : t`跟随 CLI 默认`);

              return (
                <div
                  key={`${tier.id}-${idx}`}
                  className="rounded-xl border border-[var(--border)] bg-[var(--surface)]"
                  data-tier-candidate={idx}
                >
                  <div className="flex items-center justify-between gap-2 px-3 py-2.5">
                    <button
                      type="button"
                      onClick={() => setExpandedIdx(expanded ? -1 : idx)}
                      className="flex min-w-0 flex-1 items-center gap-2 text-left"
                    >
                      <Badge size="sm" tone={idx === 0 ? "info" : "neutral"}>
                        {idx === 0 ? t`主选 #1` : t`备用 #${idx + 1}`}
                      </Badge>
                      <ExecutorLogo executor={cand.harness} size="xs" variant="glyph" />
                      <span className="truncate text-[12px] text-[var(--ink)]">
                        {harnessDisplayName(cand.harness)} · <span className="font-mono" title={cand.model}>{picked ?? (cand.model || t`默认`)}</span> · {cand.effort || t`默认`}
                      </span>
                    </button>
                    <div className="flex shrink-0 items-center gap-0.5">
                      <IconButton
                        label={t`上移`}
                        size="sm"
                        disabled={idx === 0}
                        onClick={() => moveCand(idx, -1)}
                        icon={<ArrowUp className="size-3.5" strokeWidth={1.75} />}
                      />
                      <IconButton
                        label={t`下移`}
                        size="sm"
                        disabled={idx === candidates.length - 1}
                        onClick={() => moveCand(idx, 1)}
                        icon={<ArrowDown className="size-3.5" strokeWidth={1.75} />}
                      />
                      <IconButton
                        label={t`删除候选`}
                        size="sm"
                        disabled={candidates.length <= 1}
                        onClick={() => removeCand(idx)}
                        icon={<Trash2 className="size-3.5" strokeWidth={1.75} />}
                      />
                      <IconButton
                        label={expanded ? t`收起` : t`展开`}
                        size="sm"
                        onClick={() => setExpandedIdx(expanded ? -1 : idx)}
                        icon={expanded ? <ChevronUp className="size-3.5" strokeWidth={1.75} /> : <ChevronDown className="size-3.5" strokeWidth={1.75} />}
                      />
                    </div>
                  </div>

                  {twin >= 0 && twin < idx && (
                    <div className="flex items-center justify-between gap-2 px-3 pb-2 text-[12px] text-[var(--ink-3)]" data-same-model={twin}>
                      <span>{t`和 #${twin + 1} 是同一个模型，名字会自动对应，不用分开写。`}</span>
                      <Button variant="secondary" size="sm" onClick={() => join(twin, idx)}>{t`合成一项`}</Button>
                    </div>
                  )}
                  {blocked(cand) && <p role="alert" className="m-0 px-3 pb-2 text-[12px] text-[var(--attention-fg)]">{t`此候选已移除或默认模型不可用。请换一个候选，或到模型页恢复。`}</p>}
                  {expanded && (
                    <div className="flex flex-col gap-3 border-t border-[var(--hairline)] bg-[var(--card)] px-3.5 py-3">
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <div className="flex flex-col gap-1">
                          <label className="text-[11.5px] font-medium text-[var(--ink-3)]">{t`执行器 (Harness)`}</label>
                          <Select
                            size="sm"
                            value={cand.harness}
                            aria-label={t`候选 #${idx + 1} 执行器`}
                            options={harnesses.map((h) => ({
                              value: h,
                              label: harnessDisplayName(h),
                              description: h,
                            }))}
                            onChange={(val) => {
                              const nextCat = resolveCatalog(inScope(nodes, cand), "", val);
                              const nextEfforts = effortsForSelection(nextCat, "");
                              const keepEff = cand.effort && nextEfforts.includes(cand.effort) ? cand.effort : "";
                              updateCand(idx, { harness: val, model: "", effort: keepEff });
                            }}
                          />
                        </div>

                        <div className="flex flex-col gap-1">
                          <label className="text-[11.5px] font-medium text-[var(--ink-3)]">{t`推理强度 (Effort)`}</label>
                          <Select
                            size="sm"
                            value={cand.effort || "default"}
                            aria-label={t`候选 #${idx + 1} 推理强度`}
                            options={[
                              { value: "default", label: t`跟随默认`, description: cat?.default_effort ? t`CLI 默认: ${cat.default_effort}` : undefined },
                              ...efforts.map((eff) => ({ value: eff, label: effortLabel(eff) })),
                            ]}
                            onChange={(val) => updateCand(idx, { effort: val === "default" ? "" : val })}
                          />
                        </div>
                      </div>

                      <div className="flex flex-col gap-1.5">
                        <div className="flex items-center justify-between">
                          <label className="text-[11.5px] font-medium text-[var(--ink-3)]">{t`模型 (Model)`}</label>
                          <span className="truncate font-mono text-[11px] text-[var(--ink-2)]">{displayModel}</span>
                        </div>
                        <TextField
                          value={modelSearch[idx] ?? ""}
                          onChange={(e) => setModelSearch((prev) => ({ ...prev, [idx]: e.target.value }))}
                          placeholder={t`搜索探测到的模型或输入自定义模型 ID…`}
                          prefix={<Search className="size-3.5 text-[var(--ink-3)]" strokeWidth={1.75} />}
                          aria-label={t`搜索候选 #${idx + 1} 的模型`}
                        />
                        <div className="max-h-[168px] overflow-y-auto rounded-lg border border-[var(--border)] bg-[var(--surface)] p-1">
                          {!isDefault && tier.id !== "review" && <button type="button" className="block w-full px-2 py-2 text-left text-xs" onClick={() => updateCand(idx, { model: "", follow: "default" })}>{t`跟随默认模型`}</button>}
                          <button type="button" className="block w-full px-2 py-2 text-left text-xs" onClick={() => updateCand(idx, { model: "", follow: "executor" })}>{t`跟随执行器默认型号`}</button>
                          <button
                            type="button"
                            disabled={blocked({ ...cand, model: "" })}
                            onClick={() => updateCand(idx, { model: "" })}
                            className={`flex w-full items-center justify-between rounded-md px-2 py-1.5 text-left text-[12px] ${
                              !cand.model && !cand.follow ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]" : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                            }`}
                          >
                            <span>{t`跟随 CLI 默认${cat?.default_model ? ` (${cat.default_model})` : ""}`}</span>
                            {!cand.model && !cand.follow && <Badge size="sm" tone="info">{t`当前`}</Badge>}
                          </button>
                          {(modelSearch[idx] ?? "").trim() &&
                            !blocked({ ...cand, model: q }) && !allModels.some((m) => [m.id, ...(m.names ?? [])].includes((modelSearch[idx] ?? "").trim())) && (
                              <button
                                type="button"
                                onClick={() => {
                                  const custom = (modelSearch[idx] ?? "").trim();
                                  updateCand(idx, { model: custom });
                                  setModelSearch((prev) => ({ ...prev, [idx]: "" }));
                                }}
                                className="flex w-full items-center justify-between rounded-md px-2 py-1.5 text-left font-mono text-[12px] text-[var(--working-fg)] hover:bg-[var(--working-soft)]"
                              >
                                <span>{t`使用自定义 ID: ${(modelSearch[idx] ?? "").trim()}`}</span>
                              </button>
                            )}
                          {filteredModels.slice(0, 60).map((m) => (
                            <button
                              key={m.id}
                              type="button"
                              onClick={() => {
                                const nextEfforts = effortsForSelection(cat, m.id);
                                const keepEff = cand.effort && nextEfforts.includes(cand.effort) ? cand.effort : "";
                                updateCand(idx, { model: m.id, listed: true, effort: keepEff });
                              }}
                              className={`flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-[12px] ${
                                picked === m.id ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]" : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                              }`}
                            >
                              <span className="truncate font-mono text-[11.5px]">{m.id}</span>
                              <span className="shrink-0 text-[10.5px] text-[var(--ink-3)]">{supportText(nodes, { ...cand, model: m.id, effort: "" })}</span>
                            </button>
                          ))}
                        </div>
                        {names.length > 0 && (
                          <div className="text-[11.5px] text-[var(--ink-3)]" data-model-names>
                            <div>{t`各设备上的叫法不同，派过去时自动换成那台的名字：`}</div>
                            {names.map((n) => <div key={n.node} className="flex justify-between gap-3 pt-0.5"><span className="shrink-0">{n.node}</span><span className="truncate font-mono text-[var(--ink-2)]" title={n.name}>{n.name}</span></div>)}
                          </div>
                        )}
                      </div>

                      <div className="flex flex-col gap-2 rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 py-2.5">
                        <Switch
                          placement="end"
                          size="sm"
                          label={t`自动选择设备`}
                          description={t`关闭后可限定此候选仅在勾选的设备上执行。`}
                          checked={autoNode}
                          onChange={(e) => {
                            if (e.target.checked) {
                              updateCand(idx, { allowed_node_ids: undefined });
                            } else {
                              const firstId = nodes[0]?.ID;
                              updateCand(idx, { allowed_node_ids: firstId ? [firstId] : [] });
                            }
                          }}
                        />
                        {!autoNode && (
                          <div className="flex flex-col gap-1.5 pt-1">
                            {nodes.map((n) => (
                              <Checkbox
                                key={n.ID}
                                variant="card"
                                label={n.Name}
                                description={n.Status === "online" ? t`在线` : t`离线`}
                                checked={(cand.allowed_node_ids ?? []).includes(n.ID) || (cand.allowed_node_ids ?? []).includes(n.Name)}
                                onChange={(e) => toggleAllowedNode(idx, n.ID, e.target.checked)}
                              />
                            ))}
                          </div>
                        )}
                      </div>
                    </div>
                  )}
                </div>
              );
            })}
          </section>

          {errMsg && (
            <div className="rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger-fg)]">
              {errMsg}
            </div>
          )}
        </div>

        <div className="flex shrink-0 items-center justify-end gap-2 border-t border-[var(--hairline)] px-5 py-3">
          <Button variant="secondary" size="sm" onClick={onClose}>{t`取消`}</Button>
          <Button
            variant="primary"
            size="sm"
            disabled={saveMut.isPending || candidates.length === 0 || candidates.some(blocked)}
            onClick={() => saveMut.mutate()}
          >
            {saveMut.isPending ? t`保存中…` : t`保存档位`}
          </Button>
        </div>
      </aside>
    </div>
  );
}
