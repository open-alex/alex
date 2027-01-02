import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useLocation } from "wouter";
import { api, type NodeInfo, type SessionInfo, type VersionInfo } from "@/api/client";
import { useOwnerPage } from "@/api/webAccess";
import { ExecutorLogo, stripAlexDelta } from "@/components/brand/ProductLogo";
import { Button, Go } from "@/components/kit/button";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Detail, Notice, Sec } from "@/components/kit/page";
import { Facts, Fold, Glyph, Menu, Row, Rows, Tag, type Tone } from "@/components/kit/parts";
import { useAvailability } from "@/components/models/availability";
import { CatalogDialog } from "@/components/models/CatalogDialog";
import { ExecSheet } from "@/components/models/ExecSheet";
import { cannotAsk, formatRelativeTime, healthBadgeMeta, healthNote, unrestrictedHere } from "@/components/models/modelUtils";
import { Switch } from "@/components/kit/form";
import { toast } from "@/components/shell/Toast";
import { isUnread, Reading, Unread } from "@/components/Unread";
import { stateLine, useWorkStatus } from "@/lib/workStatus";
import { Connect } from "./Connect";
import { DeleteNodeDialog } from "./DeleteNodeDialog";
import { DeviceSessions } from "./DeviceSessions";
import { ConsentRow } from "./SystemConsents";
import { NodeCapacity } from "./NodeCapacity";
import { NodeDirectories } from "./NodeDirectories";
import { LabelChips } from "./LabelChips";
import { labelList } from "./labels";
import { DiagDialog, LabelsDialog, NameDialog } from "./NodeForms";
import { RestartDialog, ServiceDialog } from "./NodeRestart";
import { followReleases, UpgradeDialog, UpgradeProgress, upgrading, waiting, WorkRow } from "./NodeUpgrade";
import { busy, nodeState, NodeVersion, runnerName, startedWords, startTime } from "./NodeVersion";
import { repoAt, useRepositories } from "./repositories";

const TONE: Record<ReturnType<typeof healthBadgeMeta>["tone"], Tone> = { success: "good", warning: "warn", danger: "bad", neutral: "faint" };
type Ask = "upgrade" | "name" | "labels" | "slots" | "dirs" | "restart" | "service" | "diag" | "remove";

