import { t } from "@lingui/core/macro";
import { Plus, X } from "lucide-react";
import { useId, useRef, useState, type ReactNode } from "react";
import { flushSync } from "react-dom";
import type { NodeInfo } from "@/api/client";
import { Button, IconButton } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { TextCell, TextField } from "@/components/kit/form";
import { Grid, Stack, Text } from "@/components/kit/layout";
import { Code } from "@/components/kit/parts";
import { LabelChips } from "./LabelChips";
import { labelList, sameLabels, USUAL, type Labels } from "./labels";

type Save = (body: { name?: string; labels?: Labels }) => Promise<unknown>;

/** 别名存在 alias 标签里，可以有几个。标签之间用逗号隔开，所以别名之间用顿号。 */
function withAlias(labels: Labels | null, alias: string): Labels {
  const { alias: _, ...rest } = labels ?? {};
  const names = alias.split(/[、,，;；]/).map((name) => name.trim()).filter(Boolean);
  return names.length ? { ...rest, alias: names.join("、") } : rest;
}

/** 一张表单存一样东西：存好了才关，没存成写在里面。在哪一格按回车都算存。 */
function Sheet({ title, note, yes, ready = true, check, save, close, children }: { title: string; note?: string; yes: string; ready?: boolean; /** 按了才查，写错的留在里面 */ check?: () => boolean; save: () => Promise<unknown>; close: () => void; children: ReactNode }) {
  const [saving, setSaving] = useState(false), [failed, setFailed] = useState(""), id = useId();
  const go = async () => {
    if (saving || !ready || check && !check()) return;
    setSaving(true); setFailed("");
    try { await save(); close(); } catch (e) { setFailed((e as Error).message); setSaving(false); }
  };
  return (
    <Dialog open hold onOpenChange={(open) => { if (!open && !saving) close(); }} title={title} note={note} size="sm"
      foot={<><Button variant="ghost" disabled={saving} onClick={close}>{t`取消`}</Button><Button variant="primary" type="submit" form={id} disabled={!ready} loading={saving}>{yes}</Button></>}>
      <Stack as="form" id={id} className="gap-4" onSubmit={(e) => { e.preventDefault(); void go(); }}>{children}{failed && <Text size="xs" tone="bad" role="alert">{failed}</Text>}</Stack>
    </Dialog>
  );
}

export function NameDialog({ node, save, close }: { node: NodeInfo; save: Save; close: () => void }) {
  const [name, setName] = useState(node.Name), [alias, setAlias] = useState(node.Labels?.alias ?? "");
  return (
    <Sheet title={t`名称和别名`} yes={t`保存`} ready={!!name.trim()} close={close} save={() => save({ name: name.trim(), labels: withAlias(node.Labels, alias) })}>
      <TextField name={t`名称`} value={name} onChange={setName} />
      <TextField name={t`别名`} value={alias} onChange={setAlias} placeholder={t`例如：mbp、笔记本`} note={t`你平时怎么叫它。说「派到 mbp 去做」就会去这台。有几个就用顿号隔开。`} />
    </Sheet>
  );
}

/** 设备每次连上都会重报这几个，改了也留不住。 */
const REPORTED = ["os", "arch", "host", "local"];
/** 别名是一台一个的叫法，显卡这些是各台自己认出来的，几台一起改没有意义，还容易误删。 */
const OWN = ["alias", ...USUAL];
const nameOf = (key: string) => key === "alias" ? t`别名` : key;
const keyOf = (name: string) => name.trim() === t`别名` ? "alias" : name.trim();
/** differs 是几台写的不一样，那一格就空着，写明现在是什么；不动它就各留各的。 */
interface LabelRow { id: number; name: string; value: string; differs?: { key: string; now: string } }

/** 几台现在有哪些标签：都一样的写值，不一样的写明各是什么。 */
function common(nodes: NodeInfo[]): { same: Labels; differs: Labels } {
  const same: Labels = {}, differs: Labels = {};
  for (const key of new Set(nodes.flatMap((n) => Object.keys(n.Labels ?? {})))) {
    if (REPORTED.includes(key) || (nodes.length > 1 && OWN.includes(key))) continue;
    const values = nodes.map((n) => n.Labels?.[key]), kinds = [...new Set(values.filter((v) => v !== undefined))], having = values.filter((v) => v !== undefined).length;
    if (kinds.length === 1 && having === nodes.length) same[key] = kinds[0]!;
    else differs[key] = kinds.length === 1 ? t`${having} 台是 ${kinds[0]!}` : kinds.join(" / ");
  }
  return { same, differs };
}

