import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronRight, Plus, RefreshCw, ServerOff, Trash2, X } from "lucide-react";
import { useMemo, useState } from "react";
import { useLocation } from "wouter";
import { DeviceTabs } from "./DeviceTabs";
import { PageHead } from "@/components/shell/PageHead";
import { isUnread, Unread } from "@/components/Unread";
import { api, type NodeInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { EmptyState } from "@/components/affect/empty-state-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { formatRelativeTime, healthBadgeMeta, healthNote } from "@/components/models/modelUtils";
import { DeleteNodeDialog } from "@/components/nodes/DeleteNodeDialog";
import { NodeState, NodeVersion, buildLabel, startTime } from "@/components/nodes/NodeVersion";
import { upgrading } from "@/components/nodes/NodeUpgrade";
import { NodeBatchUpgrade } from "@/components/nodes/NodeBatchUpgrade";
import { PairNodeDialog } from "@/components/nodes/PairNodeDialog";
import { PendingPairLine } from "@/components/nodes/PendingPairLine";
import { TopologyStage } from "@/components/nodes/TopologyStage";
import { usePairing } from "@/components/nodes/usePairing";

export function NodesPage() {
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const [filter, setFilter] = useState<"all" | "online" | "offline">("all");
  const [pairOpen, setPairOpen] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<NodeInfo | null>(null);
  const [refreshingId, setRefreshingId] = useState<string | null>(null);
  const [refreshErr, setRefreshErr] = useState<string | null>(null);

  const statusQ = useQuery({ queryKey: ["status"], queryFn: api.status });
  const nodesQ = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, refetchInterval: (q) => (q.state.data?.some(upgrading) ? 1000 : false) });
  const feishuStQ = useQuery({ queryKey: ["feishuStatus"], queryFn: api.feishuStatus });

  const nodes = nodesQ.data ?? [];
  const refused = nodes.find((n) => n.Refused);
  const pairing = usePairing(pairOpen);

  const refreshMut = useMutation({
    mutationFn: (nodeId: string) => api.refreshNodeCatalog(nodeId),
    onMutate: (nodeId) => {
      setRefreshingId(nodeId);
      setRefreshErr(null);
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["tiers"] });
    },
    onError: (e: Error) => setRefreshErr(e.message),
    onSettled: () => setRefreshingId(null),
  });

  const onlineCount = useMemo(() => nodes.filter((n) => n.Status === "online").length, [nodes]);
  const offlineCount = nodes.length - onlineCount;
  const filtered = useMemo(() => {
    if (filter === "online") return nodes.filter((n) => n.Status === "online");
    if (filter === "offline") return nodes.filter((n) => n.Status !== "online");
    return nodes;
  }, [nodes, filter]);

  const slotActive = statusQ.data?.slot_status.active ?? 0;
  const slotCap = statusQ.data?.slot_status.slot_cap ?? 2;
  const feishuRunning = feishuStQ.data?.running ?? false;
  const alex = statusQ.data?.version;
  const since = statusQ.data?.version_since;
  const started = statusQ.data?.started_at;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageHead path="/nodes" note={<Badge size="sm" tone={onlineCount > 0 ? "success" : "neutral"} dot>
            {nodesQ.data ? t`${onlineCount}/${nodes.length} 在线` : "—"}</Badge>}>
