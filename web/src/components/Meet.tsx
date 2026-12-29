import { useProfileField } from "@/lib/useProfileField";
import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Link, useLocation } from "wouter";
import { api } from "@/api/client";
import { useOwnerPage } from "@/api/webAccess";
import { Basis, Facets, PortraitReview, readingNote, swapped } from "./MeetPortrait";
import { FACETS, linesIn } from "@/lib/facets";
import { meetApi, useAlex, useMeeting, useMeetingHistory, type DraftLine, type Meeting, type MeetDevice } from "@/api/meet";
import { AlexFace } from "@/components/AlexFace";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { Seg } from "@/components/look/Seg";
import { useTextDraft } from "@/lib/composer";

function useDecide(done?: (m: Meeting) => void) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: meetApi.decide,
    onSuccess: (m) => {
      qc.setQueryData(["meet"], m);
      done?.(m);
    },
    onSettled: () => {
      for (const key of ["meet", "thread", "threads", "look", "personalSettings"]) void qc.invalidateQueries({ queryKey: [key] });
    },
  });
}

/** 「开始」和「重新认识」都开到那条对话里去。 */
export function useBeginMeeting() {
  const [, go] = useLocation();
  return useDecide((m) => m.thread_id && go(`/c/${m.thread_id}`));
}

function Problem({ error }: { error: Error | null }) {
  return error && <p role="alert" className="hm-sub hm-bad">{error.message}</p>;
}

/** 首页：第一次来时打招呼，聊到一半时留个入口。交代了事就当场让开：等服务器说了再收，
 *  页面正滚到这句的交代那里，会停在半路。 */
export function MeetGreeting({ working }: { working: boolean }) {
  const m = useMeeting().data;
  const alex = useAlex();
  const begin = useBeginMeeting();
  const skip = useDecide();
  if (!m) return null;
  const going: Partial<Record<Meeting["state"], string>> = {
    talking: t`我们聊到一半，随时可以接着聊。`,
    asking: t`要不要看以前的对话，等你点一下。`,
    reading: t`正在看你以前的对话，看完写草稿。`,
    writing: t`正在写草稿。`,
    stuck: t`草稿没写出来，去看看。`,
    draft: t`草稿写好了，等你看一遍再存。`,
  };
  const now = going[m.state];
  if ((m.state === "offered" ? working : !now) || m.tucked === m.state) return null;
  const problem = begin.error ?? skip.error;
  return (
    <section aria-label={t`互相认识`} data-meet={m.state} className="companion-panel-card hm-meet">
      <AlexFace {...alex} size={36} round tile />
      <div className="companion-orow-copy">
        <b>{now ? t`互相认识` : t`你好，我是 ${alex.name}。`}</b>
        <span className="hm-sub">{now ?? t`先花几分钟认识一下：怎么称呼你，你喜欢怎么合作。聊的时候想先办别的事，直接说。`}</span>
        {problem && <span role="alert" className="hm-sub hm-bad">{problem.message}</span>}
      </div>
      <div className="hm-acts">
        {now ? (
          <>
            <Link href={`/c/${m.thread_id}`} className="btn sm primary">{t`去看看`}</Link>
            <button type="button" className="btn sm ghost" disabled={skip.isPending} onClick={() => skip.mutate({ action: "tuck" })}>{t`收起`}</button>
          </>
        ) : (
          <>
            <button type="button" className="btn sm primary" disabled={begin.isPending} onClick={() => begin.mutate({ action: "begin" })}>{begin.isPending && <Spin />}{t`开始`}</button>
            <button type="button" className="btn sm ghost" disabled={begin.isPending} onClick={() => skip.mutate({ action: "skip" })}>{t`先不用`}</button>
          </>
        )}
      </div>
    </section>
  );
}

function Panel({ state, title, children }: { state: string; title?: ReactNode; children: ReactNode }) {
  return (
    <section data-meet={state} aria-label={t`互相认识`} className="companion-panel-card hm-card hm-met">
      {title && <h3>{title}</h3>}
      {children}
    </section>
  );
}

