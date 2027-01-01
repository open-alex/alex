import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Fragment, useState } from "react";
import { api, type Availability, type HarnessCapabilityMatrix, type ModelTier, type NodeInfo } from "@/api/client";
import { useOwnerPage } from "@/api/webAccess";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { Button } from "@/components/kit/button";
import { Drawer } from "@/components/kit/dialog";
import { Chips, Find } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Glyph, Row, Rows, Tag } from "@/components/kit/parts";
import { program, removed, sameModel, useAvailability } from "@/components/models/availability";
import { CatalogDialog } from "@/components/models/CatalogDialog";
import { ExecSheet } from "@/components/models/ExecSheet";
import { EFFORT_LABELS, harnessDisplayName, healthBadgeMeta, resolveCatalog } from "@/components/models/modelUtils";
import { toast } from "@/components/shell/Toast";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Reading } from "@/components/Unread";
import { permissionTiers } from "@/lib/permission";
import { Trouble } from "./capability";

/** The programs that do the work: where each can run, which models it has, and what may not be used. */
export function Executors() {
  const qc = useQueryClient(), owner = useOwnerPage(), devices = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }), q = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });
  const { nodes, harnesses, blocked, list } = useAvailability(devices.data ?? []), online = nodes.filter((n) => n.Status === "online"), off = list.disabled_harnesses.length + list.disabled_models.length;
  const [seen, setSeen] = useState<string | null>(null), [catalog, setCatalog] = useState<{ open: boolean; harness?: string }>({ open: false }), [managing, setManaging] = useState(false);
  const refresh = useMutation({
    // One that does not answer does not keep the others from being read.
    mutationFn: async () => { let ok = 0; for (const n of online) await api.refreshNodeCatalog(n.ID).then(() => ok++, () => {}); return ok; },
    onSuccess: (ok) => { for (const key of ["nodes", "tiers"]) void qc.invalidateQueries({ queryKey: [key] }); toast(t`已刷新 ${ok}/${online.length} 台在线设备目录`); },
  });
  const wait = [devices, q].find((it) => !it.data);
  if (wait) return <Sec name={t`执行器`} bare><Reading of={wait} /></Sec>;
  return (
    <>
      <Sec name={t`执行器`} note={t`点开看每台设备的状态和模型`} acts={<><Button variant="ghost" disabled={!harnesses.length} onClick={() => setCatalog({ open: true })}>{t`完整模型目录`}</Button><Button loading={refresh.isPending} disabled={!online.length} onClick={() => refresh.mutate()}>{t`全部设备刷新`}</Button></>}>
        {nodes.length ? harnesses.map((h) => {
          const at = nodes.flatMap((node) => { const it = node.Harnesses?.find((x) => x.Harness === h); return it ? [{ node, it }] : []; }), n = resolveCatalog(nodes, "", h)?.models?.length ?? 0;
          const states = at.map(({ node, it }) => {
            const { label, tone } = healthBadgeMeta(it.Health, node.Status === "online", it.Status);
            return { id: node.ID, name: node.Name, tone, word: tone !== "success" ? label : node.ActiveSlots ? t`忙 ${node.ActiveSlots}/${node.SlotCap ?? 2}` : t`闲` };
          }), ready = states.filter((it) => it.tone === "success").length;
          return <Row key={h} hooks={{ "data-executor": h }} lead={<Glyph big><ExecutorLogo executor={h} size="md" /></Glyph>} title={harnessDisplayName(h)} opens={harnessDisplayName(h)} onOpen={() => setSeen(h)}
            note={<Text size="xs" tone="soft">{states.map((it, i) => <Fragment key={it.id}>{i > 0 && " · "}{it.name} <Text size="xs" tone={it.tone === "warning" ? "warn" : it.tone === "danger" ? "bad" : "soft"}>{it.word}</Text></Fragment>)}{blocked({ harness: h }) && " · " + t`请手选模型`}</Text>}
            value={<><Text size="xs" tone="soft">{t`${n} 个模型`}</Text><Tag tone={!ready ? "bad" : states.some((it) => it.tone === "warning" || it.tone === "danger") ? "warn" : "good"}>{t`${ready}/${online.length} 就绪`}</Tag></>} />;
        }) : <Row title={<Text tone="soft">{t`尚未配对设备，请先在「设备」页面配对设备。`}</Text>} />}
        {owner && <Row hooks={{ "data-availability": "" }} title={t`管理可用的执行器和模型`} note={t`不想用的从这里移除，所有设备都不再用它接新任务`} value={off ? t`已移除 ${off} 项` : t`都在用`} onOpen={() => setManaging(true)} />}
      </Sec>
      <Compare />

      <ExecSheet harness={seen} onClose={() => setSeen(null)} nodes={nodes} usage={q.data?.harness_usage?.find((u) => u.harness === seen)} onRefreshAll={() => refresh.mutate()} refreshing={refresh.isPending} onOpenCatalog={(harness) => setCatalog({ open: true, harness })} />
      <CatalogDialog open={catalog.open && !!harnesses.length} onOpenChange={(open) => setCatalog((was) => ({ ...was, open }))} nodes={nodes} harnesses={harnesses} initialHarness={catalog.harness} />
      {owner && <Manage open={managing} onOpenChange={setManaging} nodes={devices.data!} tiers={q.data!.tiers} />}
    </>
  );
}

