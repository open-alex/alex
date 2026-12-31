import "@/styles/graphite.css";
import "./preferences.css";
import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, ChevronLeft, ChevronUp, Search } from "lucide-react";
import { useState } from "react";
import { Link, useParams, useSearch } from "wouter";
import { api, type WorkResult } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { ResultDetail } from "@/components/results/ResultDetail";
import { ResultRow } from "@/components/results/ResultRow";
import { isUnread, Unread } from "@/components/Unread";
import { PhoneViews, WorkHeader } from "./WorkHeader";

const FIRST = 40;
export const useResults = () => useQuery({ queryKey: ["results"], queryFn: api.results });

/** 按要不要他管来分：等他的在最前，做完的在最后。 */
export function resultGroups(list: WorkResult[]) {
  const of = (...states: string[]) => list.filter((r) => states.includes(r.state));
  return [
    { key: "owner", name: t`等你`, rows: of("owner") },
    { key: "doing", name: t`在路上`, rows: of("doing") },
    { key: "failed", name: t`没有上成`, rows: of("failed") },
    { key: "idle", name: t`待开始`, rows: of("idle") },
    { key: "done", name: t`做完了`, rows: of("done") },
  ].filter((g) => g.rows.length);
}
const inWords = (r: WorkResult) => [r.title, r.summary, r.said, ...r.products.flatMap((p) => [p.title, p.note, p.commit]), ...r.threads.map((x) => x.title)].join(" ").toLowerCase();

/** 全部事项，和点开的那一件。 */
export function ResultsPage() {
  const { resultId: id } = useParams<{ resultId?: string }>();
  const q = useResults(), all = q.data ?? [];
  const [words, setWords] = useState(new URLSearchParams(useSearch()).get("q") ?? "");
  const [most, setMost] = useState(FIRST);
  const find = words.trim().toLowerCase(), groups = resultGroups(all), order = groups.flatMap((g) => g.rows);
  const at = order.findIndex((r) => r.id === id), step = (by: number) => (at >= 0 ? order[at + by] : undefined);
  const go = (r: WorkResult | undefined, name: string, Icon: typeof ChevronUp) => r
    ? <Link href={"/results/" + r.id} className="res-step" aria-label={`${name}：${r.title}`} title={r.title}><Icon size={17} aria-hidden /></Link>
    : <span className="res-step" aria-hidden><Icon size={17} /></span>;
  let left = most;
  return (
    <div className="graphite-page preferences-page results-page flex min-h-0 min-w-0 flex-1 flex-col">
      <WorkHeader view={id ? "detail" : "list"} />
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="workspace">
          {id ? (
            <>
              <nav className="res-bar" aria-label={t`事项`}><Link href="/results"><ChevronLeft size={16} aria-hidden />{t`全部事项`}</Link><span>{go(step(-1), t`上一件`, ChevronUp)}{go(step(1), t`下一件`, ChevronDown)}</span></nav>
              <ResultDetail id={id} />
            </>
          ) : (
            <>
              <PhoneViews view="list" />
              {isUnread(q) ? <Unread of={q} /> : !q.data ? <p role="status">{t`正在加载…`}</p> : (
                <>
                  <TextField className="work-search mb-5" prefix={<Search size={16} aria-hidden />} size="lg" type="search" clearable labels={{ clear: t`清除搜索` }} aria-label={t`搜索事项`} placeholder={t`搜事项、产物，或者你说过的话`} value={words} onChange={(e) => { setWords(e.target.value); setMost(FIRST); }} />
                  {groups.map((g) => {
                    const fit = find ? g.rows.filter((r) => inWords(r).includes(find)) : g.rows, rows = fit.slice(0, Math.max(0, left));
                    left -= rows.length;
                    return rows.length > 0 && <section key={g.key} aria-label={g.name} data-result-group={g.key} className="res-group"><h2>{g.name}<span>{fit.length}</span></h2>{rows.map((r) => <ResultRow key={r.id} result={r} />)}</section>;
                  })}
                  {left <= 0 && <Button variant="ghost" className="res-more" onClick={() => setMost(most + FIRST)}>{t`再看一些`}</Button>}
                  {!all.length ? <p className="res-none">{t`还没有做出来的东西。交代一件事，做好以后会列在这里。`}</p> : find && left === most && <p className="res-none">{t`没有匹配的事项。`}</p>}
                  <p className="res-foot"><Link href="/missions">{t`自动推进和等待的记录`}</Link></p>
                </>
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
}
