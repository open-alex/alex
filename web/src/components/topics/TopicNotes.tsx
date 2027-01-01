import { t } from "@lingui/core/macro";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Bookmark, Plus } from "lucide-react";
import { useState } from "react";
import { reqJSON, webHeaders } from "@/api/client";
import { Button, Go } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { AreaField, ChipsField, Find, TextField } from "@/components/kit/form";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Empty, Facts, Panel, Row, Tag } from "@/components/kit/parts";

type RecordKind = "decision" | "lesson";
type Source = { message: string; thread: string; text: string };
type Note = Source & { kind: RecordKind; revision: string; active: boolean; reason?: string; premise?: string; changedBy?: string };
type Notes = { topic: string; shared: boolean; compare: boolean; sources: Source[]; notes: Note[] };
type Edit = Source & Partial<Note> & { topic: string };

const types = () => ({ decision: t`决定`, lesson: t`经验` });

export function TopicNotes({ thread, title, close }: { thread: string; title: string; close: () => void }) {
  const [editing, edit] = useState<Edit>();
  const [choosing, choose] = useState(false);
  const [search, find] = useState("");
  const [q, run] = useState("");
  const [remove, confirm] = useState("");
  const url = "/api/v1/threads/" + encodeURIComponent(thread) + "/topic-notes";
  const list = useQuery({
    queryKey: ["topic-notes", thread, q], gcTime: 0,
    queryFn: ({ signal }) => reqJSON<Notes>(url + (q ? "?q=" + encodeURIComponent(q) : ""), { headers: webHeaders, cache: "no-store", signal }),
  });
  const data = list.isError ? undefined : list.data;
  const back = () => { edit(undefined); choose(false); find(""); run(""); confirm(""); };
  const change = useMutation({
    mutationFn: (body: object) => reqJSON(url, { method: "POST", headers: webHeaders, body: JSON.stringify(body) }),
    onSuccess: async () => { back(); await list.refetch(); },
    onError: () => list.refetch(),
  });
  const problem = list.error ?? change.error;
  const busy = change.isPending;
  const exiting = () => { if (!busy) close(); };
  const cancel = () => { change.reset(); back(); };
  const stale = !!editing && (!data || editing.topic !== data.topic || !(editing.revision
    ? data.notes.some(n => n.revision === editing.revision)
    : data.sources.some(n => n.message === editing.message)));
  const note = (n: Note) => {
    const newer = n.changedBy && data!.notes.find(other => other.message === n.changedBy && other.active);
    const apply = (action: string) => change.mutate({ action, topic: data!.topic, message: n.message, revision: n.revision });
    return <Stack key={n.message} as="article" data-topic-note className="gap-1.5 border-b py-4 first:pt-0 last:border-0 last:pb-0">
      <Flex className="text-xs"><Text size="xs" tone="soft">{types()[n.kind]}</Text>{!n.active && <Tag tone="calm" dashed>{t`已停用`}</Tag>}<Grow /><Go size="xs" className="-mr-2" to={"/c/" + n.thread + "?reply=" + encodeURIComponent(n.message)} onClick={exiting}>{t`查看原话`}</Go></Flex>
      <Text block strong className="leading-6 whitespace-pre-wrap">{n.text}</Text>
      {(n.reason || n.premise) && <Facts of={[[t`原因`, n.reason], [t`适用前提`, n.premise]]} />}
      {newer && <Stack data-premise-change className="mt-1"><Panel tone="warn" title={t`前提可能变了`} note={newer.text} foot={<><Button disabled={busy} onClick={() => apply("acknowledge")}>{t`知道了`}</Button><Go to={"/c/" + newer.thread + "?reply=" + encodeURIComponent(newer.message)} onClick={exiting}>{t`查看新原话`}</Go></>} /></Stack>}
      <Flex wrap className="mt-1 gap-1.5">
        {remove === n.revision ? <>
          <Text size="xs" tone="soft">{t`只移除记录，保留原话。`}</Text>
          <Button variant="destructive" disabled={busy} onClick={() => apply("forget")}>{t`确认移除`}</Button>
          <Button variant="ghost" onClick={() => confirm("")}>{t`取消`}</Button>
        </> : <>
          <Button disabled={busy} onClick={() => edit({ ...n, topic: data!.topic })}>{t`编辑`}</Button>
          <Button variant="ghost" disabled={busy} onClick={() => apply(n.active ? "retire" : "restore")}>{n.active ? t`不再沿用` : t`恢复沿用`}</Button>
          <Button variant="ghost" disabled={busy} onClick={() => confirm(n.revision)}>{t`移除`}</Button>
        </>}
      </Flex>
    </Stack>;
  };
  return (
    <Dialog open onOpenChange={v => { if (!v) exiting(); }} title={t`决定与经验`} hold={!!editing}
      note={data?.notes.length === 1 && data.notes[0]!.text === title ? undefined : title} foot={editing || choosing ? <>
        <Button disabled={busy} onClick={cancel}>{t`取消`}</Button>
        {editing && <Button variant="primary" loading={busy} disabled={stale} onClick={() => change.mutate({
          action: "save", topic: editing.topic, message: editing.message, revision: editing.revision,
          kind: editing.kind, reason: editing.reason, premise: editing.premise,
        })}>{t`保存记录`}</Button>}
      </> : <Button variant="primary" disabled={!data || busy} icon={<Plus />} onClick={() => { change.reset(); confirm(""); choose(true); }}>{t`从原话添加`}</Button>}>
      {problem && <Flex role="alert"><Text size="xs" tone="bad">{problem.message}</Text><Button size="xs" onClick={() => { cancel(); void list.refetch(); }}>{t`刷新`}</Button></Flex>}
      {list.isPending && <Text size="xs" tone="soft" role="status">{t`加载中…`}</Text>}
      {data && <Text size="xs" tone="soft" block>{data.shared
        ? t`只有同一话题的本人对话会参考生效中的记录，最多 8 条。原话撤回后不再沿用。`
        : t`个人档案共用已关闭。可以在这里查阅记录，不会自动带入对话。`}</Text>}
      {data?.compare && editing?.kind === "decision" && !editing.revision && data.notes.some(n => n.kind === "decision" && n.premise && n.active) &&
        <Text size="xs" tone="soft" block>{t`已启用本机话题分类器，保存时会核对先前的前提。只提示，不自动修改。`}</Text>}
      {editing ? stale ? <Text role="alert">{t`原话或记录已变，请取消后重新选择。`}</Text> : <>
        <Text block className="rounded-md bg-fill px-3 py-2 leading-6 whitespace-pre-wrap">{editing.text}</Text>
        <ChipsField<RecordKind> name={t`记成`} value={editing.kind ?? "decision"} onChange={kind => edit({ ...editing, kind })} of={(["decision", "lesson"] as const).map(kind => ({ value: kind, label: types()[kind] }))} />
        <AreaField name={t`原因（可选）`} rows={2} maxLength={200} value={editing.reason ?? ""} onChange={reason => edit({ ...editing, reason })} />
        <TextField name={t`适用前提（可选）`} maxLength={200} value={editing.premise ?? ""} onChange={premise => edit({ ...editing, premise })} />
      </> : choosing ? <>
        <Flex as="form" onSubmit={e => { e.preventDefault(); run(search.trim()); }}>
          <Find grow hint={t`搜索本人原话`} maxLength={100} value={search} onChange={find} />
          <Button type="submit">{t`搜索`}</Button>
        </Flex>
        {data && (data.sources.length ? <Stack role="list" className="-mx-2">
          {data.sources.map(m => <Row key={m.message} title={m.text} onOpen={() => edit({ ...m, kind: "decision", topic: data.topic })} />)}
        </Stack> : <Text size="xs" tone="soft" block>{t`没有可添加的本人原话。`}</Text>)}
      </> : data && (data.notes.length ? <Stack>{data.notes.map(note)}</Stack>
        : <Empty icon={<Bookmark />} title={t`还没有记录`} note={t`选一句你说过的话，记住当时为什么这样定。`} />)}
    </Dialog>
  );
}
