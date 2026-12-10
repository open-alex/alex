import { ChevronRight, KeyRound, Monitor, Orbit, Server, Shield, Terminal } from "lucide-react";
import type { NodeDTO, SystemInfoDTO } from "../../api/client";
import { Button } from "../beautifui/Button";
import {
  classifyEndpointRoute,
  formatGiB,
  formatHostLine,
  formatVersionTag,
  meterFillRatio,
} from "../../lib/devices";
import { homeTilde } from "../../lib/dirBrowse";
import { formatRelativeTime } from "../../lib/topology";

interface HubTabViewProps {
  systemInfo: SystemInfoDTO | null;
  localNode: NodeDTO | null;
  onOpenNode: (nodeId: string) => void;
  onOpenPair: () => void;
}

export function HubTabView({
  systemInfo,
  localNode,
  onOpenNode,
  onOpenPair,
}: HubTabViewProps) {
  const versionTag = formatVersionTag(systemInfo?.version, systemInfo?.commit);
  const hostLine = systemInfo
    ? formatHostLine({
        os: systemInfo.os,
        osVersion: systemInfo.os_version,
        arch: systemInfo.arch,
        cpuCores: systemInfo.cpu_cores,
        memTotalBytes: systemInfo.mem_total_bytes,
      })
    : "";

  const endpoints: { url: string; route: string }[] = [];
  const seen = new Set<string>();
  const addEp = (raw?: string) => {
    const s = (raw || "").trim();
    if (!s) return;
    const url = /^https?:\/\//i.test(s)
      ? s
      : s.startsWith(":")
        ? `http://127.0.0.1${s}`
        : `http://${s}`;
    if (seen.has(url)) return;
    seen.add(url);
    endpoints.push({ url, route: classifyEndpointRoute(url) });
  };
  addEp(systemInfo?.public_url);
  addEp(systemInfo?.listen_addr);
  if (endpoints.length === 0 && typeof window !== "undefined") {
    addEp(window.location.origin);
  }

  const cpuRatio = systemInfo?.cpu_usage ?? localNode?.cpu_usage ?? null;
  const cpuMeter = cpuRatio != null ? meterFillRatio(cpuRatio) : null;

  const memTotal = systemInfo?.mem_total_bytes ?? localNode?.mem_total_bytes ?? 0;
  const memFree = systemInfo?.mem_free_bytes ?? localNode?.mem_free_bytes ?? null;
  const memUsed = memTotal > 0 && memFree != null ? Math.max(0, memTotal - memFree) : null;
  const memMeter = memTotal > 0 && memUsed != null ? meterFillRatio(memUsed / memTotal) : null;

  const diskTotal = systemInfo?.disk_total_bytes ?? localNode?.disk_total_bytes ?? 0;
  const diskFree = systemInfo?.disk_free_bytes ?? localNode?.disk_free_bytes ?? null;
  const diskUsed = diskTotal > 0 && diskFree != null ? Math.max(0, diskTotal - diskFree) : null;
  const diskMeter = diskTotal > 0 && diskUsed != null ? meterFillRatio(diskUsed / diskTotal) : null;

  return (
    <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-[minmax(0,1.25fr)_minmax(0,1fr)]">
      <div className="flex min-w-0 flex-col gap-4">
        <section className="ade-lift overflow-hidden">
          <header className="flex items-start gap-3 px-5 pt-4 pb-3">
            <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-inset text-ink-2">
              <Orbit className="size-4" strokeWidth={1.65} />
            </span>
            <div className="min-w-0 flex-1">
              <h2 className="text-[15px] font-semibold tracking-tight text-ink">中心 Hub</h2>
              <p className="mt-0.5 text-[12px] text-ink-2">
                单实例控制平面，负责会话状态、空间隔离、拓扑调度与跨主机产物中转。
              </p>
            </div>
            <span className="inline-flex shrink-0 items-center gap-1 rounded-[5px] bg-[var(--green-tint)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--green)]">
              <span className="size-1.5 rounded-full bg-current" />
              运行中
            </span>
          </header>

          <dl className="grid grid-cols-1 gap-x-5 gap-y-2.5 px-5 pt-1 pb-4.5 text-[13px] sm:grid-cols-[7.5rem_minmax(0,1fr)]">
            <dt className="text-ink-2">版本</dt>
            <dd className="min-w-0 font-mono text-[12.5px] text-ink">{versionTag}</dd>
            <dt className="text-ink-2">访问地址</dt>
            <dd className="flex min-w-0 flex-col gap-1.5">
              {endpoints.map((ep) => (
                <div key={ep.url} className="flex flex-wrap items-center gap-1.5">
                  <span className="break-all font-mono text-[12px] text-ink">{ep.url}</span>
                  {ep.route && (
                    <span className="rounded-[5px] bg-inset px-1.5 py-0.5 text-[11px] font-medium text-ink-2">
                      {ep.route}
                    </span>
                  )}
                </div>
              ))}
            </dd>
            <dt className="text-ink-2">Hub ID</dt>
            <dd className="min-w-0 font-mono text-[12.5px] text-ink">
              {systemInfo?.hub_id || "default"}
            </dd>
            {systemInfo?.data_dir && (
              <>
                <dt className="text-ink-2">数据目录</dt>
                <dd
                  title={systemInfo.data_dir}
                  className="min-w-0 break-all font-mono text-[12px] text-ink-2"
                >
                  {homeTilde(systemInfo.data_dir)}
                </dd>
              </>
            )}
            {systemInfo?.started_at && (
              <>
                <dt className="text-ink-2">启动于</dt>
                <dd className="min-w-0 text-ink-2 tabular-nums">
                  {formatRelativeTime(systemInfo.started_at)}
                </dd>
              </>
            )}
          </dl>
        </section>

        <section className="ade-lift overflow-hidden">
          <header className="flex items-start gap-3 px-5 pt-4 pb-3">
            <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-inset text-ink-2">
              <Monitor className="size-4" strokeWidth={1.65} />
            </span>
            <div className="min-w-0 flex-1">
              <h2 className="text-[15px] font-semibold tracking-tight text-ink">Hub 宿主机</h2>
              <p className="mt-0.5 text-[12px] text-ink-2 tabular-nums">
                {[systemInfo?.hostname?.replace(/\.local$/i, ""), hostLine].filter(Boolean).join(" · ") ||
                  "当前宿主机"}
              </p>
            </div>
          </header>

          <div className="grid grid-cols-2 gap-x-5 gap-y-4 px-5 pt-1 pb-4 sm:grid-cols-3">
            <div className="flex min-w-0 flex-col gap-1">
              <span className="text-[12px] text-ink-2">CPU</span>
              <span className="text-[19px] leading-tight font-semibold text-ink tabular-nums">
                {cpuMeter ? `${cpuMeter.pct}%` : "—"}
              </span>
              <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
                <div
                  className={`h-full rounded-full transition-[width] duration-300 ${cpuMeter?.toneClass ?? "bg-accent"}`}
                  style={{ width: `${cpuMeter?.pct ?? 0}%` }}
                />
              </div>
              <span className="text-[11.5px] text-ink-3 tabular-nums">
                {systemInfo?.cpu_cores ? `${systemInfo.cpu_cores} 核` : "实时负载"}
              </span>
            </div>

            <div className="flex min-w-0 flex-col gap-1">
              <span className="text-[12px] text-ink-2">内存</span>
              <span className="text-[19px] leading-tight font-semibold text-ink tabular-nums">
                {memMeter ? `${memMeter.pct}%` : "—"}
              </span>
              <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
                <div
                  className={`h-full rounded-full transition-[width] duration-300 ${memMeter?.toneClass ?? "bg-accent"}`}
                  style={{ width: `${memMeter?.pct ?? 0}%` }}
                />
              </div>
              <span className="truncate text-[11.5px] text-ink-3 tabular-nums">
                {memUsed != null && memTotal > 0
                  ? `${formatGiB(memUsed)} / ${formatGiB(memTotal, 0)}`
                  : memTotal > 0
                    ? `共 ${formatGiB(memTotal, 0)}`
                    : "—"}
              </span>
            </div>

            <div className="flex min-w-0 flex-col gap-1">
              <span className="text-[12px] text-ink-2">磁盘</span>
              <span className="text-[19px] leading-tight font-semibold text-ink tabular-nums">
                {diskFree ? formatGiB(diskFree) : "—"}
              </span>
              <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
                <div
                  className={`h-full rounded-full transition-[width] duration-300 ${diskMeter?.toneClass ?? "bg-accent"}`}
                  style={{ width: `${diskMeter?.pct ?? 0}%` }}
                />
              </div>
              <span className="truncate text-[11.5px] text-ink-3 tabular-nums">
                {diskTotal > 0 ? `共 ${formatGiB(diskTotal, 0)} 可用` : "—"}
              </span>
            </div>
          </div>

          {localNode && (
            <button
              type="button"
              onClick={() => onOpenNode(localNode.id)}
              className="flex w-full items-center gap-3 border-t border-line px-5 py-3 text-left transition-colors hover:bg-hover"
            >
              <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-inset text-ink-2">
                <Terminal className="size-4" />
              </span>
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="flex items-center gap-1.5 text-[13.5px] font-medium text-ink">
                  <span className="truncate">{localNode.name || localNode.id}</span>
                  <span className="rounded-[5px] bg-inset px-1.5 py-0.5 text-[11px] text-ink-2">本机</span>
                </span>
                <span className="truncate text-[12px] text-ink-3 tabular-nums">
                  槽位 {localNode.active_slots}/{localNode.capacity_slots} ·{" "}
                  {localNode.harness_instances?.length ?? 0} 个执行器 ·{" "}
                  {localNode.cached_repo_keys?.length ?? 0} 份裸镜像
                </span>
              </span>
              <ChevronRight className="size-4 shrink-0 text-ink-3" />
            </button>
          )}
        </section>
      </div>

      <div className="flex min-w-0 flex-col gap-4">
        <section className="ade-lift overflow-hidden">
          <header className="flex items-start gap-3 px-5 pt-4 pb-3">
            <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-inset text-ink-2">
              <Server className="size-4" strokeWidth={1.65} />
            </span>
            <div className="min-w-0 flex-1">
              <h2 className="text-[15px] font-semibold tracking-tight text-ink">远端节点接入</h2>
              <p className="mt-0.5 text-[12px] text-ink-2">
                节点通过出站 WSS 主动连接 Hub，无需在执行机暴露监听端口。
              </p>
            </div>
          </header>
          <div className="flex items-center justify-between gap-3 border-t border-line px-5 py-3">
            <div className="min-w-0">
              <div className="text-[13px] font-medium text-ink">接受远端节点</div>
              <div className="text-[12px] text-ink-3">
                经 <code className="font-mono">/ws/node</code> 建立双向 Protobuf 长连接
              </div>
            </div>
            <span className="inline-flex shrink-0 items-center gap-1 rounded-[5px] bg-[var(--green-tint)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--green)]">
              <span className="size-1.5 rounded-full bg-current" />
              开启
            </span>
          </div>
          <div className="flex items-center justify-between gap-3 border-t border-line px-5 py-3">
            <div className="min-w-0">
              <div className="text-[13px] font-medium text-ink">一次性配对口令</div>
              <div className="text-[12px] text-ink-3">
                10 分钟内有效，换取按节点独立可吊销凭据
              </div>
            </div>
            <Button type="button" variant="secondary" size="xs" onClick={onOpenPair}>
              生成命令
            </Button>
          </div>
        </section>

        <section className="ade-lift overflow-hidden">
          <header className="flex items-start gap-3 px-5 pt-4 pb-3">
            <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-inset text-ink-2">
              <Shield className="size-4" strokeWidth={1.65} />
            </span>
            <div className="min-w-0 flex-1">
              <h2 className="text-[15px] font-semibold tracking-tight text-ink">调度与安全边界</h2>
              <p className="mt-0.5 text-[12px] text-ink-2">
                跨节点协作与执行隔离均由内核确定性强制执行。
              </p>
            </div>
          </header>
          <div className="border-t border-line px-5 py-3">
            <div className="text-[13px] font-medium text-ink">跨主机产物中转</div>
            <div className="text-[12px] text-ink-3">
              单文件上限 16 MiB · SHA-256 校验 · 同空间直通留审计
            </div>
          </div>
          <div className="border-t border-line px-5 py-3">
            <div className="text-[13px] font-medium text-ink">普通目录写互斥</div>
            <div className="text-[12px] text-ink-3">
              多只读并发；同路径读写任务串行排队，解绑永不删宿主机文件
            </div>
          </div>
          <div className="border-t border-line px-5 py-3">
            <div className="text-[13px] font-medium text-ink">OS 沙箱隔离</div>
            <div className="text-[12px] text-ink-3">
              macOS Seatbelt / Linux bwrap 屏蔽宿主机密钥目录与 Hub 数据根
            </div>
          </div>
        </section>

        <section className="ade-lift overflow-hidden">
          <header className="flex items-start gap-3 px-5 pt-4 pb-3">
            <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-inset text-ink-2">
              <KeyRound className="size-4" strokeWidth={1.65} />
            </span>
            <div className="min-w-0 flex-1">
              <h2 className="text-[15px] font-semibold tracking-tight text-ink">系统诊断快照</h2>
              <p className="mt-0.5 text-[12px] text-ink-2">
                按需展开原始控制平面元数据用于排障。
              </p>
            </div>
          </header>
          {systemInfo && (
            <div className="border-t border-line px-5 py-3">
              <details className="group text-[12px] text-ink-3">
                <summary className="inline-flex cursor-pointer list-none items-center gap-1 hover:text-ink-2">
                  <ChevronRight className="size-3.5 transition-transform group-open:rotate-90" />
                  <span>展开原始 SystemInfo JSON</span>
                </summary>
                <pre className="mt-2.5 max-h-52 overflow-auto rounded-[10px] bg-inset p-3 font-mono text-[11px] leading-relaxed text-ink-2">
                  {JSON.stringify(systemInfo, null, 2)}
                </pre>
              </details>
            </div>
          )}
        </section>
      </div>
    </div>
  );
}
