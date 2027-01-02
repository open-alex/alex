import { t } from "@lingui/core/macro";
import { RefreshCw } from "lucide-react";
import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import type { NodeInfo } from "@/api/client";
import { Button, Spinner } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { CheckField, Chips, ChipsField, PickField, TextField } from "@/components/kit/form";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Notice } from "@/components/kit/page";
import { Code, Fold, Mark, Row, Rows, Tag } from "@/components/kit/parts";
import { AllowUpdate } from "./NodeRestart";
import { ConsentList } from "./SystemConsents";
import { buildHint, buildLabel, runnerName } from "./NodeVersion";
import {
  BOOTSTRAP_PLATFORMS,
  PAIRING_COUNTDOWN_MS,
  PAIRING_TTL_SECONDS,
  PAIRING_URGENT_MS,
  PLATFORM_LABELS,
  bootstrapAuditCommand,
  bootstrapInstallCommand,
  chooseInitialPlatform,
  copyHostInstallCommand,
  detectBrowserPlatform,
  formatBytes,
  formatCountdown,
  pairCommand,
  sourceInstallCommand,
  targetPlatformKey,
  pairTarget,
  type BootstrapPlatformKey,
} from "./pairing";
import type { PairingState, PendingPair } from "./usePairing";

function useNowTick(active: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return undefined;
    setNow(Date.now());
    const id = window.setInterval(() => setNow(Date.now()), PAIRING_COUNTDOWN_MS);
    return () => window.clearInterval(id);
  }, [active]);
  return now;
}

function formatDetectedLabel(raw: string): string {
  try {
    const u = new URL(raw);
    const host = u.hostname;
    if (host.startsWith("100.")) return `${host} (Tailscale)`;
    if (host.startsWith("192.168.") || host.startsWith("10.") || /^172\.(1[6-9]|2\d|3[01])\./.test(host)) {
      return t`${host} (局域网)`;
    }
    return host;
  } catch {
    return raw;
  }
}

const CUSTOM = "custom";
const isUrl = (text: string) => /^https?:\/\//.test(text.trim());

/** 那台设备用哪个地址连过来。现在这个地址没问题时不提。 */
function Address({ pending, onSelect }: { pending: PendingPair; onSelect: (url: string) => void }) {
  const [typed, setTyped] = useState<string>();
  if (!pending.loopback && !pending.plainHttp) return null;
  const known = Array.from(new Set([...pending.detectedUrls, ...(pending.loopback ? [] : [pending.hubUrl])]));
  const own = typed !== undefined, apply = () => { if (own && isUrl(typed)) { onSelect(typed.trim()); setTyped(undefined); } };
  return (
    <Stack className="gap-3" data-pair-network-notice>
      <Notice tone={pending.loopback ? "warn" : "calm"} title={pending.loopback ? t`别的设备连不上现在这个地址` : undefined}>
        {pending.loopback
          ? <>{t`${pending.hubUrl} 只有运行 Alex 的那台设备自己打得开，请换一个地址。`}{pending.isLoopbackListen && <> {t`Alex 现在也只在本机等连接，要先用 --addr 0.0.0.0:9740 重新启动它。`}</>}</>
          : t`${pending.hubUrl} 没有加密，只在 Tailscale 或信得过的局域网里用。从公网连要换成 HTTPS 地址。`}
      </Notice>
      <PickField name={t`连接地址`} placeholder={t`选一个别的设备打得开的地址`} value={own ? CUSTOM : known.includes(pending.hubUrl) ? pending.hubUrl : undefined}
        of={[...known.map((url) => ({ value: url, label: formatDetectedLabel(url) })), { value: CUSTOM, label: t`自己填一个` }]}
        onChange={(url) => url === CUSTOM ? setTyped("") : (setTyped(undefined), onSelect(url))} />
      {own && <Flex className="items-end">
        <Stack className="flex-1"><TextField name={t`自定义地址`} value={typed} onChange={setTyped} placeholder="https://hub.example.ts.net:9740" onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); apply(); } }} /></Stack>
        <Button size="md" disabled={!isUrl(typed)} onClick={apply}>{t`用这个地址`}</Button>
      </Flex>}
    </Stack>
  );
}

