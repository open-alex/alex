import { useQuery } from "@tanstack/react-query";
import { AlertTriangle, Check, Minus } from "lucide-react";
import { useState } from "react";
import { api, type HarnessCapabilityMatrix, type PermissionMode } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";

const PERMISSION_ROWS: Array<{ key: PermissionMode; label: string; desc: string }> = [
  { key: "default", label: "默认询问", desc: "执行受限操作前请求确认" },
  { key: "accept_edits", label: "自动编辑", desc: "工作区改动免确认，命令按策略审批" },
  { key: "plan", label: "只读规划", desc: "仅分析与规划，不直接写文件" },
  { key: "bypass", label: "完全放行", desc: "跳过原生审批提示（高风险）" },
];

const EFFORT_ROWS: Array<{ key: string; label: string }> = [
  { key: "none", label: "关闭 (none)" },
  { key: "low", label: "低 (low)" },
  { key: "medium", label: "中 (medium)" },
  { key: "high", label: "高 (high)" },
  { key: "xhigh", label: "极高 (xhigh)" },
  { key: "max", label: "最高 (max)" },
];

function harnessTitle(h: HarnessCapabilityMatrix): string {
  return HARNESS_DISPLAY[h.harness]?.label ?? h.label ?? h.harness;
}

export function CapabilitiesMatrixCard() {
  const [view, setView] = useState<"all" | "permissions" | "efforts">("all");
  const capQ = useQuery({
    queryKey: ["capabilities"],
    queryFn: api.capabilities,
    staleTime: 60_000,
  });

  const matrix = capQ.data ?? [];
  const showPerms = view === "all" || view === "permissions";
  const showEfforts = view === "all" || view === "efforts";

  return (
    <Card>
      <CardHeader
        title="统一权限 × 推理强度翻译矩阵"
        description="真实展示各执行器对规范权限模式与推理强度的原生映射；不支持的组合如实标注降级。"
        action={
          <SegmentedControl
            size="sm"
            variant="tray"
            value={view}
            onChange={(v) => setView(v as "all" | "permissions" | "efforts")}
            options={[
              { value: "all", label: "全部" },
              { value: "permissions", label: "权限" },
              { value: "efforts", label: "推理" },
            ]}
          />
        }
      />
      <CardContent>
        {capQ.isLoading ? (
          <div className="flex items-center gap-2 py-4 text-[12.5px] text-[var(--ink-3)]">
            <Spinner size={14} /> 正在加载执行器能力矩阵…
          </div>
        ) : capQ.isError ? (
          <div className="rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-2 text-[12.5px] text-[var(--danger-fg)]">
            无法加载能力矩阵：{(capQ.error as Error)?.message || "请求失败"}
          </div>
        ) : matrix.length === 0 ? (
          <div className="py-3 text-[12.5px] text-[var(--ink-3)]">暂无可用执行器翻译数据。</div>
        ) : (
          <>
            {/* Desktop table */}
            <div className="hidden overflow-x-auto md:block">
              <table className="w-full min-w-[680px] border-separate border-spacing-1 text-[12px]">
                <thead>
                  <tr>
                    <th className="w-[172px] px-2.5 pb-2 text-left text-[11.5px] font-medium text-[var(--ink-3)]">
                      规范选项
                    </th>
                    {matrix.map((h) => (
                      <th key={h.harness} className="px-2.5 pb-2 text-left align-bottom font-medium text-[var(--ink)]">
                        <div className="flex items-center gap-2">
                          <ExecutorLogo executor={h.harness} size="sm" variant="tile" />
                          <div className="min-w-0">
                            <div className="truncate text-[12.5px] font-semibold leading-tight">{harnessTitle(h)}</div>
                            <div className="mt-0.5 text-[10.5px] font-normal text-[var(--ink-3)]">
                              {h.supports_mcp ? "支持工具挂载" : "无每会话工具挂载"}
                            </div>
                          </div>
                        </div>
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {showPerms && (
                    <>
                      <tr>
                        <td
                          colSpan={matrix.length + 1}
                          className="px-2.5 pt-1 pb-1 text-[11px] font-semibold tracking-wide text-[var(--ink-3)]"
                        >
                          权限模式 (PermissionMode)
                        </td>
                      </tr>
                      {PERMISSION_ROWS.map((row) => (
                        <tr key={row.key}>
                          <td className="rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 py-2 align-top">
                            <div className="font-medium text-[var(--ink)]">{row.label}</div>
                            <div className="mt-0.5 text-[11px] leading-snug text-[var(--ink-3)]">{row.desc}</div>
                          </td>
                          {matrix.map((h) => {
                            const tr = h.permissions.find((p) => p.canonical === row.key);
                            if (!tr) {
                              return (
                                <td
                                  key={h.harness}
                                  className="rounded-lg border border-dashed border-[var(--border)] px-3 py-2 text-[var(--ink-3)]"
                                >
                                  <Minus className="size-3.5" strokeWidth={1.75} />
                                </td>
                              );
                            }
                            return (
                              <td
                                key={h.harness}
                                className={`rounded-lg border px-3 py-2 align-top ${
                                  tr.degraded
                                    ? "border-[var(--attention)]/35 bg-[var(--attention-soft)]"
                                    : "border-[var(--border)] bg-[var(--card)]"
                                }`}
                              >
                                <div className="flex flex-wrap items-center justify-between gap-1.5">
                                  <code className="break-all font-mono text-[11px] text-[var(--ink)]">
                                    {tr.native_mode}
                                  </code>
                                  {tr.degraded ? (
                                    <Badge size="sm" tone="warning" icon={<AlertTriangle strokeWidth={2} />}>
                                      降级
                                    </Badge>
                                  ) : (
                                    <Check className="size-3.5 shrink-0 text-[var(--success)]" strokeWidth={2} />
                                  )}
                                </div>
                                {tr.note && (
                                  <div className="mt-1 text-[10.5px] leading-snug text-[var(--ink-2)]">{tr.note}</div>
                                )}
                              </td>
                            );
                          })}
                        </tr>
                      ))}
                    </>
                  )}

                  {showEfforts && (
                    <>
                      <tr>
                        <td
                          colSpan={matrix.length + 1}
                          className="px-2.5 pt-3 pb-1 text-[11px] font-semibold tracking-wide text-[var(--ink-3)]"
                        >
                          推理强度 (ReasoningEffort)
                        </td>
                      </tr>
                      {EFFORT_ROWS.map((row) => (
                        <tr key={row.key}>
                          <td className="rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 py-2 align-middle">
                            <span className="font-medium text-[var(--ink)]">{row.label}</span>
                          </td>
                          {matrix.map((h) => {
                            const tr = h.efforts.find((e) => e.canonical === row.key);
                            if (!tr) {
                              return (
                                <td
                                  key={h.harness}
                                  className="rounded-lg border border-dashed border-[var(--border)] px-3 py-2 text-[var(--ink-3)]"
                                >
                                  <Minus className="size-3.5" strokeWidth={1.75} />
                                </td>
                              );
                            }
                            return (
                              <td
                                key={h.harness}
                                className={`rounded-lg border px-3 py-2 align-top ${
                                  tr.degraded
                                    ? "border-[var(--attention)]/35 bg-[var(--attention-soft)]"
                                    : "border-[var(--border)] bg-[var(--card)]"
                                }`}
                              >
                                <div className="flex flex-wrap items-center justify-between gap-1.5">
                                  <code className="font-mono text-[11px] text-[var(--ink)]">
                                    {tr.native || "默认"}
                                  </code>
                                  {tr.degraded ? (
                                    <Badge size="sm" tone="warning">降级 → {tr.native}</Badge>
                                  ) : (
                                    <Check className="size-3.5 shrink-0 text-[var(--success)]" strokeWidth={2} />
                                  )}
                                </div>
                                {tr.note && (
                                  <div className="mt-1 text-[10.5px] leading-snug text-[var(--ink-2)]">{tr.note}</div>
                                )}
                              </td>
                            );
                          })}
                        </tr>
                      ))}
                    </>
                  )}
                </tbody>
              </table>
            </div>

            {/* Mobile stacked cards */}
            <div className="flex flex-col gap-3 md:hidden">
              {matrix.map((h) => (
                <div key={h.harness} className="rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3">
                  <div className="mb-2.5 flex items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <ExecutorLogo executor={h.harness} size="sm" variant="tile" />
                      <div>
                        <div className="text-[13px] font-semibold">{harnessTitle(h)}</div>
                        <div className="text-[10.5px] text-[var(--ink-3)]">
                          {h.supports_mcp ? "支持工具挂载" : "无每会话工具挂载"}
                        </div>
                      </div>
                    </div>
                  </div>
                  {showPerms && (
                    <div className="mb-2.5 flex flex-col gap-1.5">
                      <div className="text-[10.5px] font-semibold text-[var(--ink-3)]">权限模式</div>
                      {PERMISSION_ROWS.map((row) => {
                        const tr = h.permissions.find((p) => p.canonical === row.key);
                        if (!tr) return null;
                        return (
                          <div
                            key={row.key}
                            className={`rounded-lg border px-2.5 py-1.5 text-[11.5px] ${
                              tr.degraded
                                ? "border-[var(--attention)]/35 bg-[var(--attention-soft)]"
                                : "border-[var(--border)] bg-[var(--card)]"
                            }`}
                          >
                            <div className="flex items-center justify-between gap-2">
                              <span className="font-medium text-[var(--ink)]">{row.label}</span>
                              <div className="flex items-center gap-1">
                                <code className="font-mono text-[10.5px] text-[var(--ink-2)]">{tr.native_mode}</code>
                                {tr.degraded && <Badge size="sm" tone="warning">降级</Badge>}
                              </div>
                            </div>
                            {tr.note && <div className="mt-0.5 text-[10.5px] text-[var(--ink-2)]">{tr.note}</div>}
                          </div>
                        );
                      })}
                    </div>
                  )}
                  {showEfforts && (
                    <div className="flex flex-col gap-1">
                      <div className="text-[10.5px] font-semibold text-[var(--ink-3)]">推理强度</div>
                      <div className="flex flex-wrap gap-1.5">
                        {EFFORT_ROWS.map((row) => {
                          const tr = h.efforts.find((e) => e.canonical === row.key);
                          if (!tr) return null;
                          return (
                            <span
                              key={row.key}
                              title={tr.note}
                              className={`inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] ${
                                tr.degraded
                                  ? "border-[var(--attention)]/40 bg-[var(--attention-soft)] text-[var(--attention-fg)]"
                                  : "border-[var(--border)] bg-[var(--card)] text-[var(--ink-2)]"
                              }`}
                            >
                              <span>{row.key}</span>
                              <span className="text-[var(--ink-3)]">→</span>
                              <span className="font-mono">{tr.native || "默认"}</span>
                            </span>
                          );
                        })}
                      </div>
                    </div>
                  )}
                </div>
              ))}
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}
