import { t } from "@lingui/core/macro";
import { Check } from "lucide-react";
import { useLocation } from "wouter";
import type { KnowledgeEntry } from "@/api/client";
import { Button, Jump } from "@/components/kit/button";
import { Flex, Prose, Stack, Text, Title } from "@/components/kit/layout";
import { Markdown } from "@/components/kit/markdown";
import { Detail, Pager, Sec, Split } from "@/components/kit/page";
import { Empty, Facts, Group, Mark, Menu, Panel, Row, type MenuEntry } from "@/components/kit/parts";
import { usePhone } from "@/components/look/Look";
import { when } from "@/components/shell/twigs";
import { isUnread, Unread } from "@/components/Unread";
import { clockTime } from "@/lib/workStatus";
import { useDoing } from "@/components/kit/useDoing";
import { useAsk } from "./dialogs";
import { reach, saidAt, toCorrect, undecided, useAt, useKeep, type Item, type Knowledge, type Point, type Wish } from "./records";

const ask = (id: string) => ({ view: "ask", ask: id });
/** 每一件要问的那句话，和答应以后会怎样。 */
function question(w: Wish): [ask: string, why: string] {
  if (w.kind === "public") return [t`同意给群里的人看吗？`, t`同意以后，群里的同事问到时 Alex 可以拿这段内容回答。现在只有你查得到。`];
  if (w.kind === "profile") return [t`这句说得对吗？`, t`确认以后，你自己的对话都会带上它。和你手填的档案不一样时，以手填的为准。`];
  if (w.kind === "same") return [t`留哪一条？`, t`同一个名字记了不同的内容。没定之前，用最新的一条。`];
  if (w.kind === "old") return [t`还用得上吗？`, t`有效期已过，不再带进对话，内容还留着。`];
  const p = w.point, where = p.Kind === "preference" ? t`你自己的对话都会带上这一条。` : p.Local || !p.Project ? t`只在原来那条对话里用。` : t`「${p.Project}」里的相关对话都会带上这一条。`;
  return [p.State === "conflict" ? t`和记过的不一样，换成这条吗？` : p.Kind === "preference" ? t`这是你一贯的要求吗？` : p.Kind === "requirement" ? t`要当成这个项目的要求吗？` : t`要记下来吗？`, where];
}

/** 一件事的几种答法：最要紧的在最前，行里也用它。 */
export function useAnswers() {
  const keep = useKeep(), open = useAsk(), { run, busy, doing } = useDoing(), [, navigate] = useLocation();
  const of = (w: Wish, expected = 0): { main: [string, () => void]; also: [string, () => void][]; menu: MenuEntry[] } => {
    if (w.kind === "point") {
      const p = w.point;
      return {
        main: [p.Kind === "preference" ? t`确认为全局偏好` : t`采用`, () => run(() => keep.point(p, "accept"), t`已采用`, w.id)],
        also: [[t`纠正`, () => open({ what: "correctPoint", point: p })], [t`忽略`, () => run(() => keep.point(p, "dismiss"), t`已忽略，提取记录里还能翻到`, w.id)]],
        menu: [{ label: t`看原话`, onSelect: () => navigate(saidAt(p)) }, { label: t`忘记`, danger: true, divider: true, onSelect: () => open({ what: "forgetPoint", point: p }) }],
      };
    }
    const d = w.entry, decide = (action: Parameters<typeof keep.review>[1], done: string) => () => run(() => keep.review(d, action, expected), done, w.id);
    if (w.kind === "public") return { main: [t`同意对外`, () => open({ what: "publish", entry: d })], also: [[t`保持私密`, () => run(() => keep.change(d, "keep"), t`仍是私密，只有你查得到`, w.id)]], menu: [] };
    if (w.kind === "profile") return { main: [t`确认加入画像`, decide("accept", t`已放进我的画像`)], also: [[t`改写`, () => open({ what: "correct", entry: d })], [t`延后七天`, decide("later", t`七天后再问你`)]], menu: [{ label: t`驳回`, note: t`只是不放进画像，记忆还在`, onSelect: decide("dismiss", t`已驳回，原记忆还在`) }] };
    if (w.kind === "same") return { main: [t`保留新的`, () => open({ what: "older", older: w.older })], also: [[t`改写成一条`, () => open({ what: "correct", entry: d })]], menu: [] };
    return { main: [t`更新有效期`, () => open({ what: "expire", entry: d })], also: [[t`忘记`, () => open({ what: "forget", entry: d })]], menu: [{ label: t`纠正`, onSelect: () => open({ what: "correct", entry: d }) }] };
  };
  return { of, busy, doing };
}

