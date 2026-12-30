import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { AlertTriangle, CheckCircle2, Info } from "lucide-react";
import { useEffect, useId, useState, type FormEvent } from "react";
import type { BootstrapTarget, NodeInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Checkbox } from "@/components/affect/checkbox-clean";
import { CodeBlock } from "@/components/affect/code-block-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { harnessDisplayName, harnessDotColor } from "@/components/models/modelUtils";
import { buildHint, buildLabel } from "./NodeVersion";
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
import { AllowUpdate } from "./NodeRestart";
import type { PairingState, PendingPair } from "./usePairing";

type InstallMode = "already_installed" | "install_then_pair";
type FallbackMethod = "source" | "copy";

const CODE_LABELS = { copy: t`复制`, copied: t`已复制` };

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

function NetworkNotice({
  pending,
  onSelectUrl,
}: {
  pending: PendingPair;
  onSelectUrl: (url: string) => void;
}) {
  const [customUrl, setCustomUrl] = useState("");
  const [showCustom, setShowCustom] = useState(false);

  const candidates = Array.from(
    new Set([
      ...pending.detectedUrls,
      ...(pending.loopback ? [] : [pending.hubUrl]),
    ]),
  );

  if (!pending.loopback && !pending.plainHttp) return null;

  const applyCustom = () => {
    const trimmed = customUrl.trim();
    if (!trimmed.startsWith("http://") && !trimmed.startsWith("https://")) return;
    onSelectUrl(trimmed);
    setCustomUrl("");
    setShowCustom(false);
  };

  return (
    <div
      data-pair-network-notice
      className={`flex flex-col gap-2 rounded-lg border px-3 py-2.5 text-[12px] ${
        pending.loopback
          ? "border-[var(--attention)]/35 bg-[var(--attention-soft)] text-[var(--ink)]"
          : "border-[var(--working)]/30 bg-[var(--working-soft)] text-[var(--ink)]"
      }`}
    >
      <div className="flex items-start gap-2">
        {pending.loopback ? (
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
        ) : (
          <Info className="mt-0.5 size-3.5 shrink-0 text-[var(--working-fg)]" strokeWidth={1.75} />
        )}
        <div className="min-w-0 flex-1 leading-relaxed">
          {pending.loopback ? (
            <>
              <div className="font-semibold">{t`当前命令地址仅本机可达（Loopback）`}</div>
              <div className="text-[var(--ink-2)]">
                <Trans>其他机器无法连接 <code className="font-mono text-[11px]">{pending.hubUrl}</code>。</Trans>{" "}
                {candidates.length > 0 ? t`可直接在下方点选探测到的可达地址（命令将实时更新）：` : t`请填写其他机器可访问的 Hub 地址：`}
              </div>
              {pending.isLoopbackListen && (
                <div className="mt-1 text-[11.5px] text-[var(--ink-2)]"><Trans>
                  提示：当前 Hub 仅监听本机回环地址，远端设备连接前请以 <code className="rounded bg-[var(--card)]/70 px-1 font-mono text-[11px]">--addr 0.0.0.0:9740</code> 重启 Hub。
                </Trans></div>
              )}
            </>
          ) : (
            <div className="text-[var(--ink-2)]"><Trans>
              当前使用内网明文 HTTP（<code className="font-mono text-[11px]">{pending.hubUrl}</code>），仅建议在 Tailscale 或受信任局域网中使用；公网环境请改用 HTTPS。
            </Trans></div>
          )}
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-1.5">
        {candidates.map((url) => {
          const active = pending.hubUrl === url;
          return (
            <button
              key={url}
              type="button"
              data-pair-url-pill={url}
              onClick={() => onSelectUrl(url)}
              className={`rounded-md border px-2 py-0.5 font-mono text-[11px] transition-colors ${
                active
                  ? "border-[var(--ink)] bg-[var(--ink)] text-[var(--card)]"
                  : "border-[var(--border-strong)] bg-[var(--card)] text-[var(--ink)] hover:border-[var(--ink)]"
              }`}
            >
              {formatDetectedLabel(url)}
            </button>
          );
        })}
        <button
          type="button"
          onClick={() => setShowCustom((v) => !v)}
          className="rounded-md border border-dashed border-[var(--border-strong)] px-2 py-0.5 text-[11px] text-[var(--ink-2)] transition-colors hover:border-[var(--ink)] hover:text-[var(--ink)]"
        >
          {showCustom ? t`收起` : t`自定义地址`}
        </button>
      </div>

      {showCustom && (
        <div className="flex items-center gap-2 pt-0.5">
          <TextField
            value={customUrl}
            onChange={(e) => setCustomUrl(e.target.value)}
            placeholder="https://hub.example.ts.net:9740"
            aria-label={t`自定义 Hub 地址`}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                applyCustom();
              }
            }}
          />
          <Button
            variant="secondary"
            size="sm"
            className="shrink-0 whitespace-nowrap"
            disabled={!customUrl.trim().startsWith("http://") && !customUrl.trim().startsWith("https://")}
            onClick={applyCustom}
          >{t`应用`}</Button>
        </div>
      )}
    </div>
  );
}

