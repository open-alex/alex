import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { Monitor, Plus, ScanLine } from "lucide-react";
import { useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { Redirect, useLocation, useParams, useSearch } from "wouter";
import { api, type NodeInfo, type VersionInfo } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Chips } from "@/components/kit/form";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Notice, Page, Split, Tools } from "@/components/kit/page";
import { Empty, Mark, Row } from "@/components/kit/parts";
import { DeviceDetail } from "@/components/nodes/DeviceDetail";
import { feishuState, HubDialog } from "@/components/nodes/HubDialog";
import { NodeBatchUpgrade } from "@/components/nodes/NodeBatchUpgrade";
import { upgrading } from "@/components/nodes/NodeUpgrade";
import { busy, nodeAt, nodeConcern, nodeState, runnerName } from "@/components/nodes/NodeVersion";
import { PairNodeDialog } from "@/components/nodes/PairNodeDialog";
import { PendingPairLine } from "@/components/nodes/PendingPairLine";
import { RepositoryView, type RepoPanel } from "@/components/nodes/RepositoryView";
import { useRepositories } from "@/components/nodes/repositories";
import { usePairing } from "@/components/nodes/usePairing";
import { toast } from "@/components/shell/Toast";
import { isUnread, Reading, Unread } from "@/components/Unread";

/** 仓库以前是单独一页。旧地址和它带的参数都落到设备页的「仓库」里。 */
export function RepositoriesMoved() {
  const was = new URLSearchParams(useSearch());
  was.set("view", "repo");
  return <Redirect to={"/nodes?" + was} replace />;
}

/** 设备，和它们上面的代码。 */
export function NodesPage() {
  const { nodeId } = useParams<{ nodeId?: string }>(), [, navigate] = useLocation(), asked = new URLSearchParams(useSearch()).get("view"), view = !nodeId && asked === "repo" ? "repo" : "devices";
  const qc = useQueryClient(), [pairOpen, setPairOpen] = useState(false), [hubOpen, setHubOpen] = useState(false), [panel, show] = useState<RepoPanel>();
  const nodesQ = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, refetchInterval: (q) => (q.state.data?.some(upgrading) ? 1000 : false) });
  const status = useQuery({ queryKey: ["status"], queryFn: api.status }).data, feishu = useQuery({ queryKey: ["feishuStatus"], queryFn: api.feishuStatus }).data;
  const { inventory, repos } = useRepositories(), pairing = usePairing(pairOpen), nodes = nodesQ.data ?? [];
  const refresh = useMutation({
    mutationFn: () => Promise.allSettled(nodes.filter((n) => n.Status === "online").map((n) => api.refreshNodeCatalog(n.ID))),
    onSuccess: (done) => {
      const failed = done.filter((it) => it.status === "rejected").length;
      for (const key of ["nodes", "node", "tiers"]) void qc.invalidateQueries({ queryKey: [key] });
      toast(failed ? t`${failed} 台没刷新成，其余的都刷新了` : t`模型目录都刷新了`, { bad: failed > 0 });
    },
  });
  return (
    <Page pane name={t({ message: "设备", context: "导航" })} view={view} onView={(to) => navigate(to === "repo" ? "/nodes?view=repo" : "/nodes")}
      views={[{ id: "devices", name: t({ message: "设备", context: "导航" }), n: nodesQ.data?.length }, { id: "repo", name: t`仓库`, n: repos.length }]}
      act={view === "devices"
        ? <Button variant="ghost" icon={<Plus />} onClick={() => setPairOpen(true)}>{t`配对设备`}</Button>
        : <Button variant="ghost" icon={<ScanLine />} disabled={!inventory.data || inventory.data.Scanning || !nodesQ.data} onClick={() => show("scan")}>{t`扫描仓库`}</Button>}
      menu={view === "devices"
        ? [{ label: t`接入方式和 Hub`, onSelect: () => setHubOpen(true) }, { label: t`刷新全部模型目录`, disabled: refresh.isPending || !nodes.some((n) => n.Status === "online"), onSelect: () => refresh.mutate() }]
        : [{ label: t`从目录批量建项目`, onSelect: () => show("import") }, !!inventory.data?.State.Nodes?.length && { label: t`清除清单`, danger: true, divider: true, onSelect: () => show("clear") }]}>
      {view === "repo" ? <RepositoryView nodes={nodes} panel={panel} show={show} /> : (
        <Devices of={nodesQ} picked={nodeId} alex={status?.version} onRemoved={(id) => { pairing.clearIfNode(id); qc.removeQueries({ queryKey: ["node", id] }); navigate("/nodes", { replace: true }); }}
          top={<>
            <PendingPairLine pairing={pairing} onOpen={() => setPairOpen(true)} />
            {pairing.connectedNotice && <Notice tone="calm" title={pairing.connectedNotice} act={<Button variant="ghost" onClick={pairing.dismissConnectedNotice}>{t`知道了`}</Button>} />}
          </>}
          foot={<Button variant="ghost" className="h-auto min-h-7 max-w-full justify-start py-1 text-left whitespace-normal" onClick={() => setHubOpen(true)}>
            <Text size="xs" tone="soft">{[`Alex Hub ${status?.version?.version ?? ""}`, status?.slot_status && t`并发 ${status.slot_status.active} / ${status.slot_status.slot_cap}`, feishu && t`飞书${feishuState(feishu).name}`].filter(Boolean).join(" · ")}</Text>
          </Button>} />
      )}
      <PairNodeDialog open={pairOpen} onOpenChange={setPairOpen} pairing={pairing} nodes={nodes} />
      {hubOpen && <HubDialog status={status} feishu={feishu} close={() => setHubOpen(false)} />}
    </Page>
  );
}