/** 一台设备的全部：要处理的在最上面，再是正在做的、上面的代码和执行器，资料在最后。 */
export function DeviceDetail({ node: n, nodes, alex, onRemoved }: { node: NodeInfo; nodes: NodeInfo[]; alex?: VersionInfo; onRemoved: (id: string) => void }) {
  const qc = useQueryClient(), owner = useOwnerPage(), [ask, setAsk] = useState<Ask>();
  const online = n.Status === "online", { tone, name } = nodeState(n), close = () => setAsk(undefined);
  const again = () => { for (const key of ["nodes", "node", "tiers"]) void qc.invalidateQueries({ queryKey: [key] }); };
  const save = async (body: Parameters<typeof api.updateNode>[1]) => { await api.updateNode(n.ID, body); again(); };
  const follow = useMutation({ mutationFn: (on: boolean) => followReleases(n.ID, on), onSuccess: () => qc.invalidateQueries({ queryKey: ["nodes"] }), onError: (e: Error) => toast(e.message, { bad: true }) });
  const current = !!alex && online && n.Version === alex.version && n.Commit === alex.commit;
  const mine = owner && !n.InHub, started = startedWords(n), labels = labelList(n.Labels);
  return (
    <Stack className="contents" data-inspecting={n.ID}>
      <Detail title={n.Name}
        facts={<Flex wrap className="gap-x-4 gap-y-1">
          <Tag tone={tone}>{name}</Tag>
          <Facts of={[[online ? t`心跳` : t`最后在线`, formatRelativeTime(n.LastSeenAt)], !n.Refused && [t`版本`, <NodeVersion key="version" node={n} alex={alex} />], online && [t`并发`, `${n.ActiveSlots ?? 0} / ${n.SlotCap ?? "—"}`]]} />
        </Flex>}
        acts={<>
          {owner && !current && !upgrading(n) && !waiting(n) && <Button aria-label={t`升级 ${n.Name} 上的 Alex`} onClick={() => setAsk("upgrade")}>{t`升级`}</Button>}
          <Menu label={t`${n.Name}，更多操作`} items={[
            { label: t`名称和别名`, onSelect: () => setAsk("name") },
            { label: t`编辑标签…`, onSelect: () => setAsk("labels") },
            { label: t`并发上限`, onSelect: () => setAsk("slots") },
            { label: t`可选目录`, onSelect: () => setAsk("dirs") },
            mine && !upgrading(n) && { label: t`重启服务`, divider: true, onSelect: () => setAsk("restart") },
            mine && { label: t`后台运行和远程升级`, divider: upgrading(n), onSelect: () => setAsk("service") },
            { label: t`诊断快照`, divider: !mine, onSelect: () => setAsk("diag") },
            { label: t`移除设备`, danger: true, divider: true, onSelect: () => setAsk("remove") },
          ]} />
        </>}>
        <UpgradeProgress node={n} onNow={(restart) => setAsk(restart ? "restart" : "upgrade")} />
        {n.Refused && <Notice tone={n.Refused.Stranger ? "warn" : "bad"}><NodeVersion node={n} alex={alex} /></Notice>}
        {mine && online && n.Service === "none" && (
          <Notice data-node-service={n.Name} title={t`关掉终端就会断开`} act={<Button onClick={() => setAsk("service")} aria-label={t`把 ${n.Name} 装成后台服务`}>{t`装成后台服务`}</Button>}>{t`它是在终端里前台跑的，重启设备后也不会自己连回来。`}</Notice>
        )}
        <Stack className="gap-8">
          {owner && !n.Refused && <Connect of={n} />}
          {online && <Sec name={t`正在做`}>
            {busy(n) ? <Jobs of={n} /> : !n.Doing?.length && <Row title={<Text tone="soft">{t`现在没有在做的`}</Text>} />}
            {n.Doing?.map((it) => <WorkRow key={it.kind} of={it} />)}
            {n.Partial && <Row title={<Text size="xs" tone="soft">{t`这台设备上的程序较旧，后台在做的可能没列全。`}</Text>} />}
          </Sec>}
          <Repos of={n} />
          <Runners of={n} nodes={nodes} again={again} />
          <Recent of={n} />
          <DeviceSessions key={n.ID} node={n} />
          <Sec name={t`设备资料`}>
            <Row title={t`启动`} note={started ? <><Text size="xs" tone="soft" data-node-started={n.Name}>{started}</Text>{n.BootedAt && <Text size="xs" tone="soft"> · {t`设备 ${startTime(n.BootedAt)} 开机`}</Text>}</> : t`连上后才知道`} />
            <Row hooks={{ "data-node-labels": "" }} title={t`标签`} note={labels.length ? <LabelChips of={labels} /> : t`还没有标签`} control={[<Button key="edit" aria-label={t`编辑标签`} onClick={() => setAsk("labels")}>{t`编辑`}</Button>]} />
            {mine && <Row hooks={{ "data-node-follow": n.Name }} title={t`自动跟上新版`} note={t`发了新版，空闲两分钟后自己升级，不打断任何事。要先允许远程升级。`}
              control={[<Switch key="follow" label={t`自动跟上新版`} checked={follow.isPending ? follow.variables : !!n.Follow} disabled={follow.isPending} onChange={(on) => follow.mutate(on)} />]} />}
            {owner && <ConsentRow of={n} />}
          </Sec>
        </Stack>
      </Detail>
      {ask === "upgrade" && <UpgradeDialog node={n} close={close} />}
      {ask === "name" && <NameDialog node={n} save={save} close={close} />}
      {ask === "labels" && <LabelsDialog nodes={[n]} save={(_, body) => save(body)} close={close} />}
      {ask === "slots" && <NodeCapacity node={n} onSave={save} close={close} />}
      {ask === "dirs" && <NodeDirectories node={n} close={close} />}
      {ask === "restart" && <RestartDialog node={n} close={close} />}
      {ask === "service" && <ServiceDialog node={n} close={close} />}
      {ask === "diag" && <DiagDialog node={n} close={close} />}
      <DeleteNodeDialog node={n} open={ask === "remove"} onOpenChange={(open) => setAsk(open ? "remove" : undefined)} onDeleted={onRemoved} />
    </Stack>
  );
}

