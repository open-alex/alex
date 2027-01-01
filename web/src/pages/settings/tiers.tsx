import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type ModelCandidate, type ModelTier, type NodeInfo } from "@/api/client";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { Button } from "@/components/kit/button";
import { PickField } from "@/components/kit/form";
import { Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Facts, Fold, Glyph, Row, Tag, type Tone } from "@/components/kit/parts";
import { useAvailability } from "@/components/models/availability";
import { describe, listed, modelLabel, useModelEditor } from "@/components/models/ModelDefaults";
import { effortShort, harnessDisplayName, inScope, modelSupport, namesOn, resolveCandidateModelLabel, supportText } from "@/components/models/modelUtils";
import { TierSheet } from "@/components/models/TierSheet";
import { toast } from "@/components/shell/Toast";
import { Reading } from "@/components/Unread";
import { Trouble } from "./capability";

/** Which model new work is given to, and what is tried when that one cannot. */
export function Tiers() {
  const qc = useQueryClient(), devices = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }), q = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });
  const { nodes, blocked } = useAvailability(devices.data ?? []), editor = useModelEditor(), [edit, setEdit] = useState<{ n: number; tier: ModelTier }>(), [open, setOpen] = useState(false);
  const desk = useMutation({ mutationFn: (desk_tier: string) => api.editModels({ tier: "workhorse", purpose: "exceptions", desk_tier }), onSuccess: async () => { await qc.invalidateQueries({ queryKey: ["tiers"] }); toast(t`已保存，下一件事起生效`); } });
  const wait = [devices, q].find((it) => !it.data), data = q.data;
  if (wait || !data) return <Sec name={t`默认模型`} bare><Reading of={wait ?? q} /></Sec>;
  const main = data.tiers.find((it) => it.is_default)!, light = data.tiers.find((it) => it.id === "fast")!, shared = data.tiers.find((it) => it.id === "workhorse")!;
  const first = main.daily ?? main.candidates[0]!, small = light.candidates[0]!, now = data.preview?.[main.daily ? "default" : main.id], cli = data.cli_choice, names = new Map(namesOn(nodes, first).map((n) => [n.node, n.name]));
  const tierName = (id?: string) => data.tiers.find((it) => it.id === id)?.name ?? t`跟随默认模型`;
  // The one that names conversations need not be the first: those that take much more for one question are passed over.
  const namer = data.titles_by, sends = namer
    ? t`起标题时，你在新对话里说的头三句和回答的开头会发给 ${harnessDisplayName(namer.harness)} · ${resolveCandidateModelLabel(namer, nodes)}。Alex 替项目提交前，你就那处改动说过的话、回答的开头、改到的文件名和仓库最近几条提交说明也会发给它，用来写提交说明；没开分类器时，还用来看你是不是要先别提交。`
    : t`这一档里现在没有适合起标题的执行器，新对话先用你说的第一句当标题`;
  const state = (tier: ModelTier): [Tone, string] => {
    const at = data.preview?.[tier.id], on = nodes.find((n) => n.ID === at?.node);
    return !at?.candidate ? ["bad", t`暂无可用`] : at.fallback ? ["warn", t`使用备用模型`] : on && modelSupport(on, at.candidate) !== "yes" ? ["warn", t`待核实`] : ["good", t`主选可用`];
  };
  return (
    <>
      <Stack className="gap-1">
        <Sec name={t`默认模型`} note={t`新对话和新任务都用它`}>
          <Row hooks={{ "data-default-model": "" }} lead={<Glyph big><ExecutorLogo executor={first.harness} size="md" /></Glyph>} title={<Text strong>{modelLabel(listed(nodes, first))}</Text>} note={`${harnessDisplayName(first.harness)} · ${t`思考强度`} ${effortShort(first.effort)}`}
            value={now?.reason ? <Tag tone="warn">{t`暂时用不了`}</Tag> : now?.fallback ? <Tag tone="warn">{t`使用备用模型`}</Tag> : undefined} control={[<Button key="change" aria-label={t`更换默认模型`} onClick={() => editor.edit(main)}>{t`更换`}</Button>]} />
          <Row hooks={{ "data-light-model": "" }} title={t`轻量任务`} note={small.follow === "default" || (light.is_default && !light.daily) ? t`跟随默认模型` : describe(listed(nodes, small))} control={[<Button key="change" aria-label={t`更换轻量任务模型`} onClick={() => editor.edit(light, true)}>{t`更换`}</Button>]} />
        </Sec>
        {now?.reason && <Text block size="xs" tone="warn" className="[overflow-wrap:anywhere]">{now.reason}</Text>}
        {now?.fallback && now.candidate && <Text block size="xs" tone="warn">{t`主选暂不可用，预计使用备用模型 ${describe(now.candidate)}`}</Text>}
        {editor.receipt}
        <Fold name={t`查看设备`} note={supportText(nodes, first)}>
          <Stack className="pt-1 pb-2"><Facts wide of={inScope(nodes, first).map((n) => [n.Name, [names.get(n.Name), modelSupport(n, first) === "yes" ? t`报告支持` : modelSupport(n, first) === "unknown" ? t`待核实` : t`不支持`, n.Status !== "online" && t`离线`].filter(Boolean).join(" · ")])} /></Stack>
        </Fold>
      </Stack>

      <Sec name={t`派发档位`} note={t`从上往下试，限流或离线时换下一个`}>
        {data.tiers.map((tier) => {
          const [tone, word] = state(tier);
          return <Row key={tier.id} hooks={{ "data-tier-row": tier.id }} title={<>{tier.name}{tier.is_default && <Text size="xs" tone="soft">{" · "}{t`默认`}</Text>}</>} opens={t`编辑${tier.name}`} note={chain(tier.candidates, nodes) + (tier.candidates.some(blocked) ? " · " + t`会跳过已移除的` : "")} value={<Tag tone={tone}>{word}</Tag>}
            onOpen={() => { setEdit((was) => ({ n: (was?.n ?? 0) + 1, tier })); setOpen(true); }} />;
        })}
      </Sec>

      <Stack className="gap-1">
        <Sec name={t`单独指定的地方`} note={t`没单独指定的都用默认模型`}>
          <PickField name={t`总台`} value={desk.isPending ? desk.variables : shared.desk_tier || "default"} disabled={desk.isPending} onChange={(to) => desk.mutate(to)} of={[{ value: "default", label: t`跟随默认模型` }, ...data.tiers.map((it) => ({ value: it.id, label: it.name }))]} />
          <Row title={t`飞书私聊`} value={tierName(data.private_tier)} to="/settings?section=feishu" />
          <Row title={t`命令行`} value={cli && (cli.harness || cli.model || cli.effort) ? describe(cli) : t`跟随默认模型`} />
        </Sec>
        <Trouble of={desk.error} />
      </Stack>
      {editor.dialog(nodes)}
      {edit && <TierSheet key={edit.n} tier={edit.tier} open={open} onOpenChange={setOpen} nodes={devices.data!} sends={edit.tier.id === "fast" ? sends : undefined} />}
    </>
  );
}

/** Who is asked, in order. Two say enough; the rest is in the tier itself. */
function chain(list: ModelCandidate[], nodes: NodeInfo[]) {
  const words = list.slice(0, 2).map((c) => [harnessDisplayName(c.harness), c.follow === "default" ? t`默认模型` : resolveCandidateModelLabel(c, nodes), c.effort && effortShort(c.effort)].filter(Boolean).join(" ")), more = list.length - 2;
  return words.join(" → ") + (more > 0 ? t`，另有 ${more} 个备用` : "");
}