/** What all devices have. An offline or unpaired one must never be needed to bring something back. */
function inventory(nodes: NodeInfo[], tiers: ModelTier[], list: Availability) {
  const items = new Map<string, Map<string, string>>();
  const add = (h: string, model?: string) => {
    const key = program(h), id = model?.trim();
    if (!key) return;
    if (!items.has(key)) items.set(key, new Map());
    if (id && id !== "default") items.get(key)!.set(id.toLowerCase(), id);
  };
  for (const n of nodes) for (const h of n.Harnesses ?? []) {
    add(h.Harness, h.Capabilities?.catalog?.default_model);
    for (const m of h.Capabilities?.catalog?.models ?? []) add(h.Harness, m.id);
  }
  for (const h of list.disabled_harnesses) add(h);
  for (const m of list.disabled_models) add(m.harness, m.model);
  for (const { candidates } of tiers) for (const c of candidates) if (items.has(program(c.harness))) add(c.harness, c.model);
  return items;
}

function Manage({ open, onOpenChange, nodes, tiers }: { open: boolean; onOpenChange: (open: boolean) => void; nodes: NodeInfo[]; tiers: ModelTier[] }) {
  const qc = useQueryClient(), { query, off } = useAvailability(nodes), [search, setSearch] = useState(""), words = search.trim().toLowerCase(), list = query.data;
  const save = useMutation({
    mutationFn: api.changeAvailability,
    // A late reply can be older than what a second tab has changed.
    onSuccess: () => Promise.all(["availability", "tiers"].map((key) => qc.invalidateQueries({ queryKey: [key] }))),
  });
  const turn = (harness: string, model?: string) => {
    const restore = model ? removed(list!, harness, model) : off(harness), name = harnessDisplayName(harness) + (model ? " · " + model : "");
    return <Button key="turn" variant={restore ? "secondary" : "ghost"} aria-label={restore ? t`恢复 ${name}` : t`移除 ${name}`} disabled={save.isPending || (!!model && off(harness))} onClick={() => save.mutate({ harness, model, restore })}>{restore ? t`恢复` : t`移除`}</Button>;
  };
  const users = (h: string, model: string) => tiers.filter((tier) => tier.candidates.some((c) => program(c.harness) === h && !!c.model && sameModel(c.model, model))).map((tier) => tier.name).join("、");
  const items = list ? [...inventory(nodes, tiers, list)].flatMap(([h, ids]) => {
    const whole = !words || harnessDisplayName(h).toLowerCase().includes(words) || h.includes(words), models = [...ids.values()].filter((id) => whole || id.toLowerCase().includes(words));
    return whole || models.length ? [{ h, models: models.sort((a, b) => Number(removed(list, h, b)) - Number(removed(list, h, a))) }] : [];
  }) : [];
  return (
    <Drawer wide open={open} onOpenChange={onOpenChange} title={t`管理可用的执行器和模型`} note={t`移除后，所有设备都不再用它接新任务。历史记录和档位配置会保留，点「恢复」就能再用。移除整个执行器时，单独移除过的模型保留原来的设置。`}>
      {!list ? <Reading of={query} /> : <>
        <Flex><Find grow hint={t`查找执行器或模型`} value={search} onChange={setSearch} /></Flex>
        <Trouble of={save.error} />
        {items.map(({ h, models }) => (
          <Stack key={h} data-availability-harness={h}>
            <Rows label={harnessDisplayName(h)}>
              <Row lead={<Glyph><ExecutorLogo executor={h} size="xs" /></Glyph>} title={<Text strong>{harnessDisplayName(h)}</Text>} note={t`整个执行器`} value={off(h) ? t`已移除` : undefined} control={[turn(h)]} />
              {models.map((id) => <Row key={id} hooks={{ "data-availability-model": id }} title={<Text mono className="[overflow-wrap:anywhere]">{id}</Text>} note={users(h, id) ? t`用在 ${users(h, id)}` : undefined} value={removed(list, h, id) ? t`已移除` : undefined} control={[turn(h, id)]} />)}
            </Rows>
          </Stack>
        ))}
        {!items.length && <Text size="xs" tone="soft">{words ? t`没有匹配的执行器或模型。` : t`还没有设备报来执行器。`}</Text>}
      </>}
    </Drawer>
  );
}

