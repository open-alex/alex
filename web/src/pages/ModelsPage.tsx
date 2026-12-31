import { coverage, price } from "@/lib/usageCost";
import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronRight, RefreshCw, Search } from "lucide-react";
import { useMemo, useState } from "react";
import "@/styles/graphite.css";
import "./preferences.css";
import { PageHead } from "@/components/shell/PageHead";
import { isUnread, Unread } from "@/components/Unread";
import { api, type HarnessUsage, type ModelTier, type NodeInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { CapabilitiesMatrixCard } from "@/components/models/CapabilitiesMatrixCard";
import { ClassifierRow } from "@/components/models/ClassifierPanel";
import { CatalogDialog } from "@/components/models/CatalogDialog";
import { ExecSheet } from "@/components/models/ExecSheet";
import {
  effortShort,
  formatTokens,
  harnessDisplayName,
  healthBadgeMeta,
  modelSupport,
  resolveCandidateModelLabel,
  resolveCatalog,
} from "@/components/models/modelUtils";
import { AvailabilityPanel } from "@/components/models/AvailabilityPanel";
import { useAvailability } from "@/components/models/availability";
import { ModelDefaults, ModelExceptions } from "@/components/models/ModelDefaults";
import { TierSheet } from "@/components/models/TierSheet";

function candidateNodeLabels(allowedIds: string[] | null | undefined, nodes: NodeInfo[]): string {
  if (!allowedIds || allowedIds.length === 0) return "";
  return allowedIds
    .map((id) => nodes.find((n) => n.ID === id || n.Name === id)?.Name ?? id)
    .join(" / ");
}

export function ModelsPage() {
  const qc = useQueryClient();
  const nodesQ = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const tiersQ = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });

  const [execHarness, setExecHarness] = useState<string | null>(null);
  const [editingTier, setEditingTier] = useState<ModelTier | null>(null);
  const [catalogOpen, setCatalogOpen] = useState(false);
  const [catalogHarness, setCatalogHarness] = useState<string | undefined>(undefined);
  const [refreshMsg, setRefreshMsg] = useState<string | null>(null);

  const devices = nodesQ.data ?? [];
  const available = useAvailability(devices);
  const { nodes, harnesses } = available;
  const tiers = tiersQ.data?.tiers ?? [];
  const usageList = tiersQ.data?.harness_usage ?? [];
  const onlineNodes = useMemo(() => nodes.filter((n) => n.Status === "online"), [nodes]);

  const usageByHarness = useMemo(() => {
    const map = new Map<string, HarnessUsage>();
    for (const u of usageList) map.set(u.harness, u);
    return map;
  }, [usageList]);

  const refreshAllMut = useMutation({
    mutationFn: async () => {
      const targets = nodes.filter((n) => n.Status === "online");
      let ok = 0;
      for (const n of targets) {
        try {
          await api.refreshNodeCatalog(n.ID);
          ok++;
        } catch {
          // keep refreshing others
        }
      }
      return { ok, total: targets.length };
    },
    onSuccess: ({ ok, total }) => {
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["tiers"] });
      setRefreshMsg(t`已刷新 ${ok}/${total} 台在线设备目录`);
      window.setTimeout(() => setRefreshMsg(null), 2600);
    },
  });

  // 起标题的不一定是主选：每问一次要多花很多的会跳过。
  const namer = tiersQ.data?.titles_by;
  const titles = !tiersQ.data
    ? ""
    : namer
      ? t`起标题时，你在新对话里说的头三句和回答的开头会发给 ${harnessDisplayName(namer.harness)} · ${resolveCandidateModelLabel(namer, nodes)}。Alex 替项目提交前，你就那处改动说过的话、回答的开头、改到的文件名和仓库最近几条提交说明也会发给它，用来写提交说明；没开分类器时，还用来看你是不是要先别提交。`
      : t`这一档里现在没有适合起标题的执行器，新对话先用你说的第一句当标题`;

  const tierStates = tiers.map(tier => {
    const preview = tiersQ.data?.preview?.[tier.id];
    const on = nodes.find(n => n.ID === preview?.node);
    const avail = !preview?.candidate ? { tone: "danger" as const, label: t`暂无可用` }
      : preview.fallback ? { tone: "warning" as const, label: t`使用备用模型` }
      : on && modelSupport(on, preview.candidate) !== "yes" ? { tone: "warning" as const, label: t`待核实` }
      : { tone: "success" as const, label: t`主选可用` };
    return { tier, avail };
  });

  return (
    <div className="graphite-page preferences-page models-page flex min-h-0 min-w-0 flex-1 flex-col">
      <PageHead path="/models" name={t`模型与执行器`}>
        <Button
          variant="secondary"
          size="sm"
          disabled={!harnesses.length}
          icon={<Search className="size-3.5" strokeWidth={1.75} />}
          onClick={() => {
            setCatalogHarness(harnesses[0]);
            setCatalogOpen(true);
          }}
        >
          <span className="hidden sm:inline">{t`完整模型目录`}</span>
          <span className="sm:hidden">{t({ message: "目录", context: "模型" })}</span>
        </Button>
        <Button
          variant="secondary"
          size="sm"
          icon={<RefreshCw className={`size-3.5 ${refreshAllMut.isPending ? "animate-spin" : ""}`} strokeWidth={1.75} />}
          disabled={refreshAllMut.isPending || onlineNodes.length === 0}
          onClick={() => refreshAllMut.mutate()}
        >
          <span className="hidden sm:inline">{t`全部设备刷新`}</span>
          <span className="sm:hidden">{t`刷新`}</span>
        </Button>
      </PageHead>

      <div className="page-body">
        <div className="preferences-body mx-auto flex max-w-[1120px] flex-col gap-5">
          {refreshMsg && <Badge size="sm" tone="success" dot>{refreshMsg}</Badge>}
          {[nodesQ, tiersQ].some(isUnread) ? (
            <Unread of={[nodesQ, tiersQ]} />
          ) : nodesQ.isLoading || tiersQ.isLoading ? (
            <div className="flex items-center gap-2 py-6 text-[var(--ink-3)]">
              <Spinner size={14} />{" "}{t`正在加载设备矩阵与多层模型配置…`}</div>
          ) : (
            <>
              {tiersQ.data && tiers.length > 0 && <ModelDefaults data={tiersQ.data} nodes={nodes} manage={setEditingTier} />}
              <details>
                <summary className="cursor-pointer px-1 text-[13px] font-semibold">{t`高级设置`}</summary>
                <div className="mt-3">
                  <Card>
                    <CardHeader
                      title={t`多层模型档位`}
                      description={t`点击任意档位配置名称、是否设为默认、以及有序的主选 / 备用候选链。`}
                    />
                    <CardContent>
                      <div className="divide-y divide-[var(--hairline)]">
                        {tierStates.map(({ tier, avail }) => {
                          const primary = tier.candidates[0];
                          const backups = tier.candidates.slice(1);
                          return (
                            <button
                              key={tier.id}
                              type="button"
                              onClick={() => setEditingTier(tier)}
                              data-tier-row={tier.id}
                              className="flex w-full flex-wrap items-center justify-between gap-3 py-3 text-left transition-colors first:pt-0 last:pb-0 hover:bg-[var(--fill)]/50"
                            >
                              <div className="min-w-0 flex-1">
                                <div className="flex flex-wrap items-center gap-2">
                                  <span className="text-[13.5px] font-semibold text-[var(--ink)]">{tier.name}</span>
                                  <span className="font-mono text-[11px] text-[var(--ink-3)]">{tier.id}</span>
                                  {tier.is_default && <Badge size="sm" tone="info">{t`默认`}</Badge>}
                                  <Badge size="sm" tone={avail.tone} dot>{avail.label}</Badge>
                                </div>
                                <div className="mt-0.5 text-[12px] text-[var(--ink-3)]">{tier.description}</div>
                                {tier.candidates.some(available.blocked) && <div className="text-[12px] text-[var(--attention-fg)]">{t`派发时跳过已移除的候选。`}</div>}
                                {tier.id === "fast" && titles && <div className="mt-0.5 text-[12px] text-[var(--ink-2)]">{titles}</div>}
                                <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[11.5px]">
                                  {primary && (
                                    <span className="inline-flex flex-wrap items-center gap-1.5 rounded-md border border-[var(--border-strong)] bg-[var(--surface)] px-2 py-1 text-[11.5px] text-[var(--ink)]">
                                      <ExecutorLogo executor={primary.harness} size="xs" variant="glyph" />
                                      <span className="font-medium">{t`主选`}</span>
                                      <span>{harnessDisplayName(primary.harness)}</span>
                                      <span className="text-[var(--ink-3)]">·</span>
                                      <span className="font-mono">{resolveCandidateModelLabel(primary, nodes)}</span>
                                      <span className="text-[var(--ink-3)]">·</span>
                                      <span>{effortShort(primary.effort)}</span>
                                      {candidateNodeLabels(primary.allowed_node_ids, nodes) && (
                                        <span className="rounded bg-[var(--sunken)] px-1.5 py-0.5 text-[10.5px] text-[var(--ink-2)]">
                                          {candidateNodeLabels(primary.allowed_node_ids, nodes)}
                                        </span>
                                      )}
                                    </span>
                                  )}
                                  {backups.map((b, bi) => {
                                    const bScope = candidateNodeLabels(b.allowed_node_ids, nodes);
                                    return (
                                      <span
                                        key={bi}
                                        className="inline-flex flex-wrap items-center gap-1.5 rounded-md border border-[var(--border)] bg-transparent px-2 py-1 text-[11px] text-[var(--ink-3)]"
                                      >
                                        <ExecutorLogo executor={b.harness} size="xs" variant="glyph" muted />
                                        <span>{t`备#${bi + 2}`}</span>
                                        <span>{harnessDisplayName(b.harness)}</span>
                                        <span>·</span>
                                        <span className="font-mono">{b.model || t`默认`}</span>
                                        <span>·</span>
                                        <span>{effortShort(b.effort)}</span>
                                        {bScope && (
                                          <span className="rounded bg-[var(--sunken)] px-1.5 py-0.5 text-[10px] text-[var(--ink-2)]">
                                            {bScope}
                                          </span>
                                        )}
                                      </span>
                                    );
                                  })}
                                </div>
                              </div>
                              <ChevronRight className="size-4 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                            </button>
                          );
                        })}
                        <ModelExceptions tiers={tiers} nodes={nodes} />
                      </div>
                    </CardContent>
                  </Card>

                </div>
              </details>
              <AvailabilityPanel nodes={devices} tiers={tiers} />
              <Card><CardContent><ClassifierRow nodes={nodes} /></CardContent></Card>
              {/* 2. Node × Harness Availability Matrix */}
              <Card>
                <CardHeader
                  title={t`设备 × 执行器可用矩阵`}
                  description={t`点任意一格看设备状态和模型。需要在所有设备上移除或恢复，请展开上方的管理选项。`}
                />
                <CardContent>
                  {nodes.length === 0 ? (
                    <div className="py-4 text-[12.5px] text-[var(--ink-3)]">{t`尚未配对设备，请先在「设备」页面配对设备。`}</div>
                  ) : (
                    <>
                    {/* Desktop matrix table */}
                    <div className="hidden overflow-x-auto md:block">
                      <table className="w-full min-w-[580px] border-separate border-spacing-1.5 text-[12.5px]">
                        <thead>
                          <tr>
                            <th className="w-[140px] px-2 pb-1 text-left text-[11.5px] font-medium whitespace-nowrap text-[var(--ink-3)]">{t`设备`}</th>
                            {harnesses.map((h) => {
                              const disp = harnessDisplayName(h);
                              return (
                                <th key={h} className="px-2 pb-1 text-left text-[11.5px] font-medium text-[var(--ink-2)]">
                                  <span className="inline-flex items-center gap-1.5">
                                    <ExecutorLogo executor={h} size="sm" variant="glyph" />
                                    <span>{disp}</span>
                                  </span>
                                </th>
                              );
                            })}
                          </tr>
                        </thead>
                        <tbody>
                          {nodes.map((node: NodeInfo) => {
                            const online = node.Status === "online";
                            return (
                              <tr key={node.ID}>
                                <td className="rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 py-2">
                                  <div className="flex items-center gap-2">
                                    <span
                                      className="size-2 shrink-0 rounded-full"
                                      style={{ background: online ? "var(--success)" : "var(--ink-3)" }}
                                    />
                                    <div className="min-w-0">
                                      <div className="truncate font-medium">{node.Name}</div>
                                      <div className="text-[11px] whitespace-nowrap text-[var(--ink-3)]">
                                        {online ? t`正在做 ${node.ActiveSlots ?? 0}/${node.SlotCap ?? 2}` : t`离线`}
                                      </div>
                                    </div>
                                  </div>
                                </td>
                                {harnesses.map((h) => {
                                  const nh = (node.Harnesses ?? []).find((x) => x.Harness === h);
                                  const count = nh?.Capabilities?.catalog?.models?.length ?? 0;
                                  const health = nh?.Health;
                                  const st = health?.state ?? "healthy";

                                  if (!online) {
                                    return (
                                      <td
                                        key={h}
                                        className="alex-matrix-offline cursor-pointer rounded-lg border border-[var(--border)] px-3 py-2 text-[var(--ink-3)] transition-colors hover:border-[var(--border-strong)]"
                                        onClick={() => setExecHarness(h)}
                                      >
                                        <div className="text-[12px] font-medium">{t`设备离线`}</div>
                                        <div className="text-[11px]">{nh ? t`${count} 模型（缓存）` : t`未知`}</div>
                                      </td>
                                    );
                                  }
                                  if (!nh) {
                                    return (
                                      <td
                                        key={h}
                                        className="cursor-pointer rounded-lg border border-dashed border-[var(--border-strong)] bg-transparent px-3 py-2 text-[var(--ink-3)] transition-colors hover:bg-[var(--fill)]"
                                        onClick={() => setExecHarness(h)}
                                      >
                                        <div className="text-[12px]">{t`未安装`}</div>
                                        <div className="text-[11px]">{t`此设备未探测到`}</div>
                                      </td>
                                    );
                                  }
                                  const cellMeta = healthBadgeMeta(health, true, nh.Status);
                                  const cellStyle =
                                    cellMeta.tone === "warning"
                                      ? "border-[var(--attention)]/35 bg-[var(--attention-soft)]"
                                      : cellMeta.tone === "danger" || st === "unavailable"
                                        ? "border-[var(--danger)]/35 bg-[var(--danger-soft)]"
                                        : "border-[var(--border)] bg-[var(--card)] hover:border-[var(--border-strong)]";

                                  return (
                                    <td
                                      key={h}
                                      className={`cursor-pointer rounded-lg border px-3 py-2 transition-colors ${cellStyle}`}
                                      onClick={() => setExecHarness(h)}
                                    >
                                      <div className="flex items-center justify-between gap-2 whitespace-nowrap">
                                        <Badge size="sm" tone={cellMeta.tone} dot>{cellMeta.label}</Badge>
                                        <span className="font-mono text-[11px] tabular-nums whitespace-nowrap text-[var(--ink-3)]">{t`${count} 模型`}</span>
                                      </div>
                                      <div className="mt-1 truncate font-mono text-[11px] text-[var(--ink-2)]">
                                        {nh.defaultRemoved ? t`请手选模型` : nh.Capabilities?.catalog?.default_model || nh.Version || t`CLI 默认`}
                                      </div>
                                    </td>
                                  );
                                })}
                              </tr>
                            );
                          })}
                        </tbody>
                      </table>
                    </div>

                    {/* Mobile stacked per-node cards (no horizontal slicing) */}
                    <div className="flex flex-col gap-3 md:hidden">
                      {nodes.map((node: NodeInfo) => {
                        const online = node.Status === "online";
                        return (
                          <div key={node.ID} className="rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3">
                            <div className="mb-2.5 flex items-center justify-between gap-2">
                              <div className="flex min-w-0 items-center gap-2">
                                <span
                                  className="size-2 shrink-0 rounded-full"
                                  style={{ background: online ? "var(--success)" : "var(--ink-3)" }}
                                />
                                <span className="truncate font-semibold">{node.Name}</span>
                              </div>
                              <span className="shrink-0 font-mono text-[11px] text-[var(--ink-3)]">
                                {online ? t`正在做 ${node.ActiveSlots ?? 0}/${node.SlotCap ?? 2}` : t`离线`}
                              </span>
                            </div>
                            <div className="flex flex-col gap-1.5">
                              {harnesses.map((h) => {
                                const nh = (node.Harnesses ?? []).find((x) => x.Harness === h);
                                const count = nh?.Capabilities?.catalog?.models?.length ?? 0;
                                const cellMeta = !online
                                  ? { label: t`离线`, tone: "neutral" as const }
                                  : !nh
                                    ? { label: t`未安装`, tone: "neutral" as const }
                                    : healthBadgeMeta(nh.Health, true, nh.Status);
                                return (
                                  <button
                                    key={h}
                                    type="button"
                                    onClick={() => setExecHarness(h)}
                                    className="flex w-full items-center justify-between gap-2 rounded-lg border border-[var(--border)] bg-[var(--card)] px-2.5 py-2 text-left text-[12px]"
                                  >
                                    <div className="flex min-w-0 items-center gap-2">
                                      <ExecutorLogo
                                        executor={h}
                                        size="sm"
                                        variant="glyph"
                                        muted={!online || !nh}
                                      />
                                      <div className="min-w-0">
                                        <div className="font-medium text-[var(--ink)]">{harnessDisplayName(h)}</div>
                                        <div className="truncate font-mono text-[11px] text-[var(--ink-3)]">
                                          {nh ? (nh.Capabilities?.catalog?.default_model || t`${count} 模型`) : t`此设备未探测到`}
                                        </div>
                                      </div>
                                    </div>
                                    <div className="flex shrink-0 items-center gap-1.5">
                                      {nh && online && (
                                        <span className="font-mono text-[10.5px] tabular-nums text-[var(--ink-3)]">{count}</span>
                                      )}
                                      <Badge size="sm" tone={cellMeta.tone} dot>{cellMeta.label}</Badge>
                                    </div>
                                  </button>
                                );
                              })}
                            </div>
                          </div>
                        );
                      })}
                    </div>
                    </>
                  )}
                </CardContent>
              </Card>

              {/* 3. Executor summary cards */}
              <section className="flex flex-col gap-2.5">
                <h2 className="m-0 px-0.5 text-[13px] font-semibold text-[var(--ink-2)]">{t`执行器概览`}</h2>
                <div className="executor-list grid grid-cols-1 items-stretch gap-3 md:grid-cols-2 lg:grid-cols-3">
                  {harnesses.map((h) => {
                    const cat = resolveCatalog(nodes, "", h);
                    const usage = usageByHarness.get(h);
                    const installedNodes = onlineNodes.filter((n) => (n.Harnesses ?? []).some((x) => x.Harness === h));
                    const installedOnline = installedNodes.length;
                    const readyOnline = installedNodes.filter((n) => {
                      const nh = (n.Harnesses ?? []).find((x) => x.Harness === h);
                      return nh && (!nh.Status || nh.Status === "ready") && (nh.Health?.state ?? "healthy") === "healthy";
                    }).length;
                    const disp = harnessDisplayName(h);
                    const defaultPairs = installedNodes
                      .map((n) => {
                        const nh = (n.Harnesses ?? []).find((x) => x.Harness === h);
                        return { nodeName: n.Name, defModel: nh?.Capabilities?.catalog?.default_model || "" };
                      })
                      .filter((x) => x.defModel);
                    const uniqueDefaults = new Set(defaultPairs.map((x) => x.defModel));
                    return (
                      <Card
                        key={h}
                        interactive
                        className="flex cursor-pointer flex-col"
                        onClick={() => setExecHarness(h)}
                      >
                        <CardContent className="flex flex-1 flex-col justify-between gap-3">
                          <div>
                            <div className="flex items-center justify-between gap-2">
                              <div className="flex items-center gap-2.5">
                                <ExecutorLogo executor={h} size="md" variant="tile" muted={installedOnline === 0} />
                                <div className="text-[13.5px] font-semibold leading-tight">{disp}</div>
                              </div>
                              <Badge
                                size="sm"
                                tone={
                                  readyOnline === onlineNodes.length && readyOnline > 0
                                    ? "success"
                                    : readyOnline > 0
                                      ? "warning"
                                      : "neutral"
                                }
                                dot
                              >
                                {t`${readyOnline}/${onlineNodes.length} 就绪`}</Badge>
                            </div>

                            <div className="mt-3 flex flex-wrap items-center gap-2 text-[11.5px] text-[var(--ink-2)]">
                              <span className="rounded bg-[var(--sunken)] px-1.5 py-0.5 font-mono tabular-nums">
                                {t`${cat?.models?.length ?? 0} 模型`}</span>
                              <span className="rounded bg-[var(--sunken)] px-1.5 py-0.5 font-mono tabular-nums">
                                {t`${cat?.supported_efforts?.length ?? 0} 档强度`}</span>
                              {uniqueDefaults.size <= 1 && (
                                <span className="max-w-full truncate font-mono text-[11px] text-[var(--ink-3)]">{available.blocked({ harness: h }) ? t`请手选模型` : t`默认 ${defaultPairs[0]?.defModel || cat?.default_model || "CLI"}`}
                                </span>
                              )}
                            </div>
                            {uniqueDefaults.size > 1 && (
                              <div className="mt-2 flex flex-col gap-0.5 font-mono text-[11px] text-[var(--ink-3)]">
                                {defaultPairs.map((x) => (
                                  <div key={x.nodeName} className="flex items-center gap-1.5">
                                    <span className="shrink-0 text-[var(--ink-2)]">{x.nodeName}:</span>
                                    <span className="min-w-0 break-all">{x.defModel}</span>
                                  </div>
                                ))}
                              </div>
                            )}
                          </div>

                          <div className="grid grid-cols-3 gap-2 border-t border-[var(--hairline)] pt-2.5 text-[11px]">
                            <div>
                              <div className="text-[var(--ink-3)]">{t`用量记录`}</div>
                              <div className="font-mono font-medium tabular-nums">{usage?.runs ?? 0}</div>
                            </div>
                            <div>
                              <div className="text-[var(--ink-3)]">{t`缓存读`}</div>
                              <div className="font-mono font-medium tabular-nums">{formatTokens(usage?.cached_tokens ?? 0)}</div>
                            </div>
                            <div>
                              <div className="text-[var(--ink-3)]">{t`估算`}</div>
                              <div className="font-mono font-medium tabular-nums">
                                {price(usage, 3)}
                                {coverage(usage) && <div className="font-sans text-[11px] leading-snug text-[var(--ink-3)]">{coverage(usage)}</div>}
                              </div>
                            </div>
                          </div>
                        </CardContent>
                      </Card>
                    );
                  })}
                </div>
              </section>

              {/* 6. Unified Permission × Reasoning Effort Translation Matrix */}
              <CapabilitiesMatrixCard />
            </>
          )}
        </div>
      </div>

      <ExecSheet
        harness={execHarness}
        onClose={() => setExecHarness(null)}
        nodes={nodes}
        usage={execHarness ? usageByHarness.get(execHarness) : undefined}
        onRefreshAll={() => refreshAllMut.mutate()}
        refreshing={refreshAllMut.isPending}
        onOpenCatalog={(h) => {
          setCatalogHarness(h);
          setCatalogOpen(true);
        }}
      />

      <TierSheet
        tier={editingTier}
        onClose={() => setEditingTier(null)}
        nodes={devices}
      />

      <CatalogDialog
        harnesses={harnesses}
        open={catalogOpen && !!harnesses.length}
        onOpenChange={setCatalogOpen}
        nodes={nodes}
        initialHarness={catalogHarness}
      />
    </div>
  );
}
