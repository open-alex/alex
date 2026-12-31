import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, ServerOff, X } from "lucide-react";
import { useMemo, useState } from "react";

import { DeviceTabs } from "./DeviceTabs";
import { PageHead } from "@/components/shell/PageHead";
import { isUnread, Unread } from "@/components/Unread";
import { api, type NodeInfo } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { EmptyState } from "@/components/affect/empty-state-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { DeleteNodeDialog } from "@/components/nodes/DeleteNodeDialog";
import { upgrading } from "@/components/nodes/NodeUpgrade";
import { PairNodeDialog } from "@/components/nodes/PairNodeDialog";
import { PendingPairLine } from "@/components/nodes/PendingPairLine";
import { DeviceWorkspace, AccessLine } from "@/components/nodes/DeviceWorkspace";

import { usePairing } from "@/components/nodes/usePairing";

export function NodesPage() {
  const qc = useQueryClient();
  const [filter, setFilter] = useState<"all" | "online" | "offline">("all");
  const [pairOpen, setPairOpen] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<NodeInfo | null>(null);

  const statusQ = useQuery({ queryKey: ["status"], queryFn: api.status });
  const nodesQ = useQuery({
    queryKey: ["nodes"],
    queryFn: api.nodes,
    refetchInterval: (q) => (q.state.data?.some(upgrading) ? 1000 : false),
  });
  const feishuStQ = useQuery({ queryKey: ["feishuStatus"], queryFn: api.feishuStatus });

  const nodes = nodesQ.data ?? [];
  const refused = nodes.find((n) => n.Refused);
  const pairing = usePairing(pairOpen);

  const refreshMut = useMutation({
    mutationFn: (nodeId: string) => api.refreshNodeCatalog(nodeId),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["tiers"] });
    },
  });

  const onlineCount = useMemo(() => nodes.filter((n) => n.Status === "online").length, [nodes]);
  const offlineCount = nodes.length - onlineCount;
  const filtered = useMemo(() => {
    if (filter === "online") return nodes.filter((n) => n.Status === "online");
    if (filter === "offline") return nodes.filter((n) => n.Status !== "online");
    return nodes;
  }, [nodes, filter]);

  return (
    <div className="devices-page flex min-h-0 min-w-0 flex-1 flex-col">
      <PageHead path="/nodes" note={<DeviceTabs active="/nodes" />}>
        <Button
          variant="primary"
          size="lg"
          icon={<Plus className="size-3.5" strokeWidth={1.75} />}
          onClick={() => setPairOpen(true)}
        >{t`配对设备`}</Button>
      </PageHead>

      <div className="page-body">
        <div className="devices-body">
          <AccessLine status={statusQ.data} feishu={feishuStQ.data} />
          <PendingPairLine pairing={pairing} onOpen={() => setPairOpen(true)} />

          {pairing.connectedNotice && (
            <div className="flex items-center justify-between gap-2 rounded-xl border border-[var(--success)]/30 bg-[var(--success-soft)] px-4 py-2.5 text-[12.5px] font-medium text-[var(--success-fg)]">
              <span>{pairing.connectedNotice}</span>
              <IconButton
                label={t`关闭通知`}
                size="sm"
                onClick={pairing.dismissConnectedNotice}
                icon={<X className="size-3.5" strokeWidth={1.75} />}
              />
            </div>
          )}

          {nodesQ.data && onlineCount === 0 && (
            <div className="flex flex-wrap items-start gap-3 rounded-xl border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-4 py-3 text-[13px]">
              <ServerOff className="mt-0.5 size-4 shrink-0 text-[var(--danger-fg)]" strokeWidth={1.75} />
              <div className="min-w-0 flex-1">
                <div className="font-semibold text-[var(--danger-fg)]">{t`当前没有在线设备`}</div>
                <div className="mt-0.5 text-[12px] text-[var(--ink-2)]">
                  {refused?.Refused ? (
                    `${refused.Name} · ${refused.Refused.Why}`
                  ) : (
                    <Trans>
                      请确认 Hub 启动时未禁用本地设备（默认自动启动{" "}
                      <code className="rounded bg-[var(--sunken)] px-1 py-0.5 font-mono text-[11px]">local</code>
                      ），或点击右上角「配对设备」生成远端接入命令。
                    </Trans>
                  )}
                </div>
              </div>
            </div>
          )}

          <DeviceWorkspace
            nodes={filtered}
            status={statusQ.data}
            refreshingId={refreshMut.isPending ? refreshMut.variables : null}
            refreshError={refreshMut.isError ? { id: refreshMut.variables, message: refreshMut.error.message } : undefined}
            onRefresh={(n) => refreshMut.mutate(n.ID)}
            onRemove={setDeleteTarget}
            filters={
              <SegmentedControl
                aria-label={t`设备状态`}
                variant="underline"
                size="md"
                value={filter}
                onChange={setFilter}
                options={[
                  { value: "all", label: t`全部`, count: nodesQ.data?.length },
                  { value: "online", label: t`在线`, count: nodesQ.data && onlineCount },
                  { value: "offline", label: t`离线`, count: nodesQ.data && offlineCount },
                ]}
              />
            }
            blank={
              isUnread(nodesQ) ? (
                <Unread of={nodesQ} />
              ) : nodesQ.isLoading ? (
                <Spinner size={16} label={t`加载设备列表…`} />
              ) : !filtered.length ? (
                <EmptyState
                  icon={null}
                  bare
                  title={nodes.length ? t`当前筛选下没有设备` : t`尚未配对设备`}
                  text={nodes.length ? t`切换筛选条件查看其他状态的设备。` : t`点击右上角「配对设备」生成 token 与接入命令。`}
                />
              ) : null
            }
          />
        </div>
      </div>

      <PairNodeDialog open={pairOpen} onOpenChange={setPairOpen} pairing={pairing} nodes={nodes} />

      <DeleteNodeDialog
        node={deleteTarget}
        open={deleteTarget !== null}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null);
        }}
        onDeleted={(id) => pairing.clearIfNode(id)}
      />
    </div>
  );
}
