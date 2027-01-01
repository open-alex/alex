import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { api, type PublishingItem } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Stack, Text } from "@/components/kit/layout";
import { Mark, Row, type Tone } from "@/components/kit/parts";
import { HOME } from "@/components/shell/pages";
import { clockTime, waitTime } from "@/lib/workStatus";

/** 已上线的只列最近这几条。 */
const LATELY = 3;

/** 点到总台的「发布」：打开右栏或抽屉，滚到那一块。 */
export const RELEASES = HOME + "?show=releases";

const since = (it: PublishingItem) => (it.at ? Date.parse(it.at) : 0);

/** 各个项目的发版工具写下的，每份里新的在前。没有就是空的，页面上什么都不多。 */
export function useReleases(enabled = true) {
  const query = useQuery({ queryKey: ["publishing"], queryFn: api.publishing, enabled });
  const items = query.data?.items ?? [];
  const going = items.filter((it) => it.state !== "live");
  return { items, going, read: !query.isPending };
}

// Group only in the rail. Stage and the project view still see every commit.
// A board is newest first, including retries with identical timestamps.
export function useRailReleases() {
  const { items, read } = useReleases();
  const rows = useMemo(() => railRows(items), [items]);
  return { ...rows, read };
}

function railRows(raw: PublishingItem[]) {
  const latest = new Map<string, PublishingItem>();
  const key = (it: PublishingItem) => JSON.stringify([it.board, it.group, it.version]);
  for (const it of raw) {
    if (!it.group) continue;
    const old = latest.get(key(it));
    if (!old || since(it) > since(old)) latest.set(key(it), it);
  }
  const items = raw.filter(it => !it.group || latest.get(key(it)) === it);
  const going = items.filter(it => it.state !== "live");
  return {
    items, going, active: going.filter(isActive), boards: new Set(items.map(it => it.board)).size,
    live: items.filter(it => it.state === "live").sort((a, b) => since(b) - since(a)).slice(0, LATELY),
    stuck: going.some(it => it.state === "failed" || it.state === "held"),
  };
}
export const isActive = (it: PublishingItem) => it.state === "queued" || it.state === "checking";
export type Releases = ReturnType<typeof useRailReleases> & { sought?: boolean; onSeen?: () => void };

/** 先申请的先轮到，所以从最下面数起。各个项目各排各的。 */
export function placeOf(it: PublishingItem, going: PublishingItem[], compact = false) {
  const same = going.filter((other) => other.board === it.board);
  const line = same.filter((other) => other.state === "queued").reverse();
  const checking = same.filter((other) => other.state === "checking").length;
  const nth = line.indexOf(it) + 1;
  return checking && !compact ? t`排第 ${nth}，等前面 ${checking} 项检查完` : t`排第 ${nth}`;
}

/** 走到哪一步。 */
const stepName = (state: PublishingItem["state"]) => ({ queued: t`排队中`, checking: t`检查中`, live: t`已上线`, failed: t`没过`, held: t`扣住了`, unknown: t`状态不明` })[state];
const MARK: Record<PublishingItem["state"], { tone: Tone; value?: number; dashed?: boolean }> = { queued: { tone: "calm", dashed: true }, checking: { tone: "live" }, live: { tone: "good", value: 1 }, failed: { tone: "bad" }, held: { tone: "warn" }, unknown: { tone: "faint", dashed: true } };
/** One release: what it is, how far it is, and the conversation that waits for it. What did not pass says why. */
export function Release({ it, of }: { it: PublishingItem; of: Releases }) {
  const { state, version } = it, word = state === "queued" ? placeOf(it, of.going, true) : state === "checking" ? t`上线检查中` : state === "live" && version ? version : stepName(state);
  return (
    <Stack role="listitem">
      <Row title={<span title={[it.title, it.commit?.slice(0, 9), it.at && waitTime(it.at)].filter(Boolean).join(" · ")}>{it.title}</span>} note={[of.boards > 1 && it.project, word].filter(Boolean).join(" · ")} time={it.at ? clockTime(it.at) : ""} lead={<Mark {...MARK[state]} />} to={it.thread_id && "/c/" + it.thread_id} hooks={{ "data-release": state }} bare />
      {it.reason && (state === "failed" || state === "held") && <Stack className="pr-2 pb-2 pl-8"><Reason text={it.reason} /></Stack>}
    </Stack>
  );
}

/** 长的先露几行，写明还有，点了就地看全。 */
export function Reason({ text }: { text: string }) {
  const [whole, setWhole] = useState(false), long = text.length > 160 || text.split("\n").length > 4;
  return <Stack className="items-start">
    <Text size="xs" tone="soft" block data-release-why className={"whitespace-pre-wrap [overflow-wrap:anywhere]" + (long && !whole ? " line-clamp-4" : "")}>{text}</Text>
    {long && <Button variant="ghost" size="xs" className="-ml-2" aria-expanded={whole} onClick={() => setWhole(!whole)}>{whole ? t`收起` : t`看全文`}</Button>}
  </Stack>;
}
