import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type Availability, type ModelTier, type NodeInfo } from "@/api/client";
import { useOwnerPage } from "@/api/webAccess";
import { Reading } from "@/components/Unread";
import { Button } from "@/components/affect/button-clean";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { harnessDisplayName } from "./modelUtils";
import { program, removed, sameModel, useAvailability } from "./availability";

type Change = { harness: string; model?: string; restore: boolean };

function change(list: Availability, { harness, model, restore }: Change): Availability {
  if (!model) {
    const keep = list.disabled_harnesses.filter((h) => program(h) !== harness);
    return { ...list, disabled_harnesses: restore ? keep : [...keep, harness] };
  }
  const keep = list.disabled_models.filter((m) => program(m.harness) !== harness || !sameModel(m.model, model));
  return { ...list, disabled_models: restore ? keep : [...keep, { harness, model }] };
}

// Merge the catalogs of all devices. An offline or unpaired machine must
// never be needed to restore an entry.
function inventory(nodes: NodeInfo[], tiers: ModelTier[], list: Availability) {
  const items = new Map<string, Map<string, string>>();
  function add(h: string, model?: string) {
    const key = program(h);
    if (!key) return;
    if (!items.has(key)) items.set(key, new Map());
    const id = model?.trim();
    if (id && id !== "default") items.get(key)!.set(id.toLowerCase(), id);
  }
  for (const n of nodes) for (const h of n.Harnesses ?? []) {
    const catalog = h.Capabilities?.catalog;
    add(h.Harness, catalog?.default_model);
    for (const m of catalog?.models ?? []) add(h.Harness, m.id);
  }
  for (const h of list.disabled_harnesses) add(h);
  for (const m of list.disabled_models) add(m.harness, m.model);
  for (const { candidates } of tiers) for (const c of candidates) {
    if (items.has(program(c.harness))) add(c.harness, c.model);
  }
  return items;
}

export function AvailabilityPanel({ nodes, tiers }: { nodes: NodeInfo[]; tiers: ModelTier[] }) {
  const owner = useOwnerPage();
  const { query, off } = useAvailability(nodes);
  const [search, setSearch] = useState("");
  const qc = useQueryClient();
  const save = useMutation({
    mutationFn: async (edit: Change) => api.saveAvailability(change(await api.availability(), edit)),
    onSuccess: (saved) => {
      qc.setQueryData(["availability"], saved);
      void qc.invalidateQueries({ queryKey: ["tiers"] });
    },
  });
  if (!owner) return null;
  if (!query.data) return <Reading of={query} />;
  const list = query.data;
  const items = inventory(nodes, tiers, list);
  const count = list.disabled_harnesses.length + list.disabled_models.length;
  const match = search.trim().toLowerCase();
  function action(harness: string, model?: string) {
    const restore = model ? removed(list, harness, model) : off(harness);
    const name = model ? `${harnessDisplayName(harness)} · ${model}` : harnessDisplayName(harness);
    return <Button variant="secondary" size="sm" aria-label={restore ? t`恢复 ${name}` : t`移除 ${name}`}
      disabled={save.isPending || (!!model && off(harness))}
      onClick={() => save.mutate({ harness, model, restore })}>
      {restore ? t`恢复` : t`移除`}
    </Button>;
  }
  return (
    <details data-availability className="rounded-xl border border-[var(--border)] bg-[var(--card)] text-[13px]">
      <summary className="cursor-pointer px-4 py-3 font-semibold">
        {t`管理可用的执行器和模型`}
        {count > 0 && <span className="ml-2 text-[12px] font-normal text-[var(--ink-2)]">{t`已移除 ${count} 项`}</span>}
      </summary>
      <div className="flex flex-col gap-3 px-4 pb-4">
        <p className="m-0 text-[12px] leading-relaxed text-[var(--ink-2)]">
          {t`移除后，所有设备都不再用它接新任务。历史记录和档位配置会保留，在这里点「恢复」就能再用。移除执行器时，单独移除过的模型也会保留原来的设置。`}
        </p>
        <input type="search" aria-label={t`查找执行器或模型`} placeholder={t`查找执行器或模型`}
          className="w-full rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 py-2"
          value={search} onChange={(e) => setSearch(e.target.value)} />
        {save.error && <p role="alert" className="m-0 text-[var(--danger-fg)]">{save.error.message}</p>}
        {!items.size && <span>{t`还没有设备报来执行器。`}</span>}
        {[...items].map(([h, ids]) => {
          const label = harnessDisplayName(h);
          const whole = !match || label.toLowerCase().includes(match) || h.includes(match);
          const models = [...ids.values()].filter((id) => whole || id.toLowerCase().includes(match));
          if (!whole && !models.length) return null;
          return (
            <div key={h} className="min-w-0 overflow-hidden rounded-lg border border-[var(--border)]" data-availability-harness={h}>
              <div className="flex items-center gap-2 bg-[var(--surface)] px-3 py-2">
                <ExecutorLogo executor={h} size="sm" variant="glyph" />
                <span className="min-w-0 flex-1 truncate font-semibold">{label}</span>
                {off(h) && <span className="text-[12px] text-[var(--ink-3)]">{t`已移除`}</span>}
                {action(h)}
              </div>
              {models.map((id) => (
                <div key={id} className="flex items-center gap-2 border-t border-[var(--hairline)] px-3 py-1.5" data-availability-model={id}>
                  <span className="min-w-0 flex-1 break-all font-mono text-[12px]">{id}</span>
                  {removed(list, h, id) && <span className="shrink-0 text-[12px] text-[var(--ink-3)]">{t`已移除`}</span>}
                  {action(h, id)}
                </div>
              ))}
            </div>
          );
        })}
      </div>
    </details>
  );
}
