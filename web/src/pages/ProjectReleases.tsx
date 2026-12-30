import { t } from "@lingui/core/macro";
import { useState } from "react";
import { Link } from "wouter";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { placeOf, Reason, stepOf, useReleases } from "@/components/home/Publishing";
import { clockTime, waitTime } from "@/lib/workStatus";

const first = 8;

/** 这个项目的发版工具写下的：在排的、没过的和上线了的。 */
export function ProjectReleases({ project }: { project: string }) {
  const [all, setAll] = useState(false);
  const { items, going } = useReleases();
  const mine = items.filter((it) => it.project_ids?.includes(project));
  if (!mine.length) return null;
  return (
    <Card as="section" aria-label={t`发布`} data-project-releases>
      <CardHeader title={t`发布`} />
      <CardContent>
        {mine.slice(0, all ? undefined : first).map((it, i) => (
          <div key={it.board + (it.commit ?? it.title) + i} data-release={it.state}>
            <div className="ws-row" title={it.commit?.slice(0, 9)}>
              <div className="ws-row-main"><strong title={it.title}>{it.title}</strong></div>
              <div className="ws-row-meta">
                <span>{[stepOf(it.state)[0], it.state === "queued" && placeOf(it, going), it.state === "live" && it.version].filter(Boolean).join(" · ")}</span>
                {it.at && <time dateTime={it.at} title={waitTime(it.at)}>{clockTime(it.at)}</time>}
                {it.thread_id && <Link className="text-[var(--working-fg)] hover:underline" href={"/c/" + it.thread_id}>{t`打开在等它的对话`}</Link>}
              </div>
            </div>
            {it.reason && (it.state === "failed" || it.state === "held") && <Reason text={it.reason} />}
          </div>
        ))}
        {!all && mine.length > first && <button type="button" className="mt-2 text-[12px] text-[var(--working-fg)] hover:underline" onClick={() => setAll(true)}>{t`再看 ${mine.length - first} 条`}</button>}
      </CardContent>
    </Card>
  );
}
