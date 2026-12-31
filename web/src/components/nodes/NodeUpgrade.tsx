import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { ArrowUpCircle, Check, CheckCircle2, RefreshCw, X } from "lucide-react";
import { useEffect, useState } from "react";
import type { BootstrapTarget, NodeInfo, NodeUpgradeRun } from "@/api/client";
import { hubRequest, useOwnerPage } from "@/api/webAccess";
import { language } from "@/i18n";
import { Button } from "@/components/affect/button-clean";
import { CodeBlock } from "@/components/affect/code-block-clean";
import { AlertDialog, Dialog } from "@/components/affect/dialog-clean";
import { formatBytes, isPlainHttpUrl, PLATFORM_LABELS, targetPlatformKey, updateCommand, type BootstrapPlatformKey } from "./pairing";

/** 现在升级会打断的一件。goes_on 是重启后自己接着做，不会的写着为什么。 */
export type Turn = { id: string; thread_id?: string; title: string; steps?: string[]; goes_on: boolean; why?: string; asks?: string; blocks?: string };
export type Interrupt = { offer: boolean; old?: boolean; turns: Turn[]; queued: number };
export type Plan = {
  state: "current" | "newer" | "busy" | "installing" | "offline" | "local" | "unknown" | "unavailable" | "ready" | "manual";
  platform: string;
  /** 设备没报平台时，它自己的标签指向的平台。只决定列哪些安装包。 */
  hint?: string;
  /** 能不能从这里升级它：on 开着，off 报了平台但没开远程升级，old 什么都没报（版本太旧）。 */
  remote?: "on" | "off" | "old" | "";
  version: string;
  commit: string;
  target: { version: string; commit: string };
  packages: BootstrapTarget[];
  /** 设备忙的时候才有。 */
  interrupt?: Interrupt;
};

function build(v: string, id: string) {
  return v ? v + (id && id !== "dev" ? " · " + id.slice(0, 8) : "") : t`版本未知`;
}

const platformName = (key: string) => PLATFORM_LABELS[key as BootstrapPlatformKey] ?? key;

function explain({ state, hint, interrupt }: Pick<Plan, "state" | "hint" | "interrupt">) {
  switch (state) {
    case "current": return t`设备已在线，版本与提交号均和 Alex 一致。`;
    case "newer": return t`设备上的版本更新，请先更新总台。`;
    case "busy": return interrupt?.offer
      ? t`这台设备还在干活。可以等它空闲，也可以现在就升级：打断在跑的，重启后在原会话里自动接着做。`
      : t`这台设备还有任务、排队或审批，等它空闲后再升级。`;
    case "local": return t`这台设备与总台共用程序，请随总台一起更新。`;
    case "offline": return t`设备未连接。可以先下载程序，重启设备上的 Alex 后再核对版本。`;
    case "installing": return t`正在升级，进度写在这台设备的版本下面。`;
    case "ready": return t`升级会短暂断开这台设备。原配对和设置保留，旧程序会在原处备份为 .previous。`;
    case "unknown": return hint
      ? t`设备没有报告平台，按它自己的标签是 ${platformName(hint)}，下面只列这个平台的安装包。`
      : t`设备没有报告平台。先在那台电脑运行 uname -sm，再选对应的安装包。`;
    case "manual": return t`这台设备没有启用远程升级，或无法确认版本先后。请在设备上手动更新，保留原配对。`;
    case "unavailable": return t`暂时没有可验证的同平台安装包。`;
  }
}

