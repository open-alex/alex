import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { BookOpen, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { useLocation } from "wouter";
import { api, type KnowledgeEntry } from "@/api/client";
import { Button, Jump } from "@/components/kit/button";
import { Find, Pick } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Markdown } from "@/components/kit/markdown";
import { Detail, Filter, Labeled, Sec, Split, Tools } from "@/components/kit/page";
import { Empty, Facts, Menu, Row, Tag, type Tone } from "@/components/kit/parts";
import { usePhone } from "@/components/look/Look";
import { clockTime } from "@/lib/workStatus";
import { useDoing } from "@/components/kit/useDoing";
import { fromTemplate, useAsk } from "./dialogs";
import { archivedFrom, canJoinProfile, finds, pointKinds, pointStates, projectOf, reach, reviewOf, saidAt, seenBy, sourceOf, undecided, useAt, useKeep, versionsOf, type Item, type Knowledge, type Point } from "./records";
import { Gist, Missing, plain, Question, Said } from "./Wishes";

const GROUPS: [id: string, name: string][] = [["memory", t`记忆`], ["doc", t`文档`], ["talk", t`从对话提取`], ["archive", t`归档`], ["shared", t`共享`]];
const soon = (d?: KnowledgeEntry) => d?.status === "active" && !!d.valid_until && Date.parse(d.valid_until) - Date.now() < 7 * 86_400_000;

export function Library({ data }: { data: Knowledge }) {
  const at = useAt(), phone = usePhone(), ask = useAsk(), [word, setWord] = useState("");
  const kind = at.q.get("kind") ?? "", project = at.q.get("project") ?? "", on = { kind, project }, n = Number(!!kind) + Number(!!project);
  const narrow = (to: Partial<typeof on>) => at.go("", { view: "all", ...on, ...to }, true);
  const projects = [...new Map(data.items.map((it) => it.point).filter((p) => p && projectOf(p)).map((p) => [projectOf(p!)!, p!.Project])).entries()];
  const list = data.items.filter((it) => (!kind || it.group === kind) && (!project || (it.point && projectOf(it.point) === project)) && finds(word, it));
  // 平时只列还会用上的。做完的事写成的结论，搜到了、点名要看，或者只有它们的时候才列。
  const kept = list.filter((it) => it.group !== "archive"), done = list.length - kept.length, rows = kind || !kept.length ? list : word ? [...kept, ...list.filter((it) => it.group === "archive")] : kept;
  const other = data.all.find((d) => d.id === at.id) ?? data.said.find((p) => p.ID === at.id);
  const chosen = data.items.find((it) => it.id === at.id), now = chosen ?? (at.id ? undefined : rows[0]);
  const row = (it: Item) => (
    <Row key={it.id} title={it.title} time={it.entry?.status === "expired" ? t`已过期` : it.entry?.asks_public ? t`等你确认` : it.kind} note={plain(it.text)} current={it.id === now?.id} onOpen={() => at.go(it.id, { ...on, view: null })} hooks={{ "data-knowledge": it.group }} />
  );
  const first = (
    <Empty icon={<BookOpen />} title={t`还没有知识`} note={t`记下以后还用得上的：项目约定、做法、参考资料。你的称呼和偏好在设置里单独管。`}
      action={<><Button icon={<Plus />} onClick={() => ask({ what: "add" })}>{t`记第一条`}</Button><Button variant="ghost" onClick={() => ask(fromTemplate)}>{t`用检查清单模板开始`}</Button></>} />
  );
  return (
    <Split open={!!at.id} back={t`全部知识`} onBack={() => at.go("", { view: "all", ...on })}
      tools={<Tools pane>
        <Find grow hint={t`搜知识、项目或原话`} value={word} onChange={setWord} />
        <Filter n={n} onClear={() => narrow({ kind: "", project: "" })}>
          <Labeled name={t`类型`}><Pick label={t`类型`} value={kind} onChange={(to) => narrow({ kind: to })} of={[{ value: "", label: t`全部类型` }, ...GROUPS.map(([value, label]) => ({ value, label }))]} /></Labeled>
          {projects.length > 0 && <Labeled name={t({ message: "项目", context: "表单" })}><Pick label={t({ message: "项目", context: "表单" })} value={project} onChange={(to) => narrow({ project: to })} of={[{ value: "", label: t`全部项目` }, ...projects.map(([value, label]) => ({ value, label }))]} /></Labeled>}
        </Filter>
      </Tools>}
      list={<><Missing data={data} />{rows.length ? rows.map(row) : data.items.length ? <Text size="xs" tone="faint" className="px-2 py-1.5">{t`没有找到，换个词试试`}</Text> : phone ? first : <Text size="xs" tone="faint" className="px-2 py-1.5">{t`还没有记下的`}</Text>}
        {rows === kept && done > 0 && <Stack className="mt-3 items-start px-2"><Text size="xs" tone="faint">{t`做完的事留下的 ${done} 条不列在这里`}</Text><Button variant="ghost" className="-ml-2" onClick={() => narrow({ kind: "archive" })}>{t`看归档`}</Button></Stack>}</>}
      detail={now?.entry ? <Entry key={now.id} entry={now.entry} data={data} /> : now?.point ? <Extract key={now.id} point={now.point} data={data} />
        : other && "ID" in other ? <Extract key={other.ID} point={other} data={data} />
        : at.id ? <Empty title={t`这一条不在了`} note={t`可能已经忘记或被替换。`} action={<Button onClick={() => at.go("", { view: "all" })}>{t`看全部知识`}</Button>} />
        : !data.items.length && !phone ? first : null} />
  );
}