<Button
          variant="primary"
          size="sm"
          icon={<Plus className="size-3.5" strokeWidth={1.75} />}
          onClick={() => setPairOpen(true)}
        >{t`配对设备`}</Button>
      </PageHead>

      <div className="page-body">
        <div className="mx-auto flex max-w-[1120px] flex-col gap-5">
          <DeviceTabs active="/nodes" />
          {!isUnread(nodesQ) && <TopologyStage
            nodes={nodes}
            slotActive={slotActive}
            slotCap={slotCap}
            feishuRunning={feishuRunning}
            feishuConfigured={feishuStQ.data?.configured}
            feishuError={Boolean(feishuStQ.data?.last_error)}
          />}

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
                <div className="mt-0.5 text-[12px] text-[var(--ink-2)]">{refused?.Refused ? `${refused.Name} · ${refused.Refused.Why}` : <Trans>
                  请确认 Hub 启动时未禁用本地设备（默认自动启动 <code className="rounded bg-[var(--sunken)] px-1 py-0.5 font-mono text-[11px]">local</code>），或点击右上角「配对设备」生成远端接入命令。
                </Trans>}</div>
              </div>
            </div>
          )}

          {refreshErr && (
            <div className="rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger-fg)]">{t`刷新模型目录失败：${refreshErr}`}
            </div>
          )}

          <Card>
            <CardHeader
              title={t`设备健康`}
              description={
                <>
                  {alex && <span data-alex-version>{t`Alex 自己的版本是 ${buildLabel(alex.version, alex.commit)}。`}</span>}
                  {started && <span data-alex-started>{since ? t`这一版 ${startTime(since)} 换上，这次 ${startTime(started)} 启动。` : t`这次 ${startTime(started)} 启动。`}</span>}{t`点击任意设备进入详情页，管理能力标签、查看近期会话与诊断信息。`}</>
              }
              action={
                <div className="flex items-center gap-2">
                  {alex && <NodeBatchUpgrade nodes={filtered} alex={alex} />}
                  <div className="hidden sm:block">
                    <SegmentedControl
                      size="sm"
                      variant="tray"
                      value={filter}
                      onChange={(v) => setFilter(v as "all" | "online" | "offline")}
                      options={[
                        { value: "all", label: t`全部`, count: nodesQ.data?.length },
                        { value: "online", label: t`在线`, count: nodesQ.data && onlineCount },
                        { value: "offline", label: t`离线`, count: nodesQ.data && offlineCount },
                      ]}
                    />
                  </div>
                </div>
              }
            />
            <CardContent>
              <div className="mb-3 sm:hidden">
                <SegmentedControl
                  size="sm"
                  variant="tray"
                  value={filter}
                  onChange={(v) => setFilter(v as "all" | "online" | "offline")}
                  options={[
                    { value: "all", label: t`全部`, count: nodesQ.data?.length },
                    { value: "online", label: t`在线`, count: nodesQ.data && onlineCount },
                    { value: "offline", label: t`离线`, count: nodesQ.data && offlineCount },
                  ]}
                />
              </div>
              {isUnread(nodesQ) ? (
                <Unread of={nodesQ} />
              ) : nodesQ.isLoading ? (
                <div className="flex items-center gap-2 py-4 text-[var(--ink-3)]"><Spinner size={14} />{" "}{t`加载设备列表…`}</div>
              ) : filtered.length === 0 ? (
                <EmptyState
                  bare
                  title={nodes.length === 0 ? t`尚未配对任何设备` : t`当前筛选下没有设备`}
                  text={nodes.length === 0 ? t`点击右上角「配对设备」生成 token 与接入命令。` : t`切换筛选条件查看其他状态的设备。`}
                />
              ) : (
                <>
                  {/* Desktop Alex HealthTable */}
                  <div className="hidden overflow-x-auto md:block">
                    <table className="w-full border-collapse text-[12.5px]">
                      <thead>
                        <tr className="border-b border-[var(--hairline)] text-left text-[11.5px] font-medium text-[var(--ink-3)]">
                          <th className="whitespace-nowrap pb-2 pr-3">{t`设备`}</th>
                          <th className="whitespace-nowrap pb-2 pr-3">{t`状态`}</th>
                          <th className="whitespace-nowrap pb-2 pr-3">{t`正在做`}</th>
                          <th className="whitespace-nowrap pb-2 pr-3">{t`执行器`}</th>
                          <th className="whitespace-nowrap pb-2 pr-3">{t`标签`}</th>
                          <th className="hidden whitespace-nowrap pb-2 pr-3 lg:table-cell">{t`心跳`}</th>
                          <th className="whitespace-nowrap pb-2 text-right">{t`操作`}</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-[var(--hairline)]">
                        {filtered.map((n: NodeInfo) => {
                          const online = n.Status === "online";
                          const labels = Object.entries(n.Labels ?? {});
                          return (
                            <tr
                              key={n.ID}
                              onClick={() => navigate(`/nodes/${encodeURIComponent(n.ID)}`)}
                              className="cursor-pointer transition-colors hover:bg-[var(--fill)]/60"
                              data-node-row={n.Name}
                            >
                              <td className="py-3 pr-3">
                                <div className="flex items-center gap-2">
                                  <span
                                    className="size-2 shrink-0 rounded-full"
                                    style={{ background: online ? (n.ActiveSlots ?? 0) > 0 ? "var(--working)" : "var(--success)" : "var(--ink-3)" }}
                                  />
                                  <div className="min-w-0">
                                    <div className="font-medium text-[var(--ink)]" title={n.ID}>{n.Name}</div>
                                    <NodeVersion node={n} alex={alex} className="max-w-[300px]" />
                                  </div>
                                </div>
                              </td>
                              <td className="whitespace-nowrap py-3 pr-3">
                                <NodeState node={n} />
                              </td>
                              <td className="whitespace-nowrap py-3 pr-3 font-mono text-[12px] tabular-nums text-[var(--ink-2)]">
                                {n.ActiveSlots ?? 0}/{n.SlotCap ?? slotCap}
                              </td>
                              <td className="py-3 pr-3">
                                <div className="flex flex-wrap gap-1.5">
                                  {(n.Harnesses ?? []).length === 0 ? (
                                    <span className="text-[11.5px] text-[var(--ink-3)]">{t`无`}</span>
                                  ) : (
                                    (n.Harnesses ?? []).map((h) => {
                                      const meta = healthBadgeMeta(h.Health, online, h.Status);
                                      const warnTone = online && meta.tone === "warning";
                                      const dangerTone = online && meta.tone === "danger";
                                      const disp = HARNESS_DISPLAY[h.Harness]?.label ?? h.Harness;
                                      const count = h.Capabilities?.catalog?.models?.length ?? 0;
                                      return (
                                        <span
                                          key={h.Harness}
                                          title={`${disp}: ${meta.label}${count ? t` · ${count} 模型` : ""}${healthNote(h) ? ` · ${healthNote(h)}` : ""}`}
                                          className={`inline-flex items-center gap-1.5 whitespace-nowrap rounded-md border px-2 py-0.5 text-[11px] ${
                                            warnTone
                                              ? "border-[var(--attention)]/40 bg-[var(--attention-soft)] text-[var(--attention-fg)]"
                                              : dangerTone
                                                ? "border-[var(--danger)]/40 bg-[var(--danger-soft)] text-[var(--danger-fg)]"
                                                : "border-[var(--border)] bg-[var(--surface)] text-[var(--ink-2)]"
                                          }`}
                                        >
                                          <ExecutorLogo executor={h.Harness} size="xs" variant="glyph" muted={!online || dangerTone} />
                                          <span className="font-medium">{disp}</span>
                                          {warnTone || dangerTone ? (
                                            <span className="text-[10px]">{meta.label}</span>
                                          ) : (
                                            <span className="font-mono text-[10.5px] tabular-nums text-[var(--ink-3)]">{count}</span>
                                          )}
                                        </span>
                                      );
                                    })
                                  )}
                                </div>
                              </td>
                              <td className="py-3 pr-3">
                                <div className="flex max-w-[240px] flex-wrap gap-1">
                                  {labels.slice(0, 3).map(([k, v]) => (
                                    <span
                                      key={k}
                                      title={`${k}=${v}`}
                                      className="max-w-[160px] truncate rounded bg-[var(--sunken)] px-1.5 py-0.5 font-mono text-[10.5px] text-[var(--ink-2)]"
                                    >
                                      {k === "alias" ? t`也叫 ${v}` : `${k}=${v}`}
                                    </span>
                                  ))}
                                  {labels.length > 3 && (
                                    <span className="rounded bg-[var(--sunken)] px-1.5 py-0.5 text-[10.5px] text-[var(--ink-3)]">
                                      +{labels.length - 3}
                                    </span>
                                  )}
                                </div>
                              </td>
                              <td className="hidden whitespace-nowrap py-3 pr-3 text-[12px] text-[var(--ink-3)] lg:table-cell">
                                {formatRelativeTime(n.LastSeenAt)}
                              </td>
                              <td className="whitespace-nowrap py-3 text-right" onClick={(e) => e.stopPropagation()}>
                                <div className="inline-flex items-center gap-1.5">
                                  <Button
                                    variant="secondary"
                                    size="sm"
                                    icon={<RefreshCw className={`size-3 ${refreshingId === n.ID ? "animate-spin" : ""}`} strokeWidth={1.75} />}
                                    disabled={!online || refreshingId === n.ID}
                                    onClick={() => refreshMut.mutate(n.ID)}
                                  >{t`刷新目录`}</Button>
                                  <IconButton
                                    label={t`删除设备 ${n.Name}`}
                                    size="sm"
                                    onClick={() => setDeleteTarget(n)}
                                    icon={<Trash2 className="size-3.5" strokeWidth={1.75} />}
                                  />
                                  <ChevronRight className="size-4 text-[var(--ink-3)]" strokeWidth={1.75} />
                                </div>
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>

                  {/* Mobile stacked cards */}
                  <div className="flex flex-col gap-2.5 md:hidden">
                    {filtered.map((n: NodeInfo) => {
                      const online = n.Status === "online";
                      return (
                        <div
                          key={n.ID}
                          onClick={() => navigate(`/nodes/${encodeURIComponent(n.ID)}`)}
                          className="flex cursor-pointer flex-col gap-2 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3"
                        >
                          <div className="flex items-center justify-between gap-2">
                            <div className="min-w-0">
                              <div className="truncate font-semibold">{n.Name}</div>
                              <div className="font-mono text-[11px] text-[var(--ink-3)]">{t`正在做 ${n.ActiveSlots ?? 0}/${n.SlotCap ?? slotCap} · ${formatRelativeTime(n.LastSeenAt)}`}
                              </div>
                              <NodeVersion node={n} alex={alex} />
                            </div>
                            <NodeState node={n} />
                          </div>
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex flex-wrap gap-1.5">
                              {(n.Harnesses ?? []).map((h) => {
                                const meta = healthBadgeMeta(h.Health, online, h.Status);
                                const warnTone = online && meta.tone === "warning";
                                const dangerTone = online && meta.tone === "danger";
                                const disp = HARNESS_DISPLAY[h.Harness]?.label ?? h.Harness;
                                return (
                                  <span
                                    key={h.Harness}
                                    title={`${disp}: ${meta.label}`}
                                    className={`inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-[11px] ${
                                      warnTone
                                        ? "border-[var(--attention)]/40 bg-[var(--attention-soft)] text-[var(--attention-fg)]"
                                        : dangerTone
                                          ? "border-[var(--danger)]/40 bg-[var(--danger-soft)] text-[var(--danger-fg)]"
                                          : "border-[var(--border)] bg-[var(--card)]"
                                    }`}
                                  >
                                    <ExecutorLogo executor={h.Harness} size="xs" variant="glyph" muted={!online || dangerTone} />
                                    <span className="font-mono text-[10.5px]">
                                      {warnTone || dangerTone ? meta.label : (h.Capabilities?.catalog?.models?.length ?? 0)}
                                    </span>
                                  </span>
                                );
                              })}
                            </div>
                            <div className="ml-auto flex shrink-0 items-center gap-1.5" onClick={(e) => e.stopPropagation()}>
                              <Button
                                variant="secondary"
                                size="sm"
                                disabled={!online || refreshingId === n.ID}
                                icon={<RefreshCw className={`size-3 ${refreshingId === n.ID ? "animate-spin" : ""}`} strokeWidth={1.75} />}
                                onClick={() => refreshMut.mutate(n.ID)}
                              >{t`刷新`}</Button>
                              <IconButton
                                label={t`删除设备 ${n.Name}`}
                                size="sm"
                                onClick={() => setDeleteTarget(n)}
                                icon={<Trash2 className="size-3.5" strokeWidth={1.75} />}
                              />
                            </div>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </>
              )}
            </CardContent>
          </Card>
        </div>
      </div>

      <PairNodeDialog
        open={pairOpen}
        onOpenChange={setPairOpen}
        pairing={pairing}
        nodes={nodes}
      />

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
