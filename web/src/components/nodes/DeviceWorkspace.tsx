import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { Link } from "wouter";
import { ArrowUpRight, ChevronRight, ChevronDown, Pencil, RefreshCw, Ellipsis, CircleAlert } from "lucide-react";
import { api, type FeishuRuntimeStatus, type HubStatus, type NodeInfo } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Badge } from "@/components/affect/badge-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { formatRelativeTime, healthBadgeMeta, healthNote } from "@/components/models/modelUtils";
import { stateLine, useWorkStatus } from "@/lib/workStatus";
import { buildLabel, cannotConnect, NodeVersion, startTime } from "./NodeVersion";
import { NodeBatchUpgrade } from "./NodeBatchUpgrade";
import { upgrading } from "./NodeUpgrade";
import { LabelsDialog, labelText } from "./LabelsDialog";
import { Reading } from "@/components/Unread";
import "./device-workspace.css";

type Props = {
  nodes: NodeInfo[];
  status?: HubStatus;
  onRemove: (node: NodeInfo) => void;
  onRefresh: (node: NodeInfo) => void;
  refreshingId: string | null;
  refreshError?: { id: string; message: string };
  filters: ReactNode;
  blank: ReactNode;
};
const busy = (n: NodeInfo) => n.Status === "online" && (n.ActiveSlots ?? 0) > 0;
const runnerName = (id: string) => HARNESS_DISPLAY[id]?.label ?? id;
const endpoint = (n: NodeInfo) => "/nodes/" + encodeURIComponent(n.ID);
function state(n: NodeInfo) {
  if (upgrading(n)) return n.Upgrade?.restart ? t`正在重启` : t`正在升级`;
  if (cannotConnect(n)) return t`连不上`;
  if (n.Status !== "online") return t`离线`;
  if (busy(n)) return t`运行中`;
  return n.ActiveSlots === 0 ? t`空闲` : t`在线`;
}
function DeviceState({ node: n }: { node: NodeInfo }) {
  return (
    <Badge
      className="dw-status"
      dot
      tone={cannotConnect(n) ? "warning" : busy(n) || upgrading(n) ? "info" : n.Status === "online" ? "success" : "neutral"}
    >
      {state(n)}
    </Badge>
  );
}

export function AccessLine({ status, feishu }: { status?: HubStatus; feishu?: FeishuRuntimeStatus }) {
  const [show, expand] = useState(false);
  const detailsId = useId();
  const since = status?.version_since;
  const started = status?.started_at;
  const slots = status?.slot_status;
  const version = status?.version;
  const listener = feishu?.running && !feishu.needs_owner;
  const channel = feishu?.needs_owner
    ? t`待绑定`
    : listener
      ? t`监听中`
      : feishu?.last_error
        ? t`连接异常`
        : feishu?.configured
          ? t`已停止`
          : feishu?.configured === false
            ? t`未接入`
            : "—";
  return (
    <section className="dw-access">
      <div className="dw-routing">
        <Button
          size="sm"
          variant="ghost"
          className="dw-access-toggle"
          aria-expanded={show}
          aria-controls={detailsId}
          onClick={() => expand((v) => !v)}
          iconRight={<ChevronDown size={14} />}
        >
          {t`接入方式`}
        </Button>
        <span className="dw-methods">
          {t`网页`}
          <span>·</span>
          {t`命令行`}
        </span>
        <Link className="dw-channel" href="/channels">
          {t`飞书`}
          <Badge className="dw-status" dot tone={listener ? "success" : feishu?.last_error || feishu?.needs_owner ? "warning" : "neutral"}>
            {channel}
          </Badge>
        </Link>

        <Link className="dw-core" href="/health">
          Alex Hub {version && <span>{version.version}</span>}
          <ArrowUpRight size={13} />
        </Link>
        <span className="dw-slots">
          {t`并发`}
          <b>{slots ? `${slots.active} / ${slots.slot_cap}` : "—"}</b>
        </span>
      </div>
      <div className="dw-access-detail" id={detailsId} hidden={!show}>
        <div>
          <span>{t`入口`}</span>
          <b>
            {t`网页`} · {t`命令行`} · {t`飞书`}
          </b>
        </div>
        <div>
          <span>{t`调度`}</span>
          <b data-alex-version>Alex Hub {version && buildLabel(version.version, version.commit)}</b>
        </div>
        <div>
          <span>{t`启动时间`}</span>
          <b data-alex-started>
            {started
              ? since
                ? t`这一版 ${startTime(since)} 换上，这次 ${startTime(started)} 启动。`
                : t`这次 ${startTime(started)} 启动。`
              : "—"}
          </b>
        </div>
        <div>
          <span>{t`执行设备`}</span>
          <b>{status ? t`${status.nodes_online} / ${status.nodes_total} 在线` : "—"}</b>
        </div>
      </div>
    </section>
  );
}