function command(pkg: BootstrapTarget) {
  // Only the release's validated platform and digest are interpolated.
  // The pairing name, user-controlled labels and Hub URL are not shell input.
  const system = pkg.goos === "darwin" ? "Darwin" : "Linux";
  const arch = pkg.goarch === "amd64" ? "x86_64|amd64" : "arm64|aarch64";
  const filename = "alex-" + pkg.goos + "-" + pkg.goarch;
  return [
    "(",
    "set -eu",
    `test "$(uname -s)" = ${system}`,
    `case "$(uname -m)" in ${arch}) ;; *) exit 1 ;; esac`,
    `src="./${filename}"`,
    'bin="$HOME/.local/bin/alex"',
    'test -f "$bin" && test ! -L "$bin" || exit 1',
    'tmp=$(mktemp "$bin.XXXXXX")',
    `trap 'rm -f "$tmp"' EXIT`,
    'cp "$src" "$tmp"',
    'if command -v sha256sum >/dev/null 2>&1; then sum=$(sha256sum "$tmp"); else sum=$(shasum -a 256 "$tmp"); fi',
    'test "${sum%% *}" = "' + pkg.sha256 + '"',
    'chmod 700 "$tmp"',
    '"$tmp" version',
    'if cmp -s "$tmp" "$bin"; then exit 0; fi',
    'test ! -L "$bin.previous" && test ! -d "$bin.previous" || exit 1',
    'if ! test "$bin" -ef "$bin.previous"; then',
    '  test ! -e "$bin.previous" || { echo "Move the old alex.previous backup aside first." >&2; exit 1; }',
    '  ln "$bin" "$tmp.previous"',
    '  mv -f "$tmp.previous" "$bin.previous"',
    'fi',
    'mv -f "$tmp" "$bin"',
    ")",
  ].join("\n");
}

async function send(id: string, action: string, from = "", sha256 = "", interrupt?: Record<string, boolean>) {
  const response = await hubRequest(`/api/v1/nodes/${encodeURIComponent(id)}/upgrade`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ action, from, sha256, interrupt }),
    signal: AbortSignal.timeout(60_000),
  });
  if (!response.ok) {
    const reason = await response.json().catch(() => ({}));
    if (reason.state === "busy" && interrupt) throw new Error(t`确认之后情况又变了，没有升级，也没有打断任何任务。请看过现在的情况再确认一次。`);
    if (reason.state === "busy") throw new Error(explain({ state: "busy" }));
    if (response.status === 403) throw new Error(t`请在本人网页操作。`);
    if (action === "cancel") throw new Error(response.status === 409 ? t`没能取消，设备已经开始换程序。` : t`没能取消，请再试一次。`);
    throw new Error(t`未能完成升级。请重新核对版本和设备状态，或使用下方的手动更新方式。`);
  }
  return response;
}

export async function getUpgradePlan(id: string): Promise<Plan> {
  return (await send(id, "plan")).json();
}

export function installUpgrade(id: string, from: string, item: BootstrapTarget, cut?: Interrupt) {
  return send(id, "install", from, item.sha256,
    cut && Object.fromEntries(cut.turns.map((turn) => [turn.id, turn.goes_on])));
}

export const reread = (qc: QueryClient, id: string) => Promise.all([
  qc.invalidateQueries({ queryKey: ["nodes"] }),
  qc.invalidateQueries({ queryKey: ["node", id] }),
]);

export function TurnRow({ turn }: { turn: Turn }) {
  return <li data-cut-turn={turn.goes_on ? "goes-on" : "stays"} className="min-w-0 rounded-lg bg-[var(--fill)] px-3 py-2">
    <div className="break-words font-medium text-[var(--ink)]">{turn.title || t`没有标题的对话`}</div>
    {turn.steps?.map((step, i) => <div key={i} className="break-all text-[12px]">{t`正在执行 ${step}`}</div>)}
    {turn.why && <div className="text-[12px]">{turn.why}</div>}
    {turn.asks && <div className="text-[12px]">{t`正在等你批准「${turn.asks}」。这次请求会作废，不会当成同意，接着做到这一步会重新问你。`}</div>}
    {turn.blocks && <div className="text-[12px] text-[var(--attention-fg)]">{turn.blocks}</div>}
  </li>;
}

