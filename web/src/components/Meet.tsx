import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Pencil, Quote, RotateCcw, X } from "lucide-react";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Link, useLocation } from "wouter";
import { meetApi, useAlex, useMeeting, type DraftLine, type Meeting, type MeetDevice } from "@/api/meet";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card } from "@/components/affect/card-clean";
import { Checkbox } from "@/components/affect/checkbox-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { AlexFace } from "@/components/AlexFace";
import { useTextDraft } from "@/lib/composer";

const quiet = "text-[12.5px] leading-relaxed text-[var(--ink-2)]";
const faint = "text-[12px] leading-relaxed text-[var(--ink-3)]";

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
  return error && <p role="alert" className="m-0 text-[12.5px] text-[var(--danger-fg)]">{error.message}</p>;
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
  return (
    <section aria-label={t`互相认识`} data-meet={m.state} className="flex items-start gap-3.5 rounded-xl border border-[var(--border)] bg-[var(--card)] px-4 py-3.5 max-sm:flex-wrap">
      <AlexFace {...alex} size={36} round />
      <div className="min-w-0 flex-1 max-sm:basis-[calc(100%-52px)]">
        <p className="m-0 text-[14px] font-semibold text-[var(--ink)]">{now ? t`互相认识` : t`你好，我是 ${alex.name}。`}</p>
        <p className={`${quiet} mt-0.5 mb-0`}>{now ?? t`先花几分钟认识一下：怎么称呼你，你喜欢怎么合作。聊的时候想先办别的事，直接说。`}</p>
        <Problem error={begin.error ?? skip.error} />
      </div>
      <div className="flex shrink-0 items-center gap-1.5 self-center max-sm:ml-auto">
        {now ? (
          <>
            <Button size="sm" variant="ghost" disabled={skip.isPending} onClick={() => skip.mutate({ action: "tuck" })}>{t`收起`}</Button>
            <Link href={`/c/${m.thread_id}`} className="text-[13px] font-medium text-[var(--working-fg)] no-underline hover:underline">{t`去看看`}</Link>
          </>
        ) : (
          <>
            <Button size="sm" variant="ghost" disabled={begin.isPending} onClick={() => skip.mutate({ action: "skip" })}>{t`先不用`}</Button>
            <Button size="sm" loading={begin.isPending} onClick={() => begin.mutate({ action: "begin" })}>{t`开始`}</Button>
          </>
        )}
      </div>
    </section>
  );
}

function Panel({ state, title, children }: { state: string; title?: ReactNode; children: ReactNode }) {
  return (
    <Card as="section" data-meet={state} aria-label={t`互相认识`} className="min-w-0 p-4">
      <div className="flex min-w-0 flex-col gap-3">
        {title && <h3 className="m-0 text-[14px] font-semibold text-[var(--ink)]">{title}</h3>}
        {children}
      </div>
    </Card>
  );
}

/** 那条对话里的下一步。同意、保存、不要，只认这里的按钮。 */
export function MeetPanel({ thread }: { thread?: string }) {
  const m = useMeeting().data;
  const box = useRef<HTMLDivElement>(null);
  const step = m?.thread_id === thread ? m?.state : undefined;
  useLayoutEffect(() => {
    if (step === "asking" || step === "draft") box.current?.scrollIntoView({ block: "nearest" });
  }, [step]);
  if (!m || !thread || m.thread_id !== thread) return null;
  const view: Partial<Record<Meeting["state"], ReactNode>> = {
    talking: <Talking />,
    asking: <Consent m={m} key={m.until} />,
    reading: <Reading m={m} />,
    writing: (
      <Panel state="writing">
        <p className={`${quiet} m-0 flex items-center gap-2`}><Spinner size={14} />{t`正在写草稿，写好放在这里。`}</p>
      </Panel>
    ),
    stuck: <Stuck />,
    draft: <Draft m={m} key={JSON.stringify(m.draft)} />,
  };
  return view[m.state] ? <div ref={box} className="min-w-0">{view[m.state]}</div> : null;
}

