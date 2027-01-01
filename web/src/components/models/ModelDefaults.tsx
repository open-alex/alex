import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type ModelCandidate, type ModelTier, type NodeInfo, type TiersResponse } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent } from "@/components/affect/card-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { plainName } from "@/lib/modelNames";
import { allDiscoveredHarnesses, effortShort, effortsForSelection, harnessDisplayName, inScope, listedAs, modelSupport, namesOn, resolveCatalog, supportText } from "./modelUtils";

const label = (c: ModelCandidate) => c.model || t`随设备默认`;
const same = (a: ModelCandidate, b: ModelCandidate) => a.harness === b.harness && plainName(a.model ?? "") === plainName(b.model ?? "") && a.follow === b.follow;
const describe = (c: ModelCandidate) => [harnessDisplayName(c.harness), label(c), c.effort && effortShort(c.effort)].filter(Boolean).join(" · ");

export function useModelEditor() {
  const qc = useQueryClient();
  type Edit = { tier: string; purpose: "daily" | "light"; before: ModelCandidate };
  const [editing, edit] = useState<Edit>();
  const [undo, setUndo] = useState<Edit & { choice: ModelCandidate }>();
  const save = useMutation({
    mutationFn: (request: Edit & { choice: ModelCandidate }) => api.editModels(request),
    onSuccess: async ({ tiers }, request) => {
      qc.setQueryData<TiersResponse>(["tiers"], old => old && { ...old, tiers });
      setUndo(editing && { ...request, before: request.choice, choice: request.before });
      edit(undefined);
      await qc.invalidateQueries({ queryKey: ["tiers"] });
    },
  });
  return {
    edit: (tier: ModelTier, light = false) => {
      save.reset();
      edit({ tier: tier.id, purpose: light ? "light" : "daily", before: (!light && tier.daily) || tier.candidates[0]! });
    },
    receipt: !editing && undo && <div role="status" className="flex flex-wrap items-center gap-2 py-1 text-xs">
      {undo.purpose === "light" ? t`已更新轻量任务模型` : t`已更新默认模型`}
      <button type="button" className="underline" disabled={save.isPending} onClick={() => save.mutate(undo)}>{t`撤销`}</button>
      {save.error?.message}
    </div>,
    dialog: (nodes: NodeInfo[]) => editing && <ModelEditor original={editing.before} light={editing.purpose === "light"} nodes={nodes} pending={save.isPending} error={save.error?.message} close={() => edit(undefined)} save={choice => save.mutate({ ...editing, choice })} />,
  };
}