/** 配对后怎么跑：默认装成后台服务，前台跑是次选。 */
function RunChoices({ pending, foreground, allowUpdate, setForeground, setAllowUpdate }: {
  pending: PendingPair;
  foreground: boolean;
  allowUpdate: boolean;
  setForeground: (on: boolean) => void;
  setAllowUpdate: (on: boolean) => void;
}) {
  return (
    <div className="flex flex-col gap-2" data-pair-run={foreground ? "foreground" : "service"}>
      {foreground ? (
        <div className="text-[12px] text-[var(--ink-2)]">{t`在这个终端里前台运行，关掉终端就断开。适合临时试一下，之后随时可以在那里运行 alex node install 转成后台服务，不用重新配对。`}</div>
      ) : (
        <>
          <div className="text-[12px] text-[var(--ink-2)]">{t`会装成后台服务，关掉终端也照常运行，确认连上总台后才报成功。在同一台设备上可以重复运行。`}</div>
          <AllowUpdate checked={allowUpdate} onChange={setAllowUpdate} plainHttp={pending.plainHttp} />
        </>
      )}
      <button type="button" onClick={() => setForeground(!foreground)} className="self-start text-[11.5px] text-[var(--working-fg)] hover:underline">
        {foreground ? t`改为装成后台服务（推荐）` : t`只想在终端里临时跑一下？`}
      </button>
    </div>
  );
}

function WaitingRow({
  pending,
  creating,
  onRefresh,
}: {
  pending: PendingPair;
  creating: boolean;
  onRefresh: () => void;
}) {
  const now = useNowTick(true);
  const remainingMs = Math.max(0, pending.expiresAt - now);
  const left = formatCountdown(remainingMs);
  const urgent = remainingMs > 0 && remainingMs <= PAIRING_URGENT_MS;

  return (
    <div className="flex flex-wrap items-center gap-2 pt-1 text-[12px] text-[var(--ink-2)]">
      <span
        className="size-2 shrink-0 animate-pulse rounded-full"
        style={{ background: urgent ? "var(--attention)" : "var(--success)" }}
      />
      <span>{t`等待连接`}</span>
      {left && (
        <span className={`tabular-nums ${urgent ? "font-semibold text-[var(--attention-fg)]" : "text-[var(--ink-3)]"}`}>
          {urgent ? t`即将失效（剩余 ${left}）` : t`${left}后失效`}
        </span>
      )}
      {urgent && (
        <Button
          variant="ghost"
          size="sm"
          className="ml-auto shrink-0 whitespace-nowrap"
          loading={creating}
          onClick={onRefresh}
        >{t`刷新令牌`}</Button>
      )}
    </div>
  );
}

