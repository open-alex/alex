import { t } from "@lingui/core/macro";
import { createContext, useContext, useState } from "react";
import { useLocation } from "wouter";
import type { KnowledgeEntry } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Confirm, Dialog } from "@/components/kit/dialog";
import { AreaField, ChipsField, Find, Pick, PickField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Markdown } from "@/components/kit/markdown";
import { Sec } from "@/components/kit/page";
import { Empty, Mark, Row, Rows } from "@/components/kit/parts";
import { toast } from "@/components/shell/Toast";
import { clockTime } from "@/lib/workStatus";
import { matches } from "@/lib/matches";
import { useDoing } from "@/components/kit/useDoing";
import { Gist } from "./Wishes";
import { dayOf, endOf, pointKinds, pointStates, reach, saidAt, sourceOf, undecided, useAt, useKeep, versionsOf, type Knowledge, type LearnPreview, type Point } from "./records";

export type Ask =
  | { what: "add"; title?: string; text?: string }
  | { what: "correct" | "expire" | "versions"; entry: KnowledgeEntry }
  | { what: "correctPoint"; point: Point }
  | { what: "history" | "extracts" | "nosource" }
  | Hard;
/** 做之前再问一遍的。 */
type Hard =
  | { what: "forget"; entry: KnowledgeEntry } | { what: "purge"; entry: KnowledgeEntry } | { what: "publish"; entry: KnowledgeEntry }
  | { what: "older"; older: KnowledgeEntry[] }
  | { what: "forgetPoint"; point: Point };
export const Asking = createContext<(ask: Ask) => void>(() => {});
/** 打开一个弹窗，从清单、正文和设置里都能用。 */
export const useAsk = () => useContext(Asking);

const TEMPLATE = { title: t`发布检查清单`, text: t`## 发布前\n\n- 完成回归测试\n- 核对版本\n\n## 发布后\n\n验证服务状态并记录入口。` };
export const fromTemplate: Ask = { what: "add", ...TEMPLATE };

export function Dialogs({ ask, data, onClose }: { ask?: Ask; data: Knowledge; onClose: () => void }) {
  if (!ask) return null;
  const shut = { onClose };
  switch (ask.what) {
    case "add": return <Write {...shut} title={ask.title} text={ask.text} />;
    case "correct": return <Write {...shut} entry={ask.entry} />;
    case "correctPoint": return <CorrectPoint {...shut} point={ask.point} />;
    case "expire": return <Expire {...shut} entry={ask.entry} />;
    case "versions": return <Versions {...shut} entry={ask.entry} all={data.all} />;
    case "history": return <History {...shut} data={data} />;
    case "extracts": return <Extracts {...shut} data={data} />;
    case "nosource": return <NoSource {...shut} list={data.noSource} />;
    default: return <Sure {...shut} ask={ask} />;
  }
}
type Shut = { onClose: () => void };
const closing = (onClose: () => void) => ({ open: true, onOpenChange: (open: boolean) => { if (!open) onClose(); } });

/** 记一条新的，或纠正一条旧的。 */
function Write({ entry, title: first = "", text = "", onClose }: Shut & { entry?: KnowledgeEntry; title?: string; text?: string }) {
  const keep = useKeep(), at = useAt(), { busy, run } = useDoing();
  const [title, setTitle] = useState(first), [body, setBody] = useState(entry?.content ?? text), [until, setUntil] = useState(dayOf(entry?.valid_until));
  const save = () => run(async () => {
    const id = entry
      ? (await keep.change(entry, "correct", { content: body.trim(), valid_until: endOf(until) })).find((d) => d.id === entry.id)?.replaced_by ?? entry.id
      : await keep.add(title.trim(), body.trim(), endOf(until));
    onClose();
    if (id) at.go(id);
  }, entry ? t`已纠正，旧版本还能翻到` : t`已记下`);
  return (
    <Dialog {...closing(onClose)} hold title={entry ? t`纠正「${entry.title}」` : t`记一条`}
      note={entry ? t`旧版本保留，谁能看不变。` : t`标题写成不看上下文也能懂的结论。只有你看得到，别写密码和密钥。`}
      foot={<>
        {!entry && !title && !body && <Button variant="ghost" className="sm:mr-auto sm:-ml-2" onClick={() => { setTitle(TEMPLATE.title); setBody(TEMPLATE.text); }}>{t`用检查清单模板`}</Button>}
        <Button onClick={onClose}>{t`取消`}</Button>
        <Button variant="primary" loading={busy} disabled={!body.trim() || (!entry && !title.trim())} onClick={save}>{entry ? t`保存纠正` : t`保存`}</Button>
      </>}>
      {!entry && <TextField name={t`标题`} value={title} onChange={setTitle} maxLength={100} placeholder={t`例如：发布前要核对版本号`} />}
      <AreaField name={t`内容`} value={body} onChange={setBody} className="min-h-40" maxLength={entry ? 12000 : 2000} placeholder={t`支持 Markdown`} />
      <TextField name={t`有效至`} type="date" value={until} onChange={setUntil} note={t`留空就是长期有效。过期以后不再带进对话。`} />
    </Dialog>
  );
}

