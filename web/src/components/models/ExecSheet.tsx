import { coverage, price } from "@/lib/usageCost";
import { t } from "@lingui/core/macro";
import { ChevronDown, ChevronUp, Monitor, RefreshCw, Search, X } from "lucide-react";
import { useEffect, useState } from "react";
import type { HarnessUsage, NodeInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import {
  formatRelativeTime,
  formatTokens,
  harnessDisplayName,
  healthBadgeMeta,
  healthNote,
  resolveCatalog,
} from "./modelUtils";

interface Props {
  harness: string | null;
  onClose: () => void;
  nodes: NodeInfo[];
  usage?: HarnessUsage;
  onRefreshAll: () => void;
  refreshing: boolean;
  onOpenCatalog: (harness: string) => void;
}

export function ExecSheet({
  harness,
  onClose,
  nodes,
  usage,
  onRefreshAll,
  refreshing,
  onOpenCatalog,
}: Props) {
  const [showAllModels, setShowAllModels] = useState(false);

  useEffect(() => {
    setShowAllModels(false);
  }, [harness]);

  useEffect(() => {
    if (!harness) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [harness, onClose]);

  if (!harness) return null;

  const catalog = resolveCatalog(nodes, "", harness);
  const models = catalog?.models ?? [];
  const visibleModels = showAllModels ? models : models.slice(0, 12);
  const efforts = catalog?.supported_efforts ?? [];

  const nodeRows = nodes.map((n) => {
    const nh = (n.Harnesses ?? []).find((h) => h.Harness === harness);
    return { node: n, harness: nh };
  });

  const onlineInstalled = nodeRows.filter((r) => r.node.Status === "online" && r.harness).length;

  return (
    <div
      className="fixed inset-0 z-40 flex justify-end bg-black/30"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <aside
        className="alex-sheet-panel flex h-full w-full max-w-[460px] flex-col border-l border-[var(--border)] bg-[var(--card)] shadow-[var(--elev-popover)]"
        aria-label={t`${harnessDisplayName(harness)} 执行器详情`}
      >
        <div className="flex shrink-0 items-center justify-between gap-3 border-b border-[var(--hairline)] px-5 py-3.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <ExecutorLogo executor={harness} size="md" variant="tile" />
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <h2 className="m-0 truncate text-[14.5px] font-semibold">{harnessDisplayName(harness)}</h2>
                <span className="rounded bg-[var(--fill)] px-1.5 py-0.5 font-mono text-[10.5px] text-[var(--ink-3)]">{harness}</span>
              </div>
              <div className="text-[11.5px] text-[var(--ink-3)]">
                {t`${onlineInstalled}/${nodes.length} 台设备在线可用 · ${models.length} 个模型`}</div>
            </div>
          </div>
          <IconButton
            label={t`关闭抽屉`}
            size="sm"
            onClick={onClose}
            icon={<X className="size-4" strokeWidth={1.75} />}
          />
        </div>

        <div className="flex flex-1 flex-col gap-5 overflow-y-auto px-5 py-4">
          {/* Per-node health */}
          <section className="flex flex-col gap-2">
            <div className="text-[11.5px] font-semibold text-[var(--ink-3)]">{t`各设备安装与熔断状态`}</div>
            <div className="divide-y divide-[var(--hairline)] rounded-lg border border-[var(--border)] bg-[var(--surface)]">
              {nodeRows.length === 0 ? (
                <div className="px-3 py-3 text-[12px] text-[var(--ink-3)]">{t`暂无已配对设备。`}</div>
              ) : (
                nodeRows.map(({ node, harness: nh }) => {
                  const online = node.Status === "online";
                  const meta = nh ? healthBadgeMeta(nh.Health, online, nh.Status) : { label: online ? t`未安装` : t`离线`, tone: "neutral" as const };
                  const catCount = nh?.Capabilities?.catalog?.models?.length ?? 0;
                  return (
                    <div key={node.ID} className="flex items-center justify-between gap-2 px-3 py-2.5 text-[12.5px]">
                      <div className="flex min-w-0 items-center gap-2">
                        <Monitor className="size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                        <div className="min-w-0">
                          <div className="truncate font-medium">{node.Name}</div>
                          <div className="truncate font-mono text-[11px] text-[var(--ink-3)]">
                            {nh ? t`${nh.Version || "ready"} · ${catCount} 模型` : t`未探测到此 CLI`}
                            {nh && healthNote(nh) ? ` · ${healthNote(nh)}` : ""}
                          </div>
                        </div>
                      </div>
                      <Badge size="sm" tone={meta.tone} dot>{meta.label}</Badge>
                    </div>
                  );
                })
              )}
            </div>
          </section>

          {/* Effort chips */}
          <section className="flex flex-col gap-2">
            <div className="text-[11.5px] font-semibold text-[var(--ink-3)]">{t`支持的推理强度 (Effort)`}</div>
            <div className="flex flex-wrap gap-1.5">
              {efforts.length === 0 ? (
                <span className="text-[12px] text-[var(--ink-3)]">{t`跟随 CLI 默认`}</span>
              ) : (
                efforts.map((eff) => (
                  <span
                    key={eff}
                    className={`rounded-md border px-2 py-0.5 font-mono text-[11.5px] ${
                      eff === catalog?.default_effort
                        ? "border-[var(--border-strong)] bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                        : "border-[var(--border)] bg-[var(--surface)] text-[var(--ink-2)]"
                    }`}
                  >
                    {eff}
                    {eff === catalog?.default_effort ? t` · 默认` : ""}
                  </span>
                ))
              )}
            </div>
          </section>

          {/* Usage summary */}
          <section className="flex flex-col gap-2">
            <div className="text-[11.5px] font-semibold text-[var(--ink-3)]">{t`累计使用与缓存命中`}</div>
            <div className="grid grid-cols-3 gap-2">
              <div className="rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 py-2">
                <div className="text-[11px] text-[var(--ink-3)]">{t`用量记录`}</div>
                <div className="mt-0.5 font-mono text-[15px] font-semibold tabular-nums">{usage?.runs ?? 0}</div>
              </div>
              <div className="rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 py-2">
                <div className="text-[11px] text-[var(--ink-3)]">{t`缓存读取`}</div>
                <div className="mt-0.5 font-mono text-[15px] font-semibold tabular-nums">{formatTokens(usage?.cached_tokens ?? 0)}</div>
              </div>
              <div className="rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 py-2">
                <div className="text-[11px] text-[var(--ink-3)]">{t`估算花费`}</div>
                <div className="mt-0.5 font-mono text-[15px] font-semibold tabular-nums">
                  {price(usage)}
                  {coverage(usage) && <div className="font-sans text-[11px] leading-snug text-[var(--ink-3)]">{coverage(usage)}</div>}
                </div>
              </div>
            </div>
          </section>

          {/* Models list */}
          <section className="flex flex-col gap-2">
            <div className="flex items-center justify-between gap-2">
              <span className="text-[11.5px] font-semibold text-[var(--ink-3)]">{t`可用模型目录 (${models.length})`}</span>
              <Button
                variant="ghost"
                size="sm"
                icon={<Search className="size-3.5" strokeWidth={1.75} />}
                onClick={() => onOpenCatalog(harness)}
              >{t`打开完整搜索目录`}</Button>
            </div>
            <div className="divide-y divide-[var(--hairline)] rounded-lg border border-[var(--border)] bg-[var(--surface)]">
              {visibleModels.length === 0 ? (
                <div className="px-3 py-4 text-[12px] text-[var(--ink-3)]">{t`暂未探测到模型目录，可点击下方按钮全部设备刷新。`}</div>
              ) : (
                visibleModels.map((m) => (
                  <div key={m.id} className="flex items-center justify-between gap-2 px-3 py-2 text-[12px]">
                    <span className="min-w-0 truncate font-mono text-[11.5px]">{m.id}</span>
                    <div className="flex shrink-0 items-center gap-1.5">
                      {m.is_default && <Badge size="sm" tone="info">{t`默认`}</Badge>}
                      {m.default_effort && (
                        <span className="font-mono text-[10.5px] text-[var(--ink-3)]">{m.default_effort}</span>
                      )}
                    </div>
                  </div>
                ))
              )}
            </div>
            {models.length > 12 && (
              <Button
                variant="secondary"
                size="sm"
                icon={showAllModels ? <ChevronUp className="size-3.5" strokeWidth={1.75} /> : <ChevronDown className="size-3.5" strokeWidth={1.75} />}
                onClick={() => setShowAllModels((v) => !v)}
              >
                {showAllModels ? t`收起多余模型` : t`展开其余 ${models.length - 12} 个模型`}
              </Button>
            )}
          </section>

          {/* Technical facts */}
          <section className="flex flex-col gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--sunken)]/60 p-3 text-[11.5px]">
            <div className="font-semibold text-[var(--ink-2)]">{t`探测与熔断技术参数`}</div>
            <div className="flex justify-between gap-2">
              <span className="text-[var(--ink-3)]">probeSource</span>
              <span className="font-mono">{catalog?.source || "—"}</span>
            </div>
            <div className="flex justify-between gap-2">
              <span className="text-[var(--ink-3)]">updatedAt</span>
              <span className="font-mono">{formatRelativeTime(catalog?.updated_at)}</span>
            </div>
            <div className="flex justify-between gap-2">
              <span className="text-[var(--ink-3)]">breakerKey</span>
              <span className="font-mono">Node × Harness</span>
            </div>
          </section>
        </div>

        <div className="flex shrink-0 items-center justify-between gap-2 border-t border-[var(--hairline)] px-5 py-3">
          <Button
            variant="secondary"
            size="sm"
            icon={<RefreshCw className={`size-3.5 ${refreshing ? "animate-spin" : ""}`} strokeWidth={1.75} />}
            disabled={refreshing}
            onClick={onRefreshAll}
          >{t`全部设备刷新`}</Button>
          <Button variant="ghost" size="sm" onClick={onClose}>{t`关闭`}</Button>
        </div>
      </aside>
    </div>
  );
}