/** 打断之前要看清的：哪几件会停，哪几件回来后不会自己接着做。 */
export function InterruptDialog({ cut, name, restart = false, close, confirm }: { cut: Interrupt; name: string; restart?: boolean; close: () => void; confirm: () => void }) {
  const goOn = cut.turns.filter((turn) => turn.goes_on), stay = cut.turns.filter((turn) => !turn.goes_on);
  const running = cut.turns.length, goes = goOn.length, stays = stay.length, queued = cut.queued;
  return <AlertDialog open onOpenChange={(open) => { if (!open) close(); }} width={510}
    title={restart ? t`打断在跑的任务，现在重启节点？` : t`打断在跑的任务，现在升级？`} description={name}
    confirmLabel={restart ? t`打断并重启` : t`打断并升级`} cancelLabel={restart ? t`先不重启` : t`先不升级`} onConfirm={confirm}>
    <div className="flex min-w-0 flex-col gap-3 text-[13px] leading-relaxed text-[var(--ink-2)]">
      <p>{running ? t`有 ${running} 件在跑。正在执行的命令会中断，回来后先核对有没有生效，没生效的再重做。` : t`没有登记在跑的任务，设备刚做完手上的。`}</p>
      {goes > 0 && <section className="flex flex-col gap-1.5">
        <h3 className="font-medium text-[var(--ink)]">{t`重启后自动接着做（${goes}）`}</h3>
        <ul className="flex flex-col gap-1.5">{goOn.map((turn) => <TurnRow key={turn.id} turn={turn} />)}</ul>
      </section>}
      {stays > 0 && <section className="flex flex-col gap-1.5">
        <h3 className="font-medium text-[var(--attention-fg)]">{t`不会自动接着做（${stays}）`}</h3>
        <ul className="flex flex-col gap-1.5">{stay.map((turn) => <TurnRow key={turn.id} turn={turn} />)}</ul>
      </section>}
      {queued > 0 && <p>{restart ? t`另有 ${queued} 件在排队，重启完照常开始。` : t`另有 ${queued} 件在排队，升级完照常开始。`}</p>}
    </div>
  </AlertDialog>;
}