/** 从对话提取的：改内容，也改用在哪。还没采用的，保存就是采用。 */
function CorrectPoint({ point: p, onClose }: Shut & { point: Point }) {
  const keep = useKeep(), { busy, run } = useDoing(), [text, setText] = useState(p.Text), [local, setLocal] = useState(p.Local);
  const shared = !!p.Project && p.Kind !== "preference";
  return (
    <Dialog {...closing(onClose)} hold title={t`纠正内容和范围`} note={undecided(p) ? t`保存以后就按改过的采用。` : t`原来那一版还能对照。`}
      foot={<><Button onClick={onClose}>{t`取消`}</Button><Button variant="primary" loading={busy} disabled={!text.trim()} onClick={() => run(async () => { await keep.correctPoint(p, text.trim(), local); onClose(); }, t`已纠正`)}>{undecided(p) ? t`改好并采用` : t`保存纠正`}</Button></>}>
      <AreaField name={t`内容`} value={text} onChange={setText} className="min-h-28" maxLength={1200} />
      {shared
        ? <ChipsField name={t`用在哪`} value={local ? "talk" : "project"} onChange={(to) => setLocal(to === "talk")} of={[{ value: "talk", label: t`只在原来那条对话` }, { value: "project", label: t`整个「${p.Project}」项目` }]} />
        : <Text size="xs" tone="faint">{t`用在${reach(p)}`}</Text>}
    </Dialog>
  );
}

function Expire({ entry, onClose }: Shut & { entry: KnowledgeEntry }) {
  const keep = useKeep(), at = useAt(), { busy, run } = useDoing(), [until, setUntil] = useState(entry.status === "expired" ? "" : dayOf(entry.valid_until));
  const save = () => run(async () => {
    const rows = await keep.change(entry, "correct", { content: entry.content, valid_until: endOf(until) });
    onClose();
    at.go(rows.find((d) => d.id === entry.id)?.replaced_by ?? entry.id);
  }, until ? t`有效期改到了 ${until}` : t`已改成长期有效`);
  return (
    <Dialog {...closing(onClose)} size="sm" title={t`更新有效期`} note={entry.title} foot={<><Button onClick={onClose}>{t`取消`}</Button><Button variant="primary" loading={busy} onClick={save}>{t`更新`}</Button></>}>
      <TextField name={t`有效至`} type="date" value={until} onChange={setUntil} note={t`留空就是长期有效。`} />
    </Dialog>
  );
}

