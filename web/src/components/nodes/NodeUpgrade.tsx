import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUpCircle, CheckCircle2, RefreshCw } from "lucide-react";
import { useEffect, useState } from "react";
import type { BootstrapTarget, NodeInfo } from "@/api/client";
import { hubRequest, useOwnerPage } from "@/api/webAccess";
import { Button } from "@/components/affect/button-clean";
import { CodeBlock } from "@/components/affect/code-block-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { formatBytes, PLATFORM_LABELS, targetPlatformKey, type BootstrapPlatformKey } from "./pairing";

type Plan = {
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
};

function build(v: string, id: string) {
  return v ? v + (id && id !== "dev" ? " · " + id.slice(0, 8) : "") : t`版本未知`;
}

const platformName = (key: string) => PLATFORM_LABELS[key as BootstrapPlatformKey] ?? key;

function explain({ state, hint }: Pick<Plan, "state" | "hint">) {
  switch (state) {
    case "current": return t`设备已在线，版本与提交号均和 Alex 一致。`;
    case "newer": return t`设备上的版本更新，请先更新总台。`;
    case "busy": return t`这台设备还有任务、排队或审批，等它空闲后再升级。`;
    case "local": return t`这台设备与总台共用程序，请随总台一起更新。`;
    case "offline": return t`设备未连接。可以先下载程序，重启设备上的 Alex 后再核对版本。`;
    case "installing": return t`正在传送新版程序，请等待设备重新连接。`;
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

async function send(id: string, action: string, from = "", sha256 = "") {
  const response = await hubRequest(`/api/v1/nodes/${encodeURIComponent(id)}/upgrade`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ action, from, sha256 }),
    signal: AbortSignal.timeout(action === "install" ? 130_000 : 60_000),
  });
  if (!response.ok) {
    const reason = await response.json().catch(() => ({}));
    if (reason.state === "busy") throw new Error(explain({ state: "busy" }));
    if (reason.state === "uncertain") throw new Error(t`未收到设备的最终确认。请重新读取版本，确认后再试。`);
    if (response.status === 403) throw new Error(t`请在本人网页操作。`);
    throw new Error(t`未能完成升级。请重新核对版本和设备状态，或使用下方的手动更新方式。`);
  }
  return response;
}

