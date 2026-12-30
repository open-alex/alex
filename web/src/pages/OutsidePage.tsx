import { t } from "@lingui/core/macro";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef, type ReactNode } from "react";
import { Link, useLocation, useParams } from "wouter";
import { api, type ImportedLine, type RegisteredSession } from "@/api/client";
import { Breadcrumb } from "@/components/affect/breadcrumb-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Select } from "@/components/affect/select-clean";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { Who } from "@/components/chat/Answer";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Copy, SaidBubble } from "@/components/home/Bubble";
import { Reply } from "@/components/home/Reply";
import { hourOf } from "@/components/home/SaidRow";
import { Day, Stream, tint } from "@/components/home/Stream";
import { usePlace } from "@/components/home/usePlace";
import { Spin } from "@/components/look/Fold";
import { Look } from "@/components/look/Look";
import { Issue } from "@/components/MissionActions";
import { named } from "@/components/nodes/DeviceSessions";
import { useOutsideSessions } from "@/components/shell/useOutside";
import { Unread } from "@/components/Unread";
import { locale } from "@/i18n";

const clock = (at?: string) => (at ? new Date(at).toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" }) : t`没有记录`);

/** 本人在别的编程工具里聊的一条会话，导入进来只能看。 */
export function OutsidePage() {
  const { nodeId, source, sessionId } = useParams<{ nodeId: string; source: string; sessionId: string }>();
  const [, navigate] = useLocation();
  const list = useOutsideSessions();
  const device = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data?.find((n) => n.ID === nodeId)?.Name || nodeId;
  const s = list.data?.sessions.find((one) => one.node_id === nodeId && one.source === source && one.id === sessionId);
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="page-head">
        <Breadcrumb className="flex-1" separator="chevron" items={[
          { label: t({ message: "设备", context: "导航" }), onClick: () => navigate("/nodes") },
          { label: device, onClick: () => navigate("/nodes/" + encodeURIComponent(nodeId)) },
          { label: named(source) },
          ...(s ? [{ label: s.title || s.id }] : []),
        ]} />
      </header>
      {s ? <Transcript key={s.node_id + s.source + s.id} s={s} device={device} /> : (
        <div className="page-body"><div className="mx-auto max-w-[720px]">{list.isLoading ? <p>{t`加载中…`}</p> : list.error ? <Unread of={list} /> : <p>{t`没有登记这条会话，可能已经在原设备上删掉了。`}</p>}</div></div>
      )}
    </div>
  );
}

/** 和 Alex 的对话同一个样子，从最后看起，往上翻接着取更早的。 */
function Transcript({ s, device }: { s: RegisteredSession; device: string }) {
  const qc = useQueryClient();
  const words = useInfiniteQuery({
    queryKey: ["sessionWords", s.node_id, s.source, s.id, s.updated],
    queryFn: ({ pageParam }) => api.sessionWords(s.node_id, s.source, s.id, pageParam),
    initialPageParam: 0,
    getNextPageParam: (last) => ((last.lines[0]?.n ?? 1) > 1 ? last.lines[0]!.n : undefined),
  });
  const { hasNextPage, isFetching, fetchNextPage, data } = words;
  // 打开时才去设备上取的那条，取到了左栏和设备页的数也跟着变。
  const fresh = !s.imported && !!data;
  useEffect(() => {
    if (fresh) void qc.invalidateQueries({ queryKey: ["outside"] });
  }, [fresh, qc]);
  const older = useCallback(() => void (hasNextPage && !isFetching && fetchNextPage()), [hasNextPage, isFetching, fetchNextPage]);
  const place = usePlace(older, useRef({ follow: true, places: [] }).current);
  const lines = useMemo(() => [...(data?.pages ?? [])].reverse().flatMap((page) => page.lines), [data]);
  const problem = data?.pages[0]?.problem || s.note;
  const empty = !!data && !words.error && !lines.length && !data.pages[0]?.problem;
  return (
    <Look shut>
      <div className="hm-cols">
        <section className="companion-talk-stage hm-talk" data-look="prose" data-view="thread" data-backdrop="none" aria-label={t`对话`} style={tint} data-outside-talk={s.id}>
          <Stream place={place}>
            {data && !hasNextPage && <div className="companion-vrow" data-line="about"><About s={s} device={device} /></div>}
            {hasNextPage && (
              <div className="companion-stream-pager" data-state="end">
                <div className="companion-stream-pager-rail"><button type="button" data-older className="companion-stream-pager-pill" disabled={isFetching} onClick={older}>{t`再往前看`}</button></div>
              </div>
            )}
            {lines.map((line, i) => <Spoken key={line.n} line={line} before={lines[i - 1]} source={s.source} />)}
            {words.isLoading && <p className="hm-note"><Spin /> {s.imported ? t`加载对话…` : t`正在从设备上导入…`}</p>}
            {words.error && <Unread of={words} />}
            {empty ? (
              <div className="companion-vrow" data-line="empty">
                <div role="status" className="flex flex-col gap-2 text-sm text-[var(--ink-2)]">
                  <p className="font-medium text-[var(--ink)]">{t`这里只剩登记信息，没有对话正文。`}</p>
                  {problem && <p>{problem}</p>}
                  <p>{t`请在 ${device} 上打开 ${named(s.source)}，用上面的会话 ID 查找原记录。确认会话存在且未归档后，回到设备页重新扫描。`}</p>
                  <Link className="w-fit underline" href={"/nodes/" + encodeURIComponent(s.node_id)}>{t`回到设备页`}</Link>
                </div>
              </div>
            ) : problem && <p role="status" className="hm-note hm-warn">{problem}</p>}
          </Stream>
          {!empty && <p role="note" data-read-only className="hm-note hm-readonly">{t`从 ${device} 上的 ${named(s.source)} 导入，只能看，不能在这里接着聊。不含中间的步骤和图片。`}</p>}
        </section>
      </div>
    </Look>
  );
}

