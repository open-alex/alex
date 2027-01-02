import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import { useEffect, useState } from "react";
import type { NodeInfo } from "@/api/client";
import { hubRequest } from "@/api/webAccess";
import { Button, Spinner } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { CheckField } from "@/components/kit/form";
import { Stack, Text } from "@/components/kit/layout";
import { Code } from "@/components/kit/parts";
import { Blocked, InterruptDialog, Ongoing, reread, type AtWork, type Interrupt } from "./NodeUpgrade";
import { serviceCommand } from "./pairing";

type Plan = AtWork & { state: "ready" | "busy" | "offline" | "local" | "old" | "running"; interrupt?: Interrupt };

/** 远程升级给了总台什么，勾之前要看得见。 */
export function AllowUpdate({ checked, onChange, plainHttp = false }: { checked: boolean; onChange: (on: boolean) => void; plainHttp?: boolean }) {
  return <CheckField name={t`允许从总台远程升级`} checked={checked} onChange={onChange}
    note={<>
      {t`勾上后，你在网页上点确认，总台就能把那台设备上的 alex 程序换成它自己的那一版并重启。等于让总台决定那台设备上跑什么程序，只在你信任这个总台时勾。不勾就只能到那台设备上手动换。`}
      {plainHttp && <Text block size="xs" tone="warn" className="mt-1">{t`现在的总台地址是明文 HTTP，勾了也不起作用，要换成 HTTPS 地址。`}</Text>}
    </>} />;
}

async function ask(id: string, action: "plan" | "restart" | "wait", interrupt?: Record<string, boolean>): Promise<Plan> {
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

function explain({ state, interrupt, waits }: Plan) {
  switch (state) {
    case "ready": return t`只换进程，通常几秒内重新连上。配对、设置和版本都不变。`;
    case "busy": return interrupt?.offer
      ? !interrupt.turns.length ? t`这台设备手上的事不能打断。现在重启会先等它收尾。`
      : t`这台设备还在干活。可以等它做完再重启，也可以现在就重启：打断在跑的，重启后在原会话里自动接着做。`
      : waits ? t`这台设备还有任务或审批。选「等做完再重启」，等它空闲后再重启，不用守着。`
      : t`这台设备还有任务或审批，等它空闲后再重启。`;
    case "local": return t`这台设备和总台是同一个进程，要重启就重启总台。`;
    case "old": return t`这台设备上的 Alex 太旧，不认重启指令。要先升级它，升级本身也会重启。`;
    case "running": return t`这台设备正在升级或重启，进度写在它的最上面。`;
    case "offline": return t`设备离线，总台够不着它，没法从这里重启。请到那台设备上运行下面的命令：在跑就核对连接，没在跑就让它起来，还会装成后台服务，不用重新配对。`;
  }
}

export function RestartDialog({ node, close }: { node: NodeInfo; close: () => void }) {
  const qc = useQueryClient();
  const [asking, setAsking] = useState<Interrupt>(); // 他正看着的那份情况，确认的就是这一份
  const plan = useQuery({ queryKey: ["node-restart", node.ID], queryFn: () => ask(node.ID, "plan"), retry: false, gcTime: 0 });
  const restart = useMutation({
    mutationFn: (cut?: Interrupt) => ask(node.ID, "restart", cut && Object.fromEntries(cut.turns.map((turn) => [turn.id, turn.goes_on]))),
    onSuccess: async () => { await reread(qc, node.ID); close(); },
    onError: () => { void plan.refetch(); },
  });
  const wait = useMutation({
    mutationFn: () => ask(node.ID, "wait"),
    onSuccess: async () => { await reread(qc, node.ID); close(); },
    onError: () => { void plan.refetch(); },
  });
  useEffect(() => { void plan.refetch(); }, [node.Status]);
  const data = plan.data;
  const cut = data?.state === "busy" ? data.interrupt : undefined;
  const blocks = cut?.turns.filter((turn) => turn.blocks) ?? [];
  const error = plan.error || restart.error || wait.error, pending = restart.isPending || wait.isPending;
  const idle = !pending && !plan.isFetching && !plan.error;
  const look = async () => {
    restart.reset();
    const now = (await plan.refetch()).data;
    if (!now?.interrupt?.offer) return;
    if (now.interrupt.turns.length) setAsking(now.interrupt);
    else restart.mutate(now.interrupt);
  };
  return <>
    <Dialog open onOpenChange={(open) => { if (!open && !pending) close(); }} title={t`重启服务`} note={node.Name}
      foot={<>
        <Button variant="ghost" disabled={pending} onClick={close}>{t`关闭`}</Button>
        <Button icon={<RefreshCw />} disabled={pending} loading={plan.isFetching} onClick={() => { restart.reset(); void plan.refetch(); }}>{t`重新核对`}</Button>
        {data?.state === "ready" && <Button variant="primary" loading={restart.isPending} disabled={!idle} onClick={() => restart.mutate(undefined)}>{t`确认重启`}</Button>}
        {cut?.offer && <Button loading={restart.isPending} disabled={!idle} onClick={() => void look()}>{cut.turns.length ? t`现在重启（打断后自动接着做）` : t`现在重启`}</Button>}
        {cut && data?.waits && <Button variant="primary" loading={wait.isPending} disabled={!idle} onClick={() => wait.mutate()}>{t`等做完再重启`}</Button>}
      </>}>
      <Stack className="gap-3 empty:hidden" data-restart-state={data?.state}>
        {plan.isLoading && <Spinner label={t`正在核对设备…`} />}
        {data && <Text block role="status" className="leading-6">{explain(data)}</Text>}
        {data && <Ongoing restart of={data} turns={cut?.turns.filter((turn) => !turn.blocks)} />}
        <Blocked of={blocks} />
        {data?.state === "offline" && <><Code label={t`启动命令`}>{serviceCommand(node.ID)}</Code><Text block size="xs" tone="soft">{t`允不允许远程升级，沿用它原来的设置。`}</Text></>}
        {error && <Text block role="alert" tone="bad">{error.message}</Text>}
      </Stack>
    </Dialog>
    {asking && <InterruptDialog restart cut={asking} name={node.Name} close={() => setAsking(undefined)} confirm={() => restart.mutate(asking)} />}
  </>;
}

/** 在那台设备上运行一次，就由系统守着它，也在这里决定让不让总台升级它。 */
export function ServiceDialog({ node, close }: { node: NodeInfo; close: () => void }) {
  const [allowUpdate, setAllowUpdate] = useState(true), terminal = node.Service === "none";
  return <Dialog open onOpenChange={(open) => { if (!open) close(); }} title={t`后台运行和远程升级`} note={node.Name}
    foot={<Button variant="ghost" onClick={close}>{t`关闭`}</Button>}>
    <Text block className="leading-6">{terminal
      ? t`这台设备上的 Alex 是在终端里前台跑的，关掉终端就断开，重启设备也不会自己起来。在那台设备上另开一个终端运行：`
      : t`在那台设备的终端运行一次：装成后台服务，关掉终端、重启设备都照常连着。可以重复运行，用来改远程升级。`}</Text>
    <Code label={t`装成后台服务`}>{serviceCommand(node.ID, allowUpdate)}</Code>
    <AllowUpdate checked={allowUpdate} onChange={setAllowUpdate} />
    <Text block size="xs" tone="soft">{t`它用同一份凭据接管原来的进程，不用重新配对。有任务在跑时不会打断，会先告诉你。`}</Text>
  </Dialog>;
}