function Jobs({ of: n }: { of: NodeInfo }) {
  const [, navigate] = useLocation(), work = useWorkStatus(), threads = useQuery({ queryKey: ["threads"], queryFn: api.threads });
  if (!threads.data || !work.data) return <Reading of={!threads.data ? threads : work} />;
  // A target is only a preference. Only a running session identifies the actual device.
  const running = new Set(threads.data.filter((th) => th.latest_session?.node_id === n.ID && th.latest_session.status === "running").map((th) => th.ID));
  // One chat can also appear as a mission with its own phase.
  const jobs = new Map((work.data.doing ?? []).flatMap((item) => item.thread_id && running.has(item.thread_id) ? [[item.thread_id, item] as const] : []));
  if (!jobs.size) return <Row title={<Text tone="soft">{t`有任务占用，尚未匹配到对话`}</Text>} />;
  return Array.from(jobs, ([id, job]) => <Row key={id} hooks={{ "data-node-job": id }} lead={<Tag tone="live">{null}</Tag>} title={job.title} note={stateLine(job)} leaves onOpen={() => navigate("/c/" + encodeURIComponent(id))} />);
}

const SHOWN = 6;
function Repos({ of: n }: { of: NodeInfo }) {
  const [, navigate] = useLocation(), { inventory, projects, repos } = useRepositories();
  const here = repos.filter((r) => r.Locations.some((l) => l.Node === n.ID));
  const row = (r: (typeof here)[number]) => {
    const copies = r.Locations.filter((l) => l.Node === n.ID), main = copies.find((l) => l.Path === l.Main) ?? copies[0]!;
    return <Row key={r.ID} title={r.Name} note={<Text size="xs" tone="soft" className="wrap-anywhere">{[main.Path, main.Branch, copies.length > 1 && t`共 ${copies.length} 个目录`].filter(Boolean).join(" · ")}</Text>}
      value={r.projects.length > 1 ? t`${r.projects.length} 个项目共享` : r.projects[0]?.name ?? t`没有项目在用`} leaves onOpen={() => navigate(repoAt(r.ID))} />;
  };
  return (
    <Sec bare name={t`仓库`} note={t`这台设备上的代码`} acts={<Go to="/nodes?view=repo">{t`全部仓库`}</Go>}>
      {isUnread(inventory) ? <Unread of={inventory} /> : !inventory.data || !projects.data ? <Reading of={inventory.data ? projects : inventory} />
        : !here.length ? <Text block tone="soft">{t`还没有在它上面扫到仓库。`}</Text>
        : <>
          <Rows label={t`这台设备上的仓库`}>{here.slice(0, SHOWN).map(row)}</Rows>
          {here.length > SHOWN && <Fold name={t`其余的`} note={here.length - SHOWN}><Rows>{here.slice(SHOWN).map(row)}</Rows></Fold>}
        </>}
    </Sec>
  );
}