/** 抬起来的那一块：问什么、为什么、怎么答。在知识的正文里也用它。 */
export function Question({ of: w, expected }: { of: Wish; expected?: number }) {
  const answers = useAnswers(), [title, note] = question(w), { main, also, menu } = answers.of(w, expected);
  return (
    <Panel tone="warn" title={title} note={note} foot={<>
      <Button variant="primary" loading={answers.doing === w.id} onClick={main[1]}>{main[0]}</Button>
      {also.map(([name, act]) => <Button key={name} disabled={answers.busy} onClick={act}>{name}</Button>)}
      <Menu label={t`其他处理`} items={menu} />
    </>} />
  );
}

export function Wishes({ data }: { data: Knowledge }) {
  const at = useAt(), phone = usePhone(), open = useAsk(), answers = useAnswers(), expected = data.patrol.data?.review_version;
  const list = data.wishes, asked = at.q.get("ask"), now = list.find((w) => w.id === asked) ?? list[0], n = now ? list.indexOf(now) : -1;
  const row = (w: Wish) => {
    const [name, act] = answers.of(w, expected).main;
    return <Row key={w.id} title={w.title} note={`${w.from} · ${when(Date.parse(w.at))}`} current={w.id === now?.id} onOpen={() => at.go("", ask(w.id))} hooks={{ "data-wish": w.kind }} control={[<Button key="go" variant="ghost" loading={answers.doing === w.id} onClick={act}>{name}</Button>]} />;
  };
  const group = (name: string, rows: Wish[]) => !!rows.length && <Group name={name} count={rows.length} lead={<Mark tone="warn" />}>{rows.map(row)}</Group>;
  const none = <Empty icon={<Check />} title={t`没有要你确认的`} note={t`从对话里提取的、要给别人看的、说法对不上的，都会先在这里问你。`} />;
  return (
    <Split open={!!asked && !!now} back={t`待你确认`} onBack={() => at.go("", { view: "ask" })}
      list={<Stack className="pt-1.5">
        {group(t`要不要记下来`, list.filter((w) => !toCorrect(w)))}
        {group(t`记过的要更正`, list.filter(toCorrect))}
        {!list.length && (phone ? none : <Text size="xs" tone="faint" className="px-2 py-1.5">{t`都处理完了`}</Text>)}
        <Missing data={data} />
        {data.noSource.length > 0 && <Row title={<Text tone="soft">{t`有 ${data.noSource.length} 条缺少来源`}</Text>} onOpen={() => open({ what: "nosource" })} />}
      </Stack>}
      detail={now ? (
        <Detail key={now.id} title={now.title} facts={<Facts of={[[t`来自`, now.from], [t`时间`, clockTime(now.at)]]} />}
          nav={<Pager at={n + 1} of={list.length} onPrev={n > 0 ? () => at.go("", ask(list[n - 1]!.id)) : undefined} onNext={n < list.length - 1 ? () => at.go("", ask(list[n + 1]!.id)) : undefined} />}>
          <Question of={now} expected={expected} />
          <About wish={now} data={data} />
        </Detail>
      ) : !phone && none} />
  );
}

/** 有一份没读到时说一声，别让人以为就这些。 */
export function Missing({ data }: { data: Knowledge }) {
  const off = [data.points, data.patrol].filter(isUnread);
  return !!off.length && <Flex className="px-2"><Unread of={off} /><Text size="xs" tone="faint">{t`有一部分`}</Text></Flex>;
}