function UpgradeDialog({ node, close }: { node: NodeInfo; close: () => void }) {
  const qc = useQueryClient();
  const [selected, setSelected] = useState("");
  const [waiting, setWaiting] = useState(false);
  const [timedOut, setTimedOut] = useState(false);
  const plan = useQuery({
    queryKey: ["node-upgrade", node.ID],
    queryFn: async () => (await send(node.ID, "plan")).json() as Promise<Plan>,
    retry: false,
    gcTime: 0,
    refetchInterval: waiting ? 2000 : false,
  });
  const data = plan.data;
  const install = useMutation({
    mutationFn: async ({ item, from }: { item: BootstrapTarget; from: string }) => {
      const result = await send(node.ID, "install", from, item.sha256);
      if ((await result.json()).state !== "restart") throw new Error(t`设备没有确认收到更新，请重新读取版本。`);
    },
    onSuccess: () => {
      setWaiting(true);
      setTimedOut(false);
      void plan.refetch();
    },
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
  useEffect(() => {
    if (!waiting) return;
    const id = window.setTimeout(() => { setWaiting(false); setTimedOut(true); }, 60_000);
    return () => window.clearTimeout(id);
  }, [waiting]);
  useEffect(() => {
    if (data?.state === "current") {
      setWaiting(false);
      setTimedOut(false);
      void qc.invalidateQueries({ queryKey: ["node", node.ID] });
      void qc.invalidateQueries({ queryKey: ["nodes"] });
    }
  }, [data?.state, node.ID, qc]);
  useEffect(() => { void plan.refetch(); }, [node.Status, node.Version, node.Commit]); // refresh on registration
  const ready = data?.state === "ready" && !waiting;
  const item = data?.packages.find((p) => p.sha256 === selected) ?? (data?.platform ? data.packages[0] : undefined);
  const showManual = data && !["current", "newer", "local", "installing", "busy"].includes(data.state) && !waiting;
  const error = plan.error || install.error || download.error;
  const busy = install.isPending || download.isPending;
  return (
    <Dialog
      open onOpenChange={(open) => { if (!open && !busy) close(); }}
      title={t`升级设备上的 Alex`} description={node.Name} width={510}
      footer={<div className="flex flex-wrap items-center justify-end gap-2">
        <Button disabled={busy} variant="ghost" size="sm" onClick={close}>{t`关闭`}</Button>
        {data?.state !== "current" && <Button variant="secondary" size="sm" icon={<RefreshCw />} disabled={busy} loading={plan.isFetching} onClick={() => {
          install.reset(); download.reset(); setTimedOut(false); void plan.refetch();
        }}>{t`重新核对`}</Button>}
        {ready && item && <Button size="sm" loading={install.isPending} disabled={busy || plan.isFetching || !!plan.error}
          onClick={() => install.mutate({item, from: data.commit})}>{t`确认升级并重启`}</Button>}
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
            {waiting ? t`新版已送达，等待设备重新连接并报告版本…` : explain(data)}
          </div>
          {timedOut && <div role="alert">{t`一分钟内没有收到新版的连接，请检查设备上的 Alex 服务。`}</div>}
          {showManual && <>
            {data.remote === "old" && <p data-remote="old">{t`这台设备上的 Alex 太旧，不认远程升级，所以这里没有「确认升级并重启」。手动换一次新版，并在 node up 的启动参数里加 --allow-update，以后就能在这里一键升级。`}</p>}
            {data.remote === "off" && <p data-remote="off">{t`这台设备没有开远程升级，所以这里没有「确认升级并重启」。在它的 node up 启动参数里加 --allow-update 并重启，以后就能在这里一键升级。`}</p>}
            {!data.packages.length ? <>
              {data.hint && <p data-no-package={data.hint}>{t`总台还没有 ${platformName(data.hint)} 的安装包。`}</p>}
              <p>{t`可在与总台相同的提交上运行 make build-releases，将匹配的程序放入总台的 releases 目录，再重新核对。`}</p>
            </> : (
              <details open={!ready || !!error || timedOut}>
                <summary className="cursor-pointer font-medium text-[var(--ink)]">{t`手动更新`}</summary>
                <div className="mt-2 flex flex-col gap-2">
                  {data.packages.map((pkg) => <Button key={pkg.sha256} variant="secondary" size="sm" disabled={busy}
                    onClick={() => {setSelected(pkg.sha256);download.mutate({item:pkg,from:data.commit});}}>
                    {t`下载 ${PLATFORM_LABELS[targetPlatformKey(pkg)]} · ${formatBytes(pkg.size_bytes)}`}
                  </Button>)}
                  {item && /^[0-9a-f]{64}$/.test(item.sha256) && <>
                    <p>{t`在那台设备上停止原来的 Alex 节点，在下载目录运行下面的命令。它会校验安装包，只替换 ~/.local/bin/alex。自定义安装目录请先核对路径。`}</p>
                    <CodeBlock code={command(item)} language="sh" filename={t`校验并安装`} wrap maxHeight={160} labels={{copy:t`复制命令`,copied:t`已复制`}} />
                    <p>{t`用原服务或原启动方式重启节点，不用重新配对。若启动失败，停止节点后用同目录的 alex.previous 恢复旧程序。`}</p>
                  </>}
                  {data.remote !== "old" && data.remote !== "off" && <p className="text-[12px] text-[var(--ink-3)]">{t`下次需要远程升级时，在独立节点的 node up 启动参数中加 --allow-update，使用已保存的配对和 WSS 连接。`}</p>}
                </div>
              </details>
            )}
          </>}
        </>}
        {error && data?.state !== "current" && <p role="alert" className="text-[var(--danger-fg)]">{error.message}</p>}
      </div>
    </Dialog>
  );
}

export function NodeUpgrade({ node, current }: { node: NodeInfo; current: boolean }) {
  const [open, setOpen] = useState(false);
  const owner = useOwnerPage();
  if (!owner || (!open && current)) return null;
  return <div className="mt-0.5" onClick={(e) => e.stopPropagation()}>
    <button type="button" className="inline-flex min-h-7 items-center gap-1 text-[12px] font-medium text-[var(--accent)] hover:underline"
      aria-label={t`升级 ${node.Name} 上的 Alex`} onClick={() => setOpen(true)}>
      <ArrowUpCircle size={14} />{t`升级方式`}
    </button>
    {open && <UpgradeDialog node={node} close={() => setOpen(false)} />}
  </div>;
}
