import { streamStatus } from "../../lib/decisions";
import { TopicNotes } from "./TopicNotes";
import { useEffect, useState, type ReactNode } from "react";
import {
  Activity,
  ArrowLeft,
  ChevronRight,
  Menu,
  MessagesSquare,
  Orbit,
  Plus,
  RefreshCw,
  Search,
} from "lucide-react";
import {
  api,
  type MatterDTO,
  type ThreadDTO,
  type NodeDTO,
  type FrontDeskStreamItemDTO,
} from "../../api/client";
import { Schedule, Timeline, TimerRow } from "./SessionInfo";
import { Pending, useRead } from "./session";

export const pages = { topics: "话题", timers: "定时任务", events: "事件流", activity: "运行与诊断" };
export type ExplorePage = keyof typeof pages;
type Props = {
  pins: string[];
  togglePin: (k: string) => void;
  focus: string;
  matters: MatterDTO[];
  page: ExplorePage;
  space: string;
  threads: ThreadDTO[];
  streams: FrontDeskStreamItemDTO[];
  nodes: NodeDTO[];
  select: (id: string) => void;
  menu: () => void;
  refresh: () => Promise<void>;
  revision: number;
  main: string;
};
function name(t: ThreadDTO) {
  return t.kind === "main" ? "总台" : t.title || t.status_line || "未命名会话";
}

function Catalog({ space, select, refresh, pins, togglePin, focus, matters, streams }: Props) {
  // Search results are paged independently from the live stream feed.
  const live = new Map(streams.filter((s) => s.space_id === space).map((s) => [s.id, s]));
  const [query, search] = useState("");
  const [topic, filter] = useState(focus);
  const [rows, setRows] = useState<ThreadDTO[]>([]);
  const [cursor, more] = useState("");
  const [busy, setBusy] = useState(false);
  const [complete, done] = useState(false);
  const [error, fail] = useState("");
  const [add, create] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setBusy(true);
    if (!cursor) setRows([]);
    const id = setTimeout(
      () => {
        api
          .threadCatalog(space, query, cursor, topic, signal)
          .then((t) => {
            if (signal.aborted) return;
            setRows((prev) => (cursor ? [...prev, ...t] : t));
            done(t.length < 60);
            fail("");
          })
          .catch((e) => {
            if (!signal.aborted) fail(e.message);
          })
          .finally(() => {
            if (!signal.aborted) setBusy(false);
          });
      },
      query ? 220 : 0,
    );
    return () => {
      clearTimeout(id);
      controller.abort();
    };
  }, [space, query, cursor, topic]);
  const groups = new Map<string, ThreadDTO[]>();
  for (const t of rows) {
    if (t.kind === "main") continue;
    const key = t.topic || "";
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key)!.push(t);
  }
  const choose = (v: string) => {
    more("");
    filter(v);
    search("");
    create(false);
  };
  return (
    <>
      <div className="ws-heading">
        {topic && (
          <button onClick={() => choose("")}>
            <ArrowLeft />
            全部话题
          </button>
        )}
        <h2>{topic || "话题与会话"}</h2>
        <button className="ws-primary" onClick={() => create(!add)}>
          <Plus />
          新建会话
        </button>
      </div>
      <div className="ws-search">
        <Search />
        <input
          type="search"
          value={query}
          placeholder={topic ? "搜索此话题中的会话和正文" : "搜索话题、会话标题和对话正文"}
          onChange={(e) => {
            more("");
            search(e.target.value);
          }}
        />
      </div>
      {add && (
        <form
          className="ws-form"
          onSubmit={async (e) => {
            e.preventDefault();
            const f = new FormData(e.currentTarget);
            try {
              setBusy(true);
              const t = await api.createThread({
                space_id: space,
                title: String(f.get("title")).trim(),
                topic: String(f.get("topic")).trim(),
              });
              await refresh();
              select(t.id);
            } catch (e) {
              fail(e instanceof Error ? e.message : "创建失败");
            } finally {
              setBusy(false);
            }
          }}
        >
          <label>
            话题
            <input
              name="topic"
              maxLength={100}
              list="topic-names"
              defaultValue={topic}
              placeholder="新建或选择已有话题，留空为独立会话"
            />
          </label>
          <datalist id="topic-names">
            {[...groups.keys()].filter(Boolean).map((g) => (
              <option key={g}>{g}</option>
            ))}
          </datalist>
          <label>
            会话标题
            <input name="title" placeholder="本次要讨论什么？" required />
          </label>
          <button disabled={busy}>创建并打开</button>
        </form>
      )}
      {error && <p role="alert">{error}</p>}
      {!busy && !groups.size && !error && (
        <div className="ws-empty">
          <Orbit size={32} />
          {query ? "未找到匹配内容" : "创建会话时填写话题，即可将多段独立讨论归到一起。"}
        </div>
      )}
      {[...groups].map(([key, items]) => (
        <section key={key} className="ws-group">
          <div className="flex items-center justify-between">
            <button disabled={!key || !!topic} onClick={() => choose(key)}>
              <Orbit />
              {key || "未归入话题"}
              <small>{items.length} 段会话</small>
              {key && !topic && <ChevronRight />}
            </button>
            {key && (
              <button onClick={() => togglePin(key)}>{pins.includes(key) ? "取消置顶" : "置顶"}</button>
            )}
          </div>
          {topic && items[0]?.topic && (
            <TopicNotes key={topic} thread={items[0]} matters={matters} select={select} />
          )}
          {items.map((t) => {
            const stream = live.get(t.id);
            const status = stream && streamStatus(stream);
            const preview = status && status !== "空闲" ? status : stream?.status_line || t.status_line || t.source_channel;
            return (
              <button className="ws-item" key={t.id} onClick={() => select(t.id)}>
                <MessagesSquare />
                <span>
                  <b>{name(t)}</b>
                  <small>
                    {!stream && t.state === "archived" ? "已归档" : preview} · {t.kind === "matter" ? "事项会话" : "会话"}
                  </small>
                </span>
                <small>{new Date(stream?.last_turn_at || t.last_turn_at || t.updated_at).toLocaleDateString()}</small>
                <ChevronRight />
              </button>
            );
          })}
        </section>
      ))}
      {busy ? (
        <p>正在查找…</p>
      ) : (
        !complete &&
        rows.length > 0 && (
          <button className="ws-link" onClick={() => more(rows.at(-1)!.id)}>
            加载更多
          </button>
        )
      )}
    </>
  );
}