const Part = ({ name, children }: { name: string; children: React.ReactNode }) => <Stack as="section" className="gap-1.5" aria-label={name}><Title level={3}>{name}</Title>{children}</Stack>;
/** 定之前要看的：内容、依据、定了以后，和相近的。 */
function About({ wish: w, data }: { wish: Wish; data: Knowledge }) {
  const open = useAsk(), at = useAt();
  if (w.kind === "same") {
    const one = (d: KnowledgeEntry, now: boolean) => (
      <Sec key={d.id} bare name={now ? t`${clockTime(d.updated)} 记的，现在用这条` : t`${clockTime(d.updated)} 记的`} acts={<Flex className="gap-1.5"><Button onClick={() => open({ what: "correct", entry: d })}>{t`纠正`}</Button><Button onClick={() => open({ what: "forget", entry: d })}>{t`忘记`}</Button></Flex>}>
        <Markdown data-knowledge-body>{d.content}</Markdown>
      </Sec>
    );
    return <>{one(w.entry, true)}{w.older.map((d) => one(d, false))}</>;
  }
  const point = w.kind === "point" ? w.point : undefined;
  return (
    <>
      <Part name={w.kind === "public" ? t`会给出去的内容` : point ? t`会记下的内容` : t`内容`}><Markdown data-knowledge-body>{point?.Text ?? (w as { entry: KnowledgeEntry }).entry.content}</Markdown></Part>
      {point && <Said point={point} all={data.said} />}
      <Part name={w.kind === "old" ? t`更新以后` : t`定了以后`}>
        <Facts col of={[
          [t`用在哪`, point ? reach(point) : w.kind === "public" ? t`你自己的对话，和 Alex 所在的群` : w.kind === "profile" ? t`你自己的所有对话` : t`问到相关的事时`],
          [t`谁能看`, w.kind === "public" ? t`群里问到的人` : t`只有你`],
          [t`能不能改`, w.kind === "public" ? t`随时能改回私密` : w.kind === "profile" ? t`随时能移出画像` : t`随时能纠正或忘记`],
        ]} />
      </Part>
      <Near to={point ?? (w as { entry: KnowledgeEntry }).entry} items={data.items} onOpen={at.go} />
    </>
  );
}

/** 依据的是哪句话，能回到原处。 */
export function Said({ point: p, all }: { point: Point; all: Point[] }) {
  const before = all.find((it) => it.ID === p.Previous);
  return (
    <>
      <Part name={p.Product ? t`成果里是这么写的` : t`你是这么说的`}>
        {p.Quote && <Prose><Text className="whitespace-pre-wrap text-inherit [overflow-wrap:anywhere]" data-said>{p.Quote}</Text></Prose>}
        <Text size="xs" tone="faint">{p.Title ? t`在「${p.Title}」里` : t`在原来那条对话里`} · <Jump to={saidAt(p)}>{t`看原话`}</Jump></Text>
      </Part>
      {p.Original && <Part name={t`纠正以前`}><Prose>{p.Original}</Prose></Part>}
      {before && <Part name={undecided(p) ? t`现在记着的` : t`替代了哪一条`}><Prose>{before.Text}</Prose></Part>}
    </>
  );
}

export const plain = (text: string) => text.replace(/[#*`>\n]+|^\s*-\s/gm, " ").replace(/\s+/g, " ").trim();
/** 正文的开头，只占一行。 */
export const Gist = ({ children }: { children: string }) => <Text block clip size="xs" tone="soft">{plain(children)}</Text>;

/** 别记重了：有同一个搜索词、或名字里提到的，最多三条。 */
function Near({ to, items, onOpen }: { to: Point | KnowledgeEntry; items: Item[]; onOpen: (id: string) => void }) {
  const [id, name, words] = "ID" in to ? [to.ID, to.Subject, to.Words ?? []] : [to.id, to.title, to.words ?? []], low = words.map((w) => w.toLowerCase()).filter((w) => w.length > 1);
  const has = (it: Item, w: string) => it.words.some((x) => x.toLowerCase() === w) || it.title.toLowerCase().includes(w);
  // 到处都有的词（多半是项目名）说明不了两条相近。
  const telling = low.filter((w) => items.filter((it) => has(it, w)).length <= Math.max(2, items.length / 5));
  const near = items.filter((it) => it.id !== id).map((it) => ({ it, n: telling.filter((w) => has(it, w)).length + 2 * Number(!!name && it.title === name) }))
    .filter((x) => x.n > 0).sort((a, b) => b.n - a.n).slice(0, 3);
  return !!near.length && <Sec name={t`相近的知识`} note={t`定之前对一眼，别记重了`}>{near.map(({ it }) => <Row key={it.id} title={it.title} note={<Gist>{it.text}</Gist>} value={it.kind} onOpen={() => onOpen(it.id)} />)}</Sec>;
}
