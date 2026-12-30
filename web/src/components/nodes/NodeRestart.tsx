import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { RefreshCw, RotateCw, TerminalSquare } from "lucide-react";
import { useEffect, useState } from "react";
import type { NodeInfo } from "@/api/client";
import { hubRequest, useOwnerPage } from "@/api/webAccess";
import { Button } from "@/components/affect/button-clean";
import { Checkbox } from "@/components/affect/checkbox-clean";
import { CodeBlock } from "@/components/affect/code-block-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { InterruptDialog, TurnRow, reread, upgrading, type Interrupt } from "./NodeUpgrade";
import { serviceCommand } from "./pairing";

type Plan = { state: "ready" | "busy" | "offline" | "local" | "old" | "running"; interrupt?: Interrupt };

/** 远程升级给了总台什么，勾之前要看得见。 */
export function AllowUpdate({ checked, onChange, plainHttp = false }: { checked: boolean; onChange: (on: boolean) => void; plainHttp?: boolean }) {
  return <Checkbox variant="card" checked={checked} onChange={(e) => onChange(e.target.checked)}
    label={t`允许从总台远程升级`}
    description={<>
      {t`勾上后，你在网页上点确认，总台就能把那台设备上的 alex 程序换成它自己的那一版并重启。等于让总台决定那台设备上跑什么程序，只在你信任这个总台时勾。不勾就只能到那台设备上手动换。`}
      {plainHttp && <span className="mt-1 block text-[var(--attention-fg)]">{t`现在的总台地址是明文 HTTP，勾了也不起作用，要换成 HTTPS 地址。`}</span>}
    </>} />;
}

function ServiceCommand({ node }: { node: NodeInfo }) {
  const [allowUpdate, setAllowUpdate] = useState(true);
  return <>
    <CodeBlock code={serviceCommand(node.ID, allowUpdate)} language="bash" wrap labels={{ copy: t`复制命令`, copied: t`已复制` }} />
    <AllowUpdate checked={allowUpdate} onChange={setAllowUpdate} />
  </>;
}

async function ask(id: string, action: "plan" | "restart", interrupt?: Record<string, boolean>): Promise<Plan> {
  const response = await hubRequest(`/api/v1/nodes/${encodeURIComponent(id)}/restart`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ action, interrupt }),
    signal: AbortSignal.timeout(30_000),
  });
  if (response.ok) return response.json();
  if (response.status === 403) throw new Error(t`请在本人网页操作。`);
  if (response.status === 409) throw new Error(t`情况刚刚变了，没有重启，也没有打断任何任务。请看过现在的情况再来一次。`);
  throw new Error(t`没能重启，请再试一次。`);
}

function explain({ state, interrupt }: Plan) {
  switch (state) {
    case "ready": return t`节点会干净退出，再自己换一个新进程起来，通常几秒内重新连上。配对、设置和版本都不变。`;
    case "busy": return interrupt?.offer
      ? t`这台设备还在干活。可以等它空闲，也可以现在就重启：打断在跑的，重启后在原会话里自动接着做。`
      : t`这台设备还有任务、排队或审批，等它空闲后再重启。`;
    case "local": return t`这台设备和总台是同一个进程，要重启就重启总台。`;
    case "old": return t`这台设备上的 Alex 太旧，不认重启指令。要先升级它，升级本身也会重启。`;
    case "running": return t`这台设备正在升级或重启，进度写在它的版本下面。`;
    case "offline": return t`设备离线，总台够不着它，没法从这里重启。请到那台设备上运行下面的命令：在跑就核对连接，没在跑就让它起来，还会装成后台服务，不用重新配对。`;
  }
}

