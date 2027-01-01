import { t } from "@lingui/core/macro";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { reqJSON, webHeaders } from "@/api/client";
import { Button, Go } from "@/components/kit/button";
import { Find, PickField, SwitchField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Detail, Notice, Sec, Split } from "@/components/kit/page";
import { Empty, Fold, Row, Rows } from "@/components/kit/parts";
import { toast } from "@/components/shell/Toast";
import { Reading } from "@/components/Unread";
import { clockTime } from "@/lib/workStatus";
import { useDoing } from "@/components/kit/useDoing";
import { useAsk } from "./dialogs";
import { pointStates, useAt, useKeep, type Knowledge, type Learning } from "./records";

/** 提取现在是什么情况，一句话。 */
const talkState = (v?: Learning) => !v ? "" : !v.Shared ? t`个人档案关着，没在提取` : v.Paused ? t`已暂停` : !v.Model ? t`还没有能用的模型` : v.Calls >= v.Limit ? t`已达今日上限 ${v.Limit} 次` : t`今天用了 ${v.Calls} 次，上限 ${v.Limit}`;

export function Sources({ data }: { data: Knowledge }) {
  const at = useAt(), patrol = data.patrol.data, last = patrol?.reports?.[0], archived = data.items.filter((it) => it.group === "archive").length;
  const groups = data.wishes.filter((w) => w.kind === "same").length;
  const parts = [
    { id: "talk", name: t`从对话提取`, note: talkState(data.points.data), body: <Talk data={data} /> },
    { id: "done", name: t`做完的事`, note: !patrol ? "" : patrol.since.startsWith("0001-") ? t`没有开` : t`已留下 ${archived} 条`, body: <Done data={data} archived={archived} /> },
    { id: "feishu", name: t`飞书私有知识`, note: t`只给你自己的对话用`, body: <Feishu /> },
    { id: "daily", name: t`日常检查`, note: data.patrol.isError || patrol?.last_error ? t`上次没检查完` : groups ? t`${groups} 组待核实` : last ? t`已检查 ${last.checked} 条` : t`还没检查过`, body: <Daily data={data} groups={groups} /> },
  ];
  const asked = at.q.get("sec"), now = parts.find((p) => p.id === asked) ?? parts[0]!;
  return (
    <Split open={parts.some((p) => p.id === asked)} back={t`来源与维护`} onBack={() => at.go("", { view: "from" })}
      list={<Stack className="pt-1.5">{parts.map((p) => <Row key={p.id} title={p.name} note={p.note} current={p.id === now.id} onOpen={() => at.go("", { view: "from", sec: p.id })} />)}</Stack>}
      detail={<Detail key={now.id} title={now.name} facts={now.note && <Text size="xs" tone="soft" data-source-state>{now.note}</Text>}>{now.body}</Detail>} />
  );
}

function Talk({ data }: { data: Knowledge }) {
  const keep = useKeep(), ask = useAsk(), { busy, run } = useDoing(), v = data.points.data;
  if (!v) return <Reading of={data.points} />;
  const set = (change: object) => run(() => keep.learn({ Action: "settings", Config: { Paused: v.Paused, Hide: v.Hide, Limit: v.Limit, ...change } }));
  const counts = Object.entries(pointStates).map(([state, name]) => [name, data.said.filter((p) => p.State === state).length] as const).filter(([, n]) => n > 0).map(([name, n]) => `${name} ${n}`).join(" · ");
  const limits = [...new Set([30, 100, 300, 600, 1000, 2000, v.Limit])].sort((a, b) => a - b);
  return (
    <>
      {!v.Shared && <Notice title={t`个人档案关着，没在提取`} act={<Go variant="secondary" to="/settings?section=scope">{t`去打开`}</Go>}>{t`打开「对我生效」以后才会读新对话。`}</Notice>}
      {v.Shared && !v.Model && <Notice title={t`没有能写条目的模型`} act={<Go variant="secondary" to="/settings?section=tiers">{t`去配一个`}</Go>}>{t`给「便宜快速」配一个能用的模型就行。`}</Notice>}
      <Rows label={t`从对话提取`}>
        <SwitchField name={t`自动提取新对话`} note={t`把以后还用得上的写成条目，没有就不写。暂停期间的先留着，恢复后接着读。`} checked={!v.Paused} disabled={busy} onChange={(on) => set({ Paused: !on })} />
        <SwitchField name={t`在相关对话中引用`} note={t`关掉以后条目还在，只是不带进对话。`} checked={!v.Hide} disabled={busy} onChange={(on) => set({ Hide: !on })} />
        <PickField name={t`每日调用上限`} value={String(v.Limit)} disabled={busy} onChange={(n) => set({ Limit: Number(n) })} of={limits.map((n) => ({ value: String(n), label: t`${n} 次` }))} />
        <Row title={t`历史对话`} note={t`先看数量和字数，再确认导入`} control={[<Button key="a" onClick={() => ask({ what: "history" })}>{t`预览历史对话`}</Button>]} />
        <Row title={t`全部提取记录`} note={counts || t`还没有`} control={[<Button key="a" onClick={() => ask({ what: "extracts" })}>{t`搜索提取记录`}</Button>]} />
      </Rows>
      <Fold name={t`读了多少`}>
        <Stack className="gap-1 pb-2">
          <Text block size="xs" tone="soft">{t`读过 ${v.Done} 条，跳过 ${v.Excluded} 条，还有 ${v.Pending} 条没读，其中 ${v.Failed} 条会再试。`}</Text>
          <Text block size="xs" tone="soft">{v.Model ? t`由 ${v.Model} 来写，和给对话起名的是同一个。累计 ${v.Tokens} token。` : t`累计 ${v.Tokens} token。`}</Text>
        </Stack>
      </Fold>
    </>
  );
}