function ModelEditor({ original, light, nodes, pending, error, close, save }: {
  original: ModelCandidate; light: boolean; nodes: NodeInfo[]; pending: boolean; error?: string; close: () => void; save: (choice: ModelCandidate) => void;
}) {
  const [choice, set] = useState(original);
  const [search, find] = useState("");
  const pool = inScope(nodes, { harness: original.harness, allowed_node_ids: original.allowed_node_ids });
  const harnesses = allDiscoveredHarnesses(pool).sort((a, b) => Number(b === original.harness) - Number(a === original.harness) || a.localeCompare(b));
  const rows = harnesses.flatMap(harness => {
    const cat = resolveCatalog(pool, "", harness);
    return (cat?.models ?? []).map(m => {
      const levels = effortsForSelection(cat, m.id);
      return { harness, model: m.id, names: m.names, listed: true, effort: levels.includes(choice.effort || "") ? choice.effort : "" };
    });
  }).filter(c => [c.model, ...(c.names ?? []), harnessDisplayName(c.harness)].join(" ").toLowerCase().includes(search.trim().toLowerCase())).map(({ names: _, ...c }) => c);
  const levels = effortsForSelection(resolveCatalog(pool, "", choice.harness), choice.model || "");
  const submit = () => save(choice);
  return <Dialog open title={light ? t`轻量任务` : t`更换默认模型`} onOpenChange={open => { if (!open && !pending) close(); }}
    description={light ? t`只更改轻量任务。备用顺序和设备范围保持不变。` : t`新对话和跟随默认的新任务会使用所选模型。已有对话和单独设置的用途保持不变。`}
    footer={<><Button variant="secondary" onClick={close} disabled={pending}>{t`取消`}</Button>
      <Button onClick={submit} disabled={pending || (same(choice, original) && choice.effort === original.effort)}>{t`保存`}</Button></>}>
    <div className="flex min-w-0 flex-col gap-3 py-2 text-[13px]">
      <TextField aria-label={t`查找型号或执行器`} placeholder={t`查找型号或执行器`} value={search} onChange={e => find(e.target.value)} />
      <div role="radiogroup" aria-label={t`型号`} className="max-h-[37dvh] overflow-y-auto">
        {light && <button type="button" role="radio" aria-checked={choice.follow === "default"} onClick={() => set({ harness: original.harness, follow: "default", effort: original.effort })} className="w-full rounded-lg p-3 text-left aria-checked:bg-[var(--fill-strong)]">{t`跟随默认模型`}</button>}
        {rows.map(c => <button type="button" key={JSON.stringify([c.harness,c.model])} role="radio" aria-checked={same(c, choice)}
          onClick={() => set(c)} className="flex w-full items-center gap-3 rounded-lg px-3 py-2 text-left hover:bg-[var(--fill)] aria-checked:bg-[var(--fill-strong)]">
          <ExecutorLogo executor={c.harness} size="sm" variant="glyph" />
          <span className="min-w-0 flex-1"><span className="block break-all font-medium">{c.model}</span>
            <span className="text-xs text-[var(--ink-2)]">{harnessDisplayName(c.harness)} · {supportText(pool, c)}</span></span>
          {same(c, choice) && <span aria-hidden>✓</span>}
        </button>)}
        {!rows.length && <p className="px-3 py-2">{t`没有匹配的型号。可在高级设置中输入自定义 ID。`}</p>}
      </div>
      {choice.follow !== "default" && <label className="flex items-center justify-between gap-3">{t`思考强度`}
        <select className="rounded-md border border-[var(--border)] bg-[var(--card)] px-3 py-1.5" value={choice.effort || ""} onChange={e => set({ ...choice, effort: e.target.value })}>
          {["", ...levels].map(level => <option value={level} key={level}>{effortShort(level)}</option>)}
        </select>
      </label>}
      {error && <div role="alert">{error}</div>}
    </div>
  </Dialog>;
}

export function ModelDefaults({ data, nodes, manage }: { data: TiersResponse; nodes: NodeInfo[]; manage: (tier: ModelTier) => void }) {
  const editor = useModelEditor();
  const main = data.tiers.find(tier => tier.is_default)!;
  const light = data.tiers.find(tier => tier.id === "fast")!;
  const shared = data.tiers.find(tier => tier.id === "workhorse")!;
  const first = main.daily ?? main.candidates[0]!, small = light.candidates[0]!;
  // 设置里存的可能是某一台设备的叫法，这里写清单上的那个名字，各台的叫法在「查看设备」里。
  const listed = (c: ModelCandidate) => ({ ...c, model: (c.model && listedAs(resolveCatalog(inScope(nodes, c), "", c.harness)?.models ?? [], c.model)?.id) || c.model });
  const names = new Map(namesOn(nodes, first).map(n => [n.node, n.name]));
  const preview = data.preview?.[main.daily ? "default" : main.id];
  const tierName = (id?: string) => data.tiers.find(tier => tier.id === id)?.name ?? t`跟随默认模型`;
  const cli = data.cli_choice;
  return <Card><CardContent>
    <div className="flex flex-col gap-3 text-[13px]">
      <div className="flex items-center justify-between gap-3">
        <h2 className="m-0 text-[16px] font-semibold">{t`默认模型`}</h2>
        <Button size="sm" onClick={() => editor.edit(main)} aria-label={t`更换默认模型`}>{t`更换`}</Button>
      </div>
      <div className="flex items-center gap-3">
        <ExecutorLogo executor={first.harness} size="md" variant="tile" />
        <div className="min-w-0"><strong className="break-all text-base">{label(listed(first))}</strong>
          <div className="text-[var(--ink-2)]">{harnessDisplayName(first.harness)} · {t`思考强度`} {effortShort(first.effort)}</div>
        </div>
      </div>
      <details><summary className="cursor-pointer text-[var(--ink-2)]">{supportText(nodes, first)} · {t`查看设备`}</summary>
        {inScope(nodes, first).map(n => <div className="mt-1 break-all" key={n.ID}>{n.Name} · {names.has(n.Name) && <><span className="font-mono">{names.get(n.Name)}</span> · </>}{modelSupport(n, first) === "yes" ? t`报告支持` : modelSupport(n, first) === "unknown" ? t`待核实` : t`不支持`}{n.Status !== "online" && t`（离线）`}</div>)}
      </details>
      {preview?.reason && <div className="break-words text-[var(--attention-fg)]">{preview.reason}</div>}
      {preview?.fallback && preview.candidate && <div className="text-[var(--attention-fg)]">{t`主选暂不可用，预计使用备用模型 ${describe(preview.candidate)}`}</div>}
      <details open={!shared.references}><summary className="cursor-pointer">{t`适用于新对话和新任务`} · {t`查看例外`}</summary>
        <div className="mt-2 grid gap-1 break-words text-[var(--ink-2)]">
          <div>{t`总台`} · {tierName(shared.desk_tier)}</div>
          <div>{t`本人私聊`} · {tierName(data.private_tier)}</div>
          <div>CLI · {cli && (cli.harness || cli.model || cli.effort) ? describe(cli) : t`跟随默认模型`}</div>
          {data.tiers.filter(tier => (!tier.is_default || tier.daily) && tier.candidates[0]?.follow !== "default").map(tier =>
            <div key={tier.id}>{tier.name} · {describe(listed(tier.candidates[0]!))}</div>)}
          <div>{t`保留原有选择和设备限制。分类器与独立审查使用各自的设置。`}</div>
        </div>
      </details>
      <div className="flex items-center justify-between gap-2 border-t border-[var(--hairline)] pt-3">
        <span>{t`轻量任务`}</span>
        <span className="min-w-0 flex-1 break-all text-[var(--ink-2)]">{small.follow === "default" || (light.is_default && !light.daily) ? t`跟随默认模型` : describe(listed(small))}</span>
        <Button variant="secondary" size="sm" aria-label={t`更换轻量任务模型`} onClick={() => editor.edit(light, true)}>{t`更换`}</Button>
      </div>
      <div className="flex items-center justify-between gap-2"><span>{t`备用模型`}</span>
        <span className="flex-1 text-[var(--ink-2)]">{t`已设置 ${main.candidates.length - 1} 个`}</span>
        <Button variant="secondary" size="sm" aria-label={t`管理备用模型`} onClick={() => manage(main)}>{t`管理`}</Button>
      </div>
      {editor.receipt}
    </div>
    {editor.dialog(nodes)}
  </CardContent></Card>;
}