function UpgradeDialog({ node, close }: { node: NodeInfo; close: () => void }) {
  const qc = useQueryClient();
  const [selected, setSelected] = useState("");
  const [asking, setAsking] = useState<Plan>(); // 他正看着的那份情况，确认的就是这一份
  const plan = useQuery({
    queryKey: ["node-upgrade", node.ID],
    queryFn: () => getUpgradePlan(node.ID),
    retry: false,
    gcTime: 0,
  });
  const data = plan.data;
  const install = useMutation({
    mutationFn: ({ item, from, cut }: { item: BootstrapTarget; from: string; cut?: Interrupt }) => installUpgrade(node.ID, from, item, cut),
    // 往下走到哪一步写在设备那一行，不占着这个窗口。
    onSuccess: async () => { await reread(qc, node.ID); close(); },
    onError: () => { void plan.refetch(); },
  });
  const download = useMutation({
    mutationFn: async ({ item, from }: { item: BootstrapTarget; from: string }) => {
      const result = await send(node.ID, "download", from, item.sha256);
      const blob = await result.blob();
      if (result.headers.get("X-Alex-Release-SHA256") !== item.sha256 || blob.size !== item.size_bytes) throw new Error(t`下载未通过校验，请重试。`);
      const a = document.createElement("a");
      a.download = "alex-" + item.goos + "-" + item.goarch;
      a.href = URL.createObjectURL(blob);
      a.click();
      window.setTimeout(() => URL.revokeObjectURL(a.href), 60_000);
    },
  });
  useEffect(() => { if (data?.state === "current") void reread(qc, node.ID); }, [data?.state, node.ID, qc]);
  useEffect(() => { void plan.refetch(); }, [node.Status, node.Version, node.Commit]); // refresh on registration
  const ready = data?.state === "ready";
  const cut = data?.state === "busy" ? data.interrupt : undefined;
  const blocks = cut?.turns.filter((turn) => turn.blocks) ?? [];
  const pick = (plan?: Plan) => plan?.packages.find((p) => p.sha256 === selected) ?? (plan?.platform ? plan.packages[0] : undefined);
  const ask = async () => {
    install.reset();
    const now = (await plan.refetch()).data;
    if (now?.interrupt?.offer) setAsking(now);
  };
  const item = pick(data);
  const showManual = data && !["current", "newer", "local", "installing"].includes(data.state);
  // 这里升不了的，给一行命令：在那台设备上运行一次就换好。
  const oneLine = !!showManual && data.packages.length > 0 && data.remote !== "on";
  const line = useQuery({
    queryKey: ["node-upgrade-command", node.ID],
    queryFn: async () => (await send(node.ID, "command")).json() as Promise<{ bootstrap_token: string; public_hub_url: string }>,
    enabled: oneLine,
    retry: false,
    gcTime: 0,
    staleTime: 20 * 60_000,
  });
  const hubUrl = line.data?.public_hub_url || window.location.origin;
  const error = plan.error || install.error || download.error || line.error;
  const busy = install.isPending || download.isPending;
  return (<>
    <Dialog
      open onOpenChange={(open) => { if (!open && !busy) close(); }}
      title={t`升级设备上的 Alex`} description={node.Name} width={510}
      footer={<div className="flex flex-wrap items-center justify-end gap-2">
        <Button disabled={busy} variant="ghost" size="sm" onClick={close}>{t`关闭`}</Button>
        {data?.state !== "current" && <Button variant="secondary" size="sm" icon={<RefreshCw />} disabled={busy} loading={plan.isFetching} onClick={() => {
          install.reset(); download.reset(); void plan.refetch();
        }}>{t`重新核对`}</Button>}
        {ready && item && <Button size="sm" loading={install.isPending} disabled={busy || plan.isFetching || !!plan.error}
          onClick={() => install.mutate({item, from: data.commit})}>{t`确认升级并重启`}</Button>}
        {cut?.offer && item && <Button size="sm" loading={install.isPending} disabled={busy || plan.isFetching || !!plan.error}
          onClick={() => void ask()}>{t`现在升级（打断后自动接着做）`}</Button>}
      </div>}>
      <div className="flex min-w-0 flex-col gap-3 text-[13px] leading-relaxed text-[var(--ink-2)]">
        {plan.isLoading && <span role="status">{t`正在核对设备和可用安装包…`}</span>}
        {data && <>
          <div className="rounded-xl bg-[var(--fill)] px-3 py-2 text-[12px]">
            <div className="flex flex-wrap justify-between gap-x-3"><span>{t`设备版本`}</span><span className="font-mono">{build(data.version,data.commit)}</span></div>
            <div className="flex flex-wrap justify-between gap-x-3"><span>{t`总台版本`}</span><span className="font-mono">{build(data.target.version,data.target.commit)}</span></div>
          </div>
          <div role="status" className="flex items-start gap-2">
            {data.state === "current" && <CheckCircle2 size={18} className="mt-0.5 shrink-0 text-[var(--success)]" />}
            {explain(data)}
          </div>
          {cut?.old && <p data-interrupt="old">{t`这台设备上的 Alex 还不会在忙的时候升级。要先等它空闲升这一次，以后忙着也能在这里升。`}</p>}
          {blocks.length > 0 && <section className="flex flex-col gap-1.5" data-interrupt="blocked">
            <p>{t`这几件要先处理，现在不能打断：`}</p>
            <ul className="flex flex-col gap-1.5">{blocks.map((turn) => <TurnRow key={turn.id} turn={turn} />)}</ul>
          </section>}
          {showManual && <>
            {data.remote === "old" && <p data-remote="old">{oneLine ? t`这台设备上的 Alex 太旧，不认远程升级，所以这里没有「确认升级并重启」。` : t`这台设备上的 Alex 太旧，不认远程升级，所以这里没有「确认升级并重启」。手动换一次新版，再在那里运行 alex node install --allow-update，以后就能在这里一键升级。`}</p>}
            {data.remote === "off" && <p data-remote="off">{oneLine ? t`这台设备没有开远程升级，所以这里没有「确认升级并重启」。自己配了服务的，把 --allow-update 加进服务里 node up 的参数再重启它。` : t`这台设备没有开远程升级，所以这里没有「确认升级并重启」。在那里运行 alex node install --allow-update，以后就能在这里一键升级。自己配了服务的，把 --allow-update 加进服务里 node up 的参数再重启它。`}</p>}
            {oneLine && line.data && <div className="flex min-w-0 flex-col gap-1.5" data-one-line>
              <p>{isPlainHttpUrl(hubUrl)
                ? t`在那台设备的终端运行这一行：换成总台这一版，装成后台服务。原来的配对保留，30 分钟内有效。`
                : t`在那台设备的终端运行这一行：换成总台这一版，装成后台服务并开启远程升级。原来的配对保留，30 分钟内有效。`}</p>
              <CodeBlock code={updateCommand({ bootstrapToken: line.data.bootstrap_token, hubUrl, nodeId: node.ID })} language="sh" filename={t`一行更新`} wrap maxHeight={180} labels={{copy:t`复制命令`,copied:t`已复制`}} />
            </div>}
            {!data.packages.length ? <>
              {data.hint && <p data-no-package={data.hint}>{t`总台还没有 ${platformName(data.hint)} 的安装包。`}</p>}
              <p>{t`可在与总台相同的提交上运行 make build-releases，将匹配的程序放入总台的 releases 目录，再重新核对。`}</p>
            </> : (
              <details open={!oneLine && data.state !== "busy" && (!ready || !!error)}>
                <summary className="cursor-pointer font-medium text-[var(--ink)]">{t`手动更新`}</summary>
                <div className="mt-2 flex flex-col gap-2">
                  {data.state === "busy" && <p>{t`停下节点一样会打断在跑的任务，最好等空闲时再换。`}</p>}
                  {data.packages.map((pkg) => <Button key={pkg.sha256} variant="secondary" size="sm" disabled={busy}
                    onClick={() => {setSelected(pkg.sha256);download.mutate({item:pkg,from:data.commit});}}>
                    {t`下载 ${PLATFORM_LABELS[targetPlatformKey(pkg)]} · ${formatBytes(pkg.size_bytes)}`}
                  </Button>)}
                  {item && /^[0-9a-f]{64}$/.test(item.sha256) && <>
                    <p>{t`在那台设备上停止原来的 Alex 节点，在下载目录运行下面的命令。它会校验安装包，只替换 ~/.local/bin/alex。自定义安装目录请先核对路径。`}</p>
                    <CodeBlock code={command(item)} language="sh" filename={t`校验并安装`} wrap maxHeight={160} labels={{copy:t`复制命令`,copied:t`已复制`}} />
                    <p>{t`用原服务或原启动方式重启节点，不用重新配对。若启动失败，停止节点后用同目录的 alex.previous 恢复旧程序。`}</p>
                  </>}
                  {data.remote !== "old" && data.remote !== "off" && <p className="text-[12px] text-[var(--ink-3)]">{t`下次需要远程升级时，先在那台设备上运行 alex node install --allow-update，总台地址要是 HTTPS。`}</p>}
                </div>
              </details>
            )}
          </>}
        </>}
        {error && data?.state !== "current" && <p role="alert" className="text-[var(--danger-fg)]">{error.message}</p>}
      </div>
    </Dialog>
    {asking?.interrupt && <InterruptDialog cut={asking.interrupt} name={node.Name} close={() => setAsking(undefined)} confirm={() => {
      const item = pick(asking);
      if (item) install.mutate({ item, from: asking.commit, cut: asking.interrupt });
    }} />}
  </>);
}