function Done({ data, archived }: { data: Knowledge; archived: number }) {
  const keep = useKeep(), at = useAt(), { busy, run } = useDoing(), v = data.patrol.data;
  if (!v) return <Reading of={data.patrol} />;
  return (
    <Rows label={t`做完的事`}>
      <SwitchField name={t`归档新完成事项`} note={t`验收以后写成一条能单独看懂的结论，只有你看得到。没有以后用得上的就不写。关掉以后，留下的还在。`} checked={!v.since.startsWith("0001-")} disabled={busy} onChange={(on) => run(() => keep.check(on))} />
      {v.waiting > 0 && <Row title={t`等着写的`} value={t`${v.waiting} 件`} />}
      <Row title={t`已经留下的`} value={t`${archived} 条`} onOpen={archived ? () => at.go("", { view: "all", kind: "archive" }) : undefined} />
    </Rows>
  );
}

interface Note { Source: string; Name: string; NoteID: string; Key: string; Content: string; Object: string; Kind: string; Chat: string; Sender: string; Revision: string; At: number; Excerpt: string }
const feishu = (body: object) => reqJSON<{ Notes?: Note[] }>("/api/v1/channels/feishu/personal", { method: "POST", headers: webHeaders, cache: "no-store", body: JSON.stringify(body) });
function Feishu() {
  const [text, setText] = useState(""), [word, setWord] = useState("");
  const notes = useQuery({ queryKey: ["personal-feishu-library", word], queryFn: () => feishu({ Action: "library", Query: word }), gcTime: 0, retry: false, refetchInterval: 15_000 });
  const drop = useMutation({
    mutationFn: (n: Note) => feishu({ Action: "remove-note", ID: n.Source, Key: n.Key, NoteID: n.NoteID }),
    onSuccess: () => toast(t`已取消收录，原文还在`), onError: (e: Error) => toast(e.message, { bad: true }), onSettled: () => void notes.refetch(),
  });
  const list = notes.data?.Notes;
  return (
    <>
      <Text block size="xs" tone="soft">{t`你核对过原文、收录下来的飞书内容。原文撤回、修改或过期以后，这里的也会失效。`}</Text>
      <Flex as="form" className="k-tail" onSubmit={(e: React.FormEvent) => { e.preventDefault(); setWord(text.trim()); }}>
        <Find grow hint={t`搜索飞书私有知识`} value={text} onChange={(to) => { setText(to); if (!to) setWord(""); }} /><Button type="submit">{t`搜索`}</Button><Go to="/settings?section=mine">{t`飞书设置`}</Go>
      </Flex>
      {!list ? <Reading of={notes} /> : !list.length ? <Empty title={word ? t`没有找到` : t`还没有收录`} note={t`在飞书设置里核对原文后收录，就会出现在这里。`} /> : (
        <Rows label={t`飞书私有知识`}>
          {list.map((n) => (
            <Row key={n.NoteID} title={n.Content} hooks={{ "data-feishu-note": n.NoteID }} menu={[{ label: t`取消收录，保留原文`, disabled: drop.isPending, onSelect: () => drop.mutate(n) }]}
              note={<Stack className="gap-0.5"><Text size="xs" tone="soft">{[n.Name, clockTime(new Date(n.At).toISOString()), n.Chat || n.Kind, n.Sender].filter(Boolean).join(" · ")}</Text><Fold name={t`核对原文片段`}><Text block size="xs" tone="soft" className="whitespace-pre-wrap pb-1">{n.Excerpt}</Text><Text block size="xs" tone="faint">{n.Object} {n.Revision}</Text></Fold></Stack>} />
          ))}
        </Rows>
      )}
    </>
  );
}

