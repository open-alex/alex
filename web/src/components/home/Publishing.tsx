import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { Link } from "wouter";
import { api, type PublishingItem } from "@/api/client";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { HOME } from "@/components/shell/pages";
import { clockTime, waitTime } from "@/lib/workStatus";
import "./publishing.css";

/** 已上线的只列最近这几条。 */
const LATELY = 3;
const SHUT = "alex-released";
/** 点到总台的「发布」：打开右栏或抽屉，滚到那一块。 */
export const RELEASES = HOME + "?show=releases";

const since = (it: PublishingItem) => (it.at ? Date.parse(it.at) : 0);

/** 各个项目的发版工具写下的，每份里新的在前。没有就是空的，页面上什么都不多。 */
export function useReleases(enabled = true) {
  const query = useQuery({ queryKey: ["publishing"], queryFn: api.publishing, enabled });
  const items = query.data?.items ?? [];
  const going = items.filter((it) => it.state !== "live");
  return {
    items, going, boards: new Set(items.map((it) => it.board)).size, read: !query.isPending,
    live: items.filter((it) => it.state === "live").sort((a, b) => since(b) - since(a)).slice(0, LATELY),
    stuck: going.some((it) => it.state === "failed" || it.state === "held"),
  };
}
export type Releases = ReturnType<typeof useReleases>;

/** 先申请的先轮到，所以从最下面数起。各个项目各排各的。 */
export function placeOf(it: PublishingItem, going: PublishingItem[]) {
  const same = going.filter((other) => other.board === it.board);
  const line = same.filter((other) => other.state === "queued").reverse();
  const checking = same.filter((other) => other.state === "checking").length;
  const nth = line.indexOf(it) + 1;
  return checking ? t`排第 ${nth}，等前面 ${checking} 项检查完` : t`排第 ${nth}`;
}

export function Publishing({ of: { items, going, live, stuck, boards }, sought, onSeen }: { of: Releases; /** 他点过来就是看这一块的 */ sought?: boolean; onSeen?: () => void }) {
  const block = useRef<HTMLElement>(null);
  const here = items.length > 0;
  useEffect(() => {
    if (!sought || !here) return;
    // 抽屉和右栏刚打开还在动，等它站稳。
    const id = window.setTimeout(() => {
      block.current?.scrollIntoView({ block: "start" });
      onSeen?.();
    }, 360);
    return () => window.clearTimeout(id);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sought, here]);
  const [open, setOpen] = useState(() => localStorage.getItem(SHUT) !== "shut");
  if (!items.length) return null;
  const row = (it: PublishingItem, i: number) => <Release key={it.board + (it.commit ?? it.title) + i} it={it} whose={boards > 1 ? it.project : ""} place={it.state === "queued" ? placeOf(it, going) : ""} />;
  return (
    <section ref={block} className="companion-panel-card" aria-label={t`发布`} data-publishing>
      <div className="companion-panel-card-head">
        <span className="companion-panel-card-title"><span className="companion-panel-dot" data-s={stuck ? "wait" : going.length ? "run" : ""} /><span>{t`发布`}{boards === 1 && <span className="ax-release-whose"> · {items[0]!.project}</span>}</span></span>
        {" "}<span className="companion-sec-count num">{going.length || ""}</span>
      </div>
      <div className="companion-sec-body">
        {going.map(row)}
        {live.length > 0 && (
          <details className="ax-released" open={open} onToggle={(e) => {
            const now = e.currentTarget.open;
            setOpen(now);
            localStorage.setItem(SHUT, now ? "open" : "shut");
          }}>
            <summary><Icon name="chev" className="xs" />{t`最近上线`}<span className="num">{live.length}</span></summary>
            {live.map(row)}
          </details>
        )}
      </div>
    </section>
  );
}

/** 走到哪一步：一个词、颜色和图标。 */
export const stepOf = (state: PublishingItem["state"]) => (({
  queued: [t`排队中`, undefined, <Icon name="hourglass" />],
  checking: [t`检查中`, "working", <Spin />],
  live: [t`已上线`, "ok", <Icon name="check" />],
  failed: [t`没过`, "error", <Icon name="x" />],
  held: [t`扣住了`, "attention", <Icon name="pause" />],
  unknown: [t`状态不明`, undefined, <Icon name="more" />],
}) as const)[state];

function Release({ it, place, whose }: { it: PublishingItem; place: string; /** 不止一个项目时写明是谁的 */ whose: string }) {
  const { state, version } = it;
  const [word, tone, icon] = stepOf(state);
  const copy = (
    <>
      <span className="companion-orow-ic" data-tone={tone}>{icon}</span>
      <span className="companion-orow-copy">
        <span className="companion-orow-title">{it.title}</span>
        <span className="companion-orow-sub">
          {[whose, word, place, state === "live" && version].filter(Boolean).join(" · ")}
          {it.at && <> · <time dateTime={it.at} title={waitTime(it.at)}>{clockTime(it.at)}</time></>}
          {it.thread_id && <> · {t`有对话在等`}</>}
        </span>
      </span>
      {it.thread_id && <Icon name="chev" className="xs" />}
    </>
  );
  return (
    <article className="hm-sw ax-release" data-release={state} title={it.commit?.slice(0, 9)}>
      {it.thread_id ? <Link href={`/c/${it.thread_id}`} className="hm-sw-main" title={t`打开在等它的对话`}>{copy}</Link> : <div className="hm-sw-main">{copy}</div>}
      {it.reason && (state === "failed" || state === "held") && <Reason text={it.reason} />}
    </article>
  );
}

/** 长的先露几行，写明还有，点了就地看全。 */
export function Reason({ text }: { text: string }) {
  const [whole, setWhole] = useState(false);
  const long = text.length > 160 || text.split("\n").length > 4;
  return (
    <div className="hm-sw-more">
      <p className="ax-release-why" data-cut={(long && !whole) || undefined}>{text}</p>
      {long && <button type="button" className="hm-to hm-soft" aria-expanded={whole} onClick={() => setWhole(!whole)}>{whole ? t`收起` : t`看全文`}</button>}
    </div>
  );
}