function Entry({ entry: d, data }: { entry: KnowledgeEntry; data: Knowledge }) {
  const at = useAt(), ask = useAsk(), keep = useKeep(), { busy, run } = useDoing(), [, navigate] = useLocation();
  const old = versionsOf(d, data.all).length, from = archivedFrom(d), version = data.patrol.data?.review_version ?? 0;
  const review = reviewOf(d, data.patrol.data), used = review.action === "accept", mine = !!data.patrol.data && canJoinProfile(d);
  const settings = useQuery({ queryKey: ["personalSettings"], queryFn: api.settings, retry: false, gcTime: 0, enabled: used });
  const wish = data.wishes.find((w) => w.kind !== "point" && w.kind !== "same" && w.entry.id === d.id);
  const [tone, state]: [Tone, string] = d.status === "expired" ? ["warn", t`已过期`] : soon(d) ? ["warn", t`快到期`] : ["good", t`正在使用`];
  const decide = (action: "accept" | "revoke" | "dismiss", done: string) => run(() => keep.review(d, action, version), done);
  const links = (d.links ?? []).map((l) => data.items.find((it) => it.id === l.target)).filter((it) => !!it);
  return (
    <Detail title={d.title}
      facts={<Flex wrap className="gap-x-4 gap-y-1 text-xs"><Tag tone={tone}>{state}</Tag><Facts of={[[t`类型`, d.shared ? t`共享` : GROUPS.find(([id]) => id === d.kind)?.[1] ?? t`文档`], [t`谁能看`, seenBy(d)], [t`版本`, old + 1], [t`有效至`, d.valid_until && clockTime(d.valid_until)]]} /></Flex>}
      acts={<>{d.editable && <Button onClick={() => ask({ what: "correct", entry: d })}>{t`纠正`}</Button>}<Menu items={[
        mine && !used && { label: t`放进我的画像`, disabled: busy, onSelect: () => decide("accept", t`已放进我的画像`) },
        mine && used && { label: t`移出我的画像`, disabled: busy, onSelect: () => decide("revoke", t`已移出画像，记忆还在`) },
        d.status === "active" && d.visibility === 0 && { label: t`改回私密`, disabled: busy, onSelect: () => run(() => keep.change(d, "keep"), t`已改回私密，只有你查得到`) },
        d.editable && { label: t`更新有效期`, onSelect: () => ask({ what: "expire", entry: d }) },
        old > 0 && { label: t`查看历史版本`, onSelect: () => ask({ what: "versions", entry: d }) },
        d.editable && { label: t`忘记`, danger: true, divider: true, onSelect: () => ask({ what: "forget", entry: d }) },
      ]} /></>}>
      {wish && <Question of={wish} expected={version} />}
      <Stack className="gap-3">
        <Markdown data-knowledge-body>{d.content}</Markdown>
        {!!d.words?.length && <Text size="xs" tone="faint" className="[overflow-wrap:anywhere]" data-knowledge-words>{t`搜这些词也找得到：${d.words.join("、")}`}</Text>}
      </Stack>
      <Sec name={t`从哪来`}>
        {from && <Row title={t`原来的事项`} note={t`目标、经过和验收都在那里`} onOpen={() => navigate(from.mission)} />}
        {from?.reply && <Row title={t`原回复`} note={t`写成这一条所依据的那句回答`} onOpen={() => navigate(from.reply)} />}
        {!from && <Row title={sourceOf(d)} value={clockTime(d.updated)} />}
        {old > 0 && <Row title={t`历史版本`} note={t`改过 ${old} 次，能对照也能退回`} onOpen={() => ask({ what: "versions", entry: d })} />}
      </Sec>
      <Sec name={t`用在哪`}>
        <Row title={used ? t`你自己的所有对话` : t`问到相关的事时`} note={d.visibility === 0 ? t`群里的同事问到时，Alex 也能拿这一条回答` : d.shared ? t`你的所有 Agent 都查得到` : t`只有你查得到`} />
        {review.suggested && (
          <Row title={t`我的画像`} hooks={{ "data-profile": review.action ?? "new" }}
            note={used && settings.data && !settings.data.on ? <Text size="xs" tone="warn">{t`已放进画像，但个人档案关着。`}<Jump to="/settings?section=scope">{t`去打开`}</Jump></Text>
              : review.due ? t`到复核日期了，核对一下现在还是不是这样` : used && review.next ? t`已确认，下次复核 ${clockTime(review.next)}` : review.action === "later" && review.next ? t`已延后至 ${clockTime(review.next)}` : review.action === "dismiss" ? t`已驳回，原记忆还在` : review.action === "revoke" ? t`已移出，原记忆还在` : t`等你确认`}
            control={used && !review.due ? [<Button key="out" disabled={busy} onClick={() => decide("revoke", t`已移出画像，记忆还在`)}>{t`移出`}</Button>]
              : !wish && [<Button key="in" disabled={busy} onClick={() => decide("accept", t`已放进我的画像`)}>{t`确认加入`}</Button>, review.action === "later" && <Button key="no" disabled={busy} onClick={() => decide("dismiss", t`已驳回，原记忆还在`)}>{t`驳回`}</Button>] || []} />
        )}
      </Sec>
      {links.length > 0 && <Sec name={t`相关`}>{links.map((it) => <Row key={it.id} title={it.title} note={<Gist>{it.text}</Gist>} value={it.kind} onOpen={() => at.go(it.id)} />)}</Sec>}
    </Detail>
  );
}

