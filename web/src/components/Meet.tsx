import { useProfileField } from "@/lib/useProfileField";
import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { useLocation } from "wouter";
import { Undo2, X } from "lucide-react";
import { api } from "@/api/client";
import { useOwnerPage } from "@/api/webAccess";
import { Basis, Facets, PortraitReview, readingNote, swapped } from "./MeetPortrait";
import { FACETS, linesIn } from "@/lib/facets";
import { meetApi, useAlex, useMeeting, useMeetingHistory, type DraftLine, type Meeting, type MeetDevice } from "@/api/meet";
import { Flex, Stack, Text, Title } from "@/components/kit/layout";
import { AlexFace } from "@/components/AlexFace";
import { useTextDraft } from "@/lib/composer";
import { Button, Go, IconButton, Jump, Spinner } from "@/components/kit/button";
import { Checkbox, Chips } from "@/components/kit/form";
import { Fold, Panel } from "@/components/kit/parts";
import { Textarea } from "@/components/ui/textarea";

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
  return error && <Text size="xs" tone="bad" role="alert" block>{error.message}</Text>;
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
    <Flex as="section" wrap aria-label={t`互相认识`} data-meet={m.state} className="kit k-next w-full gap-3 p-3.5">
      <AlexFace {...alex} size={36} round tile />
      <Stack className="flex-1 basis-60 gap-0.5">
        <Text strong>{now ? t`互相认识` : t`你好，我是 ${alex.name}。`}</Text>
        <Text size="xs" tone="soft">{now ?? t`先花几分钟认识一下：怎么称呼你，你喜欢怎么合作。聊的时候想先办别的事，直接说。`}</Text>
        {problem && <Text size="xs" tone="bad" role="alert">{problem.message}</Text>}
      </Stack>
      <Flex>
        {now ? (
          <>
            <Button variant="ghost" disabled={skip.isPending} onClick={() => skip.mutate({ action: "tuck" })}>{t`收起`}</Button>
            <Go variant="primary" to={`/c/${m.thread_id}`}>{t`去看看`}</Go>
          </>
        ) : (
          <>
            <Button variant="ghost" disabled={begin.isPending} onClick={() => skip.mutate({ action: "skip" })}>{t`先不用`}</Button>
            <Button variant="primary" loading={begin.isPending} onClick={() => begin.mutate({ action: "begin" })}>{t`开始`}</Button>
          </>
        )}
      </Flex>
    </Flex>
  );
}

/** One step of it. The heading says what this is, and what can be done about it stands below. */
function Step({ state, title, note, error, acts, children }: { state: string; title?: ReactNode; note?: ReactNode; error?: Error | null; acts?: ReactNode; children?: ReactNode }) {
  return <Panel label={t`互相认识`} hooks={{ "data-meet": state }} title={title && <Title level={3}>{title}</Title>} note={note} foot={acts}>{(children || error) && <Stack className="gap-3">{children}<Problem error={error ?? null} /></Stack>}</Panel>;
}

/** 一排按钮里的一个。正在办的转着，别的先不能按。 */
function Act({ primary, ghost, spins, off, onClick, children }: { primary?: boolean; ghost?: boolean; spins?: boolean; off?: boolean; onClick: () => void; children: ReactNode }) {
  return <Button variant={primary ? "primary" : ghost ? "ghost" : "secondary"} loading={spins} disabled={off} onClick={onClick}>{children}</Button>;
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
    return <Text size="xs" tone="soft" block className="companion-vrow">{t`旧版没有保留这次草稿，仍可回看对话原文。`}</Text>;
  const view: Partial<Record<Meeting["state"], ReactNode>> = {
    talking: <Talking />,
    asking: <Consent m={m} key={m.until} />,
    reading: <Reading m={m} />,
    writing: <Step state="writing" title={<Flex><Spinner />{t`正在写草稿，写好放在这里。`}</Flex>} />,
    stuck: <Stuck />,
    draft: <Draft m={m} key={JSON.stringify(m.draft)} />,
  };
  return view[m.state] ? <div ref={box} data-line="meet" className="companion-vrow kit">{view[m.state]}</div> : null;
}

