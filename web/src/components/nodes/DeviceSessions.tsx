import { t } from "@lingui/core/macro";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import { useState } from "react";
import { api, type NodeInfo } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { Issue } from "@/components/MissionActions";
import { formatRelativeTime } from "@/components/models/modelUtils";

const step = 20;
const named = (source: string) => ({ cursor: "Cursor", opencode: "OpenCode" })[source] ?? HARNESS_DISPLAY[source]?.label ?? source;

/** 设备页上：本人直接在这台设备的编程工具里聊的会话，只有目录，没有正文。 */
export function DeviceSessions({ node }: { node: NodeInfo }) {
  const qc = useQueryClient();
  const online = node.Status === "online";
  const [source, setSource] = useState("");
  const [limit, setLimit] = useState(step);
  const list = useQuery({
    queryKey: ["deviceSessions", node.ID, source, limit],
    queryFn: () => api.deviceSessions(node.ID, source, limit),
    placeholderData: keepPreviousData,
  });
  const scan = useMutation({
    mutationFn: () => api.scanDeviceSessions(node.ID),
    onSuccess: () => {
      setSource("");
      setLimit(step);
      return qc.invalidateQueries({ queryKey: ["deviceSessions", node.ID] });
    },
  });
  const page = list.data;
  const sources = (page?.sources ?? []).filter((s) => s.count > 0);
  const all = sources.reduce((n, s) => n + s.count, 0);
  const unread = (page?.sources ?? []).filter((s) => s.problem);
  const rest = (page?.total ?? 0) - (page?.sessions.length ?? 0);
  return (
    <Card as="section" aria-label={t`其他工具里的会话`}>
      <CardHeader
        title={t`其他工具里的会话`}
        description={t`你直接在这台设备的编程工具里聊的。这里只登记来源、编号、标题和时间，正文留在设备上，不能在这里接着聊。`}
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
          <Issue error={scan.error || list.error} />
          {unread.map((s) => (
            <div key={s.source} className="text-[var(--attention-fg)]">{t`${named(s.source)}：${s.problem ?? ""}`}</div>
          ))}
          {sources.length > 1 && (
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
          {page && !page.sessions.length ? (
            <div className="text-[var(--ink-3)]">
              {page.scanned ? t`扫描过了，没有发现会话。` : online ? t`还没有扫描过。` : t`还没有扫描过，设备连上后再扫描。`}
            </div>
          ) : (
            <ul className="divide-y divide-[var(--hairline)]">
              {page?.sessions.map((s) => (
                <li key={s.source + s.id} data-device-session={s.id} className="flex items-center gap-2.5 py-2.5 first:pt-0 last:pb-0">
                  <ExecutorLogo executor={s.source} size="sm" variant="glyph" />
                  <div className="min-w-0 flex-1">
                    <div className="truncate font-medium text-[var(--ink)]" title={s.title}>{s.title || t`没有标题`}</div>
                    <div className="mt-0.5 flex min-w-0 gap-1.5 text-[11px] text-[var(--ink-3)]">
                      <span className="shrink-0">{named(s.source)}</span>
                      <span>·</span>
                      <span className="truncate font-mono" title={s.id}>{s.id}</span>
                    </div>
                  </div>
                  <span className="shrink-0 text-[11px] text-[var(--ink-3)]" title={s.updated && new Date(s.updated).toLocaleString()}>{formatRelativeTime(s.updated)}</span>
                </li>
              ))}
            </ul>
          )}
          {(rest > 0 || page?.scanned) && (
            <div className="flex flex-wrap items-center justify-between gap-2 text-[11.5px] text-[var(--ink-3)]">
              <span>{page?.scanned && t`${formatRelativeTime(page.scanned)}扫描`}</span>
              {rest > 0 && limit < 1000 && <Button size="sm" variant="secondary" loading={list.isFetching} onClick={() => setLimit(Math.min(limit + 100, 1000))}>{t`还有 ${rest} 条，再看一些`}</Button>}
            </div>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
