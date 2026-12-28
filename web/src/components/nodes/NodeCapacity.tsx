import { t } from "@lingui/core/macro";
import type { NodeInfo } from "@/api/client";
import { Select } from "@/components/affect/select-clean";

export function NodeCapacity({ node, saving, onChange }: {
  node: NodeInfo;
  saving: boolean;
  onChange: (choice: { turns: number } | { auto_turns: true }) => void;
}) {
  const { SlotCap: cap, AutoSlotCap: auto, SlotSource: source, Resources: resources } = node;
  const cpu = (resources?.cpu_millis ?? 0) / 1000;
  const bytes = resources?.memory_bytes ?? 0;
  const ram = bytes < 2 ** 30 ? Math.ceil(bytes / 2 ** 20) + " MiB" : Number((bytes / 2 ** 30).toFixed(2)) + " GiB";
  const hardware = [cpu > 0 && t`${cpu} 核 CPU`, bytes > 0 && t`${ram} 内存`].filter(Boolean).join(" · ");
  const manual = source === "manual";
  const limited = resources?.cpu_limited || resources?.memory_limited;
  const automatic = auto ? [{ value: "auto", label: t`自动 · ${auto}` }] : [];
  return (
    <div data-slot-capacity className="min-w-0 text-[11.5px] text-[var(--ink-3)]">
      <div>{t`正在做`}</div>
      <div className="mt-1 font-mono text-[20px] font-semibold tabular-nums text-[var(--ink)]">
        {node.ActiveSlots ?? 0}<span className="text-[13px] font-normal text-[var(--ink-3)]">/{cap ?? 0}</span>
      </div>
      <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1">
        <span>{manual ? t`手动上限` : t`同时最多`}</span>
        <Select
          size="sm"
          aria-label={t`同时最多做几件`}
          value={manual || !auto ? String(cap ?? "") : "auto"}
          disabled={saving}
          options={[...automatic, ...Array.from({ length: 20 }, (_, i) => ({ value: String(i + 1), label: String(i + 1) }))]}
          onChange={(turns) => onChange(turns === "auto" ? { auto_turns: true } : { turns: Number(turns) })}
        />
      </div>
      {auto && (
        <details className="mt-1.5 leading-relaxed">
          <summary className="cursor-pointer text-[var(--ink-2)]">
            {manual ? t`自动建议 ${auto} 件` : t`计算依据`}
          </summary>
          {hardware && <div>{hardware}</div>}
          {limited && <div>{t`已计入容器限制`}</div>}
          <div>{source === "configured" ? t`按总台指定的上限运行。`
            : hardware ? t`每 2 核、每 4 GiB 各算一件，取较小值，最少 1 件、最多 16 件。只上报一项时按该项计算。`
            : t`设备未上报硬件信息，沿用默认上限。`}</div>
        </details>
      )}
      {(cap ?? 0) > 1 && <div className="mt-1">{t`其中 1 个位置留给你刚说的话`}</div>}
    </div>
  );
}