export const upgrading = (node: NodeInfo) => node.Upgrade?.state === "running";

function spent(ms: number) {
  const seconds = Math.max(1, Math.round(ms / 1000));
  return seconds < 60 ? t`${seconds} 秒` : t`${Math.floor(seconds / 60)} 分 ${seconds % 60} 秒`;
}

/** 设备自己说的原因。认不出来的照原样给，旧程序不说。 */
function refusal(detail = "") {
  if (!detail) return t`设备没有接受新程序，没说原因。`;
  if (/no space|quota/.test(detail)) return t`设备的磁盘满了。`;
  if (/permission denied|not permitted|read-only/.test(detail)) return t`设备上的 Alex 没有权限改写自己的程序文件。`;
  if (/digest|wrong program|update offset|invalid release/.test(detail)) return t`新程序没有通过设备的校验。`;
  if (/program changed/.test(detail)) return t`设备上的程序文件刚被别的方式换过。`;
  if (/program location|untrusted program/.test(detail)) return t`设备上的程序文件或所在目录是链接，或者别的用户也能改写。`;
  if (/backup/.test(detail)) return t`程序旁边的 alex.previous 不是 Alex 的旧程序，没有覆盖它。`;
  return t`设备没有接受新程序：${detail}`;
}

function whyNotRestarted({ reason, detail }: NodeUpgradeRun) {
  switch (reason) {
    case "busy": return t`这台设备刚有了任务，没有重启。看过现在的情况再来一次。`;
    case "jobs": return t`设备正在做停不得的事（项目检查或提交、撤回改动，或者替别人回答），没有重启，在跑的任务也没有打断。等它做完再试。`;
    case "changed": return t`确认之后情况又变了，没有重启，也没有打断任何任务。请看过现在的情况再确认一次。`;
    case "refused": return t`设备没有接受：${detail || t`没说原因`}`;
    case "offline": return t`还没来得及重启，设备就断开了。`;
    case "slow": return t`设备没有在限定时间内回应。`;
    case "old": return t`设备重新连上了，但还是原来那个进程，没有重启。`;
    default: return t`总台没能把重启指令送到。`;
  }
}