/** 从对话提取的一条。忽略的、替代的也能从提取记录里打开看。 */
function Extract({ point: p, data }: { point: Point; data: Knowledge }) {
  const ask = useAsk(), [, navigate] = useLocation(), wish = data.wishes.find((w) => w.id === p.ID), project = projectOf(p);
  return (
    <Detail title={p.Subject || p.Text} facts={<Flex wrap className="gap-x-4 gap-y-1 text-xs"><Tag tone={p.State === "active" ? "good" : undecided(p) ? "warn" : "faint"}>{p.State === "active" ? t`正在使用` : pointStates[p.State]}</Tag><Facts of={[[t`类型`, pointKinds[p.Kind]], [t`谁能看`, t`私密`], [t`来自`, p.Product ? t`从成果提取` : t`从对话提取`]]} /></Flex>}
      acts={<>{p.State === "active" && <Button onClick={() => ask({ what: "correctPoint", point: p })}>{t`纠正`}</Button>}<Menu items={[{ label: t`看原话`, onSelect: () => navigate(saidAt(p)) }, { label: t`忘记`, danger: true, divider: true, onSelect: () => ask({ what: "forgetPoint", point: p }) }]} /></>}>
      {wish && <Question of={wish} />}
      <Markdown data-knowledge-body>{p.Text}</Markdown>
      <Said point={p} all={data.said} />
      <Sec name={t`用在哪`}>
        <Row title={p.State === "active" ? reach(p) : t`现在不用它`} note={p.State === "active" ? p.Kind === "preference" ? t`每次开对话都会带上` : t`说到相关的事时会带上` : undefined} onOpen={project ? () => navigate(`/projects/${project}?tab=know`) : undefined} opens={project ? t`打开项目 ${p.Project}` : undefined} />
        {p.Used && <Row title={t`上次引用`} value={clockTime(p.Used)} />}
      </Sec>
    </Detail>
  );
}

export function Bin({ data }: { data: Knowledge }) {
  const at = useAt(), phone = usePhone(), ask = useAsk(), keep = useKeep(), { busy, run } = useDoing();
  const list = data.gone, now = list.find((d) => d.id === at.id) ?? list[0], open = !!at.id && !!now;
  const none = <Empty icon={<Trash2 />} title={t`回收区是空的`} note={t`忘记的知识在这里留 24 小时，之后自动清掉。`} />;
  const back = (d: KnowledgeEntry) => run(async () => { await keep.change(d, "restore"); at.go(d.id); }, t`已恢复，下一轮就能用`);
  return (
    <Split open={open} back={t`回收区`} onBack={() => at.go("", { view: "bin" })}
      list={list.length
        ? <Stack className="pt-1.5">{list.map((d) => <Row key={d.id} title={d.title} time={d.expires && t`留到 ${clockTime(d.expires)}`} note={d.shared ? t`共享` : sourceOf(d)} current={d.id === now?.id} onOpen={() => at.go(d.id, { view: "bin" })} />)}<Text size="xs" tone="faint" className="px-2 pt-3">{t`24 小时内能恢复，之后自动清掉`}</Text></Stack>
        : phone ? none : <Text size="xs" tone="faint" className="px-2 py-3">{t`没有忘记的`}</Text>}
      detail={now ? (
        <Detail key={now.id} title={now.title} facts={<Facts of={[[t`可恢复至`, now.expires && clockTime(now.expires)], [t`恢复以后`, t`谁能看和原来一样`]]} />}
          acts={<><Button loading={busy} onClick={() => back(now)}>{t`撤销忘记`}</Button><Menu items={[{ label: t`彻底清理`, danger: true, onSelect: () => ask({ what: "purge", entry: now }) }]} /></>}>
          <Text tone="soft">{t`对话里已经不再用它。内容要恢复以后才看得到。`}</Text>
        </Detail>
      ) : !phone && none} />
  );
}
