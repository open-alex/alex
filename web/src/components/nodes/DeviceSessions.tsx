import { t } from "@lingui/core/macro";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useLocation } from "wouter";
import { api, type DeviceSessionPage, type NodeInfo } from "@/api/client";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { Button } from "@/components/kit/button";
import { Chips, Pick } from "@/components/kit/form";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Notice, Sec } from "@/components/kit/page";
import { Glyph, Row, Rows, Tag } from "@/components/kit/parts";
import { formatRelativeTime } from "@/components/models/modelUtils";
import { outsideAt } from "@/components/shell/useOutside";

const FIRST = 6, MORE = 100, MOST = 1000;
const counted = (page: DeviceSessionPage) => page.sources.reduce((n, s) => n + s.count, 0);
export const named = (source: string) => HARNESS_DISPLAY[source]?.label ?? source;

/** 设备页上：本人直接在这台设备的编程工具里聊的会话。说过的话扫描后逐条导入，点开看。 */
export function DeviceSessions({ node }: { node: NodeInfo }) {
  const qc = useQueryClient(), [, navigate] = useLocation(), online = node.Status === "online";
  const [source, setSource] = useState(""), [limit, setLimit] = useState(FIRST), [reviewing, setReviewing] = useState(false);
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects });
  const list = useQuery({
    queryKey: ["deviceSessions", node.ID, reviewing ? "suggested" : source, limit],
    queryFn: () => (reviewing ? api.deviceSessions(node.ID, "", MOST, true) : api.deviceSessions(node.ID, source, limit, false)),
    placeholderData: keepPreviousData,
    // 正文在后面一条条导入，看着它走完。
    refetchInterval: ({ state: { data } }) => (online && data && data.imported < counted(data) ? 3000 : false),
  });
  const scan = useMutation({
    mutationFn: () => api.scanDeviceSessions(node.ID),
    onSuccess: () => {
      setSource("");
      setLimit(FIRST);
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
  const known = projects.data ?? [], options = [{ value: "", label: t`没归项目` }, ...known.map((p) => ({ value: p.id, label: p.name }))];
  const page = list.data, shown = page?.sessions ?? [];
  // 都定下来了，就回到全部的那份。
  const settled = reviewing && !list.isPlaceholderData && page?.suggested === 0;
  useEffect(() => { if (settled) setReviewing(false); }, [settled]);
  const sources = (page?.sources ?? []).filter((s) => s.count > 0), all = page ? counted(page) : 0;
  const broken = (page?.sources ?? []).filter((s) => s.problem), rest = (page?.total ?? 0) - shown.length, suggested = page?.suggested ?? 0;
  const error = scan.error || list.error || file.error || projects.error;
  const note = page?.scanned && (page.imported < all ? t`正文已导入 ${page.imported} / ${all}` : t`${all} 条，只能看`);
  return (
    <Sec bare name={t`其他工具里的会话`} note={note || undefined}
      acts={<Button variant="ghost" disabled={!online} loading={scan.isPending} onClick={() => scan.mutate()}>{page?.scanned ? t`重新扫描` : t`扫描并登记`}</Button>}>
      <Stack className="gap-2">
        {error && <Text block size="xs" tone="bad" role="alert">{error.message}</Text>}
        {(reviewing || suggested > 0) && (
          <Notice title={reviewing ? t`核对这 ${suggested} 条建议` : t`有 ${suggested} 条归类建议`}
            act={<>
              <Button variant={reviewing ? "ghost" : "secondary"} onClick={() => setReviewing(!reviewing)}>{reviewing ? t`先不确认` : t`核对建议`}</Button>
              {reviewing && !!shown.length && !list.isPlaceholderData && <Button variant="primary" loading={file.isPending} onClick={() => file.mutate(shown.map((s) => ({ source: s.source, id: s.id, project_id: s.project_id ?? "" })))}>{t`确认这 ${shown.length} 条`}</Button>}
            </>}>
            {reviewing ? t`不对的先改掉，再确认。` : t`确认后才归进项目。`}
          </Notice>
        )}
        {broken.map((s) => <Text key={s.source} block size="xs" tone="warn">{t`${named(s.source)}：${s.problem ?? ""}`}</Text>)}
        {sources.length > 1 && !reviewing && (
          <Flex className="overflow-x-auto no-scrollbar"><Chips label={t`按来源筛选`} value={source || "all"} onChange={(v) => { setSource(v === "all" ? "" : v); setLimit(FIRST); }}
            of={[{ value: "all", label: t`全部 ${all}` }, ...sources.map((s) => ({ value: s.source, label: `${named(s.source)} ${s.count}` }))]} /></Flex>
        )}
        {page && !shown.length && !reviewing
          ? <Text block tone="soft">{page.scanned ? t`扫描过了，没有发现会话。` : online ? t`还没有扫描过。你直接在这台设备的 Codex、Claude Code 里聊的，扫描后能在这里看，也能归到项目。` : t`还没有扫描过，设备连上后再扫描。`}</Text>
          : !!shown.length && <Rows label={t`会话清单`}>{shown.map((s) => (
            <Row key={s.source + s.id} hooks={{ "data-device-session": s.id }} title={<Text clip className="block">{s.title || t`没有标题`}</Text>} opens={s.title || t`没有标题`} onOpen={() => navigate(outsideAt(s))} leaves
              lead={<Glyph><ExecutorLogo executor={s.source} size="sm" variant="glyph" /></Glyph>}
              note={[named(s.source), s.repo?.split("/").slice(-2).join("/"), formatRelativeTime(s.updated)].filter(Boolean).join(" · ")}
              value={s.project_by === "suggested" && <Tag tone="warn">{t`建议`}</Tag>}
              control={[<Pick key="project" label={t`「${s.title}」归到哪个项目`} of={options} value={known.some((p) => p.id === s.project_id) ? s.project_id! : ""} disabled={!projects.data || file.isPending}
                onChange={(project_id) => file.mutate([{ source: s.source, id: s.id, project_id }])} />]} />
          ))}</Rows>}
        {!!shown.length && !reviewing && <Flex className="k-head">
          {rest > 0 && limit < MOST && <><Button variant="ghost" loading={list.isFetching && list.isPlaceholderData} onClick={() => setLimit(Math.min(limit + MORE, MOST))}>{t`还有 ${rest} 条，再看一些`}</Button><Grow /></>}
          {page?.scanned && <Text size="xs" tone="soft">{t`${formatRelativeTime(page.scanned)}扫描`}</Text>}
        </Flex>}
      </Stack>
    </Sec>
  );
}