function Sure({ ask, onClose }: Shut & { ask: Hard }) {
  const keep = useKeep(), at = useAt(), [word, setWord] = useState("");
  const shut = closing(onClose);
  if (ask.what === "forget") {
    return (
      <Confirm {...shut} danger title={t`忘记「${ask.entry.title}」？`} note={t`马上不再用它，旧版本一起忘记。24 小时内能撤销，之后自动清掉。原对话保留。`} yes={t`忘记`}
        onYes={async () => { await keep.change(ask.entry, "forget"); toast(t`已忘记，24 小时内能撤销`); at.go(ask.entry.id, { view: "bin" }, true); }} />
    );
  }
  if (ask.what === "older") {
    return (
      <Confirm {...shut} danger title={t`只留最新的一条？`} note={t`忘记另外 ${ask.older.length} 条旧的说法。24 小时内能撤销。`} yes={t`保留新的`}
        onYes={async () => { for (const d of ask.older) await keep.change(d, "forget"); toast(t`已保留最新的一条`); }} />
    );
  }
  if (ask.what === "purge") {
    return (
      <Confirm {...shut} danger title={t`彻底清理「${ask.entry.title}」？`} note={t`不能撤销。这一条和旧版本都会清掉，之后也搜不到。原对话和已有备份里可能还有。`} yes={t`彻底清理`} ready={word === t`彻底清理`}
        onYes={async () => { await keep.change(ask.entry, "purge", { confirm: word }); toast(t`已彻底清理，旧版本也清掉了`); at.go("", { view: "bin" }, true); }}>
        <TextField name={t`输入「彻底清理」确认`} value={word} onChange={setWord} />
      </Confirm>
    );
  }
  if (ask.what === "publish") {
    return (
      <Confirm {...shut} title={t`同意给群里的人看？`} note={t`群里的同事问到时，Alex 可以拿这段内容回答。随时能改回私密。`} yes={t`同意对外`} onYes={async () => { await keep.change(ask.entry, "publish"); toast(t`已设为可对外，群里问到时 Alex 可以用它`); }}>
        <Markdown>{ask.entry.content}</Markdown>
      </Confirm>
    );
  }
  return <Confirm {...shut} danger title={t`忘记这一条？`} note={t`和它有关的版本一起忘记，不能撤销。原对话保留。`} yes={t`忘记`} onYes={async () => { await keep.point(ask.point, "forget"); toast(t`已忘记`); if (at.id === ask.point.ID) at.go("", { view: "all" }, true); }} />;
}

function Versions({ entry, all, onClose }: Shut & { entry: KnowledgeEntry; all: KnowledgeEntry[] }) {
  const keep = useKeep(), at = useAt(), { busy, run } = useDoing(), old = versionsOf(entry, all);
  const back = (d: KnowledgeEntry) => run(async () => {
    const rows = await keep.change(entry, "correct", { content: d.content, valid_until: entry.status === "expired" ? "" : entry.valid_until ?? "" });
    onClose();
    at.go(rows.find((it) => it.id === entry.id)?.replaced_by ?? entry.id);
  }, t`已退回，原来那版也留着`);
  return (
    <Dialog {...closing(onClose)} size="lg" title={t`历史版本`} note={t`退回会生成新的一版，不会丢掉现在的。`}>
      <Stack className="gap-5" data-versions>
        {[entry, ...old].map((d, n) => (
          <Sec key={d.id} bare name={t`第 ${old.length + 1 - n} 版`} note={[n ? t`已被替换` : t`现在用的`, clockTime(d.updated), sourceOf(d)].join(" · ")} acts={n > 0 && entry.editable && <Button disabled={busy} onClick={() => back(d)}>{t`退回这一版`}</Button>}>
            <Markdown data-version={n ? "old" : "now"}>{d.content}</Markdown>
          </Sec>
        ))}
      </Stack>
    </Dialog>
  );
}

/** 先看有多少，本人点了才读。 */
function History({ data, onClose }: Shut & { data: Knowledge }) {
  const keep = useKeep(), { busy, run } = useDoing(), learning = data.points.data;
  const [project, setProject] = useState(""), [days, setDays] = useState("7"), [seen, setSeen] = useState<LearnPreview>();
  const ask = (Receipt = "") => keep.learn({ Action: "history", Project: project, Days: Number(days), Receipt });
  return (
    <Dialog {...closing(onClose)} title={t`预览历史对话`} note={t`先看数量，确认导入后才调用模型。只看还没读过的本人消息，每批最多 200 条。`}
      foot={<>
        <Button onClick={onClose}>{t`取消`}</Button>
        {seen?.Count
          ? <Button variant="primary" loading={busy} onClick={() => run(async () => { await ask(seen.Receipt); onClose(); }, t`已导入，写好的会等你确认`)}>{t`确认导入本批`}</Button>
          : <Button variant="primary" loading={busy} disabled={!project || !learning?.Shared} onClick={() => run(async () => { setSeen((await ask()).Preview); })}>{t`预览范围`}</Button>}
      </>}>
      <PickField name={t({ message: "项目", context: "表单" })} placeholder={t`选一个项目`} value={project || undefined} onChange={(v) => { setProject(v); setSeen(undefined); }} of={(learning?.Projects ?? []).map((p) => ({ value: p.ID, label: p.Name }))} />
      <PickField name={t`时间`} value={days} onChange={(v) => { setDays(v); setSeen(undefined); }} of={[7, 30, 90].map((n) => ({ value: String(n), label: t`近 ${n} 天` }))} />
      {!learning?.Shared && <Text size="xs" tone="warn">{t`个人档案关着，打开「对我生效」才能提取。`}</Text>}
      {seen && (
        <Stack className="gap-1.5" data-history-preview>
          <Text>{seen.Count ? t`${seen.Project} · ${seen.Count} 条消息，共 ${seen.Characters} 字` : t`这段时间没有没读过的消息`}</Text>
          {seen.Samples?.map((line, n) => <Text key={n} block size="xs" tone="soft" className="line-clamp-2">{line}</Text>)}
        </Stack>
      )}
    </Dialog>
  );
}