function FallbackInstallPanel({ platformHint }: { platformHint?: string }) {
  const [method, setMethod] = useState<FallbackMethod>("source");
  return (
    <div className="flex flex-col gap-2">
      <SegmentedControl
        size="sm"
        variant="tray"
        fullWidth
        value={method}
        onChange={(v) => setMethod(v as FallbackMethod)}
        options={[
          { value: "source", label: t`源码安装（Go 1.27）` },
          { value: "copy", label: t`从已有主机拷贝` },
        ]}
      />
      {method === "source" ? (
        <>
          <div className="text-[11.5px] text-[var(--ink-3)]">{t`只需目标设备已安装 git 与 Go 1.27+，无需 Node.js：`}</div>
          <CodeBlock code={sourceInstallCommand()} language="bash" wrap labels={CODE_LABELS} />
        </>
      ) : (
        <>
          <div className="text-[11.5px] text-[var(--ink-3)]">{t`目标设备无 Go 工具链或内网离线时，可从同系统同架构${platformHint ? `（${platformHint}）` : ""}主机直接拷贝：`}</div>
          <CodeBlock code={copyHostInstallCommand(platformHint)} language="bash" wrap labels={CODE_LABELS} />
        </>
      )}
    </div>
  );
}

function PlatformPicker({
  targets,
  selected,
  onSelect,
}: {
  targets: readonly BootstrapTarget[];
  selected: BootstrapPlatformKey;
  onSelect: (k: BootstrapPlatformKey) => void;
}) {
  const byKey = new Map(targets.map((t) => [targetPlatformKey(t), t]));
  const chosen = byKey.get(selected);
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex flex-wrap items-center justify-between gap-2 text-[11.5px] text-[var(--ink-3)]">
        <span>{t`选择目标设备平台（查看本 Hub 已构建包）`}</span>
        {chosen && (
          <span className="font-mono tabular-nums" data-package-version>
            {buildLabel(chosen.version, chosen.commit) || t`版本未知`}
          </span>
        )}
      </div>
      <div role="radiogroup" aria-label={t`目标设备平台`} className="grid grid-cols-2 gap-1.5 max-sm:grid-cols-1">
        {BOOTSTRAP_PLATFORMS.map((key) => {
          const target = byKey.get(key);
          const active = selected === key;
          return (
            <button
              key={key}
              type="button"
              role="radio"
              aria-checked={active}
              data-pair-platform={key}
              onClick={() => onSelect(key)}
              className={`flex items-center justify-between gap-2 rounded-lg border px-2.5 py-2 text-left transition-colors ${
                active
                  ? "border-[var(--ink)] bg-[var(--sunken)] shadow-[inset_0_0_0_1px_var(--ink)]"
                  : "border-[var(--border)] bg-[var(--card)] hover:border-[var(--border-strong)]"
              }`}
            >
              <span className="min-w-0">
                <div className="truncate text-[12px] font-medium text-[var(--ink)]">{PLATFORM_LABELS[key]}</div>
                <div className="font-mono text-[10.5px] text-[var(--ink-3)]">{key}</div>
              </span>
              <span
                className={`inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap text-[11px] tabular-nums ${
                  target ? "text-[var(--success-fg)]" : "text-[var(--ink-3)]"
                }`}
              >
                <span
                  className="size-1.5 rounded-full"
                  style={{ background: target ? "var(--success)" : "var(--ink-3)" }}
                />
                {target ? formatBytes(target.size_bytes) : t`未构建`}
              </span>
            </button>
          );
        })}
      </div>
    </div>
  );
}

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  pairing: PairingState;
  nodes: readonly NodeInfo[];
}