function Timers({ space, threads, select, main, revision, refresh }: Props) {
  const options = threads.filter((t) => t.space_id === space);
  const [target, setTarget] = useState(main);
  const result = useRead(space + ":" + revision, () => api.listScheduledTimers());
  const records = result.data?.filter(
    (t) => t.thread_id === main || options.some((th) => th.id === t.thread_id),
  );
  return (
    <>
      <div className="ws-heading">
        <h2>定时任务</h2>
        <button onClick={result.retry}>
          <RefreshCw />
          刷新
        </button>
      </div>
      <div className="ws-form">
        <label>
          目标会话
          <select aria-label="目标会话" value={target} onChange={(e) => setTarget(e.target.value)}>
            <option value={main}>总台</option>
            {options
              .filter((t) => t.kind !== "main" && t.state === "open")
              .map((t) => (
                <option key={t.id} value={t.id}>
                  {name(t)}
                </option>
              ))}
          </select>
        </label>
        <Schedule
          key={target}
          threadId={target}
          refresh={async () => {
            result.retry();
            await refresh();
          }}
        />
      </div>
      {records ? (
        records.length ? (
          records.map((t) => (
            <section className="ws-group" key={t.id}>
              <button onClick={() => select(t.thread_id)}>
                {options.find((th) => th.id === t.thread_id)?.title || "总台"}
                <ChevronRight />
              </button>
              <TimerRow
                timer={t}
                refresh={async () => {
                  result.retry();
                  await refresh();
                }}
              />
            </section>
          ))
        ) : (
          <p className="ws-empty">当前空间暂无待触发的任务</p>
        )
      ) : (
        <Pending {...result} />
      )}
    </>
  );
}

