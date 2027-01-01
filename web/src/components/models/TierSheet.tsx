import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowDown, ArrowUp, Plus } from "lucide-react";
import { useState } from "react";
import { api, type ModelCandidate, type ModelTier, type NodeInfo } from "@/api/client";
import { ModelPicker, type PickerModel } from "@/components/affect/model-picker";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { Button, IconButton } from "@/components/kit/button";
import { Drawer } from "@/components/kit/dialog";
import { AreaField, CheckField, PickField, SwitchField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Facts, Glyph, Row, Rows } from "@/components/kit/parts";
import { plainName } from "@/lib/modelNames";
import { useAvailability } from "./availability";
import { effortShort, effortsForSelection, harnessDisplayName, inScope, listedAs, namesOn, resolveCatalog, supportText } from "./modelUtils";

/** Ids of the rows that are no model: what is used then is decided somewhere else. */
const DEFAULT = "\u0000default", EXECUTOR = "\u0000executor";
const scoped = (c: ModelCandidate) => !!c.allowed_node_ids?.length;

/** One tier: what it is for, and who is asked first, second and so on. Nothing counts until it is saved. */
export function TierSheet({ tier, open, onOpenChange, nodes: devices, sends }: { tier: ModelTier; open: boolean; onOpenChange: (open: boolean) => void; nodes: NodeInfo[]; /** What is sent to this tier without being asked */ sends?: string }) {
  const qc = useQueryClient(), { harnesses, nodes, blocked } = useAvailability(devices);
  const [name, setName] = useState(tier.name), [description, setDescription] = useState(tier.description), [isDefault, setIsDefault] = useState(tier.is_default), [list, setList] = useState(tier.candidates), [at, setAt] = useState(-1);
  const save = useMutation({
    mutationFn: () => api.updateTier(tier.id, { id: tier.id, name: name.trim() || tier.name, description: description.trim(), is_default: isDefault, candidates: list }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["tiers"] });
      void qc.invalidateQueries({ queryKey: ["status"] });
      onOpenChange(false);
    },
  });
  const change = (i: number, patch: Partial<ModelCandidate>) => {
    const reset = "model" in patch || "harness" in patch ? { follow: undefined, listed: undefined, inherited_node_ids: undefined } : {};
    setList((was) => was.map((c, k) => (k === i ? { ...c, ...reset, ...patch } : c)));
  };
  const move = (i: number, by: -1 | 1) => {
    setList((was) => { const next = [...was]; next.splice(i + by, 0, ...next.splice(i, 1)); return next; });
    setAt((now) => now === i ? i + by : now === i + by ? i : now);
  };
  const remove = (i: number) => { setList((was) => was.filter((_, k) => k !== i)); setAt(-1); };
  /** One model that was written twice, once for each device: the devices of both can take it. */
  const join = (first: number, second: number) => {
    const [a, b] = [list[first]!.allowed_node_ids, list[second]!.allowed_node_ids], on = a?.length && b?.length ? [...new Set([...a, ...b])] : undefined;
    setList((was) => was.flatMap((c, i) => (i === second ? [] : [i === first ? { ...c, allowed_node_ids: on } : c])));
    setAt(first);
  };
  const add = () => {
    setAt(list.length);
    setList((was) => [...was, { harness: harnesses.find((h) => h !== was[0]?.harness) ?? harnesses[0]!, model: "", effort: "medium" }]);
  };
  return (
    <Drawer wide open={open} onOpenChange={(to) => !save.isPending && onOpenChange(to)} title={t`编辑档位：${tier.name}`} note={t`从上往下试，限流或离线时换下一个。在命令行里写作 ${tier.id}。`}
      foot={<>{save.error && <Text size="xs" tone="bad" role="alert" className="mr-auto self-center">{save.error.message}</Text>}<Button variant="ghost" disabled={save.isPending} onClick={() => onOpenChange(false)}>{t`取消`}</Button>
        <Button variant="primary" loading={save.isPending} disabled={!list.length || list.some(blocked)} onClick={() => save.mutate()}>{t`保存档位`}</Button></>}>
      <TextField name={t`档位名称`} value={name} onChange={setName} placeholder={t`例如：日常主力`} />
      <AreaField name={t`用途说明`} rows={2} value={description} onChange={setDescription} placeholder={t`说明适合哪类任务`} />
      <SwitchField name={t`设为默认档位`} note={t`新对话没选档位时用它`} checked={isDefault} onChange={(on) => { setIsDefault(on); if (on && list[0]?.follow === "default") change(0, { follow: undefined, inherited_node_ids: undefined }); }} />
      <Sec bare name={t`候选`} note={t`${list.length} 个`} acts={<Button icon={<Plus />} disabled={!harnesses.length} onClick={add}>{t`添加备用`}</Button>}>
        {tier.id === "fast" && <Text block size="xs" tone={list.some((c) => c.harness === "cc") ? "soft" : "warn"} className="leading-5">{t`起标题和整理知识只问这一档里的 Claude Code。别的执行器每问一次都要多带上万字的说明，不划算。`}{sends && " " + sends}</Text>}
        {list.map((c, i) => <Candidate key={i} {...{ c, i, nodes, harnesses, blocked }} last={i === list.length - 1} alone={list.length === 1} follows={!isDefault && tier.id !== "review"} open={at === i} onOpen={() => setAt(at === i ? -1 : i)}
          twin={c.model && !c.follow ? list.findIndex((it) => !it.follow && it.harness === c.harness && !!it.model && plainName(it.model) === plainName(c.model!)) : -1}
          onChange={(patch) => change(i, patch)} onMove={(by) => move(i, by)} onRemove={() => remove(i)} onJoin={(first) => join(first, i)} />)}
      </Sec>
    </Drawer>
  );
}

