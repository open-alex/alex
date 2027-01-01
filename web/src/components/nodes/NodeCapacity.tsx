import { t } from "@lingui/core/macro";
import { useState } from "react";
import type { NodeInfo } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { ChipsField, PickField } from "@/components/kit/form";
import { Stack, Text } from "@/components/kit/layout";
import { Facts } from "@/components/kit/parts";

export type Capacity = { turns: number } | { auto_turns: true };
const COUNTS = Array.from({ length: 20 }, (_, i) => String(i + 1));

/** 一台设备同时最多做几件：自动值按它的硬件算，也可以自己定。 */
export function NodeCapacity({ node, onSave, close }: { node: NodeInfo; onSave: (choice: Capacity) => Promise<unknown>; close: () => void }) {
  const { SlotCap: cap, AutoSlotCap: auto, SlotSource: source, Resources: resources } = node;
  const was = source === "manual" || !auto ? "manual" : "auto";
  const [how, setHow] = useState<"auto" | "manual">(was), [turns, setTurns] = useState(String(cap ?? auto ?? 1));
  const [saving, setSaving] = useState(false), [failed, setFailed] = useState("");
  const cpu = (resources?.cpu_millis ?? 0) / 1000, bytes = resources?.memory_bytes ?? 0;
  const ram = bytes < 2 ** 30 ? Math.ceil(bytes / 2 ** 20) + " MiB" : Number((bytes / 2 ** 30).toFixed(2)) + " GiB";
  const hardware = [cpu > 0 && t`${cpu} 核 CPU`, bytes > 0 && t`${ram} 内存`].filter(Boolean).join(" · ");
  const same = how === was && (how === "auto" || turns === String(cap));
  const save = async () => {
    setSaving(true); setFailed("");
    try { await onSave(how === "auto" ? { auto_turns: true } : { turns: Number(turns) }); close(); } catch (e) { setFailed((e as Error).message); setSaving(false); }
  };
  return (
    <Dialog open onOpenChange={(open) => { if (!open && !saving) close(); }} title={t`并发上限`} note={node.Name} size="sm"
      foot={<><Button variant="ghost" disabled={saving} onClick={close}>{t`取消`}</Button><Button variant="primary" disabled={same} loading={saving} onClick={() => void save()}>{t`保存`}</Button></>}>
      <Stack className="gap-4" data-slot-capacity={node.Name}>
        <Facts wide of={[
          [t`正在做`, `${node.ActiveSlots ?? 0} / ${cap ?? 0}`],
          [t`硬件`, hardware && <>{hardware}{(resources?.cpu_limited || resources?.memory_limited) && <Text tone="soft">{" · "}{t`已计入容器限制`}</Text>}</>],
          [t`自动建议`, auto && t`${auto} 件`],
        ]} />
        {!!auto && <ChipsField name={t`怎么定`} value={how} onChange={setHow} of={[{ value: "auto", label: t`自动` }, { value: "manual", label: t`手动` }]}
          note={how === "manual" ? undefined : source === "configured" ? t`按总台指定的上限运行。` : hardware ? t`每 2 核、每 4 GiB 各算一件，取较小值，最少 1 件、最多 16 件。只上报一项时按该项计算。` : t`设备未上报硬件信息，沿用默认上限。`} />}
        {how === "manual" && <PickField name={t`同时最多做几件`} of={COUNTS} value={turns} onChange={setTurns} />}
        {(how === "manual" ? Number(turns) : auto ?? 0) > 1 && <Text size="xs" tone="soft">{t`其中 1 个位置留给你刚说的话`}</Text>}
        {failed && <Text size="xs" tone="bad" role="alert">{failed}</Text>}
      </Stack>
    </Dialog>
  );
}