/** 一排按钮里的一个。正在办的转着，别的先不能按。 */
function Act({ primary, ghost, spins, off, onClick, children }: { primary?: boolean; ghost?: boolean; spins?: boolean; off?: boolean; onClick: () => void; children: ReactNode }) {
  return <button type="button" className={"btn sm" + (primary ? " primary" : ghost ? " ghost" : "")} disabled={off || spins} onClick={onClick}>{spins && <Spin />}{children}</button>;
}

/** 那条对话里的下一步。同意、保存、不要，只认这里的按钮。 */
export function MeetPanel({ thread, onDraft }: { thread?: string; /** 草稿写好了，从头看起。 */ onDraft: () => void }) {
  const m = useMeeting().data;
  const owner = useOwnerPage();
  const history = useMeetingHistory();
  const box = useRef<HTMLDivElement>(null);
  const step = m?.thread_id === thread ? m?.state : undefined;
  useLayoutEffect(() => {
    if (step === "asking") box.current?.scrollIntoView({ block: "nearest" });
    else if (step === "draft") onDraft();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [step]);
  if (!owner || !m || !thread) return null;
  const review = history.data?.find((item) => item.thread_id === thread);
  if (review) return <div data-line="meet" className="companion-vrow"><PortraitReview item={review} key={thread} /></div>;
  if (m.thread_id !== thread) return null;
  if (!m.reviewed && (step === "skipped" || step === "done"))
    return <div className="companion-vrow hm-sub">{t`旧版没有保留这次草稿，仍可回看对话原文。`}</div>;
  const view: Partial<Record<Meeting["state"], ReactNode>> = {
    talking: <Talking />,
    asking: <Consent m={m} key={m.until} />,
    reading: <Reading m={m} />,
    writing: <Panel state="writing"><p className="hm-sub"><Spin /> {t`正在写草稿，写好放在这里。`}</p></Panel>,
    stuck: <Stuck />,
    draft: <Draft m={m} key={JSON.stringify(m.draft)} />,
  };
  return view[m.state] ? <div ref={box} data-line="meet" className="companion-vrow">{view[m.state]}</div> : null;
}

function Talking() {
  const decide = useDecide();
  const act = (action: string) => () => decide.mutate({ action });
  return (
    <Panel state="talking">
      <div className="hm-acts">
        <Act off={decide.isPending} onClick={act("ask")}>{t`看看以前的对话`}</Act>
        <Act off={decide.isPending} onClick={act("write")}>{t`写成草稿`}</Act>
        <Act ghost off={decide.isPending} onClick={act("skip")}>{t`先到这里`}</Act>
      </div>
      <Problem error={decide.error} />
    </Panel>
  );
}

function Stuck() {
  const decide = useDecide();
  return (
    <Panel state="stuck" title={t`草稿没写出来`}>
      <p className="hm-sub">{t`聊过的都还在，可以再试一次，也可以换个模型再试。`}</p>
      <div className="hm-acts">
        <Act primary spins={decide.isPending} onClick={() => decide.mutate({ action: "write" })}>{t`再试一次`}</Act>
        <Act ghost off={decide.isPending} onClick={() => decide.mutate({ action: "skip" })}>{t`先到这里`}</Act>
      </div>
      <Problem error={decide.error} />
    </Panel>
  );
}

function Consent({ m }: { m: Meeting }) {
  const decide = useDecide();
  const devices = m.choices ?? [];
  const open = devices.filter((d) => d.state === "waiting");
  const [left, setLeft] = useState<string[]>([]);
  const [days, setDays] = useState(String(m.days ?? 30));
  const picked = open.filter((d) => !left.includes(d.id));
  const until = m.until && new Date(m.until).toLocaleString(locale, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
  return (
    <Panel state="asking" title={t`要不要让我看看你以前和编程工具的对话？`}>
      <p className="hm-sub">{t`每台设备上你用过的各个编程工具里的对话都会看，还有你在这里跟 Alex 说过的话，由 Alex 当时选中的模型来读。先分清哪些是你说的，别的 Agent 和程序发的不算。密码、密钥和联系方式先遮住。不改任何文件，也不联网。每台写一份小结，合成草稿给你过目。`}</p>
      <div role="group" aria-label={t`看哪些设备`} className="hm-picks">
        {devices.map((d) => (
          <label key={d.id}>
            <input type="checkbox" disabled={d.state !== "waiting"} checked={picked.includes(d)} onChange={(e) => setLeft(e.target.checked ? left.filter((id) => id !== d.id) : [...left, d.id])} />
            <span>{d.name}{d.why && <span className="hm-sub">{d.why}</span>}</span>
          </label>
        ))}
      </div>
      <div className="hm-acts">
        <span className="hm-sub">{t`看多久以来的`}</span>
        <Seg label={t`看多久以来的`} value={days} onPick={setDays} options={[7, 30, 90].map((n) => [String(n), t`最近 ${n} 天`])} />
      </div>
      <div className="hm-acts">
        <Act primary spins={decide.isPending && decide.variables.action === "allow"} off={!picked.length || decide.isPending} onClick={() => decide.mutate({ action: "allow", days: +days, devices: picked.map((d) => d.id) })}>{t`可以看`}</Act>
        <Act off={decide.isPending} onClick={() => decide.mutate({ action: "decline" })}>{t`不用看`}</Act>
        {until && <span className="hm-sub">{t`${until} 前有效，不点就不看`}</span>}
      </div>
      <Problem error={decide.error} />
    </Panel>
  );
}

function Devices({ list }: { list: MeetDevice[] }) {
  return (
    <ul className="hm-devs">
      {list.map((d) => (
        <li key={d.id} data-meet-device={d.state}>
          <b>{d.name}</b>
          <span className="hm-sub">{readingNote(d)}</span>
          {d.thread_id && <Link href={`/c/${d.thread_id}`} className="hm-to">{t`打开`}</Link>}
        </li>
      ))}
    </ul>
  );
}

function Reading({ m }: { m: Meeting }) {
  const decide = useDecide();
  return (
    <Panel state="reading" title={<><Spin /> {t`正在看你以前的对话`}</>}>
      <Devices list={m.devices ?? []} />
      <p className="hm-sub">{t`可以接着聊别的，看完我把草稿放在这里。想停哪一台，打开它点停止。`}</p>
      <div className="hm-acts">
        <Act off={decide.isPending} onClick={() => decide.mutate({ action: "enough" })}>{t`不等了，先写草稿`}</Act>
        <Act ghost off={decide.isPending} onClick={() => decide.mutate({ action: "skip" })}>{t`都停掉`}</Act>
      </div>
      <Problem error={decide.error} />
    </Panel>
  );
}

const same = (l: DraftLine) => JSON.stringify([l.section, l.replaces, l.text]);

function Draft({ m }: { m: Meeting }) {
  // 改到一半离开这一页、刷新，或者 Alex 又交来一份，改过的那几条都还在。
  const [stash, setStash] = useTextDraft("meet." + m.thread_id);
  const profile = useQuery({ queryKey: ["personalSettings"], queryFn: api.settings, enabled: !!m.again, retry: false, gcTime: 0 });
  const changed = JSON.parse(stash || "{}") as Record<string, { text?: string; out?: boolean }>;
  const lines = (m.draft ?? []).map((l) => ({ ...l, out: false, ...changed[same(l)] }));
  const decide = useDecide((now) => (now.state === "done" || now.state === "skipped") && setStash(""));
  const kept = lines.filter((l) => !l.out && (l.text.trim() || l.replaces));
  const pending = decide.isPending || (!!m.again && !profile.data);
  const review = { thread_id: m.thread_id, draft_id: m.draft_id, lines: kept.map(({ out: _, basis: __, ...line }) => line) };
  const out = (m.draft ?? []).flatMap((l, i) => (lines[i]?.out ? [l.text] : []));
  const change = (l: DraftLine, to: { text?: string; out?: boolean }) => setStash(JSON.stringify({ ...changed, [same(l)]: { ...changed[same(l)], ...to } }));
  // 草稿没提到、保存后照旧留着的。
  const mentioned = kept.flatMap((l) => [l.text, ...(l.replaces ?? [])]);
  const left = profile.data ? [...FACETS.map(([, field]) => field), "style" as const].flatMap((field) => linesIn(profile.data[field])).filter((line) => !mentioned.includes(line)) : [];
  if (!lines.length) {
    return (
      <Panel state="draft" title={t`没有要改的`}>
        <p className="hm-sub">{m.again ? t`聊到的和看到的，和现在的档案都对得上。` : t`这次没有听到可以记下的。`}</p>
        <div className="hm-acts"><Act spins={decide.isPending} onClick={() => decide.mutate({ action: "skip", ...review })}>{t`好`}</Act></div>
        <Problem error={decide.error} />
      </Panel>
    );
  }
  return (
    <Panel state="draft" title={m.again ? t`更新后的个人画像` : t`我记下的，你看对不对`}>
      <p className="hm-sub">{t`这是草稿。每条都能直接改，不像你的就去掉，点「依据」看原话。`}</p>
      {profile.error && m.again && <Problem error={profile.error} />}
      <Facets lines={lines} row={(l, i) => <Line key={i} line={l} locked={pending} change={(to) => change(m.draft![i]!, to)} />} />
      {!!left.length && <details className="hm-sub">
        <summary>{t`现在的档案里还有 ${left.length} 条，保存后照旧保留`}</summary>
        {left.map((line, i) => <p key={i}>{line}</p>)}
      </details>}
      {!!m.devices?.length && (
        <details className="hm-sub">
          <summary>{t`看过哪些设备`}</summary>
          <Devices list={m.devices} />
        </details>
      )}
      <div className="hm-acts">
        <Act primary spins={decide.isPending && decide.variables.action === "save"} off={!kept.length || pending} onClick={() => decide.mutate({ action: "save", ...review, out })}>{t`保存画像`}</Act>
        <Act off={decide.isPending} onClick={() => decide.mutate({ action: "skip", ...review })}>{t`不保存`}</Act>
        {!m.devices?.length && <Act ghost off={decide.isPending} onClick={() => decide.mutate({ action: "ask" })}>{t`看看以前的对话`}</Act>}
      </div>
      <p className="hm-sub">{t`近期关注只说明最近在忙什么，满 30 天不再带进对话。其他各项长期有效，随时可以在个人档案里改。`}</p>
      <p className="hm-sub">{t`不保存不会改动档案。草稿仅本人可在这条对话里回看或清除。`}</p>
      <Problem error={decide.error} />
    </Panel>
  );
}

function Line({ line: l, change, locked }: { locked: boolean; line: DraftLine & { out: boolean }; change: (to: { text?: string; out?: boolean }) => void }) {
  const [shown, setShown] = useState(false);
  const old = swapped(l);
  const gone = !l.text && !!l.replaces;
  const field = useProfileField(l.text, 0, l.out || gone);
  const lead = { name: t`称呼你`, alex: t`你叫我` }[l.section as string];
  return (
    <div data-draft-line={l.section} data-out={l.out || undefined} className="hm-line">
      <div>
        {lead && <span className="approval-risk-badge ell">{lead}</span>}
        <div className="hm-line-text">
          {l.out || gone ? <p>{gone ? t`去掉「${old.join("」「")}」` : l.text}</p>
            : <textarea disabled={locked} ref={field} aria-label={t`改这一条：${l.text}`} rows={1} maxLength={l.section === "name" || l.section === "alex" ? 24 : 160} value={l.text} onChange={(e) => change({ text: e.target.value.replace(/\n/g, "") })} />}
          {!!old.length && !gone && <p className="hm-sub">{l.out ? t`原来的「${old.join("」「")}」照旧保留` : t`换掉「${old.join("」「")}」`}</p>}
        </div>
        {l.section !== "name" && l.section !== "alex" && !gone && <button type="button" aria-expanded={shown} className="btn xs ghost" onClick={() => setShown(!shown)}>{t`依据`}</button>}
        <button type="button" disabled={locked} className="ibtn sm" aria-label={l.out ? t`放回来` : t`去掉这一条`} title={l.out ? t`放回来` : t`去掉这一条`} onClick={() => change({ out: !l.out })}><Icon name={l.out ? "undo" : "x"} className="xs" /></button>
      </div>
      {shown && <Basis line={l} />}
    </div>
  );
}