export function PairNodeDialog({ open, onOpenChange, pairing, nodes }: Props) {
  const formId = useId();
  const [nameInput, setNameInput] = useState("");
  const [tried, setTried] = useState(false);
  const [replaceId, setReplaceId] = useState("");
  const [installMode, setInstallMode] = useState<InstallMode>("already_installed");
  const [platform, setPlatform] = useState<BootstrapPlatformKey>(() => detectBrowserPlatform());

  const [allowUpdate, setAllowUpdate] = useState(true);
  const [foreground, setForeground] = useState(false);

  const { pending, progress } = pairing;

  // Pick detected platform whenever a fresh pairing token is created.
  useEffect(() => {
    if (!pending) return;
    setInstallMode("already_installed");
    setAllowUpdate(true);
    setForeground(false);
    setPlatform(chooseInitialPlatform(pending.availableTargets, detectBrowserPlatform()));
  }, [pending?.pairingToken]); // eslint-disable-line react-hooks/exhaustive-deps

  const handleOpenChange = (next: boolean) => {
    if (!next && (progress === "connected" || progress === "expired" || progress === null)) {
      pairing.reset();
      setNameInput("");
      setTried(false);
      setReplaceId("");
    }
    onOpenChange(next);
  };

  const name = nameInput.trim();
  const { nodeId: previewId, known } = pairTarget(name, nodes);
  const replace = known !== undefined && known.ID === replaceId;
  const submitName = (e: FormEvent) => {
    e.preventDefault();
    setTried(true);
    if (!name || known?.Status === "online" || (known && !replace)) return;
    pairing.start(nameInput, replace);
  };

  const selectedTarget = pending?.availableTargets.find((t) => targetPlatformKey(t) === platform);
  const packageHint = selectedTarget
    ? buildHint(selectedTarget.version, selectedTarget.commit, { version: pending?.hubVersion ?? "", commit: pending?.hubCommit ?? "dev" })
    : "";
  const availableList = pending?.availableTargets.map((t) => targetPlatformKey(t)).join("、") ?? "";

  const command = (binary: "alex" | "~/.local/bin/alex") => pending
    ? pairCommand({ folder: pending.folder, name: pending.name, hubUrl: pending.hubUrl, token: pending.pairingToken, binary, foreground, allowUpdate })
    : "";
  const choices = pending && <RunChoices pending={pending} foreground={foreground} allowUpdate={allowUpdate} setForeground={setForeground} setAllowUpdate={setAllowUpdate} />;

  let title = t`配对设备`;
  let description: string | undefined = t`在要接入的设备上运行命令，它会以独立可吊销凭证连接到 Alex。`;
  if (pending) {
    title = t`配对设备 · ${pending.name}`;
    description = undefined;
  }

  const footer = (() => {
    if (!pending || progress === null) {
      return (
        <div className="flex items-center gap-2">
          <Button variant="secondary" size="sm" onClick={() => handleOpenChange(false)}>{t`取消`}</Button>
          <Button
            type="submit"
            form={formId}
            variant="primary"
            size="sm"
            loading={pairing.creating}
            disabled={pairing.creating}
          >{t`生成配对命令`}</Button>
        </div>
      );
    }
    if (progress === "connected") {
      return (
        <Button variant="primary" size="sm" onClick={() => handleOpenChange(false)}>{t`完成`}</Button>
      );
    }
    if (progress === "expired") {
      return (
        <div className="flex items-center gap-2">
          <Button variant="secondary" size="sm" onClick={() => handleOpenChange(false)}>{t`关闭`}</Button>
          <Button
            variant="primary"
            size="sm"
            loading={pairing.creating}
            onClick={() => pairing.start(pending.name, pending.again)}
          >{t`重新生成`}</Button>
        </div>
      );
    }
    return (
      <Button variant="secondary" size="sm" onClick={() => handleOpenChange(false)}>{t`关闭`}</Button>
    );
  })();

  return (
    <Dialog
      open={open}
      onOpenChange={handleOpenChange}
      width={560}
      closeOnBackdrop={false}
      title={title}
      description={description}
      footer={footer}
    >
      {!pending || progress === null ? (
        <form id={formId} onSubmit={submitName} className="flex flex-col gap-3 pt-1">
          <div className="flex flex-col gap-1.5">
            <label htmlFor="alex-pair-name" className="text-[12px] font-medium text-[var(--ink-2)]">{t`设备名称`}</label>
            <TextField
              id="alex-pair-name"
              value={nameInput}
              onChange={(e) => setNameInput(e.target.value)}
              placeholder={t`例如：Mac mini 或 devbox-gpu`}
              autoFocus
              autoComplete="off"
              aria-label={t`设备名称`}
            />
            <div className="text-[11.5px] text-[var(--ink-3)]">
              {known ? "" : name ? (
                <><Trans>显示名称 · 自动生成设备 ID：<code className="rounded bg-[var(--sunken)] px-1 py-0.5 font-mono text-[var(--ink-2)]">{previewId}</code></Trans></>
              ) : (
                t`在 Alex 中显示的设备名称`
              )}
            </div>
            {tried && !name && (
              <div className="text-[12px] text-[var(--danger-fg)]">{t`请先填写设备名称`}</div>
            )}
            {known?.Status === "online" && (
              <div className="text-[12px] text-[var(--danger-fg)]">{t`已经有一台叫「${name}」的设备在线，换个名字`}</div>
            )}
            {known && known.Status !== "online" && (
              <Checkbox
                variant="card"
                checked={replace}
                onChange={(e) => setReplaceId(e.target.checked ? known.ID : "")}
                label={t`替换已有的「${name}」`}
                description={t`会接着用它原来的记录，以前给它的凭据作废`}
                error={tried && !replace && t`已经有这台设备。要替换就勾上，不替换就换个名字`}
              />
            )}
          </div>
          <div className="text-[11.5px] leading-relaxed text-[var(--ink-3)]">{t`OS、架构、主机名以及已安装的 CLI（Codex / Claude / agy）会在设备连接后自动探测，无需手填标签。点击「生成配对命令」后将返回 10 分钟一次性令牌与可用的安装方式。`}</div>
          {pairing.createError && (
            <div className="rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger-fg)]">
              {pairing.createError}
            </div>
          )}
        </form>
      ) : progress === "connected" ? (
        <div className="flex flex-col gap-3 pt-1" role="status">
          <div className="flex items-center gap-2 rounded-lg border border-[var(--success)]/30 bg-[var(--success-soft)] px-3 py-2.5 text-[13px] font-medium text-[var(--success-fg)]">
            <CheckCircle2 className="size-4 shrink-0" strokeWidth={1.75} />
            <span>{t`${pending.name} 已连接上线`}</span>
          </div>
          <div className="text-[12px] text-[var(--ink-2)]">{t`自动探测到的执行器：`}</div>
          {(pairing.matchedNode?.Harnesses ?? []).length > 0 ? (
            <div className="divide-y divide-[var(--hairline)] overflow-hidden rounded-lg border border-[var(--border)]">
              {(pairing.matchedNode?.Harnesses ?? []).map((h) => (
                <div key={h.Harness} className="flex items-center justify-between gap-2 px-3 py-2 text-[12.5px]">
                  <span className="flex items-center gap-2 font-medium">
                    <span className="size-2 rounded-full" style={{ background: harnessDotColor(h.Harness) }} />
                    {harnessDisplayName(h.Harness)}
                  </span>
                  <Badge size="sm" tone="success" dot>{t`就绪 · ${h.Capabilities?.catalog?.models?.length ?? 0} 模型`}</Badge>
                </div>
              ))}
            </div>
          ) : (
            <div className="rounded-lg border border-[var(--border)] bg-[var(--sunken)] px-3 py-2 text-[12px] text-[var(--ink-3)]">{t`暂未检测到 CLI 执行器；在目标设备安装 Codex / Claude / agy 后，点击「刷新目录」即可生效。`}</div>
          )}
        </div>
      ) : progress === "paired" ? (
        <div className="flex flex-col gap-3 pt-1" role="status" data-pair-state="paired">
          <div className="flex items-center gap-2.5 rounded-lg border border-[var(--working)]/30 bg-[var(--working-soft)] px-3 py-2.5 text-[12.5px]">
            <Spinner size={14} />
            <span><Trans>
              <strong>{pending.name}</strong> 已换取独立设备凭证，正在建立 WSS 连接并上报执行器状态…
            </Trans></span>
          </div>
          <div className="text-[11.5px] text-[var(--ink-3)]">
            {pending.installBootstrapAvailable
              ? t`原一次性配对令牌与引导下载令牌已在 Hub 原子失效，无需保留终端命令。`
              : t`原一次性配对令牌已在 Hub 原子失效，无需保留终端命令。`}
          </div>
        </div>
      ) : progress === "expired" ? (
        <div className="flex flex-col gap-2.5 pt-1" data-pair-state="expired">
          <div className="flex items-start gap-2 rounded-lg border border-[var(--attention)]/35 bg-[var(--attention-soft)] px-3 py-2.5 text-[12.5px]">
            <AlertTriangle className="mt-0.5 size-4 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
            <span>{t`配对命令已失效 · ${PAIRING_TTL_SECONDS / 60} 分钟内未使用${pending.installBootstrapAvailable ? t`（只读引导下载令牌已同步作废）` : ""}`}
            </span>
          </div>
          <div className="text-[12px] text-[var(--ink-3)]"><Trans>
            设备名称「<strong className="text-[var(--ink)]">{pending.name}</strong>」已保留，点击下方「重新生成」即可获取一组新的命令。
          </Trans></div>
        </div>
      ) : (
        <div className="flex flex-col gap-3 pt-1" data-pair-state="waiting">
          <NetworkNotice pending={pending} onSelectUrl={(u) => { void pairing.selectHubUrl(u); }} />

          {pending.installBootstrapAvailable ? (
            <>
              <SegmentedControl
                size="sm"
                variant="tray"
                fullWidth
                value={installMode}
                onChange={(v) => setInstallMode(v as InstallMode)}
                options={[
                  { value: "already_installed", label: t`已安装 Alex` },
                  { value: "install_then_pair", label: t`先安装再配对` },
                ]}
              />

              {installMode === "already_installed" ? (
                <>
                  <div className="text-[12.5px] text-[var(--ink-2)]">{t`在那台设备的终端里运行：`}</div>
                  <CodeBlock code={command("alex")} language="bash" wrap labels={CODE_LABELS} />
                  {choices}
                  <div className="flex flex-wrap items-center justify-between gap-2 text-[11.5px]">
                    <span className="text-[var(--ink-3)]">{t`令牌只能用一次，兑换后自动失效`}</span>
                    <button
                      type="button"
                      onClick={() => setInstallMode("install_then_pair")}
                      className="text-[var(--working-fg)] hover:underline"
                    >{t`这台设备还没安装 Alex？去安装`}</button>
                  </div>
                </>
              ) : (
                <>
                  <PlatformPicker
                    targets={pending.availableTargets}
                    selected={platform}
                    onSelect={setPlatform}
                  />

                  {selectedTarget && pending.bootstrapToken ? (
                    <div className="flex flex-col gap-1.5">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="inline-flex items-center gap-1.5 text-[12.5px] font-semibold">
                          <Badge size="sm">1</Badge>
                          <span>{t`安装 Alex（自动校验 SHA-256）`}</span>
                        </span>
                        <span className="font-mono text-[11px] text-[var(--ink-3)] tabular-nums">
                          {platform} · {formatBytes(selectedTarget.size_bytes)} · SHA256 {selectedTarget.sha256.slice(0, 8)}…
                        </span>
                      </div>
                      {packageHint && (
                        <div className="rounded-lg border border-[var(--attention)]/35 bg-[var(--attention-soft)] px-3 py-2 text-[12px]"><Trans>
                          这个安装包{packageHint}。在 Alex 那台电脑上运行 <code className="font-mono">make build-releases</code> 重新生成，再点「刷新令牌」就会换成新的。
                        </Trans></div>
                      )}
                      <CodeBlock
                        code={bootstrapInstallCommand({
                          bootstrapToken: pending.bootstrapToken,
                          hubUrl: pending.hubUrl,
                          folder: pending.folder,
                          name: pending.name,
                          allowUpdate,
                        })}
                        language="bash"
                        wrap
                        labels={CODE_LABELS}
                      />
                      <details
                        data-pair-audit-details
                        className="rounded-lg border border-[var(--hairline)] bg-[var(--surface)] px-3 py-2 text-[12px]"
                      >
                        <summary className="cursor-pointer font-medium text-[var(--ink-2)] select-none">{t`先审查脚本再运行 / 代理与证书说明`}</summary>
                        <div className="mt-2.5 flex flex-col gap-2">
                          <CodeBlock
                            code={bootstrapAuditCommand({
                              bootstrapToken: pending.bootstrapToken,
                              hubUrl: pending.hubUrl,
                              folder: pending.folder,
                              name: pending.name,
                              allowUpdate,
                            })}
                            language="bash"
                            wrap
                            labels={CODE_LABELS}
                          />
                          <ul className="list-disc space-y-1 pl-4 text-[11.5px] text-[var(--ink-2)]">
                            <li>{t`脚本本身不含任何密钥；安装时经 curl -K - 请求头透传只读引导令牌，不入 URL query。`}</li>
                            <li>{t`自动检测 uname -s / uname -m（macOS Rosetta 2 自动优先 arm64），原子替换并执行 alex version 自检。`}</li>
                            <li>{t`代理环境自动沿用 HTTPS_PROXY / NO_PROXY；内网自签证书可通过 CURL_CA_BUNDLE 注入。`}</li>
                          </ul>
                        </div>
                      </details>
                    </div>
                  ) : (
                    <div className="flex flex-col gap-2">
                      <div className="inline-flex items-center gap-1.5 text-[12.5px] font-semibold">
                        <Badge size="sm">1</Badge>
                        <span>{t`安装 Alex（${platform} 备选方式）`}</span>
                      </div>
                      <div className="rounded-lg border border-[var(--attention)]/35 bg-[var(--attention-soft)] px-3 py-2 text-[12px]"><Trans>
                        当前 Hub 尚未构建 <strong>{platform}</strong> 预编译包（已构建：{availableList}），已切换为备选安装方式。
                      </Trans></div>
                      <FallbackInstallPanel platformHint={platform} />
                    </div>
                  )}

                  <div className="flex flex-col gap-1.5">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="inline-flex items-center gap-1.5 text-[12.5px] font-semibold">
                        <Badge size="sm">2</Badge>
                        <span>{t`配对并连接这台设备`}</span>
                      </span>
                      <span className="font-mono text-[11px] text-[var(--ink-3)]">{t`一次性令牌`}</span>
                    </div>
                    <CodeBlock code={command("~/.local/bin/alex")} language="bash" wrap labels={CODE_LABELS} />
                    {choices}
                    <div className="text-[11.5px] text-[var(--ink-3)]"><Trans>
                      使用 <code className="font-mono">~/.local/bin/alex</code> 直接启动，避免新终端尚未刷新 PATH 报错。配对完成后引导令牌与配对码同时失效。
                    </Trans></div>
                  </div>
                </>
              )}
            </>
          ) : (
            <>
              <div className="text-[12.5px] text-[var(--ink-2)]">{t`在那台设备的终端里运行：`}</div>
              <CodeBlock code={command("alex")} language="bash" wrap labels={CODE_LABELS} />
              {choices}
              <div className="text-[11.5px] text-[var(--ink-3)]"><Trans>
                令牌只能用一次 · 若新设备尚未刷新 PATH，可用 <code className="font-mono">~/.local/bin/alex</code> 替代 <code className="font-mono">alex</code>
              </Trans></div>
              <details className="border-t border-[var(--hairline)] pt-2.5 text-[12px]">
                <summary className="cursor-pointer font-medium text-[var(--ink-2)] select-none">{t`这台设备还没安装 Alex？`}</summary>
                <div className="mt-2.5 flex flex-col gap-2">
                  <div className="text-[11.5px] text-[var(--ink-3)]">{t`当前 Hub 未检测到可用的预编译发布包（${pending.degradedReason || "no_matching_releases"}），可按以下任一方式安装：`}</div>
                  <FallbackInstallPanel />
                  <div className="text-[11.5px] text-[var(--ink-3)]"><Trans>
                    提示：在 Hub 宿主机运行 <code className="font-mono">make build-releases</code> 即可自动开启自托管二进制分发。
                  </Trans></div>
                </div>
              </details>
            </>
          )}

          <WaitingRow
            pending={pending}
            creating={pairing.creating}
            onRefresh={() => pairing.start(pending.name, pending.again)}
          />
        </div>
      )}
    </Dialog>
  );
}