/** 逐行增、改、删。可以几台一起改：只动这里改过的，别的各台留着自己的。 */
export function LabelsDialog({ nodes, save, close }: { nodes: NodeInfo[]; save: (node: NodeInfo, body: { labels: Labels }) => Promise<unknown>; close: () => void }) {
  const last = useRef(0), list = useRef<HTMLElement>(null), add = useRef<HTMLButtonElement>(null), one = nodes.length === 1 ? nodes[0] : undefined;
  const row = (name = "", value = "", differs?: LabelRow["differs"]): LabelRow => ({ id: ++last.current, name, value, differs });
  const [{ same, differs }] = useState(() => common(nodes));
  const [rows, setRows] = useState(() => {
    const now = [...Object.entries(same).map(([key, value]) => row(nameOf(key), value)), ...Object.entries(differs).map(([key, now]) => row(nameOf(key), "", { key, now }))];
    return now.length ? now : [row()];
  });
  const [tried, setTried] = useState(false);
  const filled = rows.filter((r) => r.name.trim() || r.value.trim());
  const untouched = (r: LabelRow) => !r.value.trim() && !!r.differs && r.differs.key === keyOf(r.name);
  const nameError = (r: LabelRow) => {
    const key = keyOf(r.name);
    if (!key) return tried && !!r.value.trim() && t`写上名称`;
    if (/[=,]/.test(key)) return t`名称里不能有等号和逗号`;
    if (REPORTED.includes(key)) return t`这一项由设备上报，不能改`;
    if (!one && OWN.includes(key)) return t`这一项要一台一台改`;
    return rows.some((other) => other.id < r.id && keyOf(other.name) === key) && t`这个名称已经有了`;
  };
  const check = () => { setTried(true); return !filled.some((r) => !r.name.trim() || (!r.value.trim() && !untouched(r)) || nameError(r)); };
  const keep = async () => {
    const wanted = Object.fromEntries(filled.map((r) => [keyOf(r.name), untouched(r) ? undefined : r.value.trim()]));
    const gone = [...Object.keys(same), ...Object.keys(differs)].filter((key) => !(key in wanted));
    const done = await Promise.allSettled(nodes.map(async (node) => {
      // 开着这个框的时候设备可能又报了新的，所以只把这里改过的并进现在的标签。
      const next: Labels = { ...node.Labels };
      for (const key of gone) delete next[key];
      for (const [key, value] of Object.entries(wanted)) if (value !== undefined && same[key] !== value) next[key] = value;
      if (sameLabels(next, node.Labels ?? {})) return;
      await save(node, { labels: one ? withAlias(next, next.alias ?? "") : next });
    }));
    const failed = done.flatMap((it, i) => it.status === "rejected" ? [`${nodes[i]!.Name} · ${(it.reason as Error).message}`] : []);
    if (failed.length) throw new Error(one ? (done[0] as PromiseRejectedResult).reason.message : t`这几台没改成，其余的已经改了：${failed.join("；")}`);
  };
  const edit = (id: number, change: Partial<LabelRow>) => setRows((all) => all.map((r) => r.id === id ? { ...r, ...change } : r));
  const reported = Object.fromEntries(Object.entries(one?.Labels ?? {}).filter(([key]) => REPORTED.includes(key)));
  return (
    <Sheet title={one ? t`编辑「${one.Name}」的标签` : t`改 ${nodes.length} 台设备的标签`} yes={t`保存标签`} check={check} close={close} save={keep}
      note={one ? t`派活时会按标签挑设备，例如 net=corp。` : t`${nodes.map((n) => n.Name).join("、")}。只改你在这里动过的，别的标签各台照旧。`}>
      <Stack ref={list} className="gap-2">
        {rows.map((r) => (
          <Grid key={r.id} data-label-row={keyOf(r.name)} className="grid-cols-[minmax(0,2fr)_minmax(0,3fr)_auto] items-start gap-2">
            <TextCell label={t`标签名称`} value={r.name} placeholder={t`名称，如 net`} error={nameError(r)} onChange={(name) => edit(r.id, { name })} />
            <TextCell label={t`标签的值`} value={r.value} placeholder={r.differs ? t`不一样：${r.differs.now}` : t`值，如 corp`} error={tried && !!r.name.trim() && !r.value.trim() && !untouched(r) && t`写上值`} onChange={(value) => edit(r.id, { value })} />
            <IconButton size="md" label={r.name.trim() ? t`删除标签 ${r.name.trim()}` : t`删除这一行`} icon={<X />} onClick={() => { setRows((all) => all.filter((other) => other.id !== r.id)); add.current?.focus(); }} />
          </Grid>
        ))}
        <Button ref={add} variant="ghost" className="-ml-2 self-start" icon={<Plus />} onClick={() => {
          flushSync(() => setRows((all) => [...all, row()]));
          list.current?.querySelector<HTMLInputElement>("[data-label-row]:nth-last-child(2) input")?.focus();
        }}>{t`添加标签`}</Button>
      </Stack>
      {Object.keys(reported).length > 0 && <Stack className="gap-1.5"><Text size="xs" tone="soft">{t`设备自己上报，不能改：`}</Text><LabelChips of={labelList(reported)} /></Stack>}
    </Sheet>
  );
}

/** 给别人排查时用的，不含令牌和凭据。 */
export function DiagDialog({ node, close }: { node: NodeInfo; close: () => void }) {
  const text = JSON.stringify({
    id: node.ID, name: node.Name, status: node.Status, alex_version: node.Version, alex_commit: node.Commit, labels: node.Labels ?? {},
    active_slots: node.ActiveSlots ?? 0, slot_cap: node.SlotCap, slot_source: node.SlotSource, automatic_slots: node.AutoSlotCap, resources: node.Resources,
    last_seen_at: node.LastSeenAt, program_started_at: node.StartedAt, computer_started_at: node.BootedAt, last_hub_event_seq: node.LastHubEventSeq,
    harnesses: (node.Harnesses ?? []).map((h) => ({
      harness: h.Harness, version: h.Version, status: h.Status, health: h.Health,
      catalog_source: h.Capabilities?.catalog?.source, catalog_models: h.Capabilities?.catalog?.models?.length ?? 0, catalog_updated_at: h.Capabilities?.catalog?.updated_at,
    })),
  }, null, 2);
  return (
    <Dialog open onOpenChange={(open) => { if (!open) close(); }} size="lg" title={t`诊断快照`} note={t`排查问题时发给别人看的，不含令牌和凭据。`} foot={<Button variant="ghost" onClick={close}>{t`关闭`}</Button>}>
      <Code label={t`诊断快照`}>{text}</Code>
    </Dialog>
  );
}
