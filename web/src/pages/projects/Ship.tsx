import { t } from "@lingui/core/macro";
import { useState } from "react";
import { useLocation } from "wouter";
import type { PublishingItem } from "@/api/client";
import { placeOf, useReleases } from "@/components/home/Publishing";
import { Button, Go } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { Flex, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Empty, Row, Tag, type Tone } from "@/components/kit/parts";
import { clockTime, waitTime } from "@/lib/workStatus";

const FIRST = 8;
const stepOf = (it: PublishingItem) => ({
  queued: ["calm", t`排队中`, true], checking: ["live", t`检查中`], live: ["good", t`已上线`], failed: ["bad", t`没过`], held: ["warn", t`扣住了`], unknown: ["faint", t`状态不明`, true],
} satisfies Record<PublishingItem["state"], [Tone, string, dashed?: boolean]>)[it.state] as [Tone, string, dashed?: boolean];

/** 这个项目的发版工具写下的。没有接发版工具的项目是空的。 */
export const useShipping = (project: string) => {
  const { items, going, read } = useReleases();
  return { mine: items.filter((it) => it.project_ids?.includes(project)), going, read };
};
export function Ship({ project }: { project: string }) {
  const { mine, going, read } = useShipping(project), [, navigate] = useLocation(), [all, setAll] = useState(false), [why, setWhy] = useState<PublishingItem>();
  const live = mine.find((it) => it.state === "live" && it.version)?.version;
  if (!mine.length) return read ? <Empty title={t`没有发布记录`} note={t`这个项目的发版工具写下记录以后，在排的、没过的和上线了的都列在这里。`} /> : null;
  return (
    <Sec name={t`发布`} note={live && t`线上 ${live}`}>
      {mine.slice(0, all ? undefined : FIRST).map((it, i) => {
        const [tone, word, dashed] = stepOf(it), stopped = it.state === "failed" || it.state === "held", reason = stopped ? it.reason : undefined;
        return (
          <Row key={it.board + (it.commit ?? it.title) + i} hooks={{ "data-release": it.state }} title={it.title} time={it.at ? clockTime(it.at) : ""} onOpen={() => setWhy(it)}
            note={[it.state === "queued" && placeOf(it, going), reason, it.state === "live" && it.version, it.commit?.slice(0, 8)].filter(Boolean).join(" · ")}
            end={<Tag tone={tone} dashed={dashed} value={it.state === "live" ? 1 : undefined}>{word}</Tag>}
            menu={[!!it.thread_id && { label: t`打开在等它的对话`, onSelect: () => navigate("/c/" + it.thread_id) }]} />
        );
      })}
      {!all && mine.length > FIRST && <Flex className="k-head px-3 pt-1"><Button variant="ghost" onClick={() => setAll(true)}>{t`再看 ${mine.length - FIRST} 条`}</Button></Flex>}
      {why && (
        <Dialog open size="lg" onOpenChange={(open) => { if (!open) setWhy(undefined); }} title={t`发布详情`} note={[stepOf(why)[1], why.version, why.commit?.slice(0, 8), why.at && waitTime(why.at)].filter(Boolean).join(" · ")}
          foot={<>{why.thread_id && <Go to={"/c/" + why.thread_id}>{t`打开在等它的对话`}</Go>}<Button onClick={() => setWhy(undefined)}>{t`关闭`}</Button></>}>
          <Text block strong className="leading-6 break-words">{why.title}</Text>
          {why.reason && <Text block className="leading-6 break-words whitespace-pre-wrap">{why.reason}</Text>}
        </Dialog>
      )}
    </Sec>
  );
}