function Talking() {
  const decide = useDecide();
  const act = (action: string) => () => decide.mutate({ action });
  return (
    <Panel state="talking">
      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" variant="secondary" disabled={decide.isPending} onClick={act("ask")}>{t`看看以前的对话`}</Button>
        <Button size="sm" variant="secondary" disabled={decide.isPending} onClick={act("write")}>{t`写成草稿`}</Button>
        <Button size="sm" variant="ghost" disabled={decide.isPending} onClick={act("skip")}>{t`先到这里`}</Button>
      </div>
      <Problem error={decide.error} />
    </Panel>
  );
}

function Stuck() {
  const decide = useDecide();
  return (
    <Panel state="stuck" title={t`草稿没写出来`}>
      <p className={`${quiet} m-0`}>{t`聊过的都还在，可以再试一次，也可以换个模型再试。`}</p>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" loading={decide.isPending} onClick={() => decide.mutate({ action: "write" })}>{t`再试一次`}</Button>
        <Button size="sm" variant="ghost" disabled={decide.isPending} onClick={() => decide.mutate({ action: "skip" })}>{t`先到这里`}</Button>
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
      <p className={`${quiet} m-0`}>{t`每台设备上你用过的各个编程工具里的对话都会看，由 Alex 当时选中的模型来读。只看你亲手说过的话，密码、密钥和联系方式先遮住。不改任何文件，也不联网。每台写一份小结，合成草稿给你过目。`}</p>
      <div role="group" aria-label={t`看哪些设备`} className="flex flex-col gap-2">
        {devices.map((d) => (
          <Checkbox
            key={d.id}
            label={d.name}
            description={d.why}
            disabled={d.state !== "waiting"}
            checked={picked.includes(d)}
            onChange={(e) => setLeft(e.target.checked ? left.filter((id) => id !== d.id) : [...left, d.id])}
          />
        ))}
      </div>
      <div className="flex flex-wrap items-center gap-2.5">
        <span className={quiet}>{t`看多久以来的`}</span>
        <SegmentedControl
          size="sm"
          aria-label={t`看多久以来的`}
          value={days}
          onChange={setDays}
          options={[7, 30, 90].map((n) => ({ value: String(n), label: t`最近 ${n} 天` }))}
        />
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" loading={decide.isPending && decide.variables.action === "allow"} disabled={!picked.length || decide.isPending} onClick={() => decide.mutate({ action: "allow", days: +days, devices: picked.map((d) => d.id) })}>{t`可以看`}</Button>
        <Button size="sm" variant="secondary" disabled={decide.isPending} onClick={() => decide.mutate({ action: "decline" })}>{t`不用看`}</Button>
        {until && <span className={faint}>{t`${until} 前有效，不点就不看`}</span>}
      </div>
      <Problem error={decide.error} />
    </Panel>
  );
}

function readingNote(d: MeetDevice) {
  const parts = [{ waiting: t`等着开始`, reading: t`正在看`, done: t`看完了` }[d.state as string] ?? d.why ?? t`没看成`];
  const s = d.seen;
  if (s) {
    parts.push(s.total === 0 ? t`这段时间没有你说过的话` : s.lines < s.total ? t`看了 ${s.lines} 句，共 ${s.total} 句` : t`${s.total} 句，出自 ${s.talks} 段对话`);
    if (s.from) parts.push(t`只看到 ${new Date(s.from * 1000).toLocaleDateString(locale)} 以后的`);
    if (s.unread) parts.push(t`${s.unread} 段没读出来`);
    if (s.unsure) parts.push(t`${s.unsure} 条看不出是不是你写的，没有看`);
  }
  return parts.join(" · ");
}

function Devices({ list }: { list: MeetDevice[] }) {
  return (
    <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
      {list.map((d) => (
        <li key={d.id} data-meet-device={d.state} className="flex min-w-0 items-baseline gap-2 text-[13px]">
          <span className="shrink-0 font-medium text-[var(--ink)]">{d.name}</span>
          <span className={`${faint} min-w-0 flex-1`}>{readingNote(d)}</span>
          {d.thread_id && <Link href={`/c/${d.thread_id}`} className="shrink-0 text-[12px] text-[var(--working-fg)] no-underline hover:underline">{t`打开`}</Link>}
        </li>
      ))}
    </ul>
  );
}

