import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Square } from "lucide-react";
import { api, type Handover, type HandoverRow } from "@/api/client";
import { Button, Jump } from "@/components/kit/button";
import { Flex, Stack, Text, Title } from "@/components/kit/layout";
import { Fold, Panel, Tag, type Tone } from "@/components/kit/parts";

// Keep a date together even when it falls at the end of a line.
function withDates(text: string) {
  return text.split(/(\d{4}[-/]\d{1,2}[-/]\d{1,2})/).map((part, i) =>
    i % 2 ? <span className="whitespace-nowrap" key={i}>{part}</span> : part);
}

const TONES: Record<string, Tone> = { doing: "live", confirm: "info", answered: "info", owner: "warn", ask: "warn", failed: "bad", unknown: "bad" };

/** Everything the owner handed over, how it stands by now, and the way to stop it. Once it is
 *  over the receipt says it all, and only what he is still asked about stays. */
export function HandoverCard({ id, list, repeated, stopping, onStop, onError }: {
  id: string;
  list: Handover;
  /** The last answer has just listed the same. */
  repeated: boolean;
  stopping: boolean;
  onStop: () => void;
  onError: (e: Error) => void;
}) {
  const qc = useQueryClient();
  const change = useMutation({
    mutationFn: (body: Parameters<typeof api.changeHandover>[1]) => api.changeHandover(id, body),
    onError,
    onSettled: () => qc.invalidateQueries({ queryKey: ["thread", id] }),
  });
  const going = list.state === "going";
  const over = list.state === "ended";
  const items = over ? list.items.filter((row) => row.state === "ask") : list.items;
  if (over && items.length === 0) return null;
  const groups: HandoverRow[][] = [];
  for (const row of items) {
    if (groups.at(-1)?.[0].state === row.state) groups.at(-1)!.push(row);
    else groups.push([row]);
  }
  const title = {
    going: t`正在接着做没完成的`,
    ending: t`正在收尾`,
    ended: t`放了很久的这些，还做不做`,
    moved: t`换到另一条对话接着做`,
    list: t`交接清单 · 最新进度`,
  }[list.state];
  return (
    <Stack className="kit">
      <Panel label={title} hooks={{ "data-handover": list.state }} title={<Title level={3}>{title}</Title>}
        note={list.moved_to ? <Jump to={"/c/" + list.moved_to.id}>{list.moved_to.title}</Jump> : list.note && !over && <span role="status" className="tabular-nums">{list.note}</span>}
        act={going && <Button variant="ghost" icon={<Square className="size-3! fill-current" />} disabled={stopping} onClick={onStop}>{t`停止`}</Button>}>
        {groups.length > 0 && (
          <Fold start={over || !repeated} name={<Flex wrap className="gap-x-3 gap-y-1">{groups.map(([first, ...more]) => (
            <Tag key={first.state} tone={TONES[first.state] ?? "faint"}>{first.label || t`共`} <span className="tabular-nums">{more.length + 1}</span></Tag>
          ))}</Flex>}>
            <Stack className="gap-3 pt-2">
              {groups.map((rows) => (
                <Stack as="section" key={rows[0].state} className="gap-1.5" aria-label={rows[0].label} data-handover-group={rows[0].state}>
                  {groups.length > 1 && <Text size="xs" tone="soft" block>{rows[0].label}</Text>}
                  <Stack as="ul" className="gap-1.5">
                    {rows.map((row) => (
                      <Flex as="li" key={row.mission_id || row.thread_id} className="items-start">
                        <Stack className="flex-1 text-sm leading-6 wrap-anywhere">
                          <Jump to={row.to} className="block no-underline hover:underline">{withDates(row.title)}</Jump>
                          {row.note && <Text size="xs" tone="soft" block>{withDates(row.note)}</Text>}
                        </Stack>
                        {going && ["doing", "queued"].includes(row.state) && (
                          <Button variant="ghost" size="xs" className="-mr-2" disabled={change.isPending} aria-label={t`不做「${row.title}」`} title={row.state === "doing" ? t`停下这一件，其余照旧` : t`这一件不做了，其余照旧`}
                            onClick={() => change.mutate({ action: "drop", mission_id: row.mission_id, thread_id: row.thread_id })}>{t`不做`}</Button>
                        )}
                      </Flex>
                    ))}
                  </Stack>
                  {rows[0].state === "ask" && ["going", "ended"].includes(list.state) && (
                    <Flex wrap>
                      <Text size="xs" tone="soft">{t`多久以内的还算？`}</Text>
                      {([[31, t`一个月内`], [92, t`三个月内`], [3650, t`全都算`]] as const).map(([days, label]) => (
                        <Button key={days} disabled={change.isPending} onClick={() => change.mutate({ action: "take", days })}>{label}</Button>
                      ))}
                    </Flex>
                  )}
                </Stack>
              ))}
            </Stack>
          </Fold>
        )}
      </Panel>
    </Stack>
  );
}