function Talking() {
  const decide = useDecide();
  const act = (action: string) => () => decide.mutate({ action });
  return (
    <Step state="talking" error={decide.error} acts={<>
      <Act off={decide.isPending} onClick={act("ask")}>{t`看看以前的对话`}</Act>
      <Act off={decide.isPending} onClick={act("write")}>{t`写成草稿`}</Act>
      <Act ghost off={decide.isPending} onClick={act("skip")}>{t`先到这里`}</Act>
    </>} />
  );
}

function Stuck() {
  const decide = useDecide();
  return (
    <Step state="stuck" error={decide.error} title={t`草稿没写出来`} note={t`聊过的都还在，可以再试一次，也可以换个模型再试。`} acts={<>
      <Act primary spins={decide.isPending} onClick={() => decide.mutate({ action: "write" })}>{t`再试一次`}</Act>
      <Act ghost off={decide.isPending} onClick={() => decide.mutate({ action: "skip" })}>{t`先到这里`}</Act>
    </>} />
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
    <Step state="asking" error={decide.error} title={t`要不要让我看看你以前和编程工具的对话？`}
      note={t`每台设备上你用过的各个编程工具里的对话都会看，还有你在这里跟 Alex 说过的话，由 Alex 当时选中的模型来读。先分清哪些是你说的，别的 Agent 和程序发的不算。密码、密钥和联系方式先遮住。不改任何文件，也不联网。每台写一份小结，合成草稿给你过目。`}
      acts={<>
        <Act primary spins={decide.isPending && decide.variables.action === "allow"} off={!picked.length || decide.isPending} onClick={() => decide.mutate({ action: "allow", days: +days, devices: picked.map((d) => d.id) })}>{t`可以看`}</Act>
        <Act off={decide.isPending} onClick={() => decide.mutate({ action: "decline" })}>{t`不用看`}</Act>
        {until && <Text size="xs" tone="faint">{t`${until} 前有效，不点就不看`}</Text>}
      </>}>
      <Stack role="group" aria-label={t`看哪些设备`} className="gap-2">
        {devices.map((d) => (
          <Flex as="label" key={d.id} className="items-start text-sm">
            <span className="flex h-[1lh] items-center"><Checkbox label={[d.name, d.why].filter(Boolean).join(" · ")} disabled={d.state !== "waiting"} checked={picked.includes(d)} onChange={(on) => setLeft(on ? left.filter((id) => id !== d.id) : [...left, d.id])} /></span>
            <span>{d.name}{d.why && <Text size="xs" tone="soft" block>{d.why}</Text>}</span>
          </Flex>
        ))}
      </Stack>
      <Flex wrap><Text size="xs" tone="soft">{t`看多久以来的`}</Text><Chips label={t`看多久以来的`} value={days} onChange={setDays} of={[7, 30, 90].map((n) => ({ value: String(n), label: t`最近 ${n} 天` }))} /></Flex>
    </Step>
  );
}

const Devices = ({ list }: { list: MeetDevice[] }) => (
  <Stack as="ul" className="gap-1.5">
    {list.map((d) => (
      <Flex as="li" key={d.id} data-meet-device={d.state} className="items-baseline text-sm">
        <Text strong className="shrink-0">{d.name}</Text>
        <Text size="xs" tone="soft" className="flex-1">{readingNote(d)}</Text>
        {d.thread_id && <Jump to={`/c/${d.thread_id}`} className="shrink-0 text-xs">{t`打开`}</Jump>}
      </Flex>
    ))}
  </Stack>
);

