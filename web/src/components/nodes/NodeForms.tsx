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

type Labels = Record<string, string>;
type Save = (body: { name?: string; labels?: Labels }) => Promise<unknown>;

/** 别名存在 alias 标签里，可以有几个。标签之间用逗号隔开，所以别名之间用顿号。 */
function withAlias(labels: Labels | null, alias: string): Labels {
  const { alias: _, ...rest } = labels ?? {};
  const names = alias.split(/[、,，;；]/).map((name) => name.trim()).filter(Boolean);
  return names.length ? { ...rest, alias: names.join("、") } : rest;
}
const SYSTEM: Labels = { darwin: "macOS", linux: "Linux", windows: "Windows" };
/** 标签照人的说法写。 */
export const labelWords = (labels: Labels | null) => Object.entries(labels ?? {})
  .map(([k, v]) => k === "os" ? SYSTEM[v] ?? v : k === "arch" ? v : k === "alias" ? t`也叫 ${v}` : `${k}=${v}`).join(" · ");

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
const nameOf = (key: string) => key === "alias" ? t`别名` : key;
const keyOf = (name: string) => name.trim() === t`别名` ? "alias" : name.trim();
interface LabelRow { id: number; name: string; value: string }

/** 逐行增、改、删。 */
export function LabelsDialog({ node, save, close }: { node: NodeInfo; save: Save; close: () => void }) {
  const last = useRef(0), list = useRef<HTMLElement>(null), add = useRef<HTMLButtonElement>(null);
  const row = (name = "", value = ""): LabelRow => ({ id: ++last.current, name, value });
  const [before] = useState(() => Object.fromEntries(Object.entries(node.Labels ?? {}).filter(([key]) => !REPORTED.includes(key))));
  const [rows, setRows] = useState(() => { const now = Object.entries(before); return now.length ? now.map(([key, value]) => row(nameOf(key), value)) : [row()]; });
  const [tried, setTried] = useState(false);
  const filled = rows.filter((r) => r.name.trim() || r.value.trim());
  const nameError = (r: LabelRow) => {
    const key = keyOf(r.name);
    if (!key) return tried && !!r.value.trim() && t`写上名称`;
    if (/[=,]/.test(key)) return t`名称里不能有等号和逗号`;
    if (REPORTED.includes(key)) return t`这一项由设备上报，不能改`;
    return rows.some((other) => other.id < r.id && keyOf(other.name) === key) && t`这个名称已经有了`;
  };
  const check = () => { setTried(true); return !filled.some((r) => !r.name.trim() || !r.value.trim() || nameError(r)); };
  const keep = () => {
    // 开着这个框的时候设备可能又报了新的，所以只把这里改过的并进现在的标签。
    const wanted = Object.fromEntries(filled.map((r) => [keyOf(r.name), r.value.trim()])), next: Labels = { ...node.Labels };
    for (const key of Object.keys(before)) if (!(key in wanted)) delete next[key];
    for (const [key, value] of Object.entries(wanted)) if (before[key] !== value) next[key] = value;
    return save({ labels: withAlias(next, next.alias ?? "") });
  };
  const edit = (id: number, change: Partial<LabelRow>) => setRows((all) => all.map((r) => r.id === id ? { ...r, ...change } : r));
  const reported = Object.fromEntries(Object.entries(node.Labels ?? {}).filter(([key]) => REPORTED.includes(key)));
  return (
    <Sheet title={t`编辑「${node.Name}」的标签`} note={t`派活时会按标签挑设备，例如 net=corp。`} yes={t`保存标签`} check={check} close={close} save={keep}>
      <Stack ref={list} className="gap-2">
        {rows.map((r) => (
          <Grid key={r.id} data-label-row={keyOf(r.name)} className="grid-cols-[minmax(0,2fr)_minmax(0,3fr)_auto] items-start gap-2">
            <TextCell label={t`标签名称`} value={r.name} placeholder={t`名称，如 net`} error={nameError(r)} onChange={(name) => edit(r.id, { name })} />
            <TextCell label={t`标签的值`} value={r.value} placeholder={t`值，如 corp`} error={tried && !!r.name.trim() && !r.value.trim() && t`写上值`} onChange={(value) => edit(r.id, { value })} />
            <IconButton size="md" label={r.name.trim() ? t`删除标签 ${r.name.trim()}` : t`删除这一行`} icon={<X />} onClick={() => { setRows((all) => all.filter((other) => other.id !== r.id)); add.current?.focus(); }} />
          </Grid>
        ))}
        <Button ref={add} variant="ghost" className="-ml-2 self-start" icon={<Plus />} onClick={() => {
          flushSync(() => setRows((all) => [...all, row()]));
          list.current?.querySelector<HTMLInputElement>("[data-label-row]:nth-last-child(2) input")?.focus();
        }}>{t`添加标签`}</Button>
      </Stack>
      {Object.keys(reported).length > 0 && <Text size="xs" tone="soft">{t`设备自己上报，不能改：`}{labelWords(reported)}</Text>}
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
