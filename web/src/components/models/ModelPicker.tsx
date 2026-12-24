import { t } from "@lingui/core/macro";
import { Search } from "lucide-react";
import { useState } from "react";
import type { NodeHarness } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { TextField } from "@/components/affect/text-field-clean";

/** 一个执行器的模型：能搜，能填目录里没有的。上次被账号拒绝的排在最后，照样能再选。 */
export function ModelPicker({ harness, value, inherit, onChange }: {
  harness?: NodeHarness;
  /** 空就是默认。 */
  value: string;
  /** 默认那一行怎么叫。 */
  inherit: string;
  onChange: (model: string) => void;
}) {
  const [search, setSearch] = useState("");
  const typed = search.trim();
  const models = harness?.Capabilities?.catalog?.models ?? [];
  const refused = harness?.Capabilities?.refused_models ?? [];
  const shown = models
    .filter((m) => `${m.id} ${m.label}`.toLowerCase().includes(typed.toLowerCase()))
    .sort((a, b) => Number(refused.includes(a.id)) - Number(refused.includes(b.id)));
  const row = (chosen: boolean) =>
    `flex w-full items-center justify-between gap-2 rounded px-2 py-1 text-left text-[11.5px] pointer-coarse:py-2 ${
      chosen ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]" : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
    }`;

  return (
    <div className="flex flex-col gap-1" data-model-picker>
      <TextField
        value={search}
        onChange={(e) => setSearch(e.target.value)}
        placeholder={t`搜索模型或输入自定义 ID…`}
        prefix={<Search className="size-3.5 text-[var(--ink-3)]" strokeWidth={1.75} />}
        aria-label={t`搜索模型`}
      />
      <div role="listbox" aria-label={t`模型`} className="max-h-[140px] overflow-y-auto rounded-md border border-[var(--border)] bg-[var(--surface)] p-1">
        <button type="button" role="option" aria-selected={!value} onClick={() => onChange("")} className={row(!value)}>
          <span className="truncate">{inherit}</span>
          {refused.includes("") && <Badge size="sm" tone="warning">{t`上次用不了`}</Badge>}
        </button>
        {[value, typed].filter((id, i, all) => id && all.indexOf(id) === i && !models.some((m) => m.id === id)).map((id) => (
          <button
            key={id}
            type="button"
            role="option"
            aria-selected={value === id}
            onClick={() => {
              onChange(id);
              setSearch("");
            }}
            className={row(value === id)}
          >
            <span className="truncate">{value === id ? id : t`使用自定义: ${id}`}</span>
            {refused.includes(id) && <Badge size="sm" tone="warning">{t`上次用不了`}</Badge>}
          </button>
        ))}
        {shown.map((m) => (
          <button key={m.id} type="button" role="option" aria-selected={value === m.id} onClick={() => onChange(m.id)} className={row(value === m.id)}>
            <span className="truncate font-mono">{m.id}</span>
            {refused.includes(m.id) ? (
              <Badge size="sm" tone="warning">{t`上次用不了`}</Badge>
            ) : (
              m.is_default && <Badge size="sm" tone="info">{t`默认`}</Badge>
            )}
          </button>
        ))}
      </div>
    </div>
  );
}