function whyFailed({ reason, detail }: NodeUpgradeRun) {
  switch (reason) {
    case "busy": return t`这台设备有任务要做，没有换程序。等它空闲后再升级。`;
    case "jobs": return t`设备正在做停不得的事（项目检查或提交、撤回改动，或者替别人回答），没有换程序，在跑的任务也没有打断。等它做完再试。`;
    case "changed": return t`确认之后情况又变了，没有换程序，也没有打断任何任务。请看过现在的情况再确认一次。`;
    case "refused": return refusal(detail);
    case "offline": return t`传到一半，设备断开了。`;
    case "slow": return t`程序没有在限定时间内传完，设备的网络太慢或没有回应。`;
    case "old": return t`设备重新连上了，但报的不是新版，可能是新程序启动不了，已换回旧程序。`;
    default: return t`总台没能把程序传过去。`;
  }
}

function headline(run: NodeUpgradeRun) {
  if (run.restart) switch (run.state) {
    case "done": return t`节点已重启`;
    case "failed": return t`节点没有重启`;
    case "timeout": return t`一分钟内没等到设备重新连上`;
    default: return run.step === "restart" ? t`正在等节点重新连上` : t`正在让节点退出`;
  }
  switch (run.state) {
    case "done": return t`已升级到 ${run.version}`;
    case "cancelled": return t`已取消升级，设备仍是原来的版本`;
    case "failed": return t`升级失败，设备仍是原来的版本`;
    case "timeout": return t`一分钟内没等到设备重新连上`;
  }
  switch (run.step) {
    case "download": return t`正在下载`;
    case "install": return t`正在校验并安装`;
    default: return t`正在等设备重启后重新连上`;
  }
}

function note(run: NodeUpgradeRun) {
  const unsure = run.reason === "unconfirmed";
  const say = (...parts: (string | false)[]) => parts.filter(Boolean).join(language === "en" ? " " : "");
  if (run.restart) {
    if (run.state === "failed") return whyNotRestarted(run);
    if (run.state === "timeout") return t`总台够不着它了。请到那台设备上运行 alex node status 看情况，再用 alex node install 让它起来。它一连上，这里会自动更新。`;
    if (run.state !== "running") return "";
    return say(unsure && t`没收到设备的最终确认，等它连上后核对。`, !!run.interrupts && t`在跑的任务这时打断，能接着做的等设备连上后自动接着做。`);
  }
  if (run.state === "failed") return whyFailed(run);
  if (run.state === "timeout") return say(unsure ? t`没收到设备的最终确认，不确定新程序装上没有。` : t`新程序已经装好，但不确定有没有启动起来。`,
    t`请到那台设备上看 Alex 服务是否在运行，启动不了就用同目录的 alex.previous 恢复。它一连上，这里会自动核对版本。`);
  if (run.state !== "running") return "";
  if (run.step === "download") return run.interrupts ? t`在跑的任务照常做，开始换程序时才打断。现在取消，任务不受影响。` : "";
  return say(unsure && t`没收到设备的最终确认，等它连上后核对版本。`, t`已经开始换程序，不能再取消。`,
    !!run.interrupts && t`在跑的任务这时打断，能接着做的等设备连上后自动接着做。`);
}

