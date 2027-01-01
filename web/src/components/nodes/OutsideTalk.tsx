import { t } from "@lingui/core/macro";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef, type CSSProperties } from "react";
import { Link } from "wouter";
import { api, type ImportedLine, type RegisteredSession } from "@/api/client";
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
import { Button } from "@/components/kit/button";
import { Pick } from "@/components/kit/form";
import { Flex, Stack, Text, Title } from "@/components/kit/layout";
import { Facts, Glyph } from "@/components/kit/parts";
import { Unread } from "@/components/Unread";
import { locale } from "@/i18n";
import { named } from "./DeviceSessions";

const clock = (at?: string) => (at ? new Date(at).toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" }) : t`没有记录`);

// 和页头同一列宽，左右两条线才对得上。
const MEASURE = { ...tint, "--reading-width": "720px" } as CSSProperties;

/** 和 Alex 的对话同一个样子，从最后看起，往上翻接着取更早的。 */
export function OutsideTalk({ s, device }: { s: RegisteredSession; device: string }) {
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
        <section className="companion-talk-stage hm-talk max-md:[&_.companion-stream-scroll]:px-4!" data-look="prose" data-view="thread" data-backdrop="none" aria-label={t`对话`} style={MEASURE} data-outside-talk={s.id}>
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
  const qc = useQueryClient(), projects = useQuery({ queryKey: ["projects"], queryFn: api.projects });
  const file = useMutation({
    mutationFn: (project_id: string) => api.fileDeviceSessions(s.node_id, [{ source: s.source, id: s.id, project_id }]),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["projectSessions"] });
      void qc.invalidateQueries({ queryKey: ["deviceSessions", s.node_id] });
      return qc.invalidateQueries({ queryKey: ["outside"] });
    },
  });
  const known = projects.data ?? [], suggested = s.project_by === "suggested" && known.find((p) => p.id === s.project_id), error = file.error || projects.error;
  return (
    <Stack className="kit gap-4 border-b pb-6" as="section" aria-label={s.title || t`没有标题`}>
      <Flex className="items-start"><Glyph><ExecutorLogo executor={s.source} size="md" variant="glyph" /></Glyph><Title>{s.title || t`没有标题`}</Title></Flex>
      <Facts wide of={[
        [t({ message: "项目", context: "会话归在哪里" }), <Flex key="project" wrap>
          <Pick label={t`归到哪个项目`} disabled={!projects.data || file.isPending} of={[{ value: "", label: t`没归项目` }, ...known.map((p) => ({ value: p.id, label: p.name }))]}
            value={!suggested && known.some((p) => p.id === s.project_id) ? s.project_id! : ""} onChange={(id) => file.mutate(id)} />
          {suggested && <Button variant="ghost" loading={file.isPending} onClick={() => file.mutate(suggested.id)}>{t`建议归到「${suggested.name}」，点这里确认`}</Button>}
        </Flex>],
        [t`来自`, `${named(s.source)} · ${device}`],
        [t`开始`, clock(s.started)],
        [t`最近`, clock(s.updated)],
        [t`仓库`, s.repo && <Text key="repo" className="wrap-anywhere">{s.repo}</Text>],
        [t`会话 ID`, <Text key="id" mono className="wrap-anywhere select-all">{s.id}</Text>],
      ]} />
      {error && <Text block role="alert" tone="bad">{error.message}</Text>}
    </Stack>
  );
}
