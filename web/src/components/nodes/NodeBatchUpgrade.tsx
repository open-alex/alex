import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import type { NodeInfo, VersionInfo } from "@/api/client";
import { useOwnerPage } from "@/api/webAccess";
import { Button, Spinner } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { CheckField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { getUpgradePlan, installUpgrade, waitUpgrade, type Plan } from "./NodeUpgrade";
import { behind, buildLabel } from "./NodeVersion";

type Batch = { nodes: NodeInfo[]; alex: VersionInfo };

function skipReason(plan: Plan, alex: VersionInfo) {
  if (plan.target.commit !== alex.commit || plan.target.version !== alex.version) return t`总台已更新，请刷新页面`;
  switch (plan.state) {
    case "ready": return plan.packages[0]?.sha256 ? "" : t`缺少安装包`;
    case "busy": return plan.waits ? "" : t`需要手动升级`;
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
      // 每台单独确认原提交和包摘要，不传打断授权。在忙的等它做完，这里不提供强停。
      const results = await Promise.allSettled(selected.map(({ node, plan }) => plan.state === "busy" ? waitUpgrade(node.ID)
        : installUpgrade(node.ID, plan.commit, plan.packages[0])));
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

  return <Dialog open hold onOpenChange={(open) => { if (!open && !install.isPending) close(); }}
    title={t`批量升级`} note={t`升级到 ${target}。空闲的马上升，会短暂断开并重启。在忙的等它做完再升，不打断。`}
    foot={<>
      <Button variant="ghost" disabled={install.isPending} onClick={close}>{t`取消`}</Button>
      <Button disabled={install.isPending || plans.isFetching} onClick={() => { install.reset(); void plans.refetch(); }}>{t`重新核对`}</Button>
      <Button variant="primary" disabled={locked || !count} loading={install.isPending} onClick={() => install.mutate()}>{t`升级 ${count} 台`}</Button>
    </>}>
    {plans.isFetching && <Spinner label={t`正在核对设备和可用安装包…`} />}
    {failed && <Text block role="alert" tone="bad" className="break-words">{t`${failed} 未确认提交，请重新核对。其他设备的进度见设备列表。`}</Text>}
    {!!rows.length && <Stack className="gap-3">
      <CheckField name={t`全选`} disabled={locked || !ready.length} checked={!!count && count === ready.length} some={count > 0 && count < ready.length}
        onChange={(on) => setExcluded(on ? new Set() : new Set(ready.map((r) => r.node.ID)))} />
      {rows.map(({ node, plan, reason }) => {
        const why = accepted.has(node.ID) ? t`已提交升级` : reason;
        return <Flex key={node.ID} className="items-start justify-between gap-3">
          <CheckField name={node.Name} note={[plan?.version || node.Version || t`版本未知`, !why && plan?.state === "busy" && t`在忙，等做完再升`].filter(Boolean).join(" · ")} disabled={locked || !!why} checked={!why && !excluded.has(node.ID)}
            onChange={(on) => {
              const next = new Set(excluded);
              if (on) next.delete(node.ID); else next.add(node.ID);
              setExcluded(next);
            }} />
          {why && <Text size="xs" tone="soft" className="max-w-1/2 shrink-0 text-right">{why}</Text>}
        </Flex>;
      })}
    </Stack>}
  </Dialog>;
}

/** 有落后的才有这个按钮。 */
export function NodeBatchUpgrade({ nodes, alex, disabled }: { nodes: NodeInfo[]; alex: VersionInfo; /** 没有能升的也留着位置 */ disabled?: boolean }) {
  const owner = useOwnerPage(), [batch, setBatch] = useState<Batch>();
  if (!owner) return null;
  const candidates = nodes.filter((n) => behind(n, alex)), count = candidates.length;
  return <>
    {(count > 0 || disabled) && <Button disabled={!count} onClick={() => setBatch({ nodes: candidates, alex })}>{count ? t`升级 ${count} 台` : t`升级`}</Button>}
    {batch && <BatchDialog {...batch} close={() => setBatch(undefined)} />}
  </>;
}