function Events({ page, space, select, nodes, streams, revision }: Props) {
  const [q, search] = useState("");
  const [filter, choose] = useState("");
  const [source, setSource] = useState("");
  const [run, inspect] = useState("");
  const [term, submit] = useState("");
  const [version, update] = useState(revision);
  const [live, toggle] = useState(true);
  useEffect(() => {
    if (live) update(revision);
  }, [live, revision]);
  const result = useRead([term, space, version].join(":"), () => api.searchEvents(term, space));
  const events = (result.data || []).filter(
    (e) => (!filter || e.kind === filter) && (!source || source === e.source),
  );
  const runs = new Map<string, typeof events>();
  for (const ev of events) {
    if (ev.run_id) {
      if (!runs.has(ev.run_id)) runs.set(ev.run_id, []);
      runs.get(ev.run_id)!.push(ev);
    }
  }
  const latestRuns = [...runs]
    .map(([id, items]) => ({
      id,
      events: items,
      last: items.reduce((a, b) => (a.occurred_at > b.occurred_at ? a : b)),
    }))
    .sort((a, b) => b.last.occurred_at.localeCompare(a.last.occurred_at));
  const active = streams.filter((s) => s.group === "working");
  return (
    <>
      <div className="ws-heading">
        <h2>{pages[page]}</h2>
        <button onClick={() => toggle(!live)}>{live ? "暂停更新" : "继续更新"}</button>
        <button onClick={result.retry}>
          <RefreshCw />
          刷新
        </button>
      </div>
      {page === "activity" && (
        <>
          <div className="ws-stats">
            <strong>{active.length} 段会话进行中</strong>
            <span>{nodes.filter((n) => n.state === "online").length} 个节点在线</span>
            <span>{nodes.reduce((a, n) => a + n.active_slots, 0)} 个槽位在用</span>
          </div>
          {active.map((s) => (
            <button className="ws-item" onClick={() => select(s.id)} key={s.id}>
              <Activity />
              {s.title} · {s.active_harness} <ChevronRight />
            </button>
          ))}
        </>
      )}
      <form
        className="ws-search"
        onSubmit={(e) => {
          e.preventDefault();
          submit(q);
          choose("");
          setSource("");
          inspect("");
        }}
      >
        <Search />
        <input value={q} onChange={(e) => search(e.target.value)} type="search" placeholder="搜索事件内容" />
        <select aria-label="事件来源" value={source} onChange={(e) => setSource(e.target.value)}>
          <option value="">全部来源</option>
          {[...new Set(result.data?.map((e) => e.source).filter(Boolean))].map((k) => (
            <option key={k}>{k}</option>
          ))}
        </select>
        <select aria-label="事件类型" value={filter} onChange={(e) => choose(e.target.value)}>
          <option value="">全部类型</option>
          {[...new Set(result.data?.map((e) => e.kind))].map((k) => (
            <option key={k}>{k}</option>
          ))}
        </select>
        <button>搜索</button>
      </form>
      {run && (
        <div className="ws-group">
          <button onClick={() => inspect("")}>收起执行详情</button>
          <Timeline id={run} />
        </div>
      )}
      {!result.data ? (
        <Pending {...result} />
      ) : page === "activity" ? (
        <>
          <h3>最近执行 · {runs.size}</h3>
          {!latestRuns.length && <div className="ws-empty">没有匹配的执行记录</div>}
          {latestRuns.map((group) => {
            const e = group.last;
            const stream = streams.find((s) => s.id === e.thread_id);
            return (
              <section key={group.id} className="ws-event">
                <strong>{stream?.title || e.kind}</strong>
                <p>{e.summary}</p>
                <small>
                  {new Date(e.occurred_at).toLocaleString()} · {group.events.length} 条事件 ·{" "}
                  {nodes.find((n) => n.id === e.node_id)?.name || e.source}
                </small>
                <div>
                  <button
                    onClick={() => {
                      inspect(group.id);
                      document.querySelector(".ws-explore")?.scrollTo(0, 0);
                    }}
                  >
                    查看执行过程
                  </button>
                  {e.thread_id && <button onClick={() => select(e.thread_id!)}>打开会话</button>}
                </div>
              </section>
            );
          })}
        </>
      ) : events.length ? (
        events.map((e) => (
          <section className="ws-event" key={e.id}>
            <small>
              {new Date(e.occurred_at).toLocaleString()} · {e.source} · {e.kind}
            </small>
            <p>{e.summary}</p>
            {e.thread_id && <button onClick={() => select(e.thread_id!)}>打开会话</button>}
            {e.run_id && (
              <button
                onClick={() => {
                  inspect(e.run_id!);
                  document.querySelector(".ws-explore")?.scrollTo(0, 0);
                }}
              >
                查看执行过程
              </button>
            )}
            <details>
              <summary>事件信息</summary>
              <pre>{JSON.stringify(e, null, 2)}</pre>
            </details>
          </section>
        ))
      ) : (
        <div className="ws-empty">当前范围没有匹配的事件</div>
      )}
    </>
  );
}

export default function Explore(props: Props) {
  let body: ReactNode;
  switch (props.page) {
    case "topics":
      body = <Catalog {...props} />;
      break;
    case "timers":
      body = <Timers {...props} />;
      break;
    default:
      body = <Events {...props} />;
  }
  return (
    <div className="ws-explore">
      <header>
        <button className="md:hidden" aria-label="打开导航" onClick={props.menu}>
          <Menu />
        </button>
        {pages[props.page]}
      </header>
      <div>{body}</div>
    </div>
  );
}