function Spoken({ line, before, source }: { line: ImportedLine; before?: ImportedLine; source: string }) {
  const at = line.at && hourOf(line.at);
  return (
    <>
      {line.at && <Day at={line.at} before={before?.at} />}
      <div className="companion-vrow" data-line={line.n}>
        {line.mine ? (
          <SaidBubble text={line.text} at={at} tools={<Copy text={line.text} label={t`复制这句话`} />}>
            {line.at && <div className="hm-go"><time dateTime={line.at}>{at}</time></div>}
          </SaidBubble>
        ) : (
          <Reply at={at} copy={line.text} over={(!before || before.mine) && <Who harness={source} label={named(source)} />}>
            <div className="md hm-c"><MarkdownMessage content={line.text} /></div>
          </Reply>
        )}
      </div>
    </>
  );
}

/** 这条会话是哪儿来的、归在哪个项目，排在第一句话上面。 */
function About({ s, device }: { s: RegisteredSession; device: string }) {
  const qc = useQueryClient();
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects });
  const file = useMutation({
    mutationFn: (project_id: string) => api.fileDeviceSessions(s.node_id, [{ source: s.source, id: s.id, project_id }]),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["projectSessions"] });
      void qc.invalidateQueries({ queryKey: ["deviceSessions", s.node_id] });
      return qc.invalidateQueries({ queryKey: ["outside"] });
    },
  });
  const known = projects.data ?? [];
  const suggested = s.project_by === "suggested" && known.find((p) => p.id === s.project_id);
  const title = s.title || t`没有标题`;
  return (
    <Card as="section" aria-label={title}>
      <CardHeader titleAs="h2" icon={<ExecutorLogo executor={s.source} size="md" variant="glyph" />} title={title} description={`${named(s.source)} · ${device}`} />
      <CardContent>
        <dl className="grid grid-cols-[72px_minmax(0,1fr)] items-center gap-x-4 gap-y-3 text-[13px]">
          <Row name={t({ message: "项目", context: "会话归在哪里" })}>
            <Select size="sm" className="max-w-[260px]" aria-label={t`归到哪个项目`} disabled={!projects.data || file.isPending}
              options={[{ value: "", label: t`没归项目` }, ...known.map((p) => ({ value: p.id, label: p.name }))]}
              value={!suggested && known.some((p) => p.id === s.project_id) ? s.project_id! : ""} onChange={(id) => file.mutate(id)} />
            {suggested && <button type="button" className="mt-1 text-[12px] text-[var(--working-fg)] hover:underline" disabled={file.isPending} onClick={() => file.mutate(suggested.id)}>{t`建议归到「${suggested.name}」，点这里确认`}</button>}
            <Issue error={file.error || projects.error} />
          </Row>
          <Row name={t`开始`}>{clock(s.started)}</Row>
          <Row name={t`最近`}>{clock(s.updated)}</Row>
          {s.repo && <Row name={t`仓库`}><span className="break-all">{s.repo}</span></Row>}
          <Row name={t`会话 ID`}><span className="select-all break-all font-mono text-[12px]">{s.id}</span></Row>
        </dl>
      </CardContent>
    </Card>
  );
}

const Row = ({ name, children }: { name: string; children: ReactNode }) => <><dt className="self-start pt-1 text-[var(--ink-3)]">{name}</dt><dd className="min-w-0">{children}</dd></>;
