import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Link } from "wouter";
import { api, type PublishingItem } from "@/api/client";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { HOME } from "@/components/shell/pages";
import { clockTime, waitTime } from "@/lib/workStatus";
import "./publishing.css";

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
const isActive = (it: PublishingItem) => it.state === "queued" || it.state === "checking";
export type Releases = ReturnType<typeof useRailReleases> & { sought?: boolean; onSeen?: () => void };

/** 先申请的先轮到，所以从最下面数起。各个项目各排各的。 */
export function placeOf(it: PublishingItem, going: PublishingItem[], compact = false) {
  const same = going.filter((other) => other.board === it.board);
  const line = same.filter((other) => other.state === "queued").reverse();
  const checking = same.filter((other) => other.state === "checking").length;
  const nth = line.indexOf(it) + 1;
  return checking && !compact ? t`排第 ${nth}，等前面 ${checking} 项检查完` : t`排第 ${nth}`;
}

/** Only queued and checking releases belong to the running lane. */
export function Publishing({ of, children }: { of?: Releases; children?: (queue: ReactNode) => ReactNode }) {
  const { sought, onSeen } = of ?? {};
  const block = useRef<HTMLElement>(null);
  const here = !!of?.items.length;
  useEffect(() => {
    if (!sought || !here) return;
    // 抽屉和右栏刚打开还在动，等它站稳。
    const id = window.setTimeout(() => {
      const first = block.current?.querySelector("[data-release]:not([data-release=live]), .ax-released");
      if (first?.closest("details[data-task-group]")) first.closest("details")?.setAttribute("open", "");
      first?.scrollIntoView({ block: "start" });
      onSeen?.();
    }, 360);
    return () => window.clearTimeout(id);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sought, here]);
  if (!of || !here) return children?.(null) ?? null;
  const { active, going, live, boards } = of;
  const latest = live[0];
  const row = (it: PublishingItem, i: number) => <Release key={it.board + (it.commit ?? it.title) + i} it={it} whose={boards > 1 ? it.project : ""} place={it.state === "queued" ? placeOf(it, going, true) : ""} />;
  return (
    <section ref={block} aria-label={t`发布`} data-publishing>
      {children ? children(active.map(row)) : active.map(row)}
      {going.filter(it => !isActive(it)).map(row)}
      {latest && <details className="ax-released">
        <summary><Icon name="chev" className="xs" />{[t`最近上线`, latest.version, latest.at && clockTime(latest.at)].filter(Boolean).join(" · ")}</summary>
        {live.map(row)}
      </details>}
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
  const label = place || (state === "checking" ? t`上线检查中` : state === "live" && version ? version : word);
  const copy = <>
    <span className="companion-orow-ic" data-tone={tone}>{icon}</span>
    <span className="ax-release-title" title={[it.project, it.title, it.at && waitTime(it.at)].filter(Boolean).join(" · ")}>{whose && whose + " · "}{it.title}</span>
    <span data-release-step>{label}</span>
    {it.thread_id && <Icon name="chev" className="xs" />}
  </>;
  return (
    <article className="ax-release" data-release={state} title={it.commit?.slice(0, 9)}>
      {it.thread_id ? <Link href={`/c/${it.thread_id}`} className="ax-release-line" title={t`打开在等它的对话`}>{copy}</Link> : <div className="ax-release-line">{copy}</div>}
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
