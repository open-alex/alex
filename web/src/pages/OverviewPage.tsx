import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useRef, useState } from "react";
import { api, type RouteQuestion, type TimelineRow } from "@/api/client";
import { useAlex } from "@/api/meet";
import { Composer } from "@/components/chat/Composer";
import { DropFiles } from "@/components/chat/DropFiles";
import { HomeNotices } from "@/components/home/HomeNotices";
import { Timeline, type TimelineHandle } from "@/components/home/Timeline";
import { useTimeline } from "@/components/home/useTimeline";
import { SHORT, WorkBar } from "@/components/home/WorkBar";
import { MeetGreeting } from "@/components/Meet";
import { OwnerAsk } from "@/components/OwnerAsk";
import { RouteQuestions } from "@/components/RouteQuestions";
import { SentWords, Unheard } from "@/components/Unheard";
import { isUnread } from "@/components/Unread";
import { useAttachments } from "@/lib/attachments";
import { overrideOf, tierOf, useChoice, type Offer } from "@/lib/choice";
import { contents, noDevice, send as handOver, sentence, take, tierToSend, useLeftOver, useSent, useTextDraft, type Arrived, type Sent } from "@/lib/composer";
import { ownerKey, useKeptRows, useOwnerRows } from "@/lib/useOwnerRows";
import { useWorkStatus, useWorkTitle } from "@/lib/workStatus";

