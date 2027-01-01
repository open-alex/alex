import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type ModelCandidate, type ModelTier, type NodeInfo, type TiersResponse } from "@/api/client";
import { ModelPicker, type PickerModel } from "@/components/affect/model-picker";
import { Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { Flex, Text } from "@/components/kit/layout";
import { usePhone } from "@/components/look/Look";
import { plainName } from "@/lib/modelNames";
import { allDiscoveredHarnesses, effortShort, effortsForSelection, harnessDisplayName, inScope, listedAs, resolveCatalog, supportText } from "./modelUtils";

export const modelLabel = (c: ModelCandidate) => c.model || t`随设备默认`;
export const describe = (c: ModelCandidate) => [harnessDisplayName(c.harness), modelLabel(c), c.effort && effortShort(c.effort)].filter(Boolean).join(" · ");
/** What is kept may be the name one device has for it. The list has one name for all, and that is the one to show. */
export const listed = (nodes: NodeInfo[], c: ModelCandidate) => ({ ...c, model: (c.model && listedAs(resolveCatalog(inScope(nodes, c), "", c.harness)?.models ?? [], c.model)?.id) || c.model });
const same = (a: ModelCandidate, b: ModelCandidate) => a.harness === b.harness && plainName(a.model ?? "") === plainName(b.model ?? "") && a.follow === b.follow;
type Edit = { tier: string; purpose: "daily" | "light"; before: ModelCandidate };

/** Changes the model that new work is given to, here and from the composer, and takes it back. */
export function useModelEditor() {
  const qc = useQueryClient(), [editing, setEditing] = useState<Edit & { n: number }>(), [open, setOpen] = useState(false), [undo, setUndo] = useState<Edit & { choice: ModelCandidate }>();
  const save = useMutation({
    mutationFn: ({ tier, purpose, before, choice }: Edit & { choice: ModelCandidate }) => api.editModels({ tier, purpose, before, choice }),
    onSuccess: async ({ tiers }, request) => {
      qc.setQueryData<TiersResponse>(["tiers"], (old) => old && { ...old, tiers });
      setUndo(open ? { ...request, before: request.choice, choice: request.before } : undefined);
      setOpen(false);
      await qc.invalidateQueries({ queryKey: ["tiers"] });
    },
  });
  return {
    edit: (tier: ModelTier, light = false) => {
      save.reset();
      setEditing((was) => ({ n: (was?.n ?? 0) + 1, tier: tier.id, purpose: light ? "light" : "daily", before: (!light && tier.daily) || tier.candidates[0]! }));
      setOpen(true);
    },
    receipt: !open && undo && (
      <Flex role="status" wrap className="py-1">
        <Text size="xs" tone="soft">{undo.purpose === "light" ? t`已更新轻量任务模型` : t`已更新默认模型`}</Text>
        <Button size="xs" variant="ghost" loading={save.isPending} onClick={() => save.mutate(undo)}>{t`撤销`}</Button>
        {save.error && <Text size="xs" tone="bad">{save.error.message}</Text>}
      </Flex>
    ),
    dialog: (nodes: NodeInfo[]) => editing && <ModelEditor key={editing.n} open={open} original={editing.before} light={editing.purpose === "light"} nodes={nodes} pending={save.isPending} error={save.error?.message} close={() => setOpen(false)} save={(choice) => save.mutate({ ...editing, choice })} />,
  };
}

const FOLLOW = "follow", key = (c: ModelCandidate) => c.follow === "default" ? FOLLOW : JSON.stringify([c.harness, c.model]);
function ModelEditor({ open, original, light, nodes, pending, error, close, save }: {
  open: boolean; original: ModelCandidate; light: boolean; nodes: NodeInfo[]; pending: boolean; error?: string; close: () => void; save: (choice: ModelCandidate) => void;
}) {
  const phone = usePhone(), [choice, set] = useState(original), [search, find] = useState(""), words = search.trim().toLowerCase();
  const pool = inScope(nodes, { harness: original.harness, allowed_node_ids: original.allowed_node_ids });
  const harnesses = allDiscoveredHarnesses(pool).sort((a, b) => Number(b === original.harness) - Number(a === original.harness) || a.localeCompare(b));
  const all = harnesses.flatMap((harness) => {
    const cat = resolveCatalog(pool, "", harness);
    return (cat?.models ?? []).map((m) => {
      const levels = effortsForSelection(cat, m.id), c: ModelCandidate = { harness, model: m.id, listed: true, effort: levels.includes(choice.effort || "") ? choice.effort : "" };
      return { c, hit: [m.id, ...(m.names ?? []), harnessDisplayName(harness)].join(" ").toLowerCase().includes(words) };
    });
  });
  const rows = all.filter((it) => it.hit).map((it) => it.c), now = all.find(({ c }) => same(c, choice))?.c ?? choice;
  const levels = choice.follow === "default" ? [] : ["", ...effortsForSelection(resolveCatalog(pool, "", choice.harness), choice.model || "")];
  const pick = (id: string) => set(id === FOLLOW ? { harness: original.harness, follow: "default", effort: original.effort } : rows.find((c) => key(c) === id)!);
  const models: PickerModel[] = [...(light ? [{ id: FOLLOW, name: t`跟随默认模型` }] : []), ...rows.map((c) => ({ id: key(c), name: c.model!, description: `${harnessDisplayName(c.harness)} · ${supportText(pool, c)}` }))];
  return (
    <Dialog open={open} onOpenChange={(to) => { if (!to && !pending) close(); }} title={light ? t`轻量任务` : t`更换默认模型`}
      note={light ? t`只更改轻量任务。备用顺序和设备范围保持不变。` : t`新对话和跟随默认的新任务会使用所选模型。已有对话和单独设置的用途保持不变。`}
      foot={<><Button variant="ghost" disabled={pending} onClick={close}>{t`取消`}</Button>
        <Button variant="primary" loading={pending} disabled={same(choice, original) && choice.effort === original.effort} onClick={() => save(choice)}>{t`保存`}</Button></>}>
      <ModelPicker models={models} value={key(now)} onPick={pick} search={search} onSearch={find} suggested={words ? models.length === 1 ? models[0]!.id : undefined : key(now)}
        notice={models.length ? undefined : t`没有匹配的型号。要用清单里没有的，到档位里填它的 ID。`}
        efforts={levels.map((id) => ({ id, label: effortShort(id) }))} effort={choice.effort || ""} onEffort={(effort) => set({ ...choice, effort })} source={t`各设备报上来的模型`} typeFirst={!phone} />
      {error && <Text size="xs" tone="bad" role="alert">{error}</Text>}
    </Dialog>
  );
}
