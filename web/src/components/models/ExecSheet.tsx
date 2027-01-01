import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { api, type HarnessUsage, type NodeInfo } from "@/api/client";
import { ModelPicker } from "@/components/affect/model-picker";
import { Button } from "@/components/kit/button";
import { Dialog, Drawer } from "@/components/kit/dialog";
import { Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Facts, Fold, Row, Stats, Tag, type Tone } from "@/components/kit/parts";
import { usePhone } from "@/components/look/Look";
import { plainName } from "@/lib/modelNames";
import { coverage, price } from "@/lib/usageCost";
import { effortShort, formatRelativeTime, formatTokens, harnessDisplayName, healthBadgeMeta, healthNote, resolveCatalog } from "./modelUtils";

export const MARK: Record<ReturnType<typeof healthBadgeMeta>["tone"], Tone> = { success: "good", warning: "warn", danger: "bad", neutral: "faint" };
const SHOWN = 12;

interface Props { harness: string | null; onClose: () => void; nodes: NodeInfo[]; usage?: HarnessUsage; onRefreshAll: () => void; refreshing: boolean; onOpenCatalog: (harness: string) => void }
/** One executor on all devices: where it runs, which models it has there, and how much it was used. */
export function ExecSheet({ harness, onClose, nodes, usage, onRefreshAll, refreshing, onOpenCatalog }: Props) {
  const last = useRef(harness ?? "");
  if (harness) last.current = harness;
  const id = last.current, [all, setAll] = useState(""), catalog = resolveCatalog(nodes, "", id), models = catalog?.models ?? [], shown = all === id ? models : models.slice(0, SHOWN), efforts = catalog?.supported_efforts ?? [];
  const at = nodes.map((node) => ({ node, h: node.Harnesses?.find((it) => it.Harness === id), online: node.Status === "online" })), ready = at.filter((it) => it.online && it.h).length;
  return (
    <Drawer wide open={!!harness} onOpenChange={(to) => !to && onClose()} title={harnessDisplayName(id)} note={t`${ready}/${nodes.length} 台设备在线可用 · ${models.length} 个模型`}
      foot={<><Button variant="ghost" onClick={() => onOpenCatalog(id)}>{t`打开完整搜索目录`}</Button><Button loading={refreshing} onClick={onRefreshAll}>{t`全部设备刷新`}</Button></>}>
      <Sec name={t`各设备`}>
        {at.map(({ node, h, online }) => {
          const { label, tone } = h ? healthBadgeMeta(h.Health, online, h.Status) : { label: online ? t`未安装` : t`离线`, tone: "neutral" as const }, cat = h?.Capabilities?.catalog, left = h?.Health?.cooldown_at;
          return <Row key={node.ID} title={node.Name} value={<Tag tone={MARK[tone]} dashed={online && !h}>{label}</Tag>}
            note={h ? [online && t`正在做 ${node.ActiveSlots ?? 0}/${node.SlotCap ?? 2}`, h.Version, t`${cat?.models?.length ?? 0} 个模型`, cat?.updated_at && t`${formatRelativeTime(cat.updated_at)}读到`, h.defaultRemoved && t`请手选模型`, healthNote(h), left && Date.parse(left) > Date.now() && t`${new Date(left).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })} 再试`].filter(Boolean).join(" · ") : online ? t`此设备未探测到` : undefined} />;
        })}
        {!at.length && <Row title={<Text tone="soft">{t`暂无已配对设备。`}</Text>} />}
      </Sec>
      {id && <Usual harness={id} nodes={nodes} />}
      <Sec bare name={t`累计用量`}><Stats of={[{ name: t`用量记录`, value: usage?.runs ?? 0 }, { name: t`缓存读取`, value: formatTokens(usage?.cached_tokens ?? 0) }, { name: t`估算花费`, value: price(usage), note: coverage(usage) || undefined }]} /></Sec>
      <Sec name={t`模型`} note={[String(models.length), efforts.length && t`强度 ${efforts.map((e) => effortShort(e) + (e === catalog?.default_effort ? t`（默认）` : "")).join("、")}`].filter(Boolean).join(" · ")}>
        {shown.map((m) => <Row key={m.id} title={<Text mono className="[overflow-wrap:anywhere]">{m.id}</Text>} value={[m.is_default && t`默认`, m.default_effort && effortShort(m.default_effort)].filter(Boolean).join(" · ") || undefined} />)}
        {!models.length && <Row title={<Text tone="soft">{t`还没读到模型，点下面的「全部设备刷新」再试。`}</Text>} />}
        {models.length > SHOWN && <Row title={<Text tone="soft">{all === id ? t`都在这里了` : t`还有 ${models.length - SHOWN} 个`}</Text>} control={[<Button key="all" variant="ghost" onClick={() => setAll(all === id ? "" : id)}>{all === id ? t`收起` : t`全部展开`}</Button>]} />}
      </Sec>
      <Fold name={t`排查问题时看`}><Facts wide of={[[t`清单来源`, catalog?.source || "—"], [t`读到的时间`, formatRelativeTime(catalog?.updated_at)], [t`停用范围`, t`出错只停那台设备上的这一个执行器，别的照常`]]} /></Fold>
    </Drawer>
  );
}

/** The model Alex names when a tier says to go by the executor's own. */
function Usual({ harness, nodes }: { harness: string; nodes: NodeInfo[] }) {
  const qc = useQueryClient(), q = useQuery({ queryKey: ["tiers"], queryFn: api.tiers }), phone = usePhone(), [open, setOpen] = useState(false), [search, find] = useState("");
  const save = useMutation({ mutationFn: (model: string) => api.editModels({ tier: "workhorse", purpose: "exceptions", executor_models: { [harness]: model } }), onSuccess: async () => { setOpen(false); await qc.invalidateQueries({ queryKey: ["tiers"] }); } });
  const now = q.data?.tiers.find((it) => it.id === "workhorse")?.executor_models?.[harness] ?? "", ids = (resolveCatalog(nodes, "", harness)?.models ?? []).map((m) => m.id);
  const listed = ids.find((id) => now && plainName(id) === plainName(now)), rows = [...(listed || !now ? [] : [now]), ...ids].filter((id) => id.toLowerCase().includes(search.trim().toLowerCase()));
  if (!q.data) return null;
  return (
    <Sec name={t`派给它时`}>
      <Row title={t`默认型号`} note={t`档位里选「跟随执行器默认型号」时用它`} value={now ? <Text mono>{listed ?? now}</Text> : t`随设备默认`} control={[<Button key="change" aria-label={t`更换 ${harnessDisplayName(harness)} 默认型号`} onClick={() => { save.reset(); find(""); setOpen(true); }}>{t`更换`}</Button>]} />
      <Dialog open={open} onOpenChange={(to) => !save.isPending && setOpen(to)} title={t`${harnessDisplayName(harness)} 默认型号`} note={t`点一个就保存，下一件事起生效。`}>
        <ModelPicker models={[...(search.trim() ? [] : [{ id: "", name: t`随设备默认` }]), ...rows.map((id) => ({ id, name: id }))]} value={listed ?? now} onPick={(id) => save.mutate(id)} search={search} onSearch={find} suggested={rows.length === 1 ? rows[0] : undefined} efforts={[]} effort="" onEffort={() => {}} source={t`各设备报上来的模型`} typeFirst={!phone} />
        {save.error && <Text size="xs" tone="bad" role="alert">{save.error.message}</Text>}
      </Dialog>
    </Sec>
  );
}