/** 没有现成安装包时，还能怎么装。 */
function OtherWays({ platform }: { platform: string }) {
  const [way, setWay] = useState<"source" | "copy">("source");
  return (
    <Stack className="gap-2">
      <Chips label={t`安装办法`} value={way} onChange={setWay} of={[{ value: "source", label: t`源码安装（Go 1.27）` }, { value: "copy", label: t`从已有主机拷贝` }]} />
      <Text size="xs" tone="soft">{way === "source" ? t`那台设备上要有 git 和 Go 1.27 以上。` : t`从一台同样是 ${platform} 的设备直接拷过去。`}</Text>
      <Code label={t`安装命令`}>{way === "source" ? sourceInstallCommand() : copyHostInstallCommand(platform)}</Code>
    </Stack>
  );
}

function Waiting({ pending, creating, onRefresh }: { pending: PendingPair; creating: boolean; onRefresh: () => void }) {
  const left = Math.max(0, pending.expiresAt - useNowTick(true)), time = formatCountdown(left), urgent = left > 0 && left <= PAIRING_URGENT_MS;
  return (
    <Flex wrap className="min-h-7" role="status">
      <Mark tone={urgent ? "warn" : "live"} /><Text>{t`等待连接`}</Text>
      {time && <Text size="xs" tone={urgent ? "warn" : "soft"} className="tabular-nums">{urgent ? t`即将失效（剩余 ${time}）` : t`${time}后失效，只能用一次`}</Text>}
      {urgent && <><Grow /><Button icon={<RefreshCw />} loading={creating} onClick={onRefresh}>{t`刷新令牌`}</Button></>}
    </Flex>
  );
}