function Candidate({ c, i, last, alone, follows, open, twin, nodes, harnesses, blocked, onOpen, onChange, onMove, onRemove, onJoin }: {
  c: ModelCandidate; i: number; last: boolean; alone: boolean; /** It may follow the default model */ follows: boolean; open: boolean; /** The first with the same model */ twin: number;
  nodes: NodeInfo[]; harnesses: string[]; blocked: (c: ModelCandidate) => boolean;
  onOpen: () => void; onChange: (patch: Partial<ModelCandidate>) => void; onMove: (by: -1 | 1) => void; onRemove: () => void; onJoin: (first: number) => void;
}) {
  const models = resolveCatalog(inScope(nodes, c), "", c.harness)?.models ?? [], picked = c.model && listedAs(models, c.model)?.id || c.model;
  const model = c.follow === "default" ? t`跟随默认模型` : c.follow === "executor" ? t`执行器默认型号` : picked || t`随设备默认`;
  const where = scoped(c) ? c.allowed_node_ids!.map((id) => nodes.find((n) => n.ID === id || n.Name === id)?.Name ?? id).join("、") : t`自动选设备`;
  return (
    <Stack data-tier-candidate={i} className={i ? "border-t" : ""}>
      <Rows><Row lead={<Glyph><ExecutorLogo executor={c.harness} size="xs" /></Glyph>} title={<>{i + 1}. {harnessDisplayName(c.harness)} · {model}</>} opens={open ? t`收起候选 ${i + 1}` : t`展开候选 ${i + 1}`} note={`${t`思考强度`} ${effortShort(c.effort)} · ${where}`} onOpen={onOpen}
        control={[<Flex key="move" className="gap-0"><IconButton label={t`上移`} icon={<ArrowUp />} disabled={!i} onClick={() => onMove(-1)} /><IconButton label={t`下移`} icon={<ArrowDown />} disabled={last} onClick={() => onMove(1)} /></Flex>]}
        menu={[{ label: open ? t`收起` : t`展开`, onSelect: onOpen }, { label: t`删除候选`, danger: true, divider: true, disabled: alone, onSelect: onRemove }]} /></Rows>
      {twin >= 0 && twin < i && <Flex wrap data-same-model={twin} className="justify-between pb-2"><Text size="xs" tone="soft">{t`和 #${twin + 1} 是同一个模型，名字会自动对应，不用分开写。`}</Text><Button size="xs" onClick={() => onJoin(twin)}>{t`合成一项`}</Button></Flex>}
      {blocked(c) && <Text block size="xs" tone="warn" role="alert" className="pb-2">{t`此候选已移除或默认模型不可用。请换一个候选，或到「执行器与目录」恢复。`}</Text>}
      {open && <Edit {...{ c, i, follows, nodes, harnesses, blocked, onChange }} />}
    </Stack>
  );
}