function RestartDialog({ node, close }: { node: NodeInfo; close: () => void }) {
  const qc = useQueryClient();
  const [asking, setAsking] = useState<Interrupt>(); // 他正看着的那份情况，确认的就是这一份
  const plan = useQuery({ queryKey: ["node-restart", node.ID], queryFn: () => ask(node.ID, "plan"), retry: false, gcTime: 0 });
  const restart = useMutation({
    mutationFn: (cut?: Interrupt) => ask(node.ID, "restart", cut && Object.fromEntries(cut.turns.map((turn) => [turn.id, turn.goes_on]))),
    onSuccess: async () => { await reread(qc, node.ID); close(); },
    onError: () => { void plan.refetch(); },
  });
  useEffect(() => { void plan.refetch(); }, [node.Status]);
  const data = plan.data;
  const cut = data?.state === "busy" ? data.interrupt : undefined;
  const blocks = cut?.turns.filter((turn) => turn.blocks) ?? [];
  const error = plan.error || restart.error;
  const idle = !restart.isPending && !plan.isFetching && !plan.error;
  const look = async () => {
    restart.reset();
    const now = (await plan.refetch()).data;
    if (now?.interrupt?.offer) setAsking(now.interrupt);
  };
  return <>
    <Dialog open onOpenChange={(open) => { if (!open && !restart.isPending) close(); }} title={t`重启节点`} description={node.Name} width={510}
      footer={<div className="flex flex-wrap items-center justify-end gap-2">
        <Button variant="ghost" size="sm" disabled={restart.isPending} onClick={close}>{t`关闭`}</Button>
        <Button variant="secondary" size="sm" icon={<RefreshCw />} disabled={restart.isPending} loading={plan.isFetching} onClick={() => { restart.reset(); void plan.refetch(); }}>{t`重新核对`}</Button>
        {data?.state === "ready" && <Button size="sm" loading={restart.isPending} disabled={!idle} onClick={() => restart.mutate(undefined)}>{t`确认重启`}</Button>}
        {cut?.offer && <Button size="sm" loading={restart.isPending} disabled={!idle} onClick={() => void look()}>{t`现在重启（打断后自动接着做）`}</Button>}
      </div>}>
      <div className="flex min-w-0 flex-col gap-3 text-[13px] leading-relaxed text-[var(--ink-2)]" data-restart-state={data?.state}>
        {plan.isLoading && <span role="status">{t`正在核对设备…`}</span>}
        {data && <div role="status">{explain(data)}</div>}
        {blocks.length > 0 && <section className="flex flex-col gap-1.5" data-interrupt="blocked">
          <p>{t`这几件要先处理，现在不能打断：`}</p>
          <ul className="flex flex-col gap-1.5">{blocks.map((turn) => <TurnRow key={turn.id} turn={turn} />)}</ul>
        </section>}
        {data?.state === "offline" && <><CodeBlock code={serviceCommand(node.ID)} language="bash" wrap labels={{ copy: t`复制命令`, copied: t`已复制` }} />
          <p className="text-[12px]">{t`允不允许远程升级，沿用它原来的设置。`}</p></>}
        {error && <p role="alert" className="text-[var(--danger-fg)]">{error.message}</p>}
      </div>
    </Dialog>
    {asking && <InterruptDialog restart cut={asking} name={node.Name} close={() => setAsking(undefined)} confirm={() => restart.mutate(asking)} />}
  </>;
}

function ServiceDialog({ node, close }: { node: NodeInfo; close: () => void }) {
  return <Dialog open onOpenChange={(open) => { if (!open) close(); }} title={t`装成后台服务`} description={node.Name} width={510}
    footer={<Button variant="ghost" size="sm" onClick={close}>{t`关闭`}</Button>}>
    <div className="flex min-w-0 flex-col gap-3 text-[13px] leading-relaxed text-[var(--ink-2)]">
      <p>{t`这台设备上的 Alex 是在终端里前台跑的，关掉终端就断开，重启电脑也不会自己起来。在那台设备上另开一个终端运行：`}</p>
      <ServiceCommand node={node} />
      <p className="text-[12px]">{t`它会停下前台那个进程，用同一份凭据接管，不用重新配对。有任务在跑时不会打断，会先告诉你。`}</p>
    </div>
  </Dialog>;
}

const link = "inline-flex min-h-7 items-center gap-1 text-[12px] font-medium text-[var(--accent)] hover:underline";

export function NodeRestart({ node }: { node: NodeInfo }) {
  const [open, setOpen] = useState<"restart" | "service">();
  const owner = useOwnerPage();
  if (!owner || node.InHub) return null;
  const online = node.Status === "online";
  const terminal = online && node.Service === "none";
  return <div className="flex flex-col items-start" onClick={(e) => e.stopPropagation()}>
    {terminal && <div className="whitespace-normal text-[11.5px] text-[var(--attention-fg)]" data-node-service={node.Name}>{t`在终端里前台运行，关掉终端就断开。`}</div>}
    <div className="flex flex-wrap items-center gap-x-3">
      {terminal && <button type="button" className={link} aria-label={t`把 ${node.Name} 装成后台服务`} onClick={() => setOpen("service")}><TerminalSquare size={14} />{t`装成后台服务`}</button>}
      {!upgrading(node) && <button type="button" className={link} aria-label={t`重启 ${node.Name} 的节点`} onClick={() => setOpen("restart")}><RotateCw size={14} />{t`重启节点`}</button>}
    </div>
    {open === "restart" && <RestartDialog node={node} close={() => setOpen(undefined)} />}
    {open === "service" && <ServiceDialog node={node} close={() => setOpen(undefined)} />}
  </div>;
}
