import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Pencil, RefreshCw, Tag, Trash2 } from "lucide-react";
import { useMemo, useState } from "react";
import { Link, useLocation, useParams } from "wouter";
import { Unread } from "@/components/Unread";
import { api, type HarnessUsage } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Breadcrumb } from "@/components/affect/breadcrumb-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { CodeBlock } from "@/components/affect/code-block-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Select } from "@/components/affect/select-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { ExecutorLogo, HARNESS_DISPLAY, stripAlexDelta } from "@/components/brand/ProductLogo";
import { useAvailability } from "@/components/models/availability";
import { CatalogDialog } from "@/components/models/CatalogDialog";
import { ExecSheet } from "@/components/models/ExecSheet";
import { cannotAsk, formatRelativeTime, healthBadgeMeta, healthNote, unrestrictedHere } from "@/components/models/modelUtils";
import { DeleteNodeDialog } from "@/components/nodes/DeleteNodeDialog";
import { NodeState, NodeVersion } from "@/components/nodes/NodeVersion";

function labelsToText(labels: Record<string, string> | null): string {
  return Object.entries(labels ?? {})
    .map(([k, v]) => `${k}=${v}`)
    .join(",");
}

function parseLabels(raw: string): Record<string, string> | null {
  if (!raw.trim()) return {};
  const out: Record<string, string> = Object.create(null);
  for (const part of raw.split(",")) {
    const idx = part.indexOf("=");
    const key = part.slice(0, idx).trim();
    if (idx < 1 || !key || key in out) return null;
    out[key] = part.slice(idx + 1).trim();
  }
  return out;
}

/** 别名存在 alias 标签里，可以有几个。标签之间用逗号隔开，所以别名之间用顿号。 */
function withAlias(labels: Record<string, string> | null, alias: string): Record<string, string> {
  const { alias: _, ...rest } = labels ?? {};
  const names = alias.split(/[、,，;；]/).map((name) => name.trim()).filter(Boolean);
  return names.length ? { ...rest, alias: names.join("、") } : rest;
}

function sessionStatusMeta(status: string | undefined, online: boolean): {
  label: string;
  tone: "info" | "warning" | "success" | "danger" | "neutral";
} {
  switch (status) {
    case "running":
      return online ? { label: t`运行中`, tone: "info" } : { label: t`还不知道做到哪了`, tone: "warning" };
    case "waiting_approval":
      return { label: t`待审批`, tone: "warning" };
    case "paused_quota":
      return { label: t`额度暂停`, tone: "warning" };
    case "completed":
      return { label: t`已完成`, tone: "success" };
    case "failed":
      return { label: t`失败`, tone: "danger" };
    case "outcome_unknown":
      return { label: t`结果未知`, tone: "warning" };
    case "interrupted":
      return { label: t`已停止`, tone: "neutral" };
    case "detached_external":
      return { label: t`已接管`, tone: "neutral" };
    default:
      return { label: status || t`待命`, tone: "neutral" };
  }
}