const EFFORTS = ["none", "low", "medium", "high", "xhigh", "max", "ultra"];
type Cell = { native: string; note?: string; degraded?: boolean };
/** The same word means something else to each program. This says what. */
function Compare() {
  const q = useQuery({ queryKey: ["capabilities"], queryFn: api.capabilities, staleTime: 60_000 }), [view, setView] = useState<"all" | "permissions" | "efforts">("all"), of = q.data ?? [];
  const name = (h: HarnessCapabilityMatrix) => HARNESS_DISPLAY[h.harness]?.label ?? h.label ?? h.harness;
  const line = (title: string, cell: (h: HarnessCapabilityMatrix) => Cell | undefined) => (
    <TableRow key={title} className="hover:bg-transparent">
      <TableHead scope="row" className="h-auto py-2 pr-2 pl-0 align-top text-xs font-normal whitespace-normal">{title}</TableHead>
      {of.map((h) => {
        const it = cell(h);
        return <TableCell key={h.harness} className="py-2 pr-0 pl-3 align-top whitespace-normal">{it ? <Stack className="gap-0.5"><Text mono className="[overflow-wrap:anywhere]">{it.native}</Text>{it.degraded && <Text size="xs" tone="warn">{t`做不到，按这个来`}</Text>}{it.note && <Text size="xs" tone="soft" className="leading-5">{it.note}</Text>}</Stack> : <Text tone="faint">—</Text>}</TableCell>;
      })}
    </TableRow>
  );
  return (
    <Sec bare name={t`权限和推理强度对照`} note={t`同一档，各执行器实际怎么做`} acts={<Chips label={t`看哪一种`} value={view} onChange={setView} of={[{ value: "all", label: t`全部` }, { value: "permissions", label: t`权限` }, { value: "efforts", label: t`推理` }]} />}>
      {!q.data ? q.isError ? <Trouble of={q.error} /> : <Reading of={q} /> : !of.length ? <Text size="xs" tone="soft">{t`暂无可用执行器翻译数据。`}</Text> : (
        <Table className="table-fixed max-md:min-w-[680px]" aria-label={t`权限和推理强度对照`}>
          <TableHeader><TableRow className="hover:bg-transparent"><TableHead className="w-[22%] pl-0" />{of.map((h) => <TableHead key={h.harness} className="pr-0 pl-3 text-xs whitespace-normal">{name(h)}</TableHead>)}</TableRow></TableHeader>
          <TableBody>
            {view !== "efforts" && permissionTiers.map((row) => line(row.name, (h) => { const it = h.permissions.find((p) => p.canonical === row.id); return it && { native: it.native_mode, note: it.note, degraded: it.degraded }; }))}
            {view !== "permissions" && EFFORTS.map((key) => line(EFFORT_LABELS[key]!, (h) => { const it = h.efforts.find((e) => e.canonical === key); return it && { native: it.native || t`默认`, note: it.note, degraded: it.degraded }; }))}
            {view === "all" && line(t`工具挂载`, (h) => ({ native: h.supports_mcp ? t`支持` : t`不支持` }))}
          </TableBody>
        </Table>
      )}
    </Sec>
  );
}
