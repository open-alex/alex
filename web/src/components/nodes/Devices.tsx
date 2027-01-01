import { t } from "@lingui/core/macro";
import { useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { CircleArrowUp, GripVertical, Monitor } from "lucide-react";
import { useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { useLocation } from "wouter";
import { api, type NodeInfo, type VersionInfo } from "@/api/client";
import { useOwnerPage } from "@/api/webAccess";
import { Button, IconButton } from "@/components/kit/button";
import { Checkbox, Chips, Pick } from "@/components/kit/form";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Notice, Split, Tools } from "@/components/kit/page";
import { Empty, Mark, Row } from "@/components/kit/parts";
import { Slides } from "@/components/shell/motion";
import { slots, useSorting } from "@/components/shell/useSorting";
import { isUnread, Reading, Unread } from "@/components/Unread";
import { DeviceDetail } from "./DeviceDetail";
import { shownLabels } from "./labels";
import { NodeBatchUpgrade } from "./NodeBatchUpgrade";
import { LabelsDialog } from "./NodeForms";
import { behind, busy, nodeAt, nodeConcern, nodeState, runnerName } from "./NodeVersion";
import { useDeviceOrder } from "./useDeviceOrder";

const IS = { all: () => true, online: (n: NodeInfo) => n.Status === "online", offline: (n: NodeInfo) => n.Status !== "online" };
const any = () => true;

/** 设备清单和打开的那一台。平时点一行是打开；整理时点一行是勾选，右边的把手拖着排。 */
export function Devices({ of: q, picked, alex, top, foot, onRemoved }: { of: UseQueryResult<NodeInfo[]>; picked?: string; alex?: VersionInfo; top: ReactNode; foot: ReactNode; onRemoved: (id: string) => void }) {
  const [, navigate] = useLocation(), qc = useQueryClient(), owner = useOwnerPage();
  const [filter, setFilter] = useState<keyof typeof IS>("all"), [label, setLabel] = useState(""), [ticked, tick] = useState<string[] | null>(null), [labelling, setLabelling] = useState<NodeInfo[]>();
  const list = useRef<HTMLDivElement>(null), stood = useRef(""), follow = useRef<{ id: string; grip: boolean }>(undefined);
  const { sorted: nodes, put } = useDeviceOrder(q.data ?? []), tidying = ticked !== null, refused = nodes.find((n) => n.Refused);

  // 每个标签有几台，多的在前。只有一种的分不出谁是谁，不列。
  const labels = new Map<string, { word: string; n: number }>();
  for (const { id, word } of nodes.flatMap(shownLabels)) labels.set(id, { word, n: (labels.get(id)?.n ?? 0) + 1 });
  const choices = [...labels].filter(([id, { n }]) => n < nodes.length || id === label).sort(([, a], [, b]) => b.n - a.n), by = labels.has(label) ? label : "";
  const shown = nodes.filter((n) => IS[filter](n) && (!by || shownLabels(n).some((l) => l.id === by)));
  const { list: ids, dragging, onPointerDown } = useSorting(list, shown.map((n) => n.ID), put, tidying ? "[data-grip]" : undefined, any);
  const rows = ids.flatMap((id) => shown.find((n) => n.ID === id) ?? []), chosen = rows.filter((n) => ticked?.includes(n.ID));

  // 没点过哪台时先看在忙的那台，之后不跟着忙闲跳来跳去。
  const n = picked ? nodes.find((it) => it.ID === picked) : shown.find((it) => it.ID === stood.current) ?? shown.find(busy) ?? shown[0];
  if (n && !picked) stood.current = n.ID;

  // 用键盘挪了一台，焦点跟着它走。
  useLayoutEffect(() => {
    if (!follow.current) return;
    list.current?.querySelector<HTMLElement>(`[data-p="${follow.current.id}"] ${follow.current.grip ? "[data-grip]" : ".k-row-hit"}`)?.focus({ preventScroll: true });
    follow.current = undefined;
  });
  const onKeyDown = (e: KeyboardEvent) => {
    const from = e.target as HTMLElement, grip = !!from.closest("[data-grip]"), id = from.closest<HTMLElement>("[data-p]")?.dataset.p, step = { ArrowUp: -1, ArrowDown: 1 }[e.key];
    if (e.metaKey || e.ctrlKey) return;
    if (id && step && (grip || e.altKey)) {
      e.preventDefault();
      const at = ids.indexOf(id), to = at + step, next = [...ids];
      if (to < 0 || to >= ids.length) return;
      next.splice(to, 0, next.splice(at, 1)[0]!);
      follow.current = { id, grip };
      return put(next);
    }
    const all = [...(list.current?.querySelectorAll<HTMLElement>(".k-row-hit") ?? [])], at = all.indexOf(from);
    const to = all[{ ArrowUp: at - 1, ArrowDown: at + 1, Home: 0, End: all.length - 1 }[e.key] ?? -1];
    if (at < 0 || !to || e.altKey) return;
    e.preventDefault();
    to.focus();
  };

  const turn = (of: NodeInfo[], on: boolean) => tick((was) => { const keys = of.map((it) => it.ID), rest = (was ?? []).filter((id) => !keys.includes(id)); return on ? [...rest, ...keys] : rest; });
  const late = alex ? nodes.filter((it) => behind(it, alex)).length : 0;
  const tools = (
    <Tools pane>
      <Chips label={t`设备状态`} value={filter} onChange={setFilter} of={[{ value: "all", label: t`全部` }, { value: "online", label: t`在线` }, { value: "offline", label: t`离线` }]} />
      {choices.length > 0 && <Pick label={t`按标签筛选`} value={by} onChange={setLabel} of={[{ value: "", label: t`全部标签` }, ...choices.map(([value, { word, n }]) => ({ value, label: word, note: String(n) }))]} />}
      <Grow />
      {nodes.length > 1 && !tidying && <Button variant="ghost" title={t`勾选几台一起改标签或升级，拖着排先后`} onClick={() => tick([])}>{t`整理`}</Button>}
      {tidying && <Stack data-batch className="w-full pt-1 md:pl-2">
        <Flex>
          <Checkbox label={t`全选这里的`} checked={rows.length > 0 && chosen.length === rows.length} some={chosen.length > 0} disabled={!rows.length} onChange={(on) => turn(rows, on)} />
          <Text size="xs" tone={chosen.length ? "ink" : "soft"} role="status">{chosen.length ? t`已选 ${chosen.length} 台` : t`勾选要一起改的`}</Text><Grow />
          <Button disabled={!chosen.length} onClick={() => setLabelling(chosen)}>{t`改标签`}</Button>
          {alex && <NodeBatchUpgrade nodes={chosen} alex={alex} disabled />}
          <Button variant="ghost" onClick={() => tick(null)}>{t`完成`}</Button>
        </Flex>
      </Stack>}
    </Tools>
  );
  const row = (it: NodeInfo) => {
    const { tone, name } = nodeState(it), concern = nodeConcern(it), on = it.Status === "online", engines = (it.Harnesses ?? []).map((h) => runnerName(h.Harness)).join(" · ") || t`没有执行器`, has = ticked?.includes(it.ID) ?? false, words = shownLabels(it);
    return <Row key={it.ID} hooks={{ "data-node-row": it.Name, "data-device": it.ID, "data-p": it.ID, "data-drag": dragging === it.ID ? "" : undefined }} title={it.Name}
      current={tidying ? has : it.ID === n?.ID} onOpen={() => tidying ? turn([it], !has) : navigate(nodeAt(it.ID))}
      lead={tidying ? <Checkbox label={t`选择 ${it.Name}`} checked={has} onChange={(yes) => turn([it], yes)} /> : <Mark tone={concern ? "warn" : tone} />}
      time={<>{owner && behind(it, alex) && <span data-behind className="mr-2 inline-flex items-center gap-1 align-bottom text-live"><CircleArrowUp className="size-3" aria-hidden="true" />{t`可升级`}</span>}{name}</>}
      control={tidying ? [<IconButton key="grip" label={t`拖动「${it.Name}」排先后，也可以按上下键`} icon={<GripVertical />} className="cursor-grab touch-none text-faint" hooks={{ "data-grip": "" }} />] : undefined}
      note={<Stack className="gap-0.5">
        <Flex className="justify-between gap-3"><Text size="xs" tone={concern ? "warn" : "soft"} clip>{concern || engines}</Text>{on && it.SlotCap != null && <Text size="xs" tone="faint" className="shrink-0 tabular-nums">{it.ActiveSlots ?? 0} / {it.SlotCap}</Text>}</Flex>
        {words.length > 0 && <Text size="xs" tone="faint" clip data-row-labels title={words.map((l) => l.word).join(" · ")}>{words.map((l, i) => <span key={l.id} className={l.own ? "text-muted-foreground" : undefined}>{i > 0 && " · "}{l.word}</span>)}</Text>}
      </Stack>} />;
  };
  return (
    <>
      <Split open={!!picked} back={t({ message: "设备", context: "导航" })} onBack={() => navigate("/nodes")} tools={tools}
        list={<>
          <Stack className="mb-2 gap-2 empty:hidden">
            {top}
            {!!nodes.length && !nodes.some(IS.online) && <Notice tone="bad" title={t`没有一台设备在线`}>{refused?.Refused ? `${refused.Name} · ${refused.Refused.Why}` : t`现在没法派活。把其中一台打开，或者配对一台新的。`}</Notice>}
            {owner && alex && late > 0 && !tidying && <Flex data-upgrades className="justify-between px-2"><Text size="xs" tone="soft">{t`${late} 台可以升级到 ${alex.version}`}</Text><NodeBatchUpgrade nodes={nodes} alex={alex} /></Flex>}
          </Stack>
          {isUnread(q) ? <Stack className="px-2"><Unread of={q} /></Stack> : !q.data ? <Stack className="px-2"><Reading of={q} /></Stack>
            : !nodes.length ? <Empty icon={<Monitor />} title={t`尚未配对设备`} note={t`点上面的「配对设备」，把第一台接进来。`} />
            : !shown.length ? <Text block tone="soft" className="px-2 py-6 text-center">{by ? t`没有符合这两个条件的设备` : filter === "offline" ? t`没有离线的设备` : t`没有在线的设备`}</Text>
            : <Slides of={ids.join() + !!dragging} ms={210} find={() => slots(list.current!)}>
              <div ref={list} className="relative flex flex-col" onKeyDown={onKeyDown} onPointerDown={onPointerDown} role="list" aria-label={t`设备清单`}>{rows.map(row)}</div>
            </Slides>}
          {!!nodes.length && <Flex className="k-head mt-3 px-2">{foot}</Flex>}
        </>}
        detail={n ? <DeviceDetail key={n.ID} node={n} nodes={nodes} alex={alex} onRemoved={onRemoved} />
          : picked && q.data ? <Empty icon={<Monitor />} title={t`找不到设备 ${picked}`} action={<Button onClick={() => navigate("/nodes")}>{t`返回设备列表`}</Button>} />
          : picked && isUnread(q) ? <Stack className="p-4"><Unread of={q} /></Stack> : null} />
      {labelling && <LabelsDialog nodes={labelling} close={() => setLabelling(undefined)} save={async (node, body) => { await api.updateNode(node.ID, body); for (const key of ["nodes", "node", "tiers"]) void qc.invalidateQueries({ queryKey: [key] }); }} />}
    </>
  );
}
