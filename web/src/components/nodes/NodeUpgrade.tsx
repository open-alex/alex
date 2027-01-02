import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import { useEffect, useState } from "react";
import type { BootstrapTarget, NodeInfo, NodeUpgradeRun, NodeWork } from "@/api/client";
import { hubRequest, useOwnerPage } from "@/api/webAccess";
import { language } from "@/i18n";
import { Button, Spinner } from "@/components/kit/button";
import { Confirm, Dialog } from "@/components/kit/dialog";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Code, Facts, Fold, Mark, Panel, Row, Rows, Tag } from "@/components/kit/parts";
import { formatBytes, isPlainHttpUrl, PLATFORM_LABELS, targetPlatformKey, updateCommand, type BootstrapPlatformKey } from "./pairing";

/** 现在升级会打断的一件。goes_on 是重启后自己接着做，不会的写着为什么。 */
export type Turn = { id: string; thread_id?: string; title: string; steps?: string[]; goes_on: boolean; why?: string; asks?: string; blocks?: string };
export type Interrupt = { offer: boolean; old?: boolean; turns: Turn[]; queued: number };
/** 决定之前还要看到的：对话之外在做什么，开着几个终端，能不能等做完自动开始。 */
export type AtWork = { works?: NodeWork[]; partial?: boolean; terminals?: number; waits?: boolean };
export type Plan = AtWork & {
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

function explain({ state, hint, interrupt, waits }: Pick<Plan, "state" | "hint" | "interrupt" | "waits">) {
  switch (state) {
    case "current": return t`设备已在线，版本与提交号均和 Alex 一致。`;
    case "newer": return t`设备上的版本更新，请先更新总台。`;
    case "busy": return interrupt?.offer
      ? !interrupt.turns.length ? t`这台设备手上的事不能打断。现在升级会先传程序，等它收尾后再换。`
      : t`这台设备还在干活。可以等它做完再升级，也可以现在就升级：打断在跑的，重启后在原会话里自动接着做。`
      : waits ? t`这台设备还有任务或审批。选「等做完再升级」，等它空闲后再升级，不用守着。`
      : t`这台设备还有任务或审批，等它空闲后再升级。`;
    case "local": return t`这台设备与总台共用程序，请随总台一起更新。`;
    case "offline": return t`设备未连接。可以先下载程序，重启设备上的 Alex 后再核对版本。`;
    case "installing": return t`正在升级，进度写在这台设备的最上面。`;
    case "ready": return t`升级会短暂断开这台设备。原配对和设置保留，旧程序会在原处备份为 .previous。`;
    case "unknown": return hint
      ? t`设备没有报告平台，按它自己的标签是 ${platformName(hint)}，下面只列这个平台的安装包。`
      : t`设备没有报告平台。先在那台设备上运行 uname -sm，再选对应的安装包。`;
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
    if (action === "follow" || action === "unfollow") throw new Error(t`没有存上，请再试一次。`);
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

/** 等手上的做完再开始。总台重启也记得，升到那时最新的一版。 */
export const waitUpgrade = (id: string) => send(id, "wait");

/** 发了新版，空闲时自己升级。 */
export const followReleases = (id: string, on: boolean) => send(id, on ? "follow" : "unfollow");

export const reread = (qc: QueryClient, id: string) => Promise.all([
  qc.invalidateQueries({ queryKey: ["nodes"] }),
  qc.invalidateQueries({ queryKey: ["node", id] }),
]);

/** 会被打断的几件，每件写明正在做什么、回来后接不接得上。 */
export function Turns({ of }: { of: Turn[] }) {
  return <Rows>{of.map((turn) => {
    const words = [...(turn.steps ?? []).map((step) => t`正在执行 ${step}`), turn.why, turn.asks && t`正在等你批准「${turn.asks}」。这次请求会作废，不会当成同意，接着做到这一步会重新问你。`].filter((it) => !!it);
    return <Row key={turn.id} title={turn.title || t`没有标题的对话`} hooks={{ "data-cut-turn": turn.goes_on ? "goes-on" : "stays" }}
      note={(words.length > 0 || !!turn.blocks) && <Stack className="gap-0.5">{words.map((it, n) => <Text key={n} block size="xs" tone="soft" className="break-words">{it}</Text>)}{turn.blocks && <Text block size="xs" tone="warn">{turn.blocks}</Text>}</Stack>} />;
  })}</Rows>;
}
/** 正在做什么，一种一行：对话和任务，再是后台的活。 */
export function Ongoing({ of, turns = [], restart = false }: { of: AtWork; turns?: Turn[]; restart?: boolean }) {
  const works = of.works ?? [], terminals = of.terminals ?? 0;
  return <>
    {(turns.length > 0 || works.length > 0) && <Stack className="gap-1" data-ongoing>
      <Text strong>{t`正在做`}</Text>
      <Rows>
        {turns.map((turn) => <Row key={turn.id} hooks={{ "data-ongoing-turn": turn.id }} title={turn.title || t`没有标题的对话`}
          note={turn.goes_on ? t`打断后，回来会自己接着做` : turn.why} value={turn.asks ? <Tag tone="warn">{t`等你批准`}</Tag> : undefined} />)}
        {works.map((it) => <WorkRow key={it.kind} of={it} />)}
      </Rows>
    </Stack>}
    {of.partial && <Text block size="xs" tone="soft" data-partial>{t`这台设备上的程序较旧，后台在做的可能没列全。`}</Text>}
    {terminals > 0 && <Text block size="xs" tone="soft" data-terminals={terminals}>{restart ? t`开着 ${terminals} 个终端，重启后还在。` : t`开着 ${terminals} 个终端，升级后还在。`}</Text>}
  </>;
}

/** 后台的一种活，和它遇到升级会怎样。 */
export function WorkRow({ of: it }: { of: NodeWork }) {
  const fate = it.holds ? t`做完才会升级或重启` : t`升级或重启时停下，之后重做`, count = it.count;
  return <Row hooks={{ "data-node-work": it.kind }} title={count > 1 ? t`${it.name}（${count} 件）` : it.name} note={[it.detail, fate].filter(Boolean).join(" · ")} />;
}

/** 要先处理完才能打断的。 */
export const Blocked = ({ of }: { of: Turn[] }) => of.length > 0 && <Stack data-interrupt="blocked" className="gap-1"><Text strong>{t`这几件要先处理，现在不能打断：`}</Text><Turns of={of} /></Stack>;

/** 打断之前要看清的：哪几件会停，哪几件回来后不会自己接着做。 */
export function InterruptDialog({ cut, name, restart = false, close, confirm }: { cut: Interrupt; name: string; restart?: boolean; close: () => void; confirm: () => void }) {
  const goOn = cut.turns.filter((turn) => turn.goes_on), stay = cut.turns.filter((turn) => !turn.goes_on);
  const running = cut.turns.length, goes = goOn.length, stays = stay.length, queued = cut.queued;
  return <Confirm open onOpenChange={(open) => { if (!open) close(); }} onYes={confirm}
    title={restart ? t`打断 ${name} 上在跑的任务，现在重启？` : t`打断 ${name} 上在跑的任务，现在升级？`}
    note={running ? t`有 ${running} 件在跑。正在执行的命令会中断，回来后先核对有没有生效，没生效的再重做。` : t`没有登记在跑的任务，设备刚做完手上的。`}
    yes={restart ? t`打断并重启` : t`打断并升级`} no={restart ? t`先不重启` : t`先不升级`}>
    {stays > 0 && <Stack className="gap-1"><Text strong tone="warn">{t`不会自动接着做（${stays}）`}</Text><Turns of={stay} /></Stack>}
    {goes > 0 && <Stack className="gap-1"><Text strong>{t`重启后自动接着做（${goes}）`}</Text><Turns of={goOn} /></Stack>}
    {queued > 0 && <Text tone="soft">{restart ? t`另有 ${queued} 件在排队，重启完照常开始。` : t`另有 ${queued} 件在排队，升级完照常开始。`}</Text>}
  </Confirm>;
}

export function UpgradeDialog({ node, close }: { node: NodeInfo; close: () => void }) {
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
  const wait = useMutation({
    mutationFn: () => waitUpgrade(node.ID),
    onSuccess: async () => { await reread(qc, node.ID); close(); },
    onError: () => { void plan.refetch(); },
  });
  const ready = data?.state === "ready";
  const cut = data?.state === "busy" ? data.interrupt : undefined;
  const blocks = cut?.turns.filter((turn) => turn.blocks) ?? [];
  const pick = (plan?: Plan) => plan?.packages.find((p) => p.sha256 === selected) ?? (plan?.platform ? plan.packages[0] : undefined);
  const ask = async () => {
    install.reset();
    const now = (await plan.refetch()).data, item = pick(now);
    if (!now?.interrupt?.offer) return;
    if (now.interrupt.turns.length) setAsking(now);
    else if (item) install.mutate({ item, from: now.commit, cut: now.interrupt }); // 没有要打断的，不用再问一遍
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
  const error = plan.error || install.error || wait.error || download.error || line.error;
  const busy = install.isPending || wait.isPending || download.isPending;
  const facts = !!data && <Facts wide of={[[t`设备版本`, <Text key="own" mono>{build(data.version, data.commit)}</Text>], [t`总台版本`, <Text key="hub" mono>{build(data.target.version, data.target.commit)}</Text>]]} />;
  return (<>
    <Dialog
      open onOpenChange={(open) => { if (!open && !busy) close(); }}
      title={t`升级设备上的 Alex`} note={node.Name}
      foot={<>
        <Button disabled={busy} variant="ghost" onClick={close}>{t`关闭`}</Button>
        {data?.state !== "current" && <Button icon={<RefreshCw />} disabled={busy} loading={plan.isFetching} onClick={() => {
          install.reset(); download.reset(); void plan.refetch();
        }}>{t`重新核对`}</Button>}
        {ready && item && <Button variant="primary" loading={install.isPending} disabled={busy || plan.isFetching || !!plan.error}
          onClick={() => install.mutate({item, from: data.commit})}>{t`确认升级并重启`}</Button>}
        {cut?.offer && item && <Button loading={install.isPending} disabled={busy || plan.isFetching || !!plan.error}
          onClick={() => void ask()}>{cut.turns.length ? t`现在升级（打断后自动接着做）` : t`现在升级`}</Button>}
        {cut && data?.waits && <Button variant="primary" loading={wait.isPending} disabled={busy || plan.isFetching || !!plan.error}
          onClick={() => wait.mutate()}>{t`等做完再升级`}</Button>}
      </>}>
      {plan.isLoading && <Spinner label={t`正在核对设备和可用安装包…`} />}
      {data && <>
        {facts}
        <Text block role="status" className="leading-6">{data.state === "current" ? <Tag tone="good" value={1}>{explain(data)}</Tag> : explain(data)}</Text>
        {cut?.old && <Text block tone="soft" data-interrupt="old">{t`这台设备上的 Alex 还不会在忙的时候升级。要先等它空闲升这一次，以后忙着也能在这里升。`}</Text>}
        {["ready", "busy"].includes(data.state) && <Ongoing of={data} turns={cut?.turns.filter((turn) => !turn.blocks)} />}
        <Blocked of={blocks} />
        {showManual && <>
          {data.remote === "old" && <Text block tone="soft" data-remote="old">{oneLine ? t`这台设备上的 Alex 太旧，不认远程升级，所以这里没有「确认升级并重启」。` : t`这台设备上的 Alex 太旧，不认远程升级，所以这里没有「确认升级并重启」。手动换一次新版，再在那里运行 alex node install --allow-update，以后就能在这里一键升级。`}</Text>}
          {data.remote === "off" && <Text block tone="soft" data-remote="off">{oneLine ? t`这台设备没有开远程升级，所以这里没有「确认升级并重启」。自己配了服务的，把 --allow-update 加进服务里 node up 的参数再重启它。` : t`这台设备没有开远程升级，所以这里没有「确认升级并重启」。在那里运行 alex node install --allow-update，以后就能在这里一键升级。自己配了服务的，把 --allow-update 加进服务里 node up 的参数再重启它。`}</Text>}
          {oneLine && line.data && <Stack className="gap-1.5" data-one-line>
            <Text block>{isPlainHttpUrl(hubUrl)
              ? t`在那台设备的终端运行这一行：换成总台这一版，装成后台服务。原来的配对保留，30 分钟内有效。`
              : t`在那台设备的终端运行这一行：换成总台这一版，装成后台服务并开启远程升级。原来的配对保留，30 分钟内有效。`}</Text>
            <Code label={t`一行更新`}>{updateCommand({ bootstrapToken: line.data.bootstrap_token, hubUrl, nodeId: node.ID })}</Code>
          </Stack>}
          {!data.packages.length ? <Stack className="gap-1.5">
            {data.hint && <Text block data-no-package={data.hint}>{t`总台还没有 ${platformName(data.hint)} 的安装包。`}</Text>}
            <Text block tone="soft">{t`可在与总台相同的提交上运行 make build-releases，将匹配的程序放入总台的 releases 目录，再重新核对。`}</Text>
          </Stack> : (
            <Fold name={t`手动更新`} start={!oneLine && data.state !== "busy" && (!ready || !!error)}>
              <Stack className="gap-3 pt-1">
                {data.state === "busy" && <Text tone="soft">{t`停下服务一样会打断在跑的任务，最好等空闲时再换。`}</Text>}
                <Flex wrap>{data.packages.map((pkg) => <Button key={pkg.sha256} disabled={busy}
                  onClick={() => { setSelected(pkg.sha256); download.mutate({ item: pkg, from: data.commit }); }}>
                  {t`下载 ${PLATFORM_LABELS[targetPlatformKey(pkg)]} · ${formatBytes(pkg.size_bytes)}`}
                </Button>)}</Flex>
                {item && /^[0-9a-f]{64}$/.test(item.sha256) && <>
                  <Text block tone="soft">{t`在那台设备上停掉原来的 Alex，再到下载目录运行下面的命令。它会校验安装包，只替换 ~/.local/bin/alex。自定义安装目录请先核对路径。`}</Text>
                  <Code label={t`校验并安装`}>{command(item)}</Code>
                  <Text block tone="soft">{t`照原来的方式把它启动起来，不用重新配对。启动不了就停掉它，用同目录的 alex.previous 恢复旧程序。`}</Text>
                </>}
                {data.remote !== "old" && data.remote !== "off" && <Text block size="xs" tone="soft">{t`下次需要远程升级时，先在那台设备上运行 alex node install --allow-update，总台地址要是 HTTPS。`}</Text>}
              </Stack>
            </Fold>
          )}
        </>}
      </>}
      {error && data?.state !== "current" && <Text block role="alert" tone="bad">{error.message}</Text>}
    </Dialog>
    {asking?.interrupt && <InterruptDialog cut={asking.interrupt} name={node.Name} close={() => setAsking(undefined)} confirm={() => {
      const item = pick(asking);
      if (item) install.mutate({ item, from: asking.commit, cut: asking.interrupt });
    }} />}
  </>);
}

export const upgrading = (node: NodeInfo) => node.Upgrade?.state === "running";
export const waiting = (node: NodeInfo) => node.Upgrade?.state === "waiting";

function spent(ms: number) {
  const seconds = Math.max(1, Math.round(ms / 1000));
  const hours = Math.floor(seconds / 3600), minutes = Math.floor(seconds / 60) % 60;
  return seconds < 60 ? t`${seconds} 秒` : hours ? t`${hours} 小时 ${minutes} 分` : t`${minutes} 分 ${seconds % 60} 秒`;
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
    case "busy": return t`这台设备刚有了任务，没有重启。可以选「等做完再重启」。`;
    case "jobs": return t`设备一直在做停不得的事，没有重启，在跑的任务也没有打断。等它做完再试。`;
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
    case "busy": return t`这台设备有任务要做，没有换程序。可以选「等做完再升级」。`;
    case "jobs": return t`设备一直在做停不得的事，没有换程序，在跑的任务也没有打断。等它做完再试。`;
    case "changed": return t`确认之后情况又变了，没有换程序，也没有打断任何任务。请看过现在的情况再确认一次。`;
    case "refused": return refusal(detail);
    case "offline": return t`传到一半，设备断开了。`;
    case "slow": return t`程序没有在限定时间内传完，设备的网络太慢或没有回应。`;
    case "old": return t`设备重新连上了，但报的不是新版，可能是新程序启动不了，已换回旧程序。`;
    default: return t`总台没能把程序传过去。`;
  }
}

function headline(run: NodeUpgradeRun) {
  const left = run.left ?? 0;
  if (run.state === "waiting") return run.restart ? left ? t`等 ${left} 件做完后重启` : t`等空闲后重启` : left ? t`等 ${left} 件做完后升级` : t`等空闲后升级`;
  if (run.state === "running" && run.step === "settle") return t`正在等手上的事收尾`;
  if (run.restart) switch (run.state) {
    case "done": return t`服务已重启`;
    case "failed": return t`服务没有重启`;
    case "timeout": return t`一分钟内没等到设备重新连上`;
    default: return run.step === "restart" ? t`正在等设备重新连上` : t`正在让服务退出`;
  }
  switch (run.state) {
    case "done": return t`已升级到 ${run.version}`;
    case "cancelled": return t`已取消升级，设备仍是原来的版本`;
    case "failed": return t`升级失败，设备仍是原来的版本`;
    case "timeout": return t`一分钟内没等到设备重新连上`;
  }
  switch (run.step) {
    case "download": return run.auto ? t`有新版，正在自动升级` : t`正在下载`;
    case "install": return t`正在校验并安装`;
    default: return t`正在等设备重启后重新连上`;
  }
}

function note(run: NodeUpgradeRun) {
  const unsure = run.reason === "unconfirmed";
  const say = (...parts: (string | false)[]) => parts.filter(Boolean).join(language === "en" ? " " : "");
  if (run.state === "waiting") return say(run.asks ? run.restart ? t`重启在等你批准其中一步。` : t`升级在等你批准其中一步。` : t`不打断在跑的。你在这台上的对话照常做，任务和定时的先排着。`,
    run.reason === "slow" || run.reason === "offline" ? t`上次没传完，会自己再试。` : "");
  if (run.state === "running" && run.step === "settle") return say(t`提交、撤回这类事不能打断，做完马上继续。新来的排在后面，现在还能取消。`);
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

/** 升级或重启走到哪一步，写在这台设备最上面。做完的只说一句。 */
export function UpgradeProgress({ node, onNow }: { node: NodeInfo; /** 不等了，现在就来 */ onNow: (restart: boolean) => void }) {
  const qc = useQueryClient(), owner = useOwnerPage(), run = node.Upgrade;
  const cancel = useMutation({ mutationFn: () => send(node.ID, "cancel"), onSettled: () => reread(qc, node.ID) });
  if (!run) return null;
  const running = run.state === "running", broken = run.state === "failed" || run.state === "timeout";
  const loading = running && !run.restart && run.step === "download", settles = run.step === "settle", waits = run.state === "waiting";
  const steps: [string, string][] = run.restart
    ? [...(settles ? [["settle", t`等收尾`] as [string, string]] : []), ["install", t`退出`], ["restart", t`重启`], ["reconnect", t`重新连上`]]
    : [["download", t`下载`], ...(settles ? [["settle", t`等收尾`] as [string, string]] : []), ["install", t`校验并安装`], ["restart", t`重启`], ["reconnect", t`重新连上`]];
  const at = Math.max(0, steps.findIndex(([key]) => key === run.step)); // 重启没有下载这一步
  // 走过去了但没核实到的不打勾：设备没确认就不知道装上没有，没连回来就不知道重启了没有。
  const unsure = (key: string) => key === "install" ? run.reason === "unconfirmed" || run.reason === "old" : key === "restart" && run.state === "timeout";
  const passed = (key: string, i: number) => i < at && !unsure(key);
  const words = note(run);
  return (
    <Stack data-node-upgrade={node.Name} data-state={run.state}>
      <Panel tone={broken ? "bad" : running || waits ? "live" : run.state === "done" ? "good" : "calm"}
        title={<><Text strong role={broken ? "alert" : "status"}>{headline(run)}</Text><Text size="xs" tone="soft" className="font-normal tabular-nums" data-upgrade-time>{waits ? t`已等 ${spent(run.elapsed_ms)}` : running ? t`已用 ${spent(run.elapsed_ms)}` : t`用时 ${spent(run.elapsed_ms)}`}</Text></>}
        note={words && <Text size="xs" tone="soft" data-upgrade-note>{words}</Text>}
        foot={owner && (loading || running && settles || waits) && <>
          {waits && <Button aria-label={run.restart ? t`现在重启 ${node.Name}` : t`现在升级 ${node.Name}`} onClick={() => onNow(!!run.restart)}>{run.restart ? t`现在重启` : t`现在升级`}</Button>}
          <Button loading={cancel.isPending} aria-label={run.restart ? t`取消 ${node.Name} 的重启` : t`取消 ${node.Name} 的升级`} onClick={() => cancel.mutate()}>{run.restart ? t`取消重启` : t`取消升级`}</Button>
        </>}>
        {!waits && run.state !== "cancelled" && run.state !== "done" && <Flex as="ol" wrap className="gap-x-4 gap-y-1">
          {steps.map(([key, name], i) => <Flex as="li" key={key} className="gap-1.5 text-xs" aria-current={i === at ? "step" : undefined} data-passed={passed(key, i) || undefined}>
            <Mark tone={passed(key, i) ? "good" : i !== at ? "faint" : broken ? "bad" : "live"} dashed={i !== at && !passed(key, i)} value={passed(key, i) ? 1 : i === at && loading ? run.sent / run.size : undefined} />
            <Text size="xs" tone={i === at ? "ink" : "soft"} strong={i === at}>{name}</Text>
          </Flex>)}
          {loading && <><Grow /><Text size="xs" tone="soft" className="tabular-nums">{formatBytes(run.sent)} / {formatBytes(run.size)}</Text></>}
        </Flex>}
        {(running || waits) && cancel.error && <Text block role="alert" size="xs" tone="bad">{cancel.error.message}</Text>}
      </Panel>
    </Stack>
  );
}