const MORE = 30;
function Extracts({ data, onClose }: Shut & { data: Knowledge }) {
  const at = useAt(), ask = useAsk(), [, navigate] = useLocation();
  const [word, setWord] = useState(""), [kind, setKind] = useState(""), [state, setState] = useState(""), [upTo, setUpTo] = useState(MORE);
  const list = data.said.filter((p) => (!kind || p.Kind === kind) && (!state || p.State === state) && matches(word, [p.Text, p.Quote, p.Subject, p.Title, p.Project, pointKinds[p.Kind] ?? "", ...(p.Words ?? [])]));
  const open = (p: Point) => { onClose(); if (undecided(p)) at.go("", { view: "ask", ask: p.ID }); else at.go(p.ID); };
  const options = (all: string, names: Record<string, string>) => [{ value: "", label: all }, ...Object.entries(names).map(([value, label]) => ({ value, label }))];
  return (
    <Dialog {...closing(onClose)} size="lg" title={t`提取记录`} note={t`从对话和成果里写成的每一条，采用的、忽略的都在。`} className="h-[min(720px,calc(100dvh-48px))]">
      <Flex wrap>
        <Find grow hint={t`搜项目、话题或原话`} value={word} onChange={setWord} className="min-w-40" />
        <Pick label={t`类型`} value={kind} onChange={setKind} of={options(t`全部类型`, pointKinds)} />
        <Pick label={t`状态`} value={state} onChange={setState} of={options(t`全部状态`, pointStates)} />
      </Flex>
      {list.length ? (
        <Stack className="px-1">
          <Rows label={t`提取记录`}>
            {list.slice(0, upTo).map((p) => (
              <Row key={p.ID} title={p.Subject || p.Text} hooks={{ "data-extract": p.State }} onOpen={() => open(p)} lead={<Mark tone={undecided(p) ? "warn" : p.State === "active" ? "good" : "faint"} />}
                note={`${pointKinds[p.Kind] ?? p.Kind} · ${reach(p)} · ${clockTime(p.At)}`} value={pointStates[p.State]}
                menu={[{ label: t`看原话`, onSelect: () => navigate(saidAt(p)) }, { label: t`忘记`, danger: true, divider: true, onSelect: () => ask({ what: "forgetPoint", point: p }) }]} />
            ))}
          </Rows>
          {list.length > upTo && <Flex className="k-head pt-2"><Button variant="ghost" onClick={() => setUpTo(upTo + MORE)}>{t`再看 ${Math.min(MORE, list.length - upTo)} 条`}</Button></Flex>}
        </Stack>
      ) : <Empty title={t`没有匹配的提取记录`} />}
    </Dialog>
  );
}

function NoSource({ list, onClose }: Shut & { list: KnowledgeEntry[] }) {
  const at = useAt();
  return (
    <Dialog {...closing(onClose)} title={t`缺少来源的记录`} note={t`还在用，但说不出从哪来。打开核对一遍，不对就纠正或忘记。`}>
      <Stack className="px-1"><Rows label={t`缺少来源的记录`}>{list.map((d) => <Row key={d.id} title={d.title} note={<Gist>{d.content}</Gist>} onOpen={() => { onClose(); at.go(d.id); }} />)}</Rows></Stack>
    </Dialog>
  );
}