export function PairNodeDialog({ open, onOpenChange, pairing, nodes }: { open: boolean; onOpenChange: (open: boolean) => void; pairing: PairingState; nodes: readonly NodeInfo[] }) {
  const formId = useId(), first = useRef<HTMLInputElement>(null);
  const [nameInput, setNameInput] = useState(""), [tried, setTried] = useState(false), [replaceId, setReplaceId] = useState("");
  const [fresh, setFresh] = useState(false); // 那台设备上还没有 Alex
  const [platform, setPlatform] = useState<BootstrapPlatformKey>(() => detectBrowserPlatform());
  const [allowUpdate, setAllowUpdate] = useState(true), [foreground, setForeground] = useState(false);
  const { pending, progress } = pairing;

  // Pick detected platform whenever a fresh pairing token is created.
  useEffect(() => {
    if (!pending) return;
    setFresh(false);
    setAllowUpdate(true);
    setForeground(false);
    setPlatform(chooseInitialPlatform(pending.availableTargets, detectBrowserPlatform()));
  }, [pending?.pairingToken]); // eslint-disable-line react-hooks/exhaustive-deps

  const turn = (next: boolean) => {
    if (!next && (progress === "connected" || progress === "expired" || progress === null)) {
      pairing.reset();
      setNameInput("");
      setTried(false);
      setReplaceId("");
    }
    onOpenChange(next);
  };
  const close = () => turn(false);

  const name = nameInput.trim(), { nodeId: previewId, known } = pairTarget(name, nodes);
  const replace = known !== undefined && known.ID === replaceId, taken = known?.Status === "online";
  const submit = (e: FormEvent) => {
    e.preventDefault();
    setTried(true);
    if (!name || taken || (known && !replace)) return;
    pairing.start(nameInput, replace);
  };

  const body = () => {
    if (!pending || progress === null) return (
      <Stack as="form" id={formId} onSubmit={submit} className="gap-4">
        <TextField name={t`设备名称`} ref={first} value={nameInput} onChange={setNameInput} placeholder={t`例如：Mac mini 或 devbox-gpu`}
          error={tried && !name ? t`请先填写设备名称` : taken ? t`已经有一台叫「${name}」的设备在线，换个名字` : undefined}
          note={known ? undefined : name ? t`设备 ID 会是 ${previewId}` : t`系统、芯片和装了哪些工具，连上以后自己会认出来。`} />
        {known && !taken && <Stack className="gap-1.5">
          <CheckField name={t`替换已有的「${name}」`} note={t`会接着用它原来的记录，以前给它的凭据作废`} checked={replace} onChange={(on) => setReplaceId(on ? known.ID : "")} />
          {tried && !replace && <Text size="xs" tone="bad" role="alert">{t`已经有这台设备。要替换就勾上，不替换就换个名字`}</Text>}
        </Stack>}
        {pairing.createError && <Text size="xs" tone="bad" role="alert">{pairing.createError}</Text>}
      </Stack>
    );
    if (progress === "connected") {
      const found = pairing.matchedNode?.Harnesses ?? [], joined = pairing.matchedNode;
      return (
        <Stack className="gap-3" role="status">
          <Tag tone="good" value={1}>{t`${pending.name} 已连接上线`}</Tag>
          {found.length
            ? <Rows label={t`认出来的执行器`}>{found.map((h) => <Row key={h.Harness} title={runnerName(h.Harness)} value={t`${h.Capabilities?.catalog?.models?.length ?? 0} 个模型`} />)}</Rows>
            : <Text tone="soft">{t`还没有认出执行器。在那台设备上装好 Codex、Claude Code 或 Antigravity，再到设备页点「刷新目录」。`}</Text>}
          {joined?.Ways?.consents === "open" && <Stack className="gap-1.5 pt-2"><Text strong>{t`系统授权`}</Text><ConsentList of={joined} /></Stack>}
        </Stack>
      );
    }
    if (progress === "paired") return (
      <Stack className="gap-2" role="status" data-pair-state="paired">
        <Flex><Spinner /><Text>{t`「${pending.name}」认下来了，正在等它连上`}</Text></Flex>
        <Text size="xs" tone="soft">{t`刚才的命令已经作废，不用留着。`}</Text>
      </Stack>
    );
    if (progress === "expired") return (
      <Stack data-pair-state="expired"><Notice title={t`配对命令已失效`}>{t`${PAIRING_TTL_SECONDS / 60} 分钟里没有用上。名称还留着，重新生成一组就行。`}</Notice></Stack>
    );
    const command = (binary: "alex" | "~/.local/bin/alex") => pairCommand({ folder: pending.folder, name: pending.name, hubUrl: pending.hubUrl, token: pending.pairingToken, binary, foreground, allowUpdate });
    const target = pending.installBootstrapAvailable ? pending.availableTargets.find((it) => targetPlatformKey(it) === platform) : undefined;
    const hint = target ? buildHint(target.version, target.commit, { version: pending.hubVersion ?? "", commit: pending.hubCommit ?? "dev" }) : "";
    const script = target && pending.bootstrapToken ? { bootstrapToken: pending.bootstrapToken, hubUrl: pending.hubUrl, folder: pending.folder, name: pending.name, allowUpdate } : undefined;
    const size = (key: BootstrapPlatformKey) => pending.availableTargets.find((it) => targetPlatformKey(it) === key)?.size_bytes;
    return (
      <Stack className="gap-4" data-pair-state="waiting">
        <Address pending={pending} onSelect={(url) => void pairing.selectHubUrl(url)} />
        <ChipsField name={t`那台设备上`} value={fresh ? "fresh" : "has"} onChange={(v) => setFresh(v === "fresh")} of={[{ value: "has", label: t`已安装 Alex` }, { value: "fresh", label: t`先安装再配对` }]} />
        {fresh && <>
          <PickField name={t`系统`} value={platform} onChange={(key) => setPlatform(key as BootstrapPlatformKey)} hooks={{ "data-pair-platform": platform }}
            of={BOOTSTRAP_PLATFORMS.map((key) => ({ value: key, label: PLATFORM_LABELS[key], note: size(key) ? formatBytes(size(key)!) : t`没有安装包` }))}
            note={target && <Text size="xs" tone="soft">{t`安装包`} <Text size="xs" tone="soft" data-package-version>{buildLabel(target.version, target.commit) || t`版本未知`}</Text></Text>} />
          {script ? (
            <Stack className="gap-2">
              <Text>{t`第一步，在那台设备的终端安装：`}</Text>
              {hint && <Notice>{t`这个安装包${hint}。在运行 Alex 的那台设备上执行 make build-releases 重新生成，再点「刷新令牌」就会换成新的。`}</Notice>}
              <Code label={t`安装命令`}>{bootstrapInstallCommand(script)}</Code>
              <Stack data-pair-audit-details><Fold name={t`先看脚本再运行`}>
                <Stack className="gap-2 pt-1">
                  <Code label={t`先下载再看`}>{bootstrapAuditCommand(script)}</Code>
                  <Text block size="xs" tone="soft">{t`脚本里没有密钥，会自己认系统和芯片，核对安装包没被改过再替换。`}</Text>
                  <Text block size="xs" tone="soft">{t`走代理时沿用 HTTPS_PROXY 和 NO_PROXY；自签证书用 CURL_CA_BUNDLE 指定。`}</Text>
                </Stack>
              </Fold></Stack>
            </Stack>
          ) : (
            <Stack className="gap-2">
              <Text>{t`第一步，在那台设备的终端安装：`}</Text>
              <Notice tone="calm">{t`这里没有 ${PLATFORM_LABELS[platform]} 的安装包。可以用下面的办法装，或者在运行 Alex 的那台设备上执行 make build-releases 生成。`}</Notice>
              <OtherWays platform={PLATFORM_LABELS[platform]} />
            </Stack>
          )}
        </>}
        <Stack className="gap-2" data-pair-run={foreground ? "foreground" : "service"}>
          <Text>{fresh ? t`第二步，配对并连上：` : t`在那台设备的终端里运行：`}</Text>
          <Code label={t`配对命令`}>{command(fresh ? "~/.local/bin/alex" : "alex")}</Code>
          <Text block size="xs" tone="soft">{foreground
            ? t`在这个终端里前台运行，关掉终端就断开。之后随时可以在那里运行 alex node install 转成后台服务，不用重新配对。`
            : t`会装成后台服务，关掉终端也照常运行。在同一台设备上可以重复运行。`}{!fresh && <> {t`说找不到 alex 时，换成 ~/.local/bin/alex。`}</>}</Text>
        </Stack>
        {!foreground && <AllowUpdate checked={allowUpdate} onChange={setAllowUpdate} plainHttp={pending.plainHttp} />}
        <Flex className="k-head"><Button variant="ghost" onClick={() => setForeground(!foreground)}>{foreground ? t`改为装成后台服务（推荐）` : t`只想在终端里临时跑一下？`}</Button></Flex>
        <Waiting pending={pending} creating={pairing.creating} onRefresh={() => pairing.start(pending.name, pending.again)} />
      </Stack>
    );
  };

  const foot = !pending || progress === null
    ? <><Button variant="ghost" onClick={close}>{t`取消`}</Button><Button variant="primary" type="submit" form={formId} loading={pairing.creating}>{t`生成配对命令`}</Button></>
    : progress === "connected" ? <Button variant="primary" onClick={close}>{t`完成`}</Button>
    : progress === "expired" ? <><Button variant="ghost" onClick={close}>{t`关闭`}</Button><Button variant="primary" loading={pairing.creating} onClick={() => pairing.start(pending.name, pending.again)}>{t`重新生成`}</Button></>
    : <Button onClick={close}>{t`关闭`}</Button>;

  return (
    <Dialog open={open} onOpenChange={turn} hold focus={first} foot={foot}
      title={pending ? t`配对设备 · ${pending.name}` : t`配对设备`} note={pending ? undefined : t`起个名字，再到那台设备上运行给出的命令。命令只能用一次，10 分钟内有效。`}>
      {body()}
    </Dialog>
  );
}
