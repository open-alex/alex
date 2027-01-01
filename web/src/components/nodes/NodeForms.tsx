import { t } from "@lingui/core/macro";
import { useState, type ReactNode } from "react";
import type { NodeInfo } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { TextField } from "@/components/kit/form";
import { Stack, Text } from "@/components/kit/layout";
import { Code } from "@/components/kit/parts";

type Labels = Record<string, string>;
type Save = (body: { name?: string; labels?: Labels }) => Promise<unknown>;

export const labelsToText = (labels: Labels | null) => Object.entries(labels ?? {}).map(([k, v]) => `${k}=${v}`).join(",");
function parseLabels(raw: string): Labels | null {
  if (!raw.trim()) return {};
  const out: Labels = Object.create(null);
  for (const part of raw.split(",")) {
    const idx = part.indexOf("="), key = part.slice(0, idx).trim();
    if (idx < 1 || !key || key in out) return null;
    out[key] = part.slice(idx + 1).trim();
  }
  return out;
}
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

/** 一张表单存一样东西：存好了才关，没存成写在里面。 */
function Sheet({ title, note, yes, ready, save, close, children }: { title: string; note?: string; yes: string; ready: boolean; save: () => Promise<unknown>; close: () => void; children: ReactNode }) {
  const [saving, setSaving] = useState(false), [failed, setFailed] = useState("");
  const go = async () => {
    setSaving(true); setFailed("");
    try { await save(); close(); } catch (e) { setFailed((e as Error).message); setSaving(false); }
  };
  return (
    <Dialog open hold onOpenChange={(open) => { if (!open && !saving) close(); }} title={title} note={note} size="sm"
      foot={<><Button variant="ghost" disabled={saving} onClick={close}>{t`取消`}</Button><Button variant="primary" disabled={!ready} loading={saving} onClick={() => void go()}>{yes}</Button></>}>
      <Stack className="gap-4">{children}{failed && <Text size="xs" tone="bad" role="alert">{failed}</Text>}</Stack>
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

export function LabelsDialog({ node, save, close }: { node: NodeInfo; save: Save; close: () => void }) {
  const [text, setText] = useState(labelsToText(node.Labels)), labels = parseLabels(text);
  return (
    <Sheet title={t`能力标签`} note={t`派活时按标签挑设备。写成 名字=值，用逗号隔开。`} yes={t`保存标签`} ready={!!labels} close={close} save={() => save({ labels: labels! })}>
      <TextField name={t`标签`} value={text} onChange={setText} placeholder="os=darwin,arch=arm64,gpu=apple-m4" error={labels ? undefined : t`要写成 名字=值，用逗号隔开，名字不能重复`} />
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
