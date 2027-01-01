import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useLocation, useSearch } from "wouter";
import { api, type RouteQuestion, type TimelineRow } from "@/api/client";
import { useAlex } from "@/api/meet";
import { initialPermission } from "@/lib/permission";
import { AlexFace } from "@/components/AlexFace";
import { useDrop } from "@/components/chat/DropFiles";
import { Composer, type Citable, type Recent } from "@/components/chat/Composer";
import { useHomeNotices } from "@/components/home/HomeNotices";
import { DeskControls, DeskProcess, DeskTrace, useDeskDetail } from "@/components/home/DeskControls";
import { useDesk } from "@/components/home/Desk";
import { RestoreWords } from "@/components/home/SaidRow";
import { Landed, Sending } from "@/components/home/Sending";
import { keptOf, left } from "@/components/home/left";
import { useRailReleases } from "@/components/home/Publishing";
import { Side, Strip, useWork } from "@/components/home/Side";
import { tint } from "@/components/home/Stream";
import { Timeline, type TimelineHandle } from "@/components/home/Timeline";
import { useTimeline } from "@/components/home/useTimeline";
import { Icon, type IconName } from "@/components/look/Icon";
import "@/styles/graphite.css";
import "@/components/home/desk.css";
import { Look, usePhone } from "@/components/look/Look";
import { Item, Menu } from "@/components/look/Menu";
import { MeetGreeting } from "@/components/Meet";
import { OwnerAsk } from "@/components/OwnerAsk";
import { RouteQuestions } from "@/components/RouteQuestions";
import { Slides } from "@/components/shell/motion";
import { HOME } from "@/components/shell/pages";
import { useOnly } from "@/components/topics/only";
import { NoLines, TopicBar, useMatter } from "@/components/topics/TopicBar";
import { setTheme, useTheme, type Theme } from "@/lib/appearance";
import { useAttachments } from "@/lib/attachments";
import { goOn as resume, runsOn, overrideOf, tierOf, turnTiers, useChoice, type Offer, type Quoted } from "@/lib/choice";
import { toSend } from "@/lib/mention";
import { contents, isGoing, noDevice, readChoice, send as handOver, sentence, take, tierToSend, useLeftOver, useSent, useSetTextDraft, type Arrived, type Sent } from "@/lib/composer";
import { openPalette } from "@/shell/CommandPalette";

const RECENT = 6;
/** 时间线上最近说过的几条对话，和最近能引用的几句回答。 */
function recentOf(rows: TimelineRow[]) {
  const recent = new Map<string, Recent>(), citable: Citable[] = [];
  for (let i = rows.length - 1; i >= 0; i--) {
    const { id, kind, thread, text, at } = rows[i]!;
    if (recent.size < RECENT && (kind === "said" || kind === "answer") && !recent.has(thread.id)) recent.set(thread.id, { id: thread.id, title: thread.title });
    if (citable.length < RECENT && kind === "answer" && !id.endsWith(":end")) citable.push({ id, who: thread.title, text: text.replace(/\s+/g, " ").slice(0, 80), thread, at });
  }
  return { recent: [...recent.values()], citable };
}

/** 眼前看得见的那几行。换成只看一件、再换回来，还在原处的不动，别的淡入。 */
function inSight() {
  const pane = document.querySelector("[data-timeline]")!, { top, bottom } = pane.getBoundingClientRect();
  return [...pane.querySelectorAll<HTMLElement>("[data-line]")].filter((el) => {
    const at = el.getBoundingClientRect();
    return at.bottom > top && at.top < bottom;
  }).map((el) => [el.dataset.line!, el] as const);
}

