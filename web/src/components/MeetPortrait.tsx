import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { locale } from "@/i18n";
import { meetApi, type DraftLine, type MeetDevice, type MeetHistory } from "@/api/meet";
import { FACETS } from "@/lib/facets";
import { Button, Go, Jump } from "@/components/kit/button";
import { Confirm } from "@/components/kit/dialog";
import { Stack, Text, Title } from "@/components/kit/layout";
import { Fold, Panel } from "@/components/kit/parts";

/** 画像按方面分组。称呼排在最前，要去掉的旧内容排在最后。 */
export function Facets<L extends DraftLine>({ lines, row }: { lines: L[]; row: (line: L, i: number) => ReactNode }) {
  const at = lines.map((l, i) => [l, i] as const);
  const known = ["name", "alex", ...FACETS.map(([section]) => section)] as string[];
  const groups: [string, (l: L) => boolean][] = [
    [t`称呼`, (l) => l.section === "name" || l.section === "alex"],
    ...FACETS.map(([section, , title]) => [title, (l: L) => l.section === section && !!(l.text || !l.replaces)] as [string, (l: L) => boolean]),
    [t`其他`, (l) => !known.includes(l.section)],
    [t`不再保留`, (l) => !l.text && !!l.replaces],
  ];
  return groups.map(([title, belongs]) => {
    const rows = at.filter(([l]) => belongs(l));
    return rows.length > 0 && (
      <Stack as="section" key={title} aria-label={title} className="gap-1">
        <Title level={4} className="text-xs font-medium text-muted-foreground">{title}</Title>
        {rows.map(([l, i]) => row(l, i))}
      </Stack>
    );
  });
}

/** 一条的依据：本人的原话，和它是明说的还是归纳的。 */
export function Basis({ line }: { line: DraftLine }) {
  return (
    <Stack as="ul" className="list-none max-h-40 gap-1 overflow-y-auto rounded-md bg-fill px-3 py-2 text-xs leading-5 wrap-anywhere">
      <li className="text-muted-foreground">{line.stated ? t`你明说过` : line.basis?.length ? t`从你说过的话里归纳的` : t`沿用现在的档案`}{!!line.times && line.times > 1 && " · " + t`在 ${line.times} 段对话里看到`}</li>
      {line.basis?.map((b, i) => <li key={i}>「{b.quote}」 <Text size="xs" tone="faint">{[b.date, b.device, b.project].filter(Boolean).join(" · ")}</Text></li>)}
    </Stack>
  );
}

/** 换掉了哪几行。只是挪了位置的不提。 */
export const swapped = (l: DraftLine) => (l.replaces ?? []).filter((old) => old !== l.text);

/** 看了多少由设备数，不由模型说。 */
export function readingNote(d: MeetDevice) {
  const parts = [{ waiting: t`等着开始`, reading: t`正在看`, done: t`看完了` }[d.state as string] ?? d.why ?? t`没看成`];
  const s = d.seen;
  if (s) {
    parts.push(s.total === 0 ? t`这段时间没有你说过的话` : s.lines < s.total ? t`看了 ${s.lines} 句，共 ${s.total} 句` : t`${s.total} 句，出自 ${s.talks} 段对话`);
    if (s.from) parts.push(t`只看到 ${new Date(s.from * 1000).toLocaleDateString(locale)} 以后的`);
    if (s.others) parts.push(t`${s.others} 句不是你写的，没有算`);
    if (s.unread) parts.push(t`${s.unread} 段没读出来`);
    if (s.unsure) parts.push(t`${s.unsure} 条看不出是不是你写的，没有看`);
  }
  return parts.join(" · ");
}

const stamp = (at: string) => new Date(at).toLocaleString(locale, { year: "numeric", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });

/** Read the text only on explicit expansion. No draft is added to chat messages. */
export function PortraitReview({ item }: { item: MeetHistory }) {
  const [open, show] = useState(false);
  const [ask, confirm] = useState(false);
  const qc = useQueryClient();
  const id = item.thread_id;
  const key = ["meet", "review", id];
  const result = useQuery({ queryKey: key, queryFn: () => meetApi.review(id), retry: false, gcTime: 0, enabled: open });
  const remove = useMutation({
    mutationFn: () => meetApi.decide({ action: "clear_review", thread_id: id }),
    onSuccess: () => {
      qc.setQueryData<MeetHistory[]>(["meet", "history"], (old) => old?.filter((one) => one.thread_id !== id));
      qc.removeQueries({ queryKey: key });
      void qc.invalidateQueries({ queryKey: ["meet"] });
    },
  });
  const record = result.data;
  const saved = item.state === "done";
  const shown = record?.lines?.length ? record.lines : record?.draft ?? [];
  const proposed = (l: DraftLine) => record?.draft?.find((d) => d.section === l.section && d.text === l.text);
  const dropped = record?.draft?.filter((d) => d.text && !shown.some((l) => l.text === d.text)) ?? [];
  return (
    <Stack className="kit">
      <Panel label={t`画像回顾`} hooks={{ "data-meet-review": item.state }} title={saved ? t`个人画像 · 已保存` : t`个人画像 · 未采用`}
        note={<><time dateTime={item.at}>{stamp(item.at)}</time>{!saved && <> · {t`这次没有改动个人档案。仅本人可回看，不会带入后续对话。`}</>}</>}
        act={<Button aria-expanded={open} variant="ghost" onClick={() => show(!open)}>{open ? t`收起记录` : t`回看这次记录`}</Button>}
        foot={open && record && <><Go to="/settings">{t`当前档案`}</Go><Button variant="ghost" onClick={() => confirm(true)}>{t`清除这次记录`}</Button></>}>
        {open && (result.isPending ? <Text size="xs" tone="soft" block>{t`正在读取…`}</Text> : result.error ? <Text size="xs" tone="bad" role="alert" block>{result.error.message}</Text> : record && (
          <Stack className="gap-4">
            {shown.length ? <Facets lines={shown} row={(l, i) => (
              <Fold key={i} name={l.text || t`去掉「${(l.replaces ?? []).join("」「")}」`}><Basis line={{ ...l, ...proposed(l) }} /></Fold>
            )} /> : <Text size="xs" tone="soft" block>{t`这次没有形成画像。`}</Text>}
            {!!dropped.length && <Fold name={t`改过或去掉的 ${dropped.length} 条`}><Stack className="gap-1">{dropped.map((l, i) => <Text size="xs" tone="soft" block key={i}>{l.text}</Text>)}</Stack></Fold>}
            {!!item.devices.length && <Fold name={t`历史来源`}><Stack className="gap-1.5">{item.devices.map((d) => (
              <Text size="xs" tone="soft" block key={d.id}>{d.name} · {readingNote(d)}{d.thread_id && <> · <Jump to={`/c/${d.thread_id}`}>{t`打开当时的对话`}</Jump></>}</Text>
            ))}</Stack></Fold>}
          </Stack>
        ))}
      </Panel>
      <Confirm open={ask} onOpenChange={confirm} danger title={t`清除这次认识记录？`} note={t`移除这次回看的草稿、修改和依据。个人档案、已保存版本和原对话不变。清除后不能恢复。`}
        yes={t`确认清除`} onYes={() => remove.mutateAsync()} />
    </Stack>
  );
}