function Reading({ m }: { m: Meeting }) {
  const decide = useDecide();
  return (
    <Panel state="reading" title={<span className="flex items-center gap-2"><Spinner size={14} />{t`正在看你以前的对话`}</span>}>
      <Devices list={m.devices ?? []} />
      <p className={`${faint} m-0`}>{t`可以接着聊别的，看完我把草稿放在这里。想停哪一台，打开它点停止。`}</p>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" variant="secondary" disabled={decide.isPending} onClick={() => decide.mutate({ action: "enough" })}>{t`不等了，先写草稿`}</Button>
        <Button size="sm" variant="ghost" disabled={decide.isPending} onClick={() => decide.mutate({ action: "skip" })}>{t`都停掉`}</Button>
      </div>
      <Problem error={decide.error} />
    </Panel>
  );
}

const same = (l: DraftLine) => JSON.stringify([l.section, l.project, l.replaces, l.text]);

function Draft({ m }: { m: Meeting }) {
  // 改到一半离开这一页、刷新，或者 Alex 又交来一份，改过的那几条都还在。
  const [stash, setStash] = useTextDraft("meet." + m.thread_id);
  const changed = JSON.parse(stash || "{}") as Record<string, { text?: string; out?: boolean }>;
  const lines = (m.draft ?? []).map((l) => ({ ...l, out: false, ...changed[same(l)] }));
  const decide = useDecide((now) => (now.state === "done" || now.state === "skipped") && setStash(""));
  const kept = lines.filter((l) => !l.out && (l.text.trim() || l.replaces));
  const count = kept.length;
  const out = (m.draft ?? []).flatMap((l, i) => (lines[i]?.out ? [l.text] : []));
  const groups = [
    [t`怎么称呼`, ["name", "alex"]],
    [t`你在做什么`, ["doing"]],
    [t`怎么合作`, ["working"]],
    [t`各项目的约定`, ["project"]],
  ] as const;
  const change = (l: DraftLine, to: { text?: string; out?: boolean }) => setStash(JSON.stringify({ ...changed, [same(l)]: { ...changed[same(l)], ...to } }));
  if (!lines.length) {
    return (
      <Panel state="draft" title={t`没有要改的`}>
        <p className={`${quiet} m-0`}>{m.again ? t`聊到的和看到的，和现在的档案都对得上。` : t`这次没有听到可以记下的。`}</p>
        <div><Button size="sm" variant="secondary" loading={decide.isPending} onClick={() => decide.mutate({ action: "skip" })}>{t`好`}</Button></div>
        <Problem error={decide.error} />
      </Panel>
    );
  }
  return (
    <Panel state="draft" title={m.again ? t`和现在的档案不一样的地方` : t`我记下的，你看对不对`}>
      <p className={`${quiet} m-0`}>{t`点一下文字就能改，不要的去掉，以后不再提。你点了保存才会写进个人档案。`}</p>
      {groups.map(([title, sections]) => {
        const rows = lines.map((l, i) => [l, i] as const).filter(([l]) => (sections as readonly string[]).includes(l.section));
        return rows.length > 0 && (
          <div key={title} className="flex flex-col gap-1">
            <h4 className="m-0 text-[12px] font-medium text-[var(--ink-3)]">{title}</h4>
            {rows.map(([l, i]) => <Line key={i} line={l} change={(to) => change(m.draft![i], to)} />)}
          </div>
        );
      })}
      {!!m.devices?.length && (
        <details className={faint}>
          <summary className="cursor-pointer">{t`看过哪些设备`}</summary>
          <div className="mt-1.5"><Devices list={m.devices} /></div>
        </details>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" loading={decide.isPending && decide.variables.action === "save"} disabled={!count || decide.isPending} onClick={() => decide.mutate({ action: "save", lines: kept.map(({ out: _, basis: __, ...l }) => l), out })}>{t`保存这 ${count} 条`}</Button>
        <Button size="sm" variant="secondary" disabled={decide.isPending} onClick={() => decide.mutate({ action: "skip", out })}>{t`都不要`}</Button>
        {!m.devices?.length && <Button size="sm" variant="ghost" disabled={decide.isPending} onClick={() => decide.mutate({ action: "ask" })}>{t`看看以前的对话`}</Button>}
      </div>
      <p className={`${faint} m-0`}>{t`存好以后，你在网页和飞书私聊里说话，我都照着做。随时能改，也能退回上一版。群里和别人那里不会提。`}</p>
      <Problem error={decide.error} />
    </Panel>
  );
}

function Line({ line: l, change }: { line: DraftLine & { out: boolean }; change: (to: { text?: string; out?: boolean }) => void }) {
  const [shown, setShown] = useState(false);
  const field = useRef<HTMLTextAreaElement>(null);
  const fit = () => {
    if (!field.current) return;
    field.current.style.height = "auto";
    field.current.style.height = `${field.current.scrollHeight}px`;
  };
  useLayoutEffect(() => {
    fit();
    window.addEventListener("resize", fit);
    return () => window.removeEventListener("resize", fit);
  }, [l.text, l.out]);
  const gone = !l.text && !!l.replaces;
  const lead = { name: t`称呼你`, alex: t`你叫我`, project: l.project }[l.section as string];
  return (
    <div data-draft-line={l.section} data-out={l.out || undefined} className="group -mx-2 rounded-lg px-2 py-1 transition-colors hover:bg-[var(--fill)] focus-within:bg-[var(--fill)]">
      <div className="flex items-start gap-2">
        {lead && <Badge size="sm" className="mt-[3px] max-w-[40%] shrink-0 truncate">{lead}</Badge>}
        <div className="min-w-0 flex-1">
          {l.out || gone ? (
            <p className={`m-0 py-0.5 text-[13.5px] leading-relaxed [overflow-wrap:anywhere] ${l.out ? "text-[var(--ink-3)] line-through" : "text-[var(--ink)]"}`}>{gone ? t`去掉「${l.replaces ?? ""}」` : l.text}</p>
          ) : (
            <textarea
              ref={field}
              aria-label={t`改这一条：${l.text}`}
              rows={1}
              maxLength={l.section === "name" || l.section === "alex" ? 24 : 160}
              value={l.text}
              onChange={(e) => change({ text: e.target.value.replace(/\n/g, "") })}
              className="m-0 block w-full resize-none overflow-hidden rounded border-0 bg-transparent p-0 py-0.5 text-[13.5px] leading-relaxed text-[var(--ink)] outline-none"
            />
          )}
          {l.replaces && !gone && !l.out && <p className={`${faint} m-0`}>{t`换掉「${l.replaces}」`}</p>}
        </div>
        <Pencil aria-hidden className="mt-1.5 size-3 shrink-0 text-[var(--ink-3)] opacity-0 transition-opacity group-hover:opacity-60 max-md:hidden" strokeWidth={1.75} />
        {!!l.basis?.length && (
          <button type="button" aria-expanded={shown} onClick={() => setShown(!shown)} className="mt-0.5 inline-flex shrink-0 items-center gap-1 rounded px-1 py-0.5 text-[12px] text-[var(--ink-3)] hover:text-[var(--ink)]">
            <Quote className="size-3" strokeWidth={1.75} />{t`依据`}
          </button>
        )}
        <IconButton size="sm" label={l.out ? t`放回来` : t`去掉这一条`} onClick={() => change({ out: !l.out })} icon={l.out ? <RotateCcw className="size-3.5" strokeWidth={1.75} /> : <X className="size-3.5" strokeWidth={1.75} />} />
      </div>
      {shown && (
        <ul className="m-0 mt-1 mb-1 flex list-none flex-col gap-1 border-l-2 border-[var(--border)] p-0 pl-2.5">
          {!!l.times && l.times > 1 && <li className={faint}>{t`在 ${l.times} 段对话里说过`}</li>}
          {l.basis?.map((b, i) => (
            <li key={i} className={quiet}>
              「{b.quote}」<span className="text-[var(--ink-3)]">{" "}{[b.date, b.device, b.project].filter(Boolean).join(" · ")}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
