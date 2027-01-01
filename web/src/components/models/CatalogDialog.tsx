import { t } from "@lingui/core/macro";
import { Check, Copy } from "lucide-react";
import { useState } from "react";
import type { NodeInfo } from "@/api/client";
import { IconButton } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { Find, Pick } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Row, Rows } from "@/components/kit/parts";
import { effortShort, harnessDisplayName, resolveCatalog } from "./modelUtils";

const MOST = 100;

/** Every model that was reported, by name, across all executors or within one. */
export function CatalogDialog({ open, onOpenChange, nodes, initialHarness = "", harnesses }: { open: boolean; onOpenChange: (open: boolean) => void; nodes: NodeInfo[]; harnesses: string[]; initialHarness?: string }) {
  const [picked, pick] = useState<string>(), [search, setSearch] = useState(""), [copied, setCopied] = useState(""), within = picked ?? initialHarness, words = search.trim().toLowerCase();
  const all = harnesses.map((h) => ({ h, models: resolveCatalog(nodes, "", h)?.models ?? [] })), total = all.reduce((n, it) => n + it.models.length, 0);
  const found = all.filter((it) => !within || !harnesses.includes(within) || it.h === within).flatMap(({ h, models }) => models.filter((m) => [m.id, m.label, m.description ?? "", ...(m.names ?? [])].some((s) => s.toLowerCase().includes(words))).map((m) => ({ h, m })));
  const copy = async (id: string) => {
    try { await navigator.clipboard.writeText(id); setCopied(id); window.setTimeout(() => setCopied((was) => (was === id ? "" : was)), 1400); } catch { /* the browser would not let us */ }
  };
  return (
    <Dialog size="lg" open={open} onOpenChange={(to) => { onOpenChange(to); if (!to) { setSearch(""); pick(undefined); } }} title={t`完整模型目录`} note={t`各设备上的执行器报来的模型和强度。点右边复制 ID。`}>
      <Flex><Find grow hint={t`搜索完整模型目录`} value={search} onChange={setSearch} />
        {harnesses.length > 1 && <Pick label={t`执行器`} value={harnesses.includes(within) ? within : ""} onChange={pick} of={[{ value: "", label: t`全部执行器`, note: String(total) }, ...all.map(({ h, models }) => ({ value: h, label: harnessDisplayName(h), note: String(models.length) }))]} />}</Flex>
      <Stack className="min-h-40 px-3">
        {found.length ? <Rows label={t`模型`}>{found.slice(0, MOST).map(({ h, m }) => (
          <Row key={h + m.id} title={<Text mono className="[overflow-wrap:anywhere]">{m.id}</Text>} note={[harnessDisplayName(h), m.label !== m.id && m.label, m.description, m.supported_efforts?.map(effortShort).join("、")].filter(Boolean).join(" · ")} value={m.is_default ? t`默认` : undefined}
            control={[<IconButton key="copy" label={t`复制模型 ID`} icon={copied === m.id ? <Check /> : <Copy />} onClick={() => void copy(m.id)} />]} />
        ))}</Rows> : <Text tone="soft" size="xs">{total ? t`没有匹配的模型。` : t`当前执行器暂未上报模型目录。`}</Text>}
        {!!found.length && <Text block size="xs" tone="soft" className="pt-3">{t`共 ${found.length} 个模型`}{found.length > MOST && t`，这里列出前 ${MOST} 个，写几个字缩小范围`}</Text>}
      </Stack>
    </Dialog>
  );
}