function UpgradeProgress({ node, run, owner }: { node: NodeInfo; run: NodeUpgradeRun; owner: boolean }) {
  const qc = useQueryClient();
  const cancel = useMutation({ mutationFn: () => send(node.ID, "cancel"), onSettled: () => reread(qc, node.ID) });
  const running = run.state === "running";
  const broken = run.state === "failed" || run.state === "timeout";
  const steps: [string, string][] = run.restart
    ? [["install", t`退出`], ["restart", t`重启`], ["reconnect", t`重新连上`]]
    : [["download", t`下载`], ["install", t`校验并安装`], ["restart", t`重启`], ["reconnect", t`重新连上`]];
  const at = Math.max(0, steps.findIndex(([key]) => key === run.step)); // 重启没有下载这一步
  // 走过去了但没核实到的不打勾：设备没确认就不知道装上没有，没连回来就不知道重启了没有。
  const unsure = (key: string) => key === "install" ? run.reason === "unconfirmed" || run.reason === "old" : key === "restart" && run.state === "timeout";
  const passed = (key: string, i: number) => i < at && !unsure(key);
  const words = note(run);
  return (
    <div data-node-upgrade={node.Name} data-state={run.state} className="flex max-w-[320px] flex-col gap-1 py-1 text-[12px] leading-snug text-[var(--ink-2)]">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span role={broken ? "alert" : "status"} className={`font-medium ${broken ? "text-[var(--danger-fg)]" : "text-[var(--ink)]"}`}>{headline(run)}</span>
        <span className="tabular-nums text-[var(--ink-3)]" data-upgrade-time>{running ? t`已用 ${spent(run.elapsed_ms)}` : t`用时 ${spent(run.elapsed_ms)}`}</span>
      </div>
      {running && !run.restart && run.step === "download" && <div className="flex items-center gap-2">
        <progress aria-label={t`下载进度`} max={run.size} value={run.sent}
          className="h-1 min-w-0 flex-1 overflow-hidden rounded-full accent-[var(--accent)] [&::-webkit-progress-bar]:bg-[var(--fill)] [&::-webkit-progress-value]:bg-[var(--accent)]" />
        <span className="whitespace-nowrap text-[11px] tabular-nums text-[var(--ink-3)]">{formatBytes(run.sent)} / {formatBytes(run.size)}</span>
      </div>}
      {run.state !== "cancelled" && run.state !== "done" && <ol className="flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[11px]">
        {steps.map(([key, name], i) => <li key={key} aria-current={i === at ? "step" : undefined} data-passed={passed(key, i) || undefined}
          className={`inline-flex items-center gap-1 whitespace-nowrap ${passed(key, i) ? "text-[var(--success-fg)]" : i !== at ? "text-[var(--ink-3)]" : broken ? "text-[var(--danger-fg)]" : "font-medium text-[var(--accent)]"}`}>
          {passed(key, i) ? <Check size={11} /> : i === at && broken ? <X size={11} /> : <span className={`size-1.5 rounded-full bg-current ${i !== at ? "opacity-40" : ""}`} />}
          {name}
        </li>)}
      </ol>}
      {words && <p className="whitespace-normal text-[11.5px]" data-upgrade-note>{words}</p>}
      {running && cancel.error && <p role="alert" className="text-[var(--danger-fg)]">{cancel.error.message}</p>}
      {owner && running && !run.restart && run.step === "download" && <div><Button variant="secondary" size="sm" loading={cancel.isPending} disabled={cancel.isPending}
        aria-label={t`取消 ${node.Name} 的升级`} onClick={() => cancel.mutate()}>{t`取消升级`}</Button></div>}
    </div>
  );
}

export function NodeUpgrade({ node, current }: { node: NodeInfo; current: boolean }) {
  const [open, setOpen] = useState(false);
  const owner = useOwnerPage();
  const run = node.Upgrade;
  const offer = owner && !current && !upgrading(node);
  if (!run && !offer && !open) return null;
  return <div className="mt-0.5" onClick={(e) => e.stopPropagation()}>
    {run && <UpgradeProgress node={node} run={run} owner={owner} />}
    {offer && <button type="button" className="inline-flex min-h-7 items-center gap-1 text-[12px] font-medium text-[var(--accent)] hover:underline"
      aria-label={t`升级 ${node.Name} 上的 Alex`} onClick={() => setOpen(true)}>
      <ArrowUpCircle size={14} />{t`升级`}
    </button>}
    {open && <UpgradeDialog node={node} close={() => setOpen(false)} />}
  </div>;
}