export function NodeDetailPage() {
  const { nodeId } = useParams<{ nodeId: string }>();
  const [, navigate] = useLocation();
  const qc = useQueryClient();

  const [tab, setTab] = useState<"overview" | "tech">("overview");
  const [labelDlgOpen, setLabelDlgOpen] = useState(false);
  const [renameDlgOpen, setRenameDlgOpen] = useState(false);
  const [deleteDlgOpen, setDeleteDlgOpen] = useState(false);
  const [labelsInput, setLabelsInput] = useState("");
  const parsedLabels = parseLabels(labelsInput);
  const [nameInput, setNameInput] = useState("");
  const [aliasInput, setAliasInput] = useState("");
  const [actionErr, setActionErr] = useState<string | null>(null);
  const [execHarness, setExecHarness] = useState<string | null>(null);
  const [catalogOpen, setCatalogOpen] = useState(false);
  const [catalogHarness, setCatalogHarness] = useState<string | undefined>(undefined);
  const [deleted, setDeleted] = useState(false);

  const detailQ = useQuery({
    queryKey: ["node", nodeId],
    queryFn: () => api.nodeDetail(nodeId!),
    enabled: !!nodeId && !deleted,
  });
  const allNodesQ = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const statusQ = useQuery({ queryKey: ["status"], queryFn: api.status });
  const tiersQ = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });

  const node = detailQ.data?.node;
  const sessions = detailQ.data?.sessions ?? [];
  const allNodes = allNodesQ.data ?? [];
  const available = useAvailability(allNodes);

  const usageByHarness = useMemo(() => {
    const map = new Map<string, HarnessUsage>();
    for (const u of tiersQ.data?.harness_usage ?? []) map.set(u.harness, u);
    return map;
  }, [tiersQ.data?.harness_usage]);

  const refreshMut = useMutation({
    mutationFn: () => api.refreshNodeCatalog(node!.ID),
    onSuccess: () => {
      setActionErr(null);
      void qc.invalidateQueries({ queryKey: ["node", nodeId] });
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["tiers"] });
    },
    onError: (e: Error) => setActionErr(e.message),
  });

  const updateMetaMut = useMutation({
    mutationFn: (body: Parameters<typeof api.updateNode>[1]) =>
      api.updateNode(node!.ID, body),
    onSuccess: () => {
      setActionErr(null);
      setLabelDlgOpen(false);
      setRenameDlgOpen(false);
      void qc.invalidateQueries({ queryKey: ["node", nodeId] });
      void qc.invalidateQueries({ queryKey: ["nodes"] });
    },
    onError: (e: Error) => setActionErr(e.message),
  });

  if (detailQ.isLoading) {
    return (
      <div className="flex flex-1 items-center justify-center gap-2 text-[var(--ink-3)]">
        <Spinner size={14} />{" "}{t`正在加载设备详情…`}</div>
    );
  }

  if (!node && !allNodesQ.data?.every((n) => n.ID !== nodeId)) {
    return (
      <div className="flex flex-1 items-center justify-center">
        <Unread of={detailQ} />
      </div>
    );
  }

  if (!node) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3 p-6 text-center">
        <div className="text-[14px] font-semibold">{t`找不到设备 ${nodeId}`}</div>
        <Button variant="secondary" size="sm" onClick={() => navigate("/nodes")}>{t`返回设备列表`}</Button>
      </div>
    );
  }

  const openNames = () => {
    setNameInput(node.Name);
    setAliasInput(node.Labels?.alias ?? "");
    setRenameDlgOpen(true);
  };
  const online = node.Status === "online";
  const labels = Object.entries(node.Labels ?? {});
  const totalModels = (node.Harnesses ?? []).reduce((sum, h) => sum + (h.Capabilities?.catalog?.models?.length ?? 0), 0);

  const diagJSON = JSON.stringify(
    {
      id: node.ID,
      name: node.Name,
      status: node.Status,
      alex_version: node.Version,
      alex_commit: node.Commit,
      labels: node.Labels ?? {},
      active_slots: node.ActiveSlots ?? 0,
      slot_cap: node.SlotCap ?? 2,
      last_seen_at: node.LastSeenAt,
      last_hub_event_seq: node.LastHubEventSeq,
      harnesses: (node.Harnesses ?? []).map((h) => ({
        harness: h.Harness,
        version: h.Version,
        status: h.Status,
        health: h.Health,
        catalog_source: h.Capabilities?.catalog?.source,
        catalog_models: h.Capabilities?.catalog?.models?.length ?? 0,
        catalog_updated_at: h.Capabilities?.catalog?.updated_at,
      })),
    },
    null,
    2,
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="page-head">
        <div className="flex min-w-0 items-center gap-2">
          <Breadcrumb
            separator="chevron"
            items={[
              { label: t({ message: "设备", context: "导航" }), onClick: () => navigate("/nodes") },
              { label: node.Name },
            ]}
          />
          <h1 className="sr-only">{node.Name}</h1>
          <NodeState node={node} className="hidden shrink-0 sm:inline-flex" />
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <Button
            variant="secondary"
            size="sm"
            icon={<Tag className="size-3.5" strokeWidth={1.75} />}
            onClick={() => {
              setLabelsInput(labelsToText(node.Labels));
              setLabelDlgOpen(true);
            }}
          >
            <span className="hidden sm:inline">{t`编辑标签`}</span>
            <span className="sm:hidden">{t`标签`}</span>
          </Button>
          <IconButton
            label={t`名称和别名`}
            size="sm"
            className="sm:hidden"
            onClick={openNames}
            icon={<Pencil className="size-3.5" strokeWidth={1.75} />}
          />
          <Button
            variant="secondary"
            size="sm"
            className="hidden sm:inline-flex"
            icon={<Pencil className="size-3.5" strokeWidth={1.75} />}
            onClick={openNames}
          >{t`名称和别名`}</Button>
          <Button
            variant="secondary"
            size="sm"
            icon={<RefreshCw className={`size-3.5 ${refreshMut.isPending ? "animate-spin" : ""}`} strokeWidth={1.75} />}
            disabled={!online || refreshMut.isPending}
            onClick={() => refreshMut.mutate()}
          >
            <span className="hidden sm:inline">{t`刷新目录`}</span>
            <span className="sm:hidden">{t`刷新`}</span>
          </Button>
          <IconButton
            label={t`删除设备`}
            size="sm"
            onClick={() => setDeleteDlgOpen(true)}
            icon={<Trash2 className="size-3.5" strokeWidth={1.75} />}
          />
        </div>
      </header>

      <div className="page-body">
        <div className="mx-auto flex max-w-[1120px] flex-col gap-5">
          {actionErr && (
            <div className="rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger-fg)]">
              {actionErr}
            </div>
          )}

          {/* 4 Metric Tiles */}
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            <Card>
              <CardContent>
                <div className="text-[11.5px] text-[var(--ink-3)]">{t`连接状态`}</div>
                <div className="mt-1 flex items-center gap-2">
                  <NodeState node={node} />
                </div>
                <div className="mt-1 text-[11px] text-[var(--ink-3)]">{t`心跳 ${formatRelativeTime(node.LastSeenAt)}`}</div>
                <NodeVersion node={node} alex={statusQ.data?.version} />
              </CardContent>
            </Card>
            <Card>
              <CardContent>
                <div className="text-[11.5px] text-[var(--ink-3)]">{t`正在做`}</div>
                <div className="mt-1 font-mono text-[20px] font-semibold tabular-nums">
                  {node.ActiveSlots ?? 0}<span className="text-[13px] font-normal text-[var(--ink-3)]">/{node.SlotCap ?? 0}</span>
                </div>
                <div className="mt-1 flex items-center gap-2 text-[11px] text-[var(--ink-3)]">
                  <span>{t`同时最多`}</span>
                  <Select
                    size="sm"
                    aria-label={t`同时最多做几件`}
                    value={String(node.SlotCap ?? "")}
                    disabled={updateMetaMut.isPending}
                    options={Array.from({ length: 20 }, (_, i) => ({ value: String(i + 1), label: String(i + 1) }))}
                    onChange={(turns) => updateMetaMut.mutate({ turns: Number(turns) })}
                  />
                </div>
                {(node.SlotCap ?? 0) > 1 && <div className="mt-1 text-[11px] text-[var(--ink-3)]">{t`其中 1 个位置留给你刚说的话`}</div>}
              </CardContent>
            </Card>
            <Card>
              <CardContent>
                <div className="text-[11.5px] text-[var(--ink-3)]">{t`已探测执行器`}</div>
                <div className="mt-1 font-mono text-[20px] font-semibold tabular-nums">{(node.Harnesses ?? []).length}</div>
                <div className="mt-0.5 text-[11px] text-[var(--ink-3)]">{t`共 ${totalModels} 个模型`}</div>
              </CardContent>
            </Card>
            <Card>
              <CardContent>
                <div className="text-[11.5px] text-[var(--ink-3)]">{t`能力标签`}</div>
                <div className="mt-1 flex flex-wrap gap-1">
                  {labels.length === 0 ? (
                    <span className="text-[12px] text-[var(--ink-3)]">{t`无标签`}</span>
                  ) : (
                    labels.map(([k, v]) => (
                      <span
                        key={k}
                        title={`${k}=${v}`}
                        className="max-w-[160px] truncate rounded bg-[var(--sunken)] px-1.5 py-0.5 font-mono text-[10.5px] text-[var(--ink-2)]"
                      >
                        {k === "alias" ? t`也叫 ${v}` : `${k}=${v}`}
                      </span>
                    ))
                  )}
                </div>
              </CardContent>
            </Card>
          </div>

          <div className="flex items-center justify-between gap-2">
            <SegmentedControl
              size="sm"
              kind="tabs"
              variant="tray"
              value={tab}
              onChange={(v) => setTab(v as "overview" | "tech")}
              options={[
                { value: "overview", label: t`概览` },
                { value: "tech", label: t`技术细节` },
              ]}
            />
          </div>

          {tab === "overview" ? (
            <>
              {/* 3-col symmetric harness grid with ExecutorLogo tiles */}
              <Card>
                <CardHeader
                  title={t`AI 执行器`}
                  description={t`点击卡片查看熔断状态与完整模型目录。`}
                  action={<Link href="/models" className="text-[12px] text-[var(--working-fg)] no-underline hover:underline">{t`模型配置`}</Link>}
                />
                <CardContent>
                  {(node.Harnesses ?? []).length === 0 ? (
                    <div className="text-[12.5px] text-[var(--ink-3)]">{t`尚未探测到任何 CLI 执行器。`}</div>
                  ) : (
                    <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
                      {(node.Harnesses ?? []).map((h) => {
                        const meta = healthBadgeMeta(h.Health, online, h.Status);
                        const cat = h.Capabilities?.catalog;
                        const disp = HARNESS_DISPLAY[h.Harness]?.label ?? h.Harness;
                        const note = meta.tone === "success" ? "" : healthNote(h);
                        return (
                          <button
                            key={h.Harness}
                            type="button"
                            onClick={() => setExecHarness(h.Harness)}
                            className={`flex flex-col gap-3 rounded-xl border bg-[var(--surface)] p-4 text-left transition-colors hover:border-[var(--border-strong)] ${
                              meta.tone === "warning"
                                ? "border-[var(--attention)]/35"
                                : meta.tone === "danger"
                                  ? "border-[var(--danger)]/35"
                                  : "border-[var(--border)]"
                            }`}
                          >
                            <div className="flex items-start justify-between gap-2">
                              <div className="flex min-w-0 items-center gap-2.5">
                                <ExecutorLogo executor={h.Harness} size="md" variant="tile" muted={!online || meta.tone === "danger"} />
                                <div className="min-w-0">
                                  <div className="truncate text-[13.5px] font-semibold text-[var(--ink)]">{disp}</div>
                                  <div className="truncate font-mono text-[11px] text-[var(--ink-3)]">
                                    {h.Version || "CLI"}
                                  </div>
                                </div>
                              </div>
                              <Badge size="sm" tone={meta.tone} dot className="shrink-0">{meta.label}</Badge>
                            </div>
                            <div className="flex flex-wrap items-center gap-x-2 gap-y-1 border-t border-[var(--hairline)] pt-2.5 text-[11.5px] text-[var(--ink-2)]">
                              <span className="font-mono tabular-nums">{t`${cat?.models?.length ?? 0} 模型`}</span>
                              <span className="text-[var(--ink-3)]">·</span>
                              <span className="min-w-0 truncate font-mono text-[11px] text-[var(--ink-3)]">
                                {cat?.default_model || t`默认模型`}
                              </span>
                            </div>
                            {note && (
                              <div
                                className={`text-[11.5px] ${
                                  meta.tone === "danger" ? "text-[var(--danger-fg)]" : "text-[var(--attention-fg)]"
                                }`}
                              >
                                {note}
                              </div>
                            )}
                            {(cannotAsk(h) || unrestrictedHere(h)) && <div className="text-[11.5px] text-[var(--ink-3)]">{[cannotAsk(h), unrestrictedHere(h)].filter(Boolean).join(" ")}</div>}
                          </button>
                        );
                      })}
                    </div>
                  )}
                </CardContent>
              </Card>

              {/* Recent Sessions with human-readable thread titles */}
              <Card>
                <CardHeader title={t`近期会话`} action={<Badge size="sm">{sessions.length}</Badge>} />
                <CardContent>
                  {sessions.length === 0 ? (
                    <div className="py-3 text-[12.5px] text-[var(--ink-3)]">{t`此设备暂无历史会话。`}</div>
                  ) : (
                    <div className="divide-y divide-[var(--hairline)]">
                      {sessions.map((s) => {
                        const sm = sessionStatusMeta(s.Status, online);
                        const humanTitle = stripAlexDelta(s.thread_title || s.title);
                        const dirLabel = !s.CWD || s.CWD === "." ? t`默认工作区` : s.CWD;
                        const disp = HARNESS_DISPLAY[s.Harness]?.label ?? s.Harness;
                        return (
                          <Link
                            key={s.ID}
                            href={`/c/${s.ThreadID}`}
                            className="flex items-center justify-between gap-3 py-2.5 text-[12.5px] text-[var(--ink)] no-underline first:pt-0 last:pb-0 hover:bg-[var(--fill)]/40"
                          >
                            <div className="flex min-w-0 flex-1 items-center gap-2.5">
                              <ExecutorLogo executor={s.Harness} size="sm" variant="glyph" />
                              <div className="min-w-0 flex-1">
                                <div className="truncate font-medium text-[var(--ink)]">
                                  {humanTitle || t`${disp} 会话`}
                                </div>
                                <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[11px] text-[var(--ink-3)]">
                                  <span>{disp}</span>
                                  <span>·</span>
                                  <span className="font-mono">{s.Model || t`默认模型`}</span>
                                  <span>·</span>
                                  <span className="truncate">{dirLabel}</span>
                                </div>
                              </div>
                            </div>
                            <div className="flex shrink-0 items-center gap-2">
                              <Badge size="sm" tone={sm.tone} dot live={online && s.Status === "running"}>
                                {sm.label}
                              </Badge>
                              <span className="hidden text-[11px] text-[var(--ink-3)] sm:inline">{formatRelativeTime(s.UpdatedAt)}</span>
                            </div>
                          </Link>
                        );
                      })}
                    </div>
                  )}
                </CardContent>
              </Card>
            </>
          ) : (
            <Card>
              <CardHeader title={t`技术细节与安全`} description={t`脱敏诊断信息与设备生命周期控制`} />
              <CardContent>
                <div className="flex flex-col gap-4">
                  <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 py-2.5 text-[12.5px]">
                    <div>
                      <div className="font-medium">{t`能力标签`}</div>
                      <div className="mt-0.5 font-mono text-[11.5px] text-[var(--ink-3)]">
                        {labelsToText(node.Labels) || t`未设置`}
                      </div>
                    </div>
                    <Button
                      variant="secondary"
                      size="sm"
                      icon={<Tag className="size-3.5" strokeWidth={1.75} />}
                      onClick={() => {
                        setLabelsInput(labelsToText(node.Labels));
                        setLabelDlgOpen(true);
                      }}
                    >{t`编辑标签`}</Button>
                  </div>

                  <div>
                    <div className="mb-1.5 text-[12px] font-medium text-[var(--ink-2)]">{t`脱敏诊断快照（不含 Token / 凭证）`}</div>
                    <CodeBlock code={diagJSON} language="json" wrap />
                  </div>

                  <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-[var(--danger)]/30 bg-[var(--danger-soft)]/50 px-3.5 py-3">
                    <div>
                      <div className="text-[12.5px] font-semibold text-[var(--danger-fg)]">{t`删除设备`}</div>
                      <div className="text-[11.5px] text-[var(--ink-2)]">
                        {online ? t`将立即断开该设备 WSS 连接、吊销凭证并移除记录。` : t`移除后将清除 Hub 上的设备记录与熔断状态。`}
                      </div>
                    </div>
                    <Button
                      variant="destructive"
                      size="sm"
                      icon={<Trash2 className="size-3.5" strokeWidth={1.75} />}
                      onClick={() => setDeleteDlgOpen(true)}
                    >
                      {online ? t`断开并删除` : t`删除设备`}
                    </Button>
                  </div>
                </div>
              </CardContent>
            </Card>
          )}
        </div>
      </div>

      <Dialog
        open={labelDlgOpen}
        onOpenChange={setLabelDlgOpen}
        title={t`编辑设备能力标签`}
        description={t`使用 key=value 逗号分隔，路由与候选链可基于标签匹配设备。`}
        footer={
          <div className="flex items-center gap-2">
            <Button variant="secondary" size="sm" onClick={() => setLabelDlgOpen(false)}>{t`取消`}</Button>
            <Button
              variant="primary"
              size="sm"
              disabled={updateMetaMut.isPending || !parsedLabels}
              onClick={() => parsedLabels && updateMetaMut.mutate({ labels: parsedLabels })}
            >{t`保存标签`}</Button>
          </div>
        }
      >
        <div className="pt-1">
          <TextField
            value={labelsInput}
            onChange={(e) => setLabelsInput(e.target.value)}
            placeholder="os=darwin,arch=arm64,gpu=apple-m4"
            aria-label={t`设备能力标签`}
            error={!parsedLabels && t`请使用逗号分隔的 key=value 格式，键名不能重复`}
          />
        </div>
      </Dialog>

      <Dialog
        open={renameDlgOpen}
        onOpenChange={setRenameDlgOpen}
        title={t`名称和别名`}
        footer={
          <div className="flex items-center gap-2">
            <Button variant="secondary" size="sm" onClick={() => setRenameDlgOpen(false)}>{t`取消`}</Button>
            <Button
              variant="primary"
              size="sm"
              disabled={!nameInput.trim() || updateMetaMut.isPending}
              onClick={() => updateMetaMut.mutate({ name: nameInput.trim(), labels: withAlias(node.Labels, aliasInput) })}
            >{t`保存`}</Button>
          </div>
        }
      >
        <div className="flex flex-col gap-3 pt-1">
          <TextField
            label={t`名称`}
            value={nameInput}
            onChange={(e) => setNameInput(e.target.value)}
            placeholder={t`输入新设备名`}
            aria-label={t`新设备名称`}
          />
          <TextField
            label={t`别名`}
            value={aliasInput}
            onChange={(e) => setAliasInput(e.target.value)}
            placeholder={t`例如：mbp、笔记本`}
            hint={t`你平时怎么叫它。开了分类器后，说「派到 mbp 去做」就会去这台。有几个就用顿号隔开。`}
          />
        </div>
      </Dialog>

      <DeleteNodeDialog
        node={node}
        open={deleteDlgOpen}
        onOpenChange={setDeleteDlgOpen}
        onDeleted={() => {
          setDeleted(true);
          qc.removeQueries({ queryKey: ["node", nodeId] });
          navigate("/nodes");
        }}
      />

      <ExecSheet
        harness={execHarness}
        onClose={() => setExecHarness(null)}
        nodes={allNodes}
        usage={execHarness ? usageByHarness.get(execHarness) : undefined}
        onRefreshAll={() => refreshMut.mutate()}
        refreshing={refreshMut.isPending}
        onOpenCatalog={(h) => {
          setCatalogHarness(h);
          setCatalogOpen(true);
        }}
      />

      <CatalogDialog
        open={catalogOpen && !!available.harnesses.length}
        onOpenChange={setCatalogOpen}
        harnesses={available.harnesses}
        nodes={available.nodes}
        initialHarness={catalogHarness}
      />
    </div>
  );
}