function Edit({ c, i, follows, nodes, harnesses, blocked, onChange }: { c: ModelCandidate; i: number; follows: boolean; nodes: NodeInfo[]; harnesses: string[]; blocked: (c: ModelCandidate) => boolean; onChange: (patch: Partial<ModelCandidate>) => void }) {
  const [search, find] = useState(""), typed = search.trim(), cat = resolveCatalog(inScope(nodes, c), "", c.harness), models = cat?.models ?? [], names = namesOn(nodes, c), auto = !scoped(c);
  const keep = (model: string) => c.effort && effortsForSelection(cat, model).includes(c.effort) ? c.effort : "";
  const hit = models.filter((m) => [m.id, m.label, ...(m.names ?? [])].some((it) => it.toLowerCase().includes(typed.toLowerCase())));
  const known = (id: string) => models.some((m) => [m.id, ...(m.names ?? [])].includes(id)), picked = c.model && listedAs(models, c.model)?.id || c.model || "";
  const own = [c.model && !known(c.model) ? c.model : "", typed && !known(typed) && !blocked({ ...c, model: typed }) ? typed : ""].filter((id, n, all) => id && all.indexOf(id) === n);
  const rows: PickerModel[] = [
    ...(typed ? [] : [
      ...(follows ? [{ id: DEFAULT, name: t`跟随默认模型` }] : []),
      { id: EXECUTOR, name: t`跟随执行器默认型号` },
      ...(blocked({ ...c, model: "" }) ? [] : [{ id: "", name: cat?.default_model ? t`随设备默认（${cat.default_model}）` : t`随设备默认` }]),
    ]),
    ...own.map((id) => ({ id, name: id === c.model ? id : t`使用自定义: ${id}` })),
    ...hit.map((m) => ({ id: m.id, name: m.id, description: supportText(nodes, { ...c, model: m.id, effort: "" }) })),
  ];
  const pick = (id: string) => {
    find("");
    if (id === DEFAULT || id === EXECUTOR) onChange({ model: "", follow: id === DEFAULT ? "default" : "executor" });
    else onChange({ model: id, ...(known(id) && { listed: true }), effort: keep(id) });
  };
  const toggle = (id: string, on: boolean) => { const next = on ? [...new Set([...(c.allowed_node_ids ?? []), id])] : (c.allowed_node_ids ?? []).filter((it) => it !== id); onChange({ allowed_node_ids: next.length ? next : undefined }); };
  return (
    <Stack className="gap-4 pt-1 pb-5">
      <PickField name={t`执行器`} label={t`候选 #${i + 1} 执行器`} value={c.harness} of={harnesses.map((h) => ({ value: h, label: harnessDisplayName(h) }))}
        onChange={(harness) => onChange({ harness, model: "", effort: c.effort && effortsForSelection(resolveCatalog(inScope(nodes, c), "", harness), "").includes(c.effort) ? c.effort : "" })} />
      <Stack><ModelPicker models={rows} value={c.follow === "default" ? DEFAULT : c.follow === "executor" ? EXECUTOR : picked} onPick={pick} search={search} onSearch={find} suggested={typed ? hit.length === 1 ? hit[0]!.id : own.includes(typed) ? typed : undefined : undefined}
        efforts={["", ...effortsForSelection(cat, c.model ?? "")].map((id) => ({ id, label: effortShort(id) }))} effort={c.effort || ""} onEffort={(effort) => onChange({ effort })} source={t`各设备报上来的模型`} typeFirst={false} /></Stack>
      {!!names.length && <Stack data-model-names className="gap-1.5"><Text size="xs" tone="soft">{t`各设备上的叫法不同，派过去时自动换成那台的名字：`}</Text><Facts wide of={names.map((n) => [n.node, <Text key={n.node} mono>{n.name}</Text>])} /></Stack>}
      <SwitchField name={t`自动选择设备`} note={t`关掉后，只在勾选的设备上用它`} checked={auto} onChange={(on) => onChange({ allowed_node_ids: on || !nodes[0] ? undefined : [nodes[0].ID] })} />
      {!auto && <Stack className="gap-2.5">{nodes.map((n) => <CheckField key={n.ID} name={n.Name} note={n.Status === "online" ? undefined : t`离线`} checked={[n.ID, n.Name].some((id) => c.allowed_node_ids!.includes(id))} onChange={(on) => toggle(n.ID, on)} />)}</Stack>}
    </Stack>
  );
}