/** 首页就是一条对话：他在哪儿说的都在这一条线上，回答也在。 */
export function OverviewPage() {
  const qc = useQueryClient();
  const alex = useAlex();
  const files = useAttachments("home");
  const [, setText] = useTextDraft("home");
  const { choice, choose } = useChoice("home");
  const line = useTimeline();
  const flow = useRef<TimelineHandle>(null);
  /** 送到了、线上还没读到的那几句，先照样子留着，读到了再换下来，中间不空一下。 */
  const [landed, setLanded] = useState<{ it: Sent; at: number }[]>([]);
  const [spoke, setSpoke] = useState(false);
  const [offer, setOffer] = useState<Offer | null>(null);
  const [panel, setPanel] = useState(false);

  const statusQ = useQuery({ queryKey: ["status"], queryFn: api.status });
  const tiersQ = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });
  const classifierQ = useQuery({ queryKey: ["classifier"], queryFn: api.classifier });
  const feishuQ = useQuery({ queryKey: ["feishuStatus"], queryFn: api.feishuStatus });
  // 对话页的清单先取着，点过去就在。
  useQuery({ queryKey: ["threads"], queryFn: api.threads, notifyOnChangeProps: [] });
  const st = statusQ.data;
  const noOnlineNodes = !!st && st.nodes_online === 0;

  const progressQ = useWorkStatus();
  const progress = progressQ.data;
  const now = progressQ.dataUpdatedAt;
  const titleOf = useWorkTitle();
  const named = <T extends Parameters<typeof titleOf>[0]>(item: T) => ({ ...item, title: titleOf(item) });
  const waits = progress?.owner ?? [];
  const owner = useOwnerRows(waits.slice(0, SHORT).map(named), now);
  const broken = progress?.interrupted ?? [];
  const undone = useKeptRows(broken.slice(0, SHORT).map(named), ownerKey, now);

  const lost = useSent("home");
  const arrived = (res: Arrived, _: string, it: Sent) => {
    setSpoke(true);
    if (res.asking) {
      // 反问里写着这句话，它就排在那里，不在上面另外留一份。
      const asked = res.asking;
      qc.setQueryData<RouteQuestion[]>(["routeQuestions"], (was = []) => [asked, ...was.filter((q) => q.id !== asked.id)]);
    } else if (res.thread_id) setLanded((all) => [...all, { it, at: Date.now() }]);
    setOffer(res.offer_harness ? { harness: res.offer_harness, said: contents(it).prompt } : null);
    for (const key of ["timeline", "routeQuestions", "threads", "progress", "status"]) void qc.invalidateQueries({ queryKey: [key] });
  };
  useLeftOver("home", arrived);
  const here = landed.filter(({ at }) => line.query.dataUpdatedAt <= at);

  // 没有分类器时，说之前就看得到会接着哪一条。
  const goesOn = line.newest?.goes_on;
  const chooses = !!classifierQ.data?.on || !!goesOn;

  const say = (it: Sent, post: Parameters<typeof handOver>[2]["post"]) => {
    void handOver("home", it, { arrived, away: noOnlineNodes ? () => noDevice(qc) : undefined, post });
    flow.current?.toEnd();
  };
  const send = (again?: Sent) => {
    const it = again ?? take("home");
    if (!it) return;
    say(it, async (_, { picked = {} }) => {
      const over = overrideOf(picked);
      const payload = {
        ...contents(it),
        tier: await tierToSend(qc, tierOf(picked, tiersQ.data?.tiers ?? [])),
        node: over.node || undefined,
        harness: over.harness || undefined,
        model: over.model || undefined,
        effort: over.effort || undefined,
        permission_mode: picked.permission,
        cwd: picked.cwd?.trim() || undefined,
        write_intent: picked.inCopy,
        force_new_session: picked.direct,
      };
      return (external_msg_id) => api.intakeSend({ ...payload, external_msg_id });
    });
  };
  /** 断了的那件接着做，就是在它那条里说一声「继续」。框旁边选好的留给他自己的下一句。 */
  const goOn = useCallback((thread_id: string) => {
    say({ ...sentence(t`继续`), picked: {} }, async (_, it) => (external_msg_id) => api.sendChat({ ...contents(it), thread_id, external_msg_id }));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [noOnlineNodes]);
  /** 他说过的回到输入框里，接在已经写着的下面。 */
  const putBack = useCallback((row: TimelineRow) => {
    const fill = (text: string) => setText((typed) => [typed.trimEnd(), text].filter(Boolean).join("\n"));
    if (row.more) void api.timelineRow(row.id).then((whole) => fill(whole.text), () => fill(row.text));
    else fill(row.text);
    files.setItems((prev) => [...prev, ...(row.attachments ?? []).filter((a) => !prev.some((p) => p.assetId === a.id))
      .map((a) => ({ localId: a.id, assetId: a.id, uploading: false, file: { name: a.name, type: a.content_type, size: a.size_bytes } }))]);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [setText]);
  const toOwner = useCallback(() => setPanel(true), []);

  const feishu = feishuQ.data;
  const online = st && t`${st.nodes_online}/${st.nodes_total} 设备在线`;
  return (
    <DropFiles onFiles={files.add} className="flex min-h-0 flex-1 flex-col">
      {progress && <OwnerAsk owner={owner} data={progress} />}
      <header className="flex h-11 shrink-0 items-center justify-between gap-2 border-b border-[var(--hairline)] px-5 max-md:px-4">
        <h1 className="m-0 text-[13.5px] font-semibold">{t`总台`}</h1>
        <span data-now className="shrink-0 text-[12px] text-[var(--ink-3)]">
          {st
            ? <><span className="max-sm:hidden">{!feishu ? t`飞书 —` : feishu.configured ? (feishu.running ? t`飞书运行中` : feishu.last_error ? t`飞书异常` : t`飞书已停止`) : t`飞书未接入`} · </span>{online}</>
            : isUnread(statusQ) ? t`没读到` : t`加载中…`}
        </span>
      </header>
      <HomeNotices />

      <Timeline
        handle={flow}
        line={line}
        onPutBack={putBack}
        onGoOn={goOn}
        onOwner={toOwner}
        blank={!lost.others.length && !here.length && (
          <div data-blank className="m-auto max-w-[440px] px-4 py-10 text-center">
            <h2 className="m-0 text-[18px] font-semibold tracking-tight text-[var(--ink)]">{t`还没有说过话`}</h2>
            <p className="mt-2 mb-0 text-[13px] leading-relaxed text-[var(--ink-2)]">{t`说一件要做的事，或者问一句。飞书里说的也会出现在这里。`}</p>
          </div>
        )}
      >
        {here.map(({ it }) => <div key={it.number} data-landed className="pb-[23px]"><SentWords it={it} /></div>)}
        <Unheard bubble lost={lost.others} doing={choice.direct ? t`正在交出去` : t`在想这句放哪儿`} again={send} />
        <RouteQuestions onPicked={() => {
          setSpoke(true);
          void qc.invalidateQueries({ queryKey: ["timeline"] });
          flow.current?.toEnd();
        }} />
        <MeetGreeting working={spoke || lost.others.length > 0} />
      </Timeline>

      <Composer
        id="home"
        listsLost={false}
        onSend={send}
        sendLabel={t`发送`}
        offer={offer}
        onOfferDone={() => setOffer(null)}
        above={progress && <WorkBar owner={owner} waits={waits} undone={undone} broken={broken} doing={progress.doing.map(named)} data={progress} now={now}
          open={panel} onOpen={setPanel} onGoOn={(it) => goOn(it.thread_id!)} />}
        permission={{ usual: st && (st.runtime_config?.default_permission ?? "auto"), once: true, scope: t`只管接下来这一句派的事。新开的对话以后都用它，「完全放开」除外` }}
        placeholder={noOnlineNodes ? t`设备没连上，话照样写，连上就发…` : t`跟 ${alex.name} 说一件事，或者问问进度…`}
        lead={chooses && (
          <button
            type="button"
            data-auto-route-toggle
            onClick={() => choose({ direct: !choice.direct })}
            className={`inline-flex h-7 min-w-0 items-center gap-1.5 rounded-[7px] px-2 text-[12px] whitespace-nowrap transition-colors ${
              choice.direct ? "bg-[var(--fill-strong)] text-[var(--ink)]" : "text-[var(--ink-2)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
            }`}
            title={goesOn
              ? t`你一天内最后说的是这条，现在说的会接着它。点一下改成新开一件，只管这一句`
              : t`由 Alex 判断这句是接着哪件事，还是一件新事。点一下改成新开一件，只管这一句`}
          >
            <span className="size-1.5 shrink-0 rounded-full" style={{ background: choice.direct ? "var(--ink-3)" : "var(--working)" }} />
            <span className="max-w-[200px] truncate max-md:max-w-[34vw]">{choice.direct ? t`新开一件` : goesOn ? t`接着《${goesOn.title}》` : t`自动接上`}</span>
          </button>
        )}
      />
    </DropFiles>
  );
}
