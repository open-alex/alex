import "@/styles/graphite.css";
import "./preferences.css";
import { t } from "@lingui/core/macro";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { ChevronDown, ChevronLeft, ChevronUp, Search } from "lucide-react";
import { useRef, useState } from "react";
import { Link, useParams, useSearch } from "wouter";
import { api, type ResultAsk, type ResultList } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { ResultDetail } from "@/components/results/ResultDetail";
import { ResultRow } from "@/components/results/ResultRow";
import { isUnread, Unread } from "@/components/Unread";
import { useSettled } from "@/lib/useSettled";
import { PhoneViews, WorkHeader } from "./WorkHeader";

const FIRST = 40;
export const useResults = (ask: ResultAsk) => useQuery({ queryKey: ["results", ask], queryFn: () => api.results(ask) });
/** 进度页用得上的是哪几件，跟着进度变，所以和进度一起重读。 */
export const useProgressResults = () => useQuery({ queryKey: ["progress", "results"], queryFn: () => api.results({ for: "progress" }) });

const groupName = (state: string) => ({ owner: t`等你`, doing: t`在路上`, failed: t`没有上成`, idle: t`待开始`, done: t`做完了` })[state];

/** 全部事项，和点开的那一件。分组、先后和搜索由 Hub 算，这里只拿最前面的一些。 */
export function ResultsPage() {
  const { resultId: id } = useParams<{ resultId?: string }>();
  const [words, setWords] = useState(new URLSearchParams(useSearch()).get("q") ?? "");
  const [most, setMost] = useState(FIRST);
  const find = useSettled(words.trim()), ask = { q: find, limit: String(most) };
  const q = useQuery({ queryKey: ["results", ask], queryFn: () => api.results(ask), enabled: !id });
  // 换了词、再看一些的时候，原来那份留到新的读到为止。没读到也留着，只在旁边说一声。
  const had = useRef<{ find: string; list: ResultList }>(null);
  if (q.data) had.current = { find, list: q.data };
  const list = had.current?.list, lost = isUnread(q), other = had.current?.find !== words.trim();
  // 换到下一件时，两个按钮留在原处，读到了才指向新的邻居，之前按了不动。
  const near = useQuery({ queryKey: ["result", id], queryFn: () => api.result(id!), enabled: !!id, placeholderData: keepPreviousData });
  const go = (r: { id: string; title: string } | undefined, name: string, Icon: typeof ChevronUp) => r
    ? <Link href={"/results/" + (near.isPlaceholderData ? id : r.id)} onClick={(e) => { if (near.isPlaceholderData) e.preventDefault(); }} className="res-step" aria-label={`${name}：${r.title}`} title={r.title}><Icon size={17} aria-hidden /></Link>
    : <span className="res-step" aria-hidden><Icon size={17} /></span>;
  return (
    <div className="graphite-page preferences-page results-page flex min-h-0 min-w-0 flex-1 flex-col">
      <WorkHeader view={id ? "detail" : "list"} />
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="workspace">
          {id ? (
            <>
              <nav className="res-bar" aria-label={t`事项`}><Link href="/results"><ChevronLeft size={16} aria-hidden />{t`全部事项`}</Link><span>{go(near.data?.before, t`上一件`, ChevronUp)}{go(near.data?.after, t`下一件`, ChevronDown)}</span></nav>
              <ResultDetail id={id} />
            </>
          ) : (
            <>
              <PhoneViews view="list" />
              <TextField className="work-search mb-5" prefix={<Search size={16} aria-hidden />} size="lg" type="search" clearable labels={{ clear: t`清除搜索` }} aria-label={t`搜索事项`} placeholder={t`搜事项、产物，或者你说过的话`} value={words} onChange={(e) => { setWords(e.target.value); setMost(FIRST); }} />
              {lost && other && <Unread of={q} className="mb-3" />}
              {!list ? !lost && <p role="status">{t`正在加载…`}</p> : (
                <div className="res-found" data-behind={(other && list.results.length > 0) || undefined}>
                  {list.groups.map(({ state, count }) => {
                    const rows = list.results.filter((r) => r.state === state), name = groupName(state);
                    return rows.length > 0 && <section key={state} aria-label={name} data-result-group={state} className="res-group"><h2>{name}<span>{count}</span></h2>{rows.map((r) => <ResultRow key={r.id} result={r} />)}</section>;
                  })}
                  {list.groups.reduce((n, g) => n + g.count, 0) > list.results.length && (lost && !other
                    ? <Unread of={q} className="px-4" />
                    : <Button variant="ghost" className="res-more" loading={!other && q.isLoading} onClick={() => setMost(most + FIRST)}>{t`再看一些`}</Button>)}
                  {!list.results.length && (other
                    ? !lost && <p role="status" className="res-none">{t`正在找…`}</p>
                    : <p className="res-none">{find ? t`没有匹配的事项。` : t`还没有做出来的东西。交代一件事，做好以后会列在这里。`}</p>)}
                  <p className="res-foot"><Link href="/missions">{t`自动推进和等待的记录`}</Link></p>
                </div>
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
}