/** 开启主会话时，首页还保留从这里直达别处和飞书私聊的往来。 */
export function OverviewPage() {
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const phone = usePhone();
  const alex = useAlex();
  const files = useAttachments("home");
  const setText = useSetTextDraft("home");
  const { choice, choose } = useChoice("home");
  const only = useOnly();
  const line = useTimeline(only);
  const matter = useMatter(only, line.rows, line.of === only);
  const desk = useDesk();
  // The first turn can arrive before the desk query has its new ID.
  const main = desk?.on ? desk.thread_id ?? line.rows.find((r) => r.thread.desk)?.thread.id : undefined;
  const selected = !!main && choice.into?.id === main;
  const detail = useDeskDetail(main);
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, enabled: !!main }).data ?? [];
  const [trace, setTrace] = useState<string | null>(null);
  useEffect(() => setTrace(null), [main]);
  const process = useMemo(() => main ? { id: main, show: setTrace } : null, [main]);
  const active = line.rows.find((r) => r.thread.id === main && (r.state === "running" || r.state === "owner"));
  const flow = useRef<TimelineHandle>(null);
  /** 送到了、线上还没读到的那几句，先照样子留着，读到了再换下来，中间不空一下。 */
  const [landed, setLanded] = useState<{ it: Sent; at: number }[]>([]);
  const [spoke, setSpoke] = useState(false);
  const [offer, setOffer] = useState<Offer | null>(null);
  const [panel, setPanel] = useState(false);

  const statusQ = useQuery({ queryKey: ["status"], queryFn: api.status });
  const tiersQ = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });
  const classifierQ = useQuery({ queryKey: ["classifier"], queryFn: api.classifier });
  // 对话页的清单先取着，点过去就在。
  useQuery({ queryKey: ["threads"], queryFn: api.threads, notifyOnChangeProps: [] });
  const st = statusQ.data;
  const noOnlineNodes = !!st && st.nodes_online === 0;

  const lost = useSent("home");
  /** 刷新前说的那句去了哪条，那时在看哪件。线上读到了，才知道是不是说到别处去了。 */
  const [earlier, setEarlier] = useState<{ thread: string; only: string } | null>(null);
  const toAll = () => {
    left.follow = true;
    navigate(HOME);
  };
  const arrived = (res: Arrived, _: string, it: Sent, before?: boolean) => {
    setSpoke(true);
    // 说到别的事里去了，或者要问他放哪，这里都看不到，回到整条线的最下面。
    if (matter && (res.asking || (!before && res.thread_id && !matter.has(res.thread_id)))) toAll();
    else if (before) setEarlier({ thread: res.thread_id, only });
    if (res.asking) {
      // 反问里写着这句话，它就排在那里，不在上面另外留一份。
      const asked = res.asking;
      qc.setQueryData<RouteQuestion[]>(["routeQuestions"], (was = []) => [asked, ...was.filter((q) => q.id !== asked.id)]);
    } else if (res.thread_id) setLanded((all) => [...all, { it, at: Date.now() }]);
    setOffer(res.offer_harness ? { harness: res.offer_harness, said: contents(it).prompt } : null);
    for (const key of ["desk", "timeline", "routeQuestions", "threads", "progress", "status"]) void qc.invalidateQueries({ queryKey: [key] });
  };
  useLeftOver("home", (res, id, it) => arrived(res, id, it, true));
  const read = !!line.query.data && !line.query.isPlaceholderData;
  useEffect(() => {
    if (!earlier || !read) return;
    // 等回音的时候已经去看别的了，就留在那儿。
    if (matter && earlier.only === only && !matter.has(earlier.thread)) toAll();
    setEarlier(null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [earlier, only, read]);
  // 线上可能先有了这句，才等到送到了的回音。
  const there = useMemo(() => new Set(line.rows.map((r) => r.external_msg_id)), [line.rows]);
  const here = landed.filter(({ it, at }) => line.query.dataUpdatedAt <= at && !there.has(it.number));

  /** 只看着一件事，说的话就接着它，写在输入框边上。他另选了、引用了别的那句，照他的。 */
  const latest = line.of === only ? matter?.latest : undefined;

  const say = (it: Sent, post: Parameters<typeof handOver>[2]["post"]) => {
    void handOver("home", it, { arrived, away: noOnlineNodes ? () => noDevice(qc) : undefined, post });
    flow.current?.toEnd();
  };
  const send = (again?: Sent) => {
    const taken = again ?? take("home"), was = readChoice("home");
    if (!taken) return;
    // 去哪条在说的时候就定了：没送到再发，他可能已经不在看这件了。
    const it = !again && latest && !was.into && !was.direct && !was.quote ? { ...taken, picked: { ...was, into: latest } } : taken;
    say(it, async (_, { picked = {} }) => {
      const over = overrideOf(picked);
      const current = main && picked.into?.id === main && !picked.tier ? detail?.session : null;
      const payload = {
        ...contents(it),
        ...(current ? {
          ...resume(runsOn(current, nodes), over, nodes, turnTiers(picked, tiersQ.data?.tiers ?? [], current).active),
          ...(over.harness && !over.node && { node: undefined }),
        } : {
          tier: await tierToSend(qc, tierOf(picked, tiersQ.data?.tiers ?? [])),
          node: over.node || undefined,
          harness: over.harness || undefined,
          model: over.model || undefined,
          effort: over.effort || undefined,
        }),
        permission_mode: picked.permission,
        picked_node: !!over.node || undefined,
        confirmed_host: picked.confirmedHost,
        cwd_node: picked.cwdNode,
        cwd: picked.cwd === undefined ? undefined : picked.cwd.trim() || ".",
        write_intent: picked.inCopy,
        urgent: (desk?.on && picked.urgent) || undefined,
        quote: picked.quote?.id,
        mentions: toSend(it.text, picked.mentions),
      };
      const { into, direct } = picked;
      return (external_msg_id) => (into ? api.sendChat({ ...payload, thread_id: into.id, external_msg_id }) : api.intakeSend({ ...payload, filed_in: picked.filed?.id, force_new_session: direct, external_msg_id }));
    });
    // 这一句已带上目的对话和权限。先清掉完全放开，免得回执到来前下一句带到别处。
    if (!again) choose({ quote: undefined, mentions: undefined, into: undefined, direct: false, urgent: false, permission: was.permission === "bypass" ? undefined : was.permission });
  };
  /** 断了的那件接着做，就是在它那条里说一声「继续」。框旁边选好的留给他自己的下一句。 */
  const goOn = useCallback((thread_id: string, words = t`继续`) => {
    say({ ...sentence(words), picked: {} }, async (_, it) => (external_msg_id) => api.sendChat({ ...contents(it), thread_id, external_msg_id }));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [noOnlineNodes]);
  /** 他说过的回到输入框里，接在已经写着的下面。 */
  const putBack = useCallback((row: Pick<TimelineRow, "id" | "text" | "attachments" | "more">) => {
    const fill = (text: string) => setText((typed) => [typed.trimEnd(), text].filter(Boolean).join("\n"));
    if (row.more) void api.timelineRow(row.id).then((whole) => fill(whole.text), () => fill(row.text));
    else fill(row.text);
    files.setItems((prev) => [...prev, ...(row.attachments ?? []).filter((a) => !prev.some((p) => p.assetId === a.id))
      .map((a) => ({ localId: a.id, assetId: a.id, uploading: false, file: { name: a.name, type: a.content_type, size: a.size_bytes } }))]);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [setText]);
  // 后按的算：引用了一句，就去那一句所在的那条。
  const quote = useCallback((it: Quoted) => choose({ quote: it, into: undefined, direct: false }), [choose]);
  const work = useWork(goOn, only, matter ? {
    title: matter.title,
    members: !line.query.isPlaceholderData ? line.newest?.task_scope : undefined,
    loading: line.query.isPending || line.query.isPlaceholderData,
  } : null);
  const [sought, setSought] = useState(false);
  const releases = { ...useRailReleases(), sought, onSeen: () => setSought(false) };
  const asked = new URLSearchParams(useSearch()).get("show") === "releases";
  useEffect(() => {
    if (!asked || !releases.read) return;
    navigate(HOME, { replace: true });
    if (!releases.items.length) return;
    work.pick(null);
    setPanel(true);
    setSought(true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [asked, releases.read]);
  const toOwner = () => { work.pick(null); setPanel(true); };
  const { recent, citable } = useMemo(() => recentOf(line.rows), [line.rows]);

  const { over, handlers } = useDrop(files.add);
  const notices = useHomeNotices();
  /** 正问着他的那几句也算说过话。 */
  const asks = useQuery({ queryKey: ["routeQuestions"], queryFn: api.routeQuestions }).data?.length;
  const empty = !only && !!line.query.data && !line.rows.length && !here.length && !lost.others.length && !asks;

  /** 和 Alex 断着：上次读到的在线数不能当成现在的。 */
  const cut = !!st && statusQ.errorUpdatedAt > statusQ.dataUpdatedAt;
  // 和桌面右上角一样，设备都在线、还没读到，就不写。
  const devices = cut ? t`连不上` : st && st.nodes_online < st.nodes_total ? t`${st.nodes_online}/${st.nodes_total} 台在线` : "";
  return (
    <RestoreWords.Provider value={putBack}>
      {work.data && <OwnerAsk owner={work.owner} data={work.data} />}
      {!phone && <h1 className="sr-only">{t`总台`}</h1>}
      <Look side={<Side work={work} releases={releases} />} sideName={t`等你和正在做`} waiting={work.decisions.length} open={panel} onOpened={() => setPanel(false)}>
        <DeskTrace.Provider value={process}>
        <section className="companion-talk-stage graphite-page" data-look="prose" data-phone-talk={phone || undefined} data-backdrop="none" aria-label={t`对话`} style={tint} data-empty={empty || undefined} data-has-banner={!!notices || !!matter || undefined} {...handlers}>
          {phone && <PhoneTop alex={alex} devices={devices} tasks={() => { work.pick(!matter && typeof work.view !== "string" && (!work.data || work.data.home) ? null : "list"); setPanel(true); }} />}
          <Slides of={line.of} ms={240} fresh still find={inSight}>
            <Timeline
              key={line.of}
              keep={keptOf(line.of)}
              handle={flow}
              line={line}
              notices={<>{matter && <TopicBar of={matter} wrong={line.query.isError && !line.query.data ? line.query.error.message : undefined} />}{notices}</>}
              onPutBack={putBack}
              onGoOn={goOn}
              onOwner={toOwner}
              onQuote={quote}
              blank={matter ? !here.length && <NoLines of={matter} /> : empty && <Blank alex={alex} onStart={(words) => setText(words)} />}
            >
              {here.map(({ it }) => <Landed key={it.number} it={it} />)}
              <Sending lost={lost.others.filter((it) => !isGoing(it) || !there.has(it.number))} doing={choice.direct ? t`正在交出去` : t`正在看放到哪`} again={send} />
              {!line.of && (
                <>
                  <RouteQuestions onPicked={() => {
                    setSpoke(true);
                    void qc.invalidateQueries({ queryKey: ["timeline"] });
                    flow.current?.toEnd();
                  }} />
                  <MeetGreeting working={spoke || lost.others.length > 0} />
                </>
              )}
            </Timeline>
          </Slides>
          <Composer
            id="home"
            onSend={send}
            talk={selected ? { session: detail?.session, node: nodes.find((n) => n.ID === detail?.session?.NodeID)?.Name, workDir: detail?.work_dir, shut: !detail } : undefined}
            permission={selected ? { usual: detail?.permission_mode, actual: detail?.permission_actual, same: true, scope: t`只改主会话，发出下一句时生效` } : { usual: st && (st.runtime_config?.default_permission ?? initialPermission), scope: t`新开或手动选中的对话会记住这一档，自动归到旧对话时只管这一句。自动接到旧对话时，沿用两者中更严格的一档` }}
            into={{ desk: desk?.on && desk.ready, judges: !latest && !!classifierQ.data?.on, goesOn: latest ?? line.newest?.goes_on, only: !!latest, recent: recent.filter((r) => r.id !== latest?.id) }}
            cutsIn={desk?.on && desk.ready && !latest}
            citable={citable}
            over={over}
            away={noOnlineNodes}
            offer={offer}
            onOfferDone={() => setOffer(null)}
            placeholder={cut ? t`可以先写，连上再发` : noOnlineNodes ? t`设备没连上，话照样写，连上就发…` : phone ? t`跟 ${alex.name} 说` : t`说一件事，或者问问进度`}
            above={<>{phone && <Strip work={work} releases={releases} open={panel} onOpen={setPanel} />}
              {main && !only && <DeskControls key={main} id={main} selected={selected} select={(on) => choose({ into: on ? { id: main, title: t`总台` } : undefined, direct: false, quote: undefined })} />}
            </>}
          />
        </section>
        {main && trace !== null && <DeskProcess key={main + trace} id={main} reply={trace} first={active?.turn ?? active?.id ?? ""} close={() => setTrace(null)} />}
        </DeskTrace.Provider>
      </Look>
    </RestoreWords.Provider>
  );
}

type Face = ReturnType<typeof useAlex>;

/** 手机的顶栏，浮在对话上面。 */
function PhoneTop({ alex, devices, tasks }: { tasks: () => void; alex: Face; /** 设备怎么不对了，都好就是空的 */ devices: string }) {
  const [, navigate] = useLocation();
  const theme = useTheme();
  const me = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const themes: [Theme, string, IconName][] = [["light", t`浅色`, "sun"], ["dark", t`深色`, "moon"], ["system", t`跟随系统`, "monitor"]];
  return (
    <header className="mob-top hm-mtop" data-floating="true" data-mode="hub">
      <h1 className="sr-only">{t`总台`}</h1>
      <button ref={me} type="button" className="mob-scope-pill" aria-haspopup="menu" aria-expanded={open} aria-label={t`外观`} onClick={() => setOpen(!open)}><AlexFace {...alex} size={20} tile /><span className="ell">{alex.name}</span></button>
      <span className="mob-top-sp" />
      <div className="mob-gcluster">
        <button type="button" className="mob-ibtn" aria-label={t`任务清单`} onClick={tasks}><Icon name="list" /></button>
        <button type="button" className="mob-ibtn" aria-label={t`搜索`} onClick={() => openPalette()}><Icon name="search" /></button>
        {devices && (
          <button type="button" className="mob-host-btn is-pill host-chip" data-conn="reconnecting" title={t`查看设备`} onClick={() => navigate("/nodes")}>
            <span className="mob-host-btn-dot host-chip-dot" data-conn="reconnecting" /><span className="mob-host-btn-meta host-chip-name">{devices}</span>
          </button>
        )}
      </div>
      <Menu open={open} onClose={() => setOpen(false)} anchor={me} title={t`外观`}>
        {themes.map(([to, name, icon]) => <Item key={to} icon={icon} name={name} on={theme === to} onPick={() => {
          setTheme(to);
          setOpen(false);
        }} />)}
      </Menu>
    </header>
  );
}

/** 一句都没有说过。点一样就先替他起个头，写什么还是他来。 */
function Blank({ alex, onStart }: { alex: Face; onStart: (words: string) => void }) {
  const starts: [IconName, string][] = [["read", t`整理一份文档`], ["search", t`查一件事`], ["calendarClock", t`每天定时提醒我`]];
  return (
    <div className="hm-blank" data-blank>
      <div className="companion-empty-chat">
        <div className="companion-empty-stage"><AlexFace {...alex} size={64} tile /></div>
        <div className="companion-empty-copy">
          <h2 className="companion-empty-name">{t`还没有说过话`}</h2>
          <p className="companion-empty-greeting">{t`说一件要做的事，或者问一句。飞书里说的也会出现在这里。`}</p>
        </div>
        <div className="companion-choice-row hm-starters">
          {starts.map(([icon, name]) => <button key={name} type="button" className="companion-choice-pill" onClick={() => {
            onStart(t`${name}：`);
            document.querySelector<HTMLElement>(".composer-editor [role=textbox]")?.focus();
          }}><Icon name={icon} /><span className="ell">{name}</span></button>)}
        </div>
      </div>
    </div>
  );
}