function Line({
  node: n,
  pressed,
  choose,
  onKeyDown,
}: {
  node: NodeInfo;
  pressed: boolean;
  choose: () => void;
  onKeyDown: (e: KeyboardEvent<HTMLButtonElement>) => void;
}) {
  const online = n.Status === "online";
  const current = online ? n.ActiveSlots : undefined,
    limit = online ? n.SlotCap : undefined;
  const fills = current != null && limit != null && limit > 0 ? Math.min(1, Math.max(0, current / limit)) : undefined;
  const engines = (n.Harnesses ?? []).map((h) => runnerName(h.Harness)).join(" · ") || t`没有执行器`;
  const warning =
    n.Upgrade?.state === "failed" ||
    n.Upgrade?.state === "timeout" ||
    (online &&
      (n.Service === "none" || n.Harnesses?.some((h) => ["warning", "danger"].includes(healthBadgeMeta(h.Health, true, h.Status).tone))));
  return (
    <Button
      variant="ghost"
      data-node-row={n.Name}
      data-device={n.ID}
      aria-pressed={pressed}
      className="dw-row"
      onKeyDown={onKeyDown}
      onClick={choose}
      title={n.Name + " · " + engines}
    >
      <span className="dw-row-name">
        <strong>{n.Name}</strong>
        <span>{engines}</span>
      </span>
      <span className="dw-online">
        <DeviceState node={n} />
        {warning && <CircleAlert size={13} aria-label={t`需要关注`} />}
      </span>
      <span className="dw-level">
        <span>
          {current != null && <span className="dw-inline-label">{t`并发`} </span>}
          {current == null ? "—" : `${current} / ${limit ?? "—"}`}
        </span>
        {fills != null && (
          <span className="dw-track" aria-hidden="true">
            <span style={{ width: `${fills * 100}%` }} />
          </span>
        )}
      </span>
      <span className="dw-pulse" title={n.LastSeenAt ? startTime(n.LastSeenAt) : undefined}>
        {formatRelativeTime(n.LastSeenAt)}
      </span>
      <ChevronRight className="dw-open" size={14} aria-hidden="true" />
    </Button>
  );
}

function DeviceJobs({ nodeId }: { nodeId: string }) {
  const threads = useQuery({ queryKey: ["threads"], queryFn: api.threads });
  const work = useWorkStatus();
  if (!threads.data || !work.data) return <Reading of={!threads.data ? threads : work} />;
  // A target is only a preference. Only a running session identifies the actual device.
  const running = new Set(
    threads.data.filter((th) => th.latest_session?.node_id === nodeId && th.latest_session.status === "running").map((th) => th.ID),
  );
  // One chat can also appear as a mission with its own phase.
  const jobs = new Map((work.data.doing ?? []).flatMap(item =>
    item.thread_id && running.has(item.thread_id) ? [[item.thread_id, item] as const] : []));
  if (!jobs.size) return <p>{t`有任务占用，尚未匹配到对话`}</p>;
  return Array.from(jobs, ([id, job]) => (
    <Link className="dw-job" key={id} href={"/c/" + encodeURIComponent(id)}>
      <span>
        <b>{job.title}</b>
        <small>{stateLine(job)}</small>
      </span>
      <ChevronRight size={15} />
    </Link>
  ));
}