function Runners({ of: n, nodes, again }: { of: NodeInfo; nodes: NodeInfo[]; again: () => void }) {
  const limited = (n.Harnesses ?? []).flatMap((h) => { const says = [cannotAsk(h), unrestrictedHere(h)].filter(Boolean).join(""); return says ? [{ id: h.Harness, says }] : []; });
  const online = n.Status === "online", [open, setOpen] = useState<string | null>(null), [catalog, setCatalog] = useState<string>();
  const available = useAvailability(nodes), usage = useQuery({ queryKey: ["tiers"], queryFn: api.tiers }).data?.harness_usage;
  const refresh = useMutation({ mutationFn: () => api.refreshNodeCatalog(n.ID), onSuccess: again, onError: (e: Error) => toast(t`刷新模型目录失败：${e.message}`, { bad: true }) });
  return (
    <>
      <Sec bare name={online ? t`执行器` : t`上次上报的执行器`}
        acts={<><Button variant="ghost" disabled={!online} loading={refresh.isPending} onClick={() => refresh.mutate()}>{t`刷新目录`}</Button><Go to="/settings?section=executors">{t`模型配置`}</Go></>}>
        <Rows label={t`执行器`}>{n.Harnesses?.length ? n.Harnesses.map((h) => {
          const meta = healthBadgeMeta(h.Health, online, h.Status), cat = h.Capabilities?.catalog, count = cat?.models?.length;
          const about = [h.Version, count !== undefined && t`${count} 个模型`, cat?.default_model && t`默认 ${cat.default_model}`].filter(Boolean).join(" · ");
          const ill = online && meta.tone !== "success" && healthNote(h);
          return (
            <Row key={h.Harness} hooks={{ "data-node-runner": h.Harness }} title={runnerName(h.Harness)} onOpen={() => setOpen(h.Harness)}
              lead={<Glyph><ExecutorLogo executor={h.Harness} size="sm" variant="glyph" /></Glyph>}
              note={<Stack className="gap-0.5">{about && <Text size="xs" tone="soft">{about}</Text>}{ill && <Text size="xs" tone={meta.tone === "danger" ? "bad" : "warn"}>{ill}</Text>}</Stack>}
              value={<Tag tone={TONE[meta.tone]}>{meta.label}</Tag>} />
          );
        }) : <Row title={<Text tone="soft">{t`没有执行器`}</Text>} note={online ? t`在那台设备上装好 Codex、Claude Code 或 Antigravity，再点「刷新目录」。` : undefined} />}</Rows>
        {!!limited.length && <Fold name={t`在这台设备上能做到哪一步`}>
          <Rows label={t`在这台设备上能做到哪一步`}>{limited.map((it) => <Row key={it.id} hooks={{ "data-runner-limits": it.id }} title={runnerName(it.id)} note={it.says} />)}</Rows>
        </Fold>}
      </Sec>
      <ExecSheet harness={open} onClose={() => setOpen(null)} nodes={nodes} usage={usage?.find((u) => u.harness === open)} onRefreshAll={() => refresh.mutate()} refreshing={refresh.isPending} onOpenCatalog={setCatalog} />
      <CatalogDialog open={!!catalog && !!available.harnesses.length} onOpenChange={(to) => { if (!to) setCatalog(undefined); }} harnesses={available.harnesses} nodes={available.nodes} initialHarness={catalog} />
    </>
  );
}

function sessionState(status: string | undefined, online: boolean): { name: string; tone: Tone; done?: boolean } {
  switch (status) {
    case "running": return online ? { name: t`运行中`, tone: "live" } : { name: t`还不知道做到哪了`, tone: "warn" };
    case "waiting_approval": return { name: t`待审批`, tone: "warn" };
    case "paused_quota": return { name: t`额度暂停`, tone: "warn" };
    case "completed": return { name: t`已完成`, tone: "good", done: true };
    case "failed": return { name: t`失败`, tone: "bad" };
    case "outcome_unknown": return { name: t`结果未知`, tone: "warn" };
    case "interrupted": return { name: t`已停止`, tone: "calm" };
    case "detached_external": return { name: t`已接管`, tone: "calm" };
    default: return { name: status || t`待命`, tone: "calm" };
  }
}
function Recent({ of: n }: { of: NodeInfo }) {
  const [, navigate] = useLocation(), online = n.Status === "online";
  const q = useQuery({ queryKey: ["node", n.ID], queryFn: () => api.nodeDetail(n.ID) }), sessions = q.data?.sessions ?? [];
  const row = (s: SessionInfo & { title?: string }) => {
    const state = sessionState(s.Status, online), who = runnerName(s.Harness);
    return <Row key={s.ID} title={<Text clip className="block">{stripAlexDelta(s.thread_title || s.title) || t`${who} 会话`}</Text>} leaves onOpen={() => navigate("/c/" + s.ThreadID)}
      note={[`${who}${s.Model ? " " + s.Model : ""}`, !s.CWD || s.CWD === "." ? t`默认工作区` : s.CWD, formatRelativeTime(s.UpdatedAt)].join(" · ")}
      value={<Tag tone={state.tone} value={state.done ? 1 : undefined}>{state.name}</Tag>} />;
  };
  return (
    <Sec bare name={t`最近的对话`}>
      {isUnread(q) ? <Unread of={q} /> : !q.data ? <Reading of={q} /> : !sessions.length ? <Text block tone="soft">{t`还没有对话在它上面做过。`}</Text> : <>
        <Rows label={t`最近的对话`}>{sessions.slice(0, 4).map(row)}</Rows>
        {sessions.length > 4 && <Fold name={t`再早一些`} note={sessions.length - 4}><Rows>{sessions.slice(4).map(row)}</Rows></Fold>}
      </>}
    </Sec>
  );
}