const SHOWN = 6;
function Daily({ data, groups }: { data: Knowledge; groups: number }) {
  const keep = useKeep(), at = useAt(), { busy, run } = useDoing(), [all, setAll] = useState(false), v = data.patrol.data;
  if (!v) return <Reading of={data.patrol} />;
  const reports = v.reports ?? [], last = reports[0], meter = v.meter, pin = v.classifier?.pin ?? "", stale = !!meter.limit && meter.pin !== pin;
  return (
    <>
      {(v.last_error || meter.issue) && <Notice tone="bad" title={v.last_error || meter.issue} />}
      <Rows label={t`日常检查`}>
        <Row title={last ? t`上次 ${clockTime(last.at)}` : t`还没检查过`} note={t`每天看有没有变化，每周核对同名，每月全部核对一遍。不用模型。`} control={[<Button key="a" loading={busy} onClick={() => run(() => keep.check(null), t`检查完了`)}>{t`立即检查`}</Button>]} />
        {groups > 0 && <Row title={t`同名但内容不同`} value={t`${groups} 组待核实`} onOpen={() => at.go("", { view: "ask", ask: data.wishes.find((w) => w.kind === "same")!.id })} />}
        <PickField name={t`识别长期偏好`} value={stale ? undefined : String(meter.limit)} placeholder={t`模型换过了，重新选`} disabled={busy || (!v.classifier && !meter.limit)} onChange={(n) => run(() => keep.budget(Number(n), Number(n) ? pin : ""))}
          of={[{ value: "0", label: t`不识别` }, ...[...new Set([1, 3, 5, meter.limit])].filter((n) => n > 0).sort((a, b) => a - b).map((n) => ({ value: String(n), label: t`每天最多 ${n} 次`, disabled: !v.classifier }))]}
          note={v.classifier ? t`用本机模型看你记下的短记忆，像长期偏好的先问你。` : t`要先在设置的「分类器」里加一个本机地址。`} />
      </Rows>
      {!v.classifier && <Flex className="k-head"><Go to="/settings?section=judge">{t`去「分类器」`}</Go></Flex>}
      {v.classifier && (
        <Fold name={t`用了多少`}>
          <Stack className="gap-1 pb-2">
            <Text block size="xs" tone="soft">{t`今天用了 ${meter.used} 次，还有 ${meter.pending} 条没看。读了 ${meter.input} token，写了 ${meter.output} token，都在本机，不花钱。`}</Text>
            <Text block size="xs" tone="faint" className="break-all">{v.classifier.model} · {v.classifier.endpoint}</Text>
          </Stack>
        </Fold>
      )}
      <Sec name={t`检查记录`}>
        {reports.length ? reports.slice(0, all ? undefined : SHOWN).map((r) => (
          <Row key={r.at} hooks={{ "data-report": r.monthly ? "full" : r.weekly ? "weekly" : "daily" }} title={clockTime(r.at)} note={t`检查 ${r.checked} 条 · 变化 ${r.changes} 条 · 新归档 ${r.archived} 条 · 冲突 ${r.conflicts} 组`} value={r.monthly ? t`全部核对通过` : r.weekly ? t`每周复查` : t`日常`} />
        )) : <Row title={<Text tone="soft">{t`还没有检查记录`}</Text>} />}
      </Sec>
      {reports.length > SHOWN && !all && <Flex className="k-head"><Button variant="ghost" onClick={() => setAll(true)}>{t`再看 ${reports.length - SHOWN} 次`}</Button></Flex>}
    </>
  );
}
