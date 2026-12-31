import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUpCircle } from "lucide-react";
import { useState } from "react";
import type { NodeInfo, VersionInfo } from "@/api/client";
import { useOwnerPage } from "@/api/webAccess";
import { Button } from "@/components/affect/button-clean";
import { Checkbox } from "@/components/affect/checkbox-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { getUpgradePlan, installUpgrade, upgrading, type Plan } from "./NodeUpgrade";
import { buildLabel } from "./NodeVersion";

type Batch = { nodes: NodeInfo[]; alex: VersionInfo };

function skipReason(plan: Plan, alex: VersionInfo) {
  if (plan.target.commit !== alex.commit || plan.target.version !== alex.version) return t`总台已更新，请刷新页面`;
  switch (plan.state) {
    case "ready": return plan.packages[0]?.sha256 ? "" : t`缺少安装包`;
    case "busy": return t`设备忙，已跳过`;
    case "installing": return t`正在升级`;
    case "offline": return t`设备离线`;
    case "current": return t`已是最新版本`;
    case "newer": return t`比 Alex 新`;
    case "local": return t`随总台更新`;
    case "unavailable": return t`缺少安装包`;
    default: return t`需要手动升级`;
  }
}

function BatchDialog({ nodes, alex, close }: Batch & { close: () => void }) {
  const qc = useQueryClient();
  const [excluded, setExcluded] = useState(new Set<string>());
  const [accepted, setAccepted] = useState(new Set<string>());
  // 固定用户看到的这批设备和目标版本，刷新列表或切回窗口不自动改变勾选。
  const plans = useQuery({
    queryKey: ["batch-upgrade", alex.commit, nodes.map(n => n.ID)],
    gcTime: 0,
    staleTime: Infinity,
    queryFn: () => Promise.all(nodes.map(async node => {
      if (accepted.has(node.ID)) return { node };
      try {
        const plan = await getUpgradePlan(node.ID);
        return { node, plan, reason: skipReason(plan, alex) };
      } catch {
        return { node, reason: t`核对失败` };
      }
    })),
  });
  const rows = plans.data ?? [];
  const ready = rows.flatMap(({ node, plan, reason }) =>
    plan && !reason && !accepted.has(node.ID) ? [{ node, plan }] : []);
  const selected = ready.filter(r => !excluded.has(r.node.ID));
  const count = selected.length;
  const install = useMutation({
    mutationFn: async () => {
      // 每台单独确认原提交和包摘要，不传打断授权。总台会再检查一次设备是否空闲。
      const results = await Promise.allSettled(selected.map(({ node, plan }) =>
        installUpgrade(node.ID, plan.commit, plan.packages[0])));
      const sent = new Set(accepted), failed: string[] = [];
      results.forEach((result, i) => {
        const node = selected[i].node;
        if (result.status === "fulfilled") sent.add(node.ID);
        else failed.push(node.Name);
        void qc.invalidateQueries({ queryKey: ["node", node.ID] });
      });
      setAccepted(sent);
      await qc.invalidateQueries({ queryKey: ["nodes"] });
      return failed;
    },
    onSuccess: failed => { if (!failed.length) close(); },
  });
  const failed = install.data?.join("、");
  const locked = install.isPending || plans.isFetching || !!failed;
  const target = buildLabel(alex.version, alex.commit);

  return <Dialog open onOpenChange={open => { if (!open && !install.isPending) close(); }}
    title={t`批量升级`} description={t`升级到 ${target}。所选设备会短暂断开并重启，忙碌设备会跳过。`}
    width={480} closeLabel={t`关闭`} closeButton={!install.isPending}
    footer={<div className="flex flex-wrap items-center justify-end gap-2">
      <Button size="sm" variant="ghost" disabled={install.isPending} onClick={close}>{t`取消`}</Button>
      <Button size="sm" variant="secondary" disabled={install.isPending || plans.isFetching}
        onClick={() => { install.reset(); void plans.refetch(); }}>{t`重新核对`}</Button>
      <Button size="sm" disabled={locked || !count} loading={install.isPending}
        onClick={() => install.mutate()}>{t`升级 ${count} 台`}</Button>
    </div>}>
    {plans.isFetching && <div role="status">{t`正在核对设备和可用安装包…`}</div>}
    {failed && <p role="alert" className="mb-3 break-words text-[13px] text-[var(--danger-fg)]">
      {t`${failed} 未确认提交，请重新核对。其他设备的进度见设备列表。`}
    </p>}
    {!!rows.length && <div className="divide-y divide-[var(--hairline)]">
      <Checkbox className="pb-2" label={t`全选`} disabled={locked || !ready.length}
        checked={!!count && count === ready.length} indeterminate={count > 0 && count < ready.length}
        onChange={e => setExcluded(e.target.checked ? new Set() : new Set(ready.map(r => r.node.ID)))} />
      {rows.map(({ node, plan, reason }) => {
        const note = accepted.has(node.ID) ? t`已提交升级` : reason;
        return <div key={node.ID} className="flex items-center justify-between gap-3 py-2">
          <Checkbox className="min-w-0" aria-label={node.Name} label={<span className="break-all">{node.Name}</span>}
            description={plan?.version || node.Version || t`版本未知`}
            disabled={locked || !!note} checked={!note && !excluded.has(node.ID)}
            onChange={e => {
              const next = new Set(excluded);
              if (e.target.checked) next.delete(node.ID);
              else next.add(node.ID);
              setExcluded(next);
            }} />
          {note && <span className="max-w-1/2 text-right text-[12px] text-[var(--ink-2)]">{note}</span>}
        </div>;
      })}
    </div>}
  </Dialog>;
}

export function NodeBatchUpgrade({ nodes, alex }: Batch) {
  const owner = useOwnerPage();
  const [batch, setBatch] = useState<Batch>();
  if (!owner) return null;
  const candidates = nodes.filter(n => n.Status === "online" && !n.InHub && !upgrading(n)
    && (n.Version !== alex.version || n.Commit !== alex.commit));
  return <>
    {!!candidates.length && <Button variant="secondary" size="sm" icon={<ArrowUpCircle />}
      onClick={() => setBatch({ nodes: candidates, alex })}>{t`批量升级`}</Button>}
    {batch && <BatchDialog {...batch} close={() => setBatch(undefined)} />}
  </>;
}