function Reading({ m }: { m: Meeting }) {
  const decide = useDecide();
  return (
    <Step state="reading" error={decide.error} title={<Flex><Spinner />{t`正在看你以前的对话`}</Flex>} note={t`可以接着聊别的，看完我把草稿放在这里。想停哪一台，打开它点停止。`} acts={<>
      <Act off={decide.isPending} onClick={() => decide.mutate({ action: "enough" })}>{t`不等了，先写草稿`}</Act>
      <Act ghost off={decide.isPending} onClick={() => decide.mutate({ action: "skip" })}>{t`都停掉`}</Act>
    </>}>
      <Devices list={m.devices ?? []} />
    </Step>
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
  if (!lines.length)
    return <Step state="draft" error={decide.error} title={t`没有要改的`} note={m.again ? t`聊到的和看到的，和现在的档案都对得上。` : t`这次没有听到可以记下的。`}
      acts={<Act spins={decide.isPending} onClick={() => decide.mutate({ action: "skip", ...review })}>{t`好`}</Act>} />;
  return (
    <Step state="draft" error={decide.error} title={m.again ? t`更新后的个人画像` : t`我记下的，你看对不对`} note={t`这是草稿。每条都能直接改，不像你的就去掉，点「依据」看原话。`} acts={<>
      <Act primary spins={decide.isPending && decide.variables.action === "save"} off={!kept.length || pending} onClick={() => decide.mutate({ action: "save", ...review, out })}>{t`保存画像`}</Act>
      <Act off={decide.isPending} onClick={() => decide.mutate({ action: "skip", ...review })}>{t`不保存`}</Act>
      {!m.devices?.length && <Act ghost off={decide.isPending} onClick={() => decide.mutate({ action: "ask" })}>{t`看看以前的对话`}</Act>}
    </>}>
      {profile.error && m.again && <Problem error={profile.error} />}
      <Stack className="gap-4"><Facets lines={lines} row={(l, i) => <Line key={i} line={l} locked={pending} change={(to) => change(m.draft![i]!, to)} />} /></Stack>
      <Stack className="items-start">
        {!!left.length && <Fold name={t`现在的档案里还有 ${left.length} 条，保存后照旧保留`}><Stack className="gap-1 pb-2">{left.map((line, i) => <Text size="xs" tone="soft" block key={i}>{line}</Text>)}</Stack></Fold>}
        {!!m.devices?.length && <Fold name={t`看过哪些设备`}><Devices list={m.devices} /></Fold>}
      </Stack>
      <Text size="xs" tone="soft" block>{t`近期关注只说明最近在忙什么，满 30 天不再带进对话。其他各项长期有效，随时可以在个人档案里改。`}{t`不保存不会改动档案。草稿仅本人可在这条对话里回看或清除。`}</Text>
    </Step>
  );
}

function Line({ line: l, change, locked }: { locked: boolean; line: DraftLine & { out: boolean }; change: (to: { text?: string; out?: boolean }) => void }) {
  const [shown, setShown] = useState(false);
  const old = swapped(l);
  const gone = !l.text && !!l.replaces;
  const field = useProfileField(l.text, 2, l.out || gone);
  const lead = { name: t`称呼你`, alex: t`你叫我` }[l.section as string];
  return (
    <Stack data-draft-line={l.section} data-out={l.out || undefined} className="gap-1.5">
      <Flex className="items-start gap-1.5">
        {lead && <Text size="xs" tone="soft" className="w-12 shrink-0 leading-8">{lead}</Text>}
        <Stack className="flex-1 gap-0.5">
          {l.out || gone ? <Text block tone="faint" className={"py-1.5 leading-5 wrap-anywhere" + (l.out ? " line-through" : "")}>{gone ? t`去掉「${old.join("」「")}」` : l.text}</Text>
            : <Textarea disabled={locked} ref={field} aria-label={t`改这一条：${l.text}`} rows={1} maxLength={l.section === "name" || l.section === "alex" ? 24 : 160} value={l.text} onChange={(e) => change({ text: e.target.value.replace(/\n/g, "") })} className="min-h-0 resize-none px-2 py-1.5 leading-5" />}
          {!!old.length && !gone && <Text size="xs" tone="soft" block>{l.out ? t`原来的「${old.join("」「")}」照旧保留` : t`换掉「${old.join("」「")}」`}</Text>}
        </Stack>
        {l.section !== "name" && l.section !== "alex" && !gone && <Button aria-expanded={shown} variant="ghost" onClick={() => setShown(!shown)}>{t`依据`}</Button>}
        <IconButton disabled={locked} label={l.out ? t`放回来` : t`去掉这一条`} icon={l.out ? <Undo2 /> : <X />} onClick={() => change({ out: !l.out })} />
      </Flex>
      {shown && <Basis line={l} />}
    </Stack>
  );
}