const IS = { all: () => true, online: (n: NodeInfo) => n.Status === "online", offline: (n: NodeInfo) => n.Status !== "online" };
function Devices({ of: q, picked, alex, top, foot, onRemoved }: { of: UseQueryResult<NodeInfo[]>; picked?: string; alex?: VersionInfo; top: ReactNode; foot: ReactNode; onRemoved: (id: string) => void }) {
  const [, navigate] = useLocation(), [filter, setFilter] = useState<keyof typeof IS>("all"), list = useRef<HTMLElement>(null), stood = useRef("");
  const nodes = q.data ?? [], shown = nodes.filter(IS[filter]), refused = nodes.find((n) => n.Refused);
  // 没点过哪台时先看在忙的那台，之后不跟着忙闲跳来跳去。
  const n = picked ? nodes.find((it) => it.ID === picked) : shown.find((it) => it.ID === stood.current) ?? shown.find(busy) ?? shown[0];
  if (n && !picked) stood.current = n.ID;
  const move = (e: KeyboardEvent) => {
    const rows = [...(list.current?.querySelectorAll<HTMLElement>(".k-row-hit") ?? [])], at = rows.indexOf(e.target as HTMLElement);
    const to = rows[{ ArrowUp: at - 1, ArrowDown: at + 1, Home: 0, End: rows.length - 1 }[e.key] ?? -1];
    if (at < 0 || !to || e.altKey || e.metaKey || e.ctrlKey) return;
    e.preventDefault();
    to.focus();
  };
  return (
    <Split open={!!picked} back={t({ message: "设备", context: "导航" })} onBack={() => navigate("/nodes")}
      tools={<Tools pane>
        <Chips label={t`设备状态`} value={filter} onChange={setFilter} of={[{ value: "all", label: t`全部` }, { value: "online", label: t`在线` }, { value: "offline", label: t`离线` }]} />
        <Grow />{alex && <NodeBatchUpgrade nodes={nodes} alex={alex} />}
      </Tools>}
      list={<>
        <Stack className="mb-2 gap-2 empty:hidden">
          {top}
          {!!nodes.length && !nodes.some(IS.online) && <Notice tone="bad" title={t`没有一台设备在线`}>{refused?.Refused ? `${refused.Name} · ${refused.Refused.Why}` : t`现在没法派活。把其中一台打开，或者配对一台新的。`}</Notice>}
        </Stack>
        {isUnread(q) ? <Stack className="px-2"><Unread of={q} /></Stack> : !q.data ? <Stack className="px-2"><Reading of={q} /></Stack>
          : !nodes.length ? <Empty icon={<Monitor />} title={t`尚未配对设备`} note={t`点上面的「配对设备」，把第一台接进来。`} />
          : !shown.length ? <Text block tone="soft" className="px-2 py-6 text-center">{filter === "offline" ? t`没有离线的设备` : t`没有在线的设备`}</Text>
          : <Stack ref={list} onKeyDown={move} role="list" aria-label={t`设备清单`}>{shown.map((it) => {
            const { tone, name } = nodeState(it), concern = nodeConcern(it), on = it.Status === "online", engines = (it.Harnesses ?? []).map((h) => runnerName(h.Harness)).join(" · ") || t`没有执行器`;
            return <Row key={it.ID} hooks={{ "data-node-row": it.Name, "data-device": it.ID }} title={it.Name} current={it.ID === n?.ID} onOpen={() => navigate(nodeAt(it.ID))}
              lead={<Mark tone={concern ? "warn" : tone} />} time={name} note={concern ? <Text size="xs" tone="warn" clip className="block">{concern}</Text> : engines} end={on && it.SlotCap != null && `${it.ActiveSlots ?? 0} / ${it.SlotCap}`} />;
          })}</Stack>}
        {!!nodes.length && <Flex className="k-head mt-3 px-2">{foot}</Flex>}
      </>}
      detail={n ? <DeviceDetail key={n.ID} node={n} nodes={nodes} alex={alex} onRemoved={onRemoved} />
        : picked && q.data ? <Empty icon={<Monitor />} title={t`找不到设备 ${picked}`} action={<Button onClick={() => navigate("/nodes")}>{t`返回设备列表`}</Button>} />
        : picked && isUnread(q) ? <Stack className="p-4"><Unread of={q} /></Stack> : null} />
  );
}
