import { t } from "@lingui/core/macro";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import { useEffect, useState } from "react";
import { Link } from "wouter";
import { api, type DeviceSessionPage, type NodeInfo } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Select } from "@/components/affect/select-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { Issue } from "@/components/MissionActions";
import { outsideAt } from "@/components/shell/useOutside";
import { formatRelativeTime } from "@/components/models/modelUtils";

const step = 20;
const counted = (page: DeviceSessionPage) => page.sources.reduce((n, s) => n + s.count, 0);
export const named = (source: string) => HARNESS_DISPLAY[source]?.label ?? source;

/** 设备页上：本人直接在这台设备的编程工具里聊的会话。说过的话扫描后逐条导入，点开看。 */
export function DeviceSessions({ node }: { node: NodeInfo }) {
  const qc = useQueryClient();
  const online = node.Status === "online";
  const [source, setSource] = useState("");
  const [limit, setLimit] = useState(step);
  const [reviewing, setReviewing] = useState(false);
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects });
  const list = useQuery({
    queryKey: ["deviceSessions", node.ID, reviewing ? "suggested" : source, limit],
    queryFn: () => (reviewing ? api.deviceSessions(node.ID, "", 1000, true) : api.deviceSessions(node.ID, source, limit, false)),
    placeholderData: keepPreviousData,
    // 正文在后面一条条导入，看着它走完。
    refetchInterval: ({ state: { data } }) => (online && data && data.imported < counted(data) ? 3000 : false),
  });
  const scan = useMutation({
    mutationFn: () => api.scanDeviceSessions(node.ID),
    onSuccess: () => {
      setSource("");
      setLimit(step);
      void qc.invalidateQueries({ queryKey: ["outside"] });
      return qc.invalidateQueries({ queryKey: ["deviceSessions", node.ID] });
    },
  });
  const file = useMutation({
    mutationFn: (sessions: { source: string; id: string; project_id: string }[]) => api.fileDeviceSessions(node.ID, sessions),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["projectSessions"] });
      void qc.invalidateQueries({ queryKey: ["outside"] });
      return qc.invalidateQueries({ queryKey: ["deviceSessions", node.ID] });
    },
  });
  const known = projects.data ?? [];
  const options = [{ value: "", label: t`没归项目` }, ...known.map((p) => ({ value: p.id, label: p.name }))];
  const page = list.data;
  // 都定下来了，就回到全部的那份。
  const settled = reviewing && !list.isPlaceholderData && page?.suggested === 0;
  useEffect(() => {
    if (settled) setReviewing(false);
  }, [settled]);
  const sources = (page?.sources ?? []).filter((s) => s.count > 0);
  const all = page ? counted(page) : 0;
  const unread = (page?.sources ?? []).filter((s) => s.problem);
  const rest = (page?.total ?? 0) - (page?.sessions.length ?? 0);
  return (
    <Card as="section" aria-label={t`其他工具里的会话`}>
      <CardHeader
        title={t`其他工具里的会话`}
        description={t`你直接在这台设备的编程工具里聊的。扫描后逐条导入双方说过的话，点开就能看，不能在这里接着聊。能看出仓库的也登记仓库地址，方便归到项目。`}
        action={
          <Button
            size="sm"
            variant="secondary"
            icon={<RefreshCw className="size-3.5" strokeWidth={1.75} />}
            disabled={!online}
            loading={scan.isPending}
            onClick={() => scan.mutate()}
          >
            {page?.scanned ? t`重新扫描` : t`扫描并登记`}
          </Button>
        }
      />
      <CardContent>
        <div className="flex flex-col gap-3 text-[12.5px]">
          <Issue error={scan.error || list.error || file.error || projects.error} />
          {(reviewing || !!page?.suggested) && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-[var(--sunken)] px-3 py-2">
              <span>{reviewing ? t`核对这 ${page?.suggested ?? 0} 条建议，不对的先在右边改掉，再确认。` : t`有 ${page?.suggested ?? 0} 条归类建议，确认后才归进项目。`}</span>
              <span className="flex gap-2">
                <Button size="sm" variant="secondary" onClick={() => setReviewing(!reviewing)}>{reviewing ? t`先不确认` : t`核对建议`}</Button>
                {reviewing && !!page?.sessions.length && !list.isPlaceholderData && (
                  <Button size="sm" loading={file.isPending} onClick={() => file.mutate(page.sessions.map((s) => ({ source: s.source, id: s.id, project_id: s.project_id ?? "" })))}>{t`确认这 ${page.sessions.length} 条`}</Button>
                )}
              </span>
            </div>
          )}
          {unread.map((s) => (
            <div key={s.source} className="text-[var(--attention-fg)]">{t`${named(s.source)}：${s.problem ?? ""}`}</div>
          ))}
          {sources.length > 1 && !reviewing && (
            <div className="max-w-full overflow-x-auto">
              <SegmentedControl
                size="sm"
                variant="tray"
                aria-label={t`按来源筛选`}
                value={source}
                onChange={(v) => {
                  setSource(v);
                  setLimit(step);
                }}
                options={[{ value: "", label: t`全部 ${all}` }, ...sources.map((s) => ({ value: s.source, label: `${named(s.source)} ${s.count}` }))]}
              />
            </div>
          )}
          {page && !page.sessions.length && !reviewing ? (
            <div className="text-[var(--ink-3)]">
              {page.scanned ? t`扫描过了，没有发现会话。` : online ? t`还没有扫描过。` : t`还没有扫描过，设备连上后再扫描。`}
            </div>
          ) : (
            <ul className="divide-y divide-[var(--hairline)]">
              {page?.sessions.map((s) => (
                <li key={s.source + s.id} data-device-session={s.id} className="flex flex-wrap items-center gap-2.5 py-2.5 first:pt-0 last:pb-0 sm:flex-nowrap">
                  <ExecutorLogo executor={s.source} size="sm" variant="glyph" />
                  <div className="min-w-0 flex-1">
                    <Link href={outsideAt(s)} className="block truncate font-medium text-[var(--ink)] no-underline hover:underline" title={s.title}>{s.title || t`没有标题`}</Link>
                    <div className="mt-0.5 flex min-w-0 gap-1.5 text-[11px] text-[var(--ink-3)]">
                      <span className="shrink-0">{named(s.source)}</span>
                      <span>·</span>
                      {s.repo && <><span className="max-w-[60%] truncate" title={s.repo}>{s.repo.split("/").slice(-2).join("/")}</span><span>·</span></>}
                      <span className="truncate font-mono" title={s.id}>{s.id}</span>
                    </div>
                  </div>
                  <span className="shrink-0 text-[11px] text-[var(--ink-3)]" title={s.updated && new Date(s.updated).toLocaleString()}>{formatRelativeTime(s.updated)}</span>
                  <div className="flex w-full items-center justify-end gap-2 sm:w-[230px] sm:shrink-0">
                    {s.project_by === "suggested" && <span className="shrink-0 text-[11px] text-[var(--attention-fg)]">{t`建议`}</span>}
                    <Select size="sm" className="w-[180px]" align="end" options={options} value={known.some((p) => p.id === s.project_id) ? s.project_id! : ""} disabled={!projects.data || file.isPending}
                      aria-label={t`「${s.title}」归到哪个项目`} onChange={(project_id) => file.mutate([{ source: s.source, id: s.id, project_id }])} />
                  </div>
                </li>
              ))}
            </ul>
          )}
          {(rest > 0 || page?.scanned) && (
            <div className="flex flex-wrap items-center justify-between gap-2 text-[11.5px] text-[var(--ink-3)]">
              <span>{page?.scanned && t`${formatRelativeTime(page.scanned)}扫描`}{!!page && page.imported < all && <> · {t`正文已导入 ${page.imported} / ${all}`}</>}</span>
              {rest > 0 && !reviewing && limit < 1000 && <Button size="sm" variant="secondary" loading={list.isFetching} onClick={() => setLimit(Math.min(limit + 100, 1000))}>{t`还有 ${rest} 条，再看一些`}</Button>}
            </div>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
