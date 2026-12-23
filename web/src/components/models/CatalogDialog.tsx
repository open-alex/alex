import { t } from "@lingui/core/macro";
import { Check, Copy, Search } from "lucide-react";
import { useMemo, useState } from "react";
import type { NodeInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { allDiscoveredHarnesses, harnessDisplayName, resolveCatalog } from "./modelUtils";

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  nodes: NodeInfo[];
  initialHarness?: string;
}

export function CatalogDialog({ open, onOpenChange, nodes, initialHarness }: Props) {
  const harnesses = useMemo(() => allDiscoveredHarnesses(nodes), [nodes]);
  const [selected, setSelected] = useState(initialHarness || harnesses[0] || "codex");
  const [query, setQuery] = useState("");
  const [copiedId, setCopiedId] = useState<string | null>(null);

  const activeHarness = harnesses.includes(selected) ? selected : harnesses[0] || "codex";
  const catalog = useMemo(() => resolveCatalog(nodes, "", activeHarness), [nodes, activeHarness]);
  const models = catalog?.models ?? [];

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return models;
    return models.filter(
      (m) =>
        m.id.toLowerCase().includes(q) ||
        m.label.toLowerCase().includes(q) ||
        (m.description ?? "").toLowerCase().includes(q),
    );
  }, [models, query]);

  const copyId = async (id: string) => {
    try {
      await navigator.clipboard.writeText(id);
      setCopiedId(id);
      window.setTimeout(() => setCopiedId((prev) => (prev === id ? null : prev)), 1400);
    } catch {
      // ignore clipboard denial in headless contexts
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        onOpenChange(next);
        if (!next) setQuery("");
      }}
      title={t`完整模型目录`}
      description={t`跨执行器检索已探测到的原生 CLI 模型与支持的推理强度，点击 ID 可复制。`}
    >
      <div className="flex flex-col gap-3 pt-1">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <SegmentedControl
            size="sm"
            variant="tray"
            value={activeHarness}
            onChange={(val) => {
              setSelected(val);
              setQuery("");
            }}
            options={harnesses.map((h) => {
              const cnt = resolveCatalog(nodes, "", h)?.models?.length ?? 0;
              return { value: h, label: harnessDisplayName(h), count: cnt || undefined };
            })}
          />
          <span className="inline-flex items-center gap-1.5 text-[11.5px] text-[var(--ink-3)]">
            <ExecutorLogo executor={activeHarness} size="xs" variant="glyph" />
            <span>{t`共 ${filtered.length} 个模型`}</span>
          </span>
        </div>

        <TextField
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder={t`搜索模型 ID、名称或说明…`}
          prefix={<Search className="size-3.5 text-[var(--ink-3)]" strokeWidth={1.75} />}
          aria-label={t`搜索完整模型目录`}
        />

        <div className="max-h-[380px] overflow-y-auto rounded-lg border border-[var(--border)] bg-[var(--surface)]">
          {filtered.length === 0 ? (
            <div className="px-4 py-8 text-center text-[12.5px] text-[var(--ink-3)]">
              {models.length === 0 ? t`当前执行器暂未上报模型目录。` : t`没有匹配的模型。`}
            </div>
          ) : (
            <div className="divide-y divide-[var(--hairline)]">
              {filtered.map((m) => (
                <div
                  key={m.id}
                  className="flex flex-col gap-1.5 px-3 py-2.5 text-[12.5px] hover:bg-[var(--fill)]"
                >
                  <div className="flex flex-wrap items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => void copyId(m.id)}
                      className="inline-flex max-w-full items-center gap-1.5 rounded bg-[var(--sunken)] px-2 py-0.5 font-mono text-[11.5px] font-medium text-[var(--ink)] hover:bg-[var(--fill-strong)]"
                      title={t`复制模型 ID`}
                    >
                      <span className="break-all">{m.id}</span>
                      {copiedId === m.id ? (
                        <Check className="size-3 shrink-0 text-[var(--success)]" strokeWidth={1.75} />
                      ) : (
                        <Copy className="size-3 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                      )}
                    </button>
                    {m.is_default && (
                      <Badge size="sm" tone="info">{t`默认`}</Badge>
                    )}
                  </div>
                  {(m.label !== m.id || m.description) && (
                    <div className="text-[11.5px] text-[var(--ink-3)]">
                      {m.label !== m.id ? m.label : ""}
                      {m.label !== m.id && m.description ? " · " : ""}
                      {m.description ?? ""}
                    </div>
                  )}
                  {(m.supported_efforts ?? []).length > 0 && (
                    <div className="flex flex-wrap items-center gap-1 pt-0.5">
                      {(m.supported_efforts ?? []).map((eff) => (
                        <span
                          key={eff}
                          className="rounded border border-[var(--border)] bg-[var(--card)] px-1.5 py-0.5 font-mono text-[10.5px] text-[var(--ink-2)]"
                        >
                          {eff}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      </div>
    </Dialog>
  );
}
