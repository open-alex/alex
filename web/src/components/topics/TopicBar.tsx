import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useRef, useState, type RefObject } from "react";
import { Link, useLocation } from "wouter";
import { api, type TimelineRow } from "@/api/client";
import { stripTitleMarkdown } from "@/components/chat/chatUtils";
import { Banner } from "@/components/home/HomeNotices";
import { Icon } from "@/components/look/Icon";
import { HOME } from "@/components/shell/pages";
import { TopicMenu } from "./TopicMenu";

/** 只看着的那件事：叫什么、一共几条、有哪几条。以线上写的为准，线上还没有的看对话的清单。 */
export function useMatter(only: string, line: TimelineRow[], /** 线上已经只剩这一件了 */ alone: boolean) {
  const list = useQuery({ queryKey: ["threads"], queryFn: api.threads }).data;
  if (!only) return undefined;
  const threads = list ?? [];
  const rows = alone ? line : line.filter(({ thread }) => thread.id === only || thread.topic?.id === only);
  const topic = rows.find((r) => r.thread.topic)?.thread.topic ?? threads.find((th) => th.ID === only || th.topic?.id === only)?.topic;
  const listed = threads.filter((th) => th.ID === only || (topic && th.topic?.id === topic.id)).map((th) => ({ id: th.ID, title: stripTitleMarkdown(th.Title) }));
  /** 他在这件事里最后是在哪条说的，接着说就在那条。 */
  const latest = rows.filter((r) => r.kind === "said").at(-1)?.thread ?? listed[0];
  return {
    topic, listed, latest: latest && { id: latest.id, title: latest.title },
    title: topic?.title ?? rows[0]?.thread.title ?? listed[0]?.title ?? "",
    /** 有哪几条读到了没有。没读到的时候，has 说没有不算数。 */
    known: !!list,
    has: (id: string) => rows.some((r) => r.thread.id === id) || listed.some((th) => th.id === id),
  };
}
type Matter = NonNullable<ReturnType<typeof useMatter>>;

/** 只看一件事的时候，线上面写着看的是哪件，和怎么回去。 */
export function TopicBar({ of: { topic, title }, wrong }: { of: Matter; /** 读不到，多半是没有这件事了 */ wrong?: string }) {
  const [, navigate] = useLocation();
  const more = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const name = t`「${title}」的更多操作`;
  return (
    <div className="hm-banner" data-only>
      <Banner icon={<Icon name="suites" />} title={wrong ?? <span className="hm-only"><span className="ell">{t`只看《${title}》`}</span><span className="hm-sub">{t`${topic?.n ?? 1} 条对话`}</span></span>}
        acts={
          <>
            {topic && <button ref={more} type="button" className="ibtn sm" aria-haspopup="menu" aria-expanded={open} aria-label={name} title={name} onClick={() => setOpen(!open)}><Icon name="more" /></button>}
            <button type="button" className="btn xs" onClick={() => navigate(HOME)}>{t`看全部`}</button>
          </>
        } />
      {topic && <TopicMenu open={open} onClose={() => setOpen(false)} anchor={more as RefObject<HTMLElement | null>} topic={topic} />}
    </div>
  );
}

/** 这件事在线上一行都没有：定时任务每次做的，他没在里面说过话。从这里去看每一次。 */
export function NoLines({ of: { listed } }: { of: Matter }) {
  return (
    <div className="hm-blank" data-blank>
      <div className="companion-empty-chat">
        <div className="companion-empty-copy">
          <h2 className="companion-empty-name">{t`你还没有在这件事里说过话`}</h2>
          <p className="companion-empty-greeting">{t`它做了什么，写在下面这几条对话里。`}</p>
        </div>
        <div className="companion-choice-row hm-starters">
          {listed.slice(0, 6).map(({ id, title }) => <Link key={id} href={`/c/${id}`} className="companion-choice-pill"><Icon name="chat" /><span className="ell">{title}</span></Link>)}
        </div>
      </div>
    </div>
  );
}