export function ModelExceptions({ tiers, nodes }: { tiers: ModelTier[]; nodes: NodeInfo[] }) {
  const shared = tiers.find(tier => tier.id === "workhorse")!;
  const qc = useQueryClient();
  const [draft, change] = useState<Pick<ModelTier, "desk_tier" | "executor_models">>();
  const models = { ...shared.executor_models, ...draft?.executor_models };
  const save = useMutation({
    mutationFn: () => api.editModels({ tier: shared.id, purpose: "exceptions", ...draft }),
    onSuccess: async () => { await qc.invalidateQueries({ queryKey: ["tiers"] }); change(undefined); },
  });
  const input = "min-w-0 flex-1 rounded-md border border-[var(--border)] bg-[var(--card)] px-2 py-1.5";
  return <div className="grid gap-2 py-3 text-[13px]">
    <label className="flex items-center gap-3"><span className="w-28">{t`总台`}</span>
      <select className={input} value={draft?.desk_tier ?? shared.desk_tier ?? "default"} onChange={e => change({ ...draft, desk_tier: e.target.value })}>
        <option value="default">{t`跟随默认模型`}</option>
        {tiers.map(tier => <option value={tier.id} key={tier.id}>{tier.name}</option>)}
      </select>
    </label>
    <strong className="mt-2">{t`执行器默认型号`}</strong>
    {[...new Set([...allDiscoveredHarnesses(nodes), ...Object.keys(models)])].map(h => <label key={h} className="flex items-center gap-3">
      <span className="w-28">{harnessDisplayName(h)}</span>
      <select className={input} value={models[h] || ""} onChange={e => change({ ...draft, executor_models: { ...draft?.executor_models, [h]: e.target.value } })}>
        <option value="">{t`随设备默认`}</option>
        {[...new Set([models[h], ...(resolveCatalog(nodes, "", h)?.models ?? []).filter(m => !models[h] || plainName(m.id) !== plainName(models[h]!)).map(m => m.id)])].filter(Boolean).map(id => <option key={id} value={id}>{id}</option>)}
      </select>
    </label>)}
    {draft && <Button disabled={save.isPending} onClick={() => save.mutate()}>{t`保存例外`}</Button>}
    {save.error && <div role="alert">{save.error.message}</div>}
  </div>;
}
