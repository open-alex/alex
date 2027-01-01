import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus, ScanLine } from "lucide-react";
import { useState } from "react";
import { Redirect, useLocation, useParams, useSearch } from "wouter";
import { api } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Text } from "@/components/kit/layout";
import { Notice, Page } from "@/components/kit/page";
import { Devices } from "@/components/nodes/Devices";
import { feishuState, HubDialog } from "@/components/nodes/HubDialog";
import { upgrading } from "@/components/nodes/NodeUpgrade";
import { PairNodeDialog } from "@/components/nodes/PairNodeDialog";
import { PendingPairLine } from "@/components/nodes/PendingPairLine";
import { RepositoryView, type RepoPanel } from "@/components/nodes/RepositoryView";
import { useRepositories } from "@/components/nodes/repositories";
import { usePairing } from "@/components/nodes/usePairing";
import { toast } from "@/components/shell/Toast";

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