type DetailsProps = Pick<Props, "onRefresh" | "onRemove" | "refreshingId" | "refreshError" | "status"> & { node: NodeInfo; compact: boolean; onLabels: () => void };
function DeviceDetails({ node: n, compact, status, onLabels, onRemove, onRefresh, refreshingId, refreshError }: DetailsProps) {
  const online = n.Status === "online";
  const [more, show] = useState(false);
  const moreId = useId();
  const labels = Object.entries(n.Labels ?? {});
  const heartbeat = (
    <div className="dw-overline">
      <DeviceState node={n} />
      <span>{online ? t`上次心跳` : t`最后在线`} {formatRelativeTime(n.LastSeenAt)}</span>
    </div>
  );
  return (
    <article className="dw-inspect" data-inspecting={n.ID}>
      <header className="dw-inspect-head">
        {compact ? heartbeat : <h2>{n.Name}</h2>}
        <Link href={endpoint(n)}>
          {t`设备详情`}
          <ArrowUpRight size={14} />
        </Link>
      </header>
      {!compact && heartbeat}
      {busy(n) && (
        <section className="dw-jobs">
          <h3>{t`正在做`}</h3>
          <DeviceJobs nodeId={n.ID} />
        </section>
      )}
      <section className="dw-runners">
        <h3>{online ? t`执行器` : t`上次上报的执行器`}</h3>
        {n.Harnesses?.length ? (
          n.Harnesses.map((h) => {
            const meta = healthBadgeMeta(h.Health, online, h.Status);
            const count = h.Capabilities?.catalog?.models?.length;
            return (
              <div key={h.Harness} className="dw-runner">
                <span>{runnerName(h.Harness)}</span>
                <small>{count !== undefined ? t`${count} 个模型` : ""}</small>
                <span className="dw-health" data-tone={meta.tone}>
                  {meta.label}
                </span>
                {online && meta.tone !== "success" && healthNote(h) && <p>{healthNote(h)}</p>}
              </div>
            );
          })
        ) : (
          <p>{t`没有执行器`}</p>
        )}
      </section>
      <section className="dw-maintain">
        <div className="dw-section-title">
          <h3>{t`运行与维护`}</h3>
          <IconButton
            variant="ghost"
            label={t`更多操作`}
            icon={<Ellipsis size={16} />}
            onClick={() => show((v) => !v)}
            aria-expanded={more}
            aria-controls={moreId}
          />
        </div>
        <div className="dw-tags">
          {labels.map(([key, value]) => (
            <span key={key} title={key + "=" + value}>{labelText(key, value)}</span>
          ))}
          <Button variant="ghost" size="sm" className="dw-tags-edit" icon={<Pencil size={12} />} onClick={onLabels}>{t`编辑标签`}</Button>
        </div>
        <NodeVersion node={n} alex={status?.version} className="dw-version" />
        <div className="dw-action-row">
          <Button
            size="sm"
            variant="secondary"
            icon={<RefreshCw size={14} />}
            disabled={!online || !!refreshingId}
            loading={refreshingId === n.ID}
            onClick={() => onRefresh(n)}
          >{t`刷新模型目录`}</Button>
        </div>
        {refreshError?.id === n.ID && <p role="alert">{t`刷新模型目录失败：${refreshError.message}`}</p>}
        <div className="dw-more" id={moreId} hidden={!more}>
          <Button variant="ghost" size="sm" onClick={() => onRemove(n)}>{t`删除设备`}</Button>
        </div>
      </section>
    </article>
  );
}

export function DeviceWorkspace({ nodes, filters, blank, ...rest }: Props) {
  const container = useRef<HTMLDivElement>(null);
  const [compact, setCompact] = useState(true);
  const [picked, pick] = useState("");
  const [sheet, setSheet] = useState("");
  const [labeling, setLabeling] = useState(false);
  useLayoutEffect(() => {
    const box = container.current;
    if (!box) return;
    const measure = () => {
      if (box.clientWidth) setCompact(box.clientWidth < 786);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(box);
    return () => observer.disconnect();
  }, []);
  const selected = nodes.find((n) => n.ID === picked) ?? nodes.find(busy) ?? nodes[0];
  useEffect(() => {
    if (selected && picked !== selected.ID) pick(selected.ID);
  }, [picked, selected?.ID]);
  useEffect(() => {
    if (!compact || !nodes.some((n) => n.ID === sheet)) setSheet("");
  }, [compact, sheet, nodes]);
  const select = (id: string) => {
    pick(id);
    if (compact) setSheet(id);
  };
  const move = (event: KeyboardEvent<HTMLButtonElement>, index: number) => {
    const keys: Record<string, number> = { ArrowUp: index - 1, ArrowDown: index + 1, Home: 0, End: nodes.length - 1 };
    const next = keys[event.key];
    if (!nodes[next] || event.altKey || event.metaKey || event.ctrlKey) return;
    event.preventDefault();
    container.current?.querySelectorAll<HTMLButtonElement>("[data-device]")[next]?.focus();
    if (!compact) pick(nodes[next].ID);
  };
  const panel = selected && (!compact || !sheet || sheet === selected.ID) && (
    <DeviceDetails key={selected.ID} node={selected} compact={compact} onLabels={() => setLabeling(true)} {...rest} />
  );
  return (
    <div ref={container} className="dw-main" data-compact={compact}>
      <section className="dw-list" aria-label={t`设备清单`}>
        <div className="dw-filters">
          {filters}
          {rest.status?.version && <NodeBatchUpgrade nodes={nodes} alex={rest.status.version} />}
        </div>
        {blank ?? (
          <>
            <div className="dw-columns">
              <span>{t`设备`}</span>
              <span>{t`状态`}</span>
              <span>{t`并发`}</span>
              <span>{t`心跳`}</span>
            </div>
            {nodes.map((n, i) => (
              <Line
                key={n.ID}
                node={n}
                pressed={selected?.ID === n.ID && (!compact || !!sheet)}
                choose={() => select(n.ID)}
                onKeyDown={(e) => move(e, i)}
              />
            ))}
          </>
        )}
      </section>
      {compact ? (
        <Dialog
          className="dw-sheet"
          title={selected?.Name ?? t`设备`}
          closeLabel={t`关闭`}
          open={!!sheet && sheet === selected?.ID}
          onOpenChange={(v) => {
            if (!v) setSheet("");
          }}
        >
          {panel}
        </Dialog>
      ) : (
        panel
      )}
      {selected && <LabelsDialog key={"labels " + selected.ID} node={selected} open={labeling} onOpenChange={setLabeling} />}
    </div>
  );
}
