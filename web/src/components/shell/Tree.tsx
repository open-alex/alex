import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { Archive, Reply } from "lucide-react";
import { createContext, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent, type MouseEvent, type ReactNode } from "react";
import { Link, useLocation } from "wouter";
import { ownerNotes, useWorkStatus } from "@/lib/workStatus";
import { DeskNotes } from "@/components/home/DeskNote";
import { api } from "@/api/client";
import { Spin, useStays } from "@/components/look/Fold";
import { Icon, type IconName } from "@/components/look/Icon";
import { Head, Item, Line, Menu } from "@/components/look/Menu";
import { useProjectTalk } from "./useProjectTalk";
import "./navigation.css";
import { useOnly } from "@/components/topics/only";
import { TopicMenu } from "@/components/topics/TopicMenu";
import { reducedMotion } from "@/lib/motion";
import { COLORS, useDots } from "./dots";
import { MergeProject } from "@/components/MergeProject";
import { Mark } from "./Mark";
import { play, Slides } from "./motion";
import { keep } from "./tabs";
import { active, grouped, justFiled, owed, owedTogether, passes, recentGroups, stateOf, STATES, together, twigs, waiting, when, type By, type Filter, type Group, type Talk, type Twig } from "./twigs";
import { useArrivals, useFilingNow } from "./filed";
import { useFiling } from "./useFiling";
import { useLayout } from "./useLayout";
import { useNewTalk } from "./useNewTalk";
import { inHisOrder, useProjectOrder } from "./useProjectOrder";
import { useOutside } from "./useOutside";
import { usePin } from "./usePin";
import { useTalks, WHOLE, type Talks } from "./useTalks";

/** 四个并排，英文里要用短的。 */
const FILTERS: [Filter, string][] = [["recent", t`最近`], ["run", t({ message: "进行中", context: "筛选" })], ["wait", t({ message: "等你", context: "筛选" })], ["all", t`全部`]];
const EMPTY: Record<Filter, string> = { all: t`还没有对话`, wait: t`没有等你的`, run: t`暂无进行中的对话`, recent: t`还没有最近的对话` };
const WAYS: [By, string, IconName][] = [["project", t`按项目`, "folder"], ["device", t`按设备`, "monitor"], ["state", t`按状态`, "checks"], ["time", t`按时间`, "clock"], ["folder", t`按目录`, "code"]];
const GROUP_ICON: Partial<Record<By, IconName>> = { device: "monitor", time: "clock", folder: "code" };
/** 左栏里一组先放这么多条，其余的点了再放。要他看的、在跑的、正看着的、刚归好的不算在里面。 */
const FIRST = 8;
/** 两天没有动静的项目先收着。 */
const QUIET = 2 * 864e5;
/** 收起来的动画走完要这么久。 */
const FOLDING = 260;

/** 一页共用一次选择，手机抽屉重开和切换宽窄时保留，新页面从最近开始。 */
export const TreeFilter = createContext<[Filter, (next: Filter) => void] | null>(null);

interface TreeProps {
  list: Talks;
  /** 一共有几件在等他。不全在这棵树里：有的没有对话，有的在群里，有的那条对话更早。 */
  owner: number;
  /** 正看着的那条 */
  current?: string;
  /** 要新开一条了，手机上先收起抽屉 */
  onNew?: () => void;
  /** 一组先放几条。手机的抽屉占满屏，放得多，昨晚那条点开抽屉就看得见。 */
  first?: number;
}

/** 左栏的对话：项目，一件事，再是对话。只有一条的那件事直接就是那条对话。 */
export function Tree({ list: whole, owner, current: thread, onNew, first = FIRST }: TreeProps) {
  const [pathname] = useLocation(), current = thread ?? pathname;
  const [narrow, setNarrow] = useState(WHOLE);
  const [finding, setFinding] = useState(false);
  const finder = useRef<HTMLButtonElement>(null);
  const words = narrow.words.trim(), narrowed = !!(words || narrow.node || narrow.place);
  const found = useTalks(narrow, narrowed);
  // 新的结果到之前，眼前还是原来那些，不空一下。
  const before = useRef(whole);
  const list = !narrowed ? whole : found.ready || found.failed || found.talks.length ? found : before.current;
  useEffect(() => void (before.current = list));
  const { rest, busy, failed, ready } = list;
  // Alex 的对话读到了再一起放，不然先出来的那些会把组的先后定下来。
  const outside = useOutside(narrow);
  const talks = useMemo(() => (ready && outside.length ? [...list.talks, ...outside].sort((a, b) => b.at - a.at) : list.talks), [ready, list.talks, outside]);
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data ?? [];
  const newTalk = useNewTalk();
  const { layout, save } = useLayout();
  const { colorOf, paint } = useDots();
  const savedBy: By = layout.tree?.by ?? "project", shut = layout.tree?.shut;
  const [pageFilter, setPageFilter] = useContext(TreeFilter)!;
  // 搜索、归档和设备范围可以找回历史对话，退出后接着看原来选的状态。
  const [within, setWithin] = useState<Filter>("all");
  const filter = narrowed ? within : pageFilter;
  const [quick, setQuick] = useState<"unread" | "failed" | "done" | "">("");
  const [scope, setScope] = useState<Pick<Group, "id" | "name">>();
  const recent = filter === "recent" && !quick;
  const flat = recent && !!layout.tree?.recent_flat;
  const by = recent ? "project" : savedBy;
  const groupName = flat ? t`平铺` : WAYS.find(([w]) => w === by)![1];
  // 在「进行中」打开的那条刚结束时，留到切走为止。计数仍然只数在跑的。
  const kept = useRef("");
  const tracking = !quick && filter === "run" && !narrowed;
  useLayoutEffect(() => {
    if (!tracking || kept.current !== current) kept.current = "";
    if (tracking && talks.some((x) => x.id === current && passes(x, "run"))) kept.current = current;
  }, [current, tracking, talks]);
  const pick = (next: Filter) => {
    setQuick("");
    setScope(undefined);
    if (next === "recent" && narrowed) {
      setFinding(false);
      setNarrow(WHOLE);
      setWithin("all");
      setPageFilter(next);
    } else if (narrowed) setWithin(next);
    else setPageFilter(next);
  };
  const unreadCount = talks.filter((item) => item.unread).length;
  const failedCount = talks.filter((item) => item.failed).length;
  const seen = useRef<Record<By, string[]>>({ project: [], device: [], state: [], time: [], folder: [] });
  // 置顶的从它那一组挪到最上面，先置顶的在前，新来一句也不换位置。归在哪个项目、哪件事都没变，取消了就回去。归档的里面不分。
  const canPin = narrow.place !== "archived";
  const [pinned, groups] = useMemo(() => {
    const up = canPin ? talks.filter((x) => x.pinned).sort((a, b) => a.pinned - b.pinned) : [];
    const rest = up.length ? talks.filter((x) => !x.pinned) : talks;
    return [up, recent ? recentGroups(rest, current, flat) : grouped(rest, by, seen.current[by])];
  }, [talks, by, canPin, recent, current, flat]);
  const running = useMemo(() => {
    const counts = new Map<string, number>();
    for (const x of talks) if (passes(x, "run")) {
      const id = x.project?.id ?? "";
      counts.set(id, (counts.get(id) ?? 0) + 1);
    }
    return counts;
  }, [talks]);

  // 自己打开过的，动静没了也不自己合上，免得正看着就缩回去。
  const stayed = useRef(new Set<string>());
  const isOpen = (key: string, usual: () => boolean) => {
    const chosen = shut?.[key];
    if (chosen !== undefined) return !chosen;
    if (!recent && filter !== "all") return true;
    if (!stayed.current.has(key) && usual()) stayed.current.add(key);
    return stayed.current.has(key);
  };
  const isCurrent = (talk: Talk) => talk.id === current;
  // 搜索和快捷筛选临时摊开，不覆盖本人保存的收放。四个常用状态都能正常收放。
  const spread = narrowed || !!quick || !!scope;
  const wholeProject = by === "project" && filter === "all" && !spread;
  // 刚建的项目正往里归，那一组就算还空着也列出来，写着看到第几条。
  const now = useFilingNow(), filing = wholeProject && canPin && now?.running ? now : undefined;
  const groupOpen = (g: Group) => spread || isOpen(g.key, () =>
    recent ? g === groups[0] || g.talks.some((x) => isCurrent(x) || Date.now() - x.at < QUIET) : by !== "project" || !!filing?.for.includes(g.id) || g.talks.some((x) => active(x) || isCurrent(x) || justFiled(x) || Date.now() - x.at < QUIET));
  const twigOpen = (twig: Twig) => spread || isOpen(twig.key, () => twig.talks.some((x) => active(x) || isCurrent(x)));
  /** 先记下来的先丢：接口只收这么多。 */
  const store = (change: Record<string, boolean>) => save({ tree: { ...layout.tree, by: savedBy, shut: Object.fromEntries(Object.entries({ ...shut, ...change }).slice(-900)) } });

  const fits = (x: Talk) => {
    if (quick === "unread") return x.unread;
    if (quick === "failed") return x.failed;
    if (quick === "done") return stateOf(x) === "done";
    if (scope && (x.project?.id ?? "") !== scope.id) return false;
    return recent || passes(x, filter) || (tracking && kept.current === current && isCurrent(x));
  };
  const box = useRef<HTMLDivElement>(null);
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects }).data ?? [];
  const { drag, onPointerDown } = useFiling(box, projects, by === "project" && canPin && !recent);
  const canOrder = by === "project" && canPin && !recent;
  const listed = (canOrder ? inHisOrder(groups, layout.projects) : groups).map((g) => ({ g, talks: g.talks.filter(fits) })).filter((x) => x.talks.length > 0);
  // 平时不列空的项目；拖着的时候都要放得进去，排在没归项目的上面。
  const empty = drag ? [...projects, { id: "", name: t`没归项目` }].filter((p) => !listed.some(({ g }) => g.id === p.id)).map(({ id, name }) => ({ g: { key: "p:" + id, id, name, talks: [] }, talks: [] })) : [];
  const awaited = filing && !drag ? projects.filter((p) => filing.for.includes(p.id) && !listed.some(({ g }) => g.id === p.id)).map(({ id, name }) => ({ g: { key: "p:" + id, id, name, talks: [] }, talks: [] })) : [];
  const shown = [...awaited, ...listed.filter(({ g }) => g.id || !drag), ...empty, ...listed.filter(({ g }) => !g.id && drag)];
  const pins = pinned.filter(fits);
  const selectedIn = (list: Talk[]) => recent && list.some(isCurrent);
  const place = useProjectOrder(box, canOrder ? shown.flatMap(({ g }) => g.id || []) : []);
  useArrivals(box, wholeProject && canPin && !drag ? new Map(shown.flatMap(({ g, talks }) => twigs(talks).map((twig) => [twig.key, g.key] as const))) : undefined);
  const count = (f: Filter) => f === "wait" ? (narrowed ? waiting(talks) : owner)
    : f === "run" ? talks.filter((x) => passes(x, f)).length : undefined;
  const progress = useWorkStatus().data;
  const notes = !quick && filter === "wait" && !narrowed ? ownerNotes(progress) : [];
  const elsewhere = !quick && filter === "wait" && !narrowed ? Math.max(0, owner - waiting(talks) - notes.length) : 0;
  const allShut = !flat && !spread && shown.length > 0 && shown.every(({ g }) => !groupOpen(g));

  const [roving, setRoving] = useState("");
  const [hue, setHue] = useState({ open: false, id: "", name: "" });
  const dot = useRef<HTMLElement>(null);
  const [merging, setMerging] = useState({ open: false, id: "", name: "" });
  const recolor = (id: string, name: string, from: HTMLElement) => {
    dot.current = from;
    setHue({ open: true, id, name });
  };
  const [asked, ask] = useState<Asked & { /** 从哪一行点开的 */ node?: string; open: boolean }>({ open: false });
  const dots = useRef<HTMLElement>(null);
  const onAsk: Branches["onAsk"] = (of, e) => {
    e.stopPropagation();
    e.preventDefault();
    const row = e.currentTarget.closest<HTMLElement>("[data-node]")!, { node } = row.dataset;
    dots.current = row.querySelector<HTMLElement>("[data-ask]");
    ask({ ...of, node, open: !(asked.open && asked.node === node) });
  };
  const pinIt = usePin();
  // 挪了地方就是另一行了，焦点跟过去，键盘才能接着走。
  const follow = useRef("");
  const onPin = (id: string, on: boolean) => {
    follow.current = id;
    pinIt({ id, on });
  };
  const [sorting, setSorting] = useState(false);
  const sort = useRef<HTMLButtonElement>(null);
  const begin = useProjectTalk();
  const only = useOnly();

  const rows = () => [...box.current!.querySelectorAll<HTMLElement>("[data-node]")].filter((el) => !el.closest("[inert]"));
  // 整棵树在 Tab 里只占一站：上次停的那行，没有就是正看着的，再没有就是第一行。
  useLayoutEffect(() => {
    const all = rows();
    const stop = all.find((el) => el.dataset.node === roving) ?? all.find((el) => el.ariaCurrent === "true") ?? all[0];
    for (const el of box.current!.querySelectorAll<HTMLElement>("[data-node]")) el.tabIndex = el === stop ? 0 : -1;
    if (!follow.current || document.activeElement !== document.body) return;
    (all.find((el) => el.dataset.node === follow.current) ?? stop)?.focus({ preventScroll: true });
    follow.current = "";
  });
  const onKeyDown = (e: KeyboardEvent<HTMLElement>) => {
    const from = e.target as HTMLElement, row = from.closest<HTMLElement>("[data-node]")!;
    // 行里的小按钮自己管回车；关上它的选单以后，上下键接着从这一行走。
    if ((from !== row && !e.key.startsWith("Arrow")) || e.altKey || e.metaKey || e.ctrlKey) return;
    const all = rows(), at = all.indexOf(row), level = Number(row.ariaLevel), open = row.ariaExpanded;
    const go = (to?: HTMLElement) => {
      to?.focus();
      to?.scrollIntoView({ block: "nearest" });
    };
    const menu = row.querySelector<HTMLElement>(".hm-pd-b, [data-ask]");
    if (((e.key === "F10" && e.shiftKey) || e.key === "ContextMenu") && menu) menu.click();
    else if (e.key === "Enter" || e.key === " ") (row.querySelector<HTMLElement>("a") ?? row).click();
    else if (e.key === "ArrowDown") go(all[at + 1]);
    else if (e.key === "ArrowUp") go(all[at - 1]);
    else if (e.key === "Home") go(all[0]);
    else if (e.key === "End") go(all.at(-1));
    else if (e.key === "ArrowRight") {
      if (open === "false") row.click();
      else if (open === "true") go(all[at + 1]);
    } else if (e.key === "ArrowLeft") {
      if (open === "true" && !spread) row.click();
      else go(all.slice(0, at).reverse().find((el) => Number(el.ariaLevel) < level));
    } else return;
    e.preventDefault();
  };

  const [more, setMore] = useState<string[]>([]);
  const order = pins.map((x) => x.id).join() + " " + shown.map(({ g, talks: list }) => g.key + ">" + list.map((x) => x.id + (x.topic?.id ?? "")).join()).join(" ") + filter + by + more.join();
  const see = (change: Partial<typeof narrow>) => {
    setSorting(false);
    setWithin("all");
    setScope(undefined);
    setQuick("");
    setNarrow({ ...narrow, ...change });
  };
  const emptyRun = ready && !quick && !narrowed && filter === "run";
  const none = quick === "done" ? t`还没有做完的` : quick === "failed" ? t`没有失败的对话` : quick === "unread" ? t`没有未读对话` : words || narrow.node ? t`没有匹配的对话` : narrow.place === "archived" ? t`没有归档的对话` : narrow.place ? t`群里还没有人问过` : EMPTY[filter];
  return (
    <>
      <div className="sbb hm-tree" data-tree="rails">
        <div className="sh sb-proj-head">
          <span className="t">{t`对话`}{list.total !== undefined && <span className="hm-total num" data-thread-total>{list.total + outside.length}</span>}</span>
          {(!!quick || unreadCount > 0 || failedCount > 0) && (
            <div className="ax-quick-filter" role="group" aria-label={t`快速筛选`}>
              {(unreadCount > 0 || quick === "unread") && (
                <button type="button" aria-pressed={quick === "unread"} onClick={() => {
                  setScope(undefined);
                  setQuick(quick === "unread" ? "" : "unread");
                }}>{t`未读`} <span>{unreadCount}</span></button>
              )}
              {(failedCount > 0 || quick === "failed") && (
                <button type="button" aria-pressed={quick === "failed"} onClick={() => {
                  setScope(undefined);
                  setQuick(quick === "failed" ? "" : "failed");
                }}>{STATES.failed} <span>{failedCount}</span></button>
              )}
            </div>
          )}
          <button type="button" className="ibtn" aria-label={t`新建对话`} title={t`新建对话`} onClick={() => {
            onNew?.();
            newTalk();
          }}><Icon name="plus" /></button>
          <button ref={finder} type="button" className="ibtn" aria-expanded={finding} aria-label={t`在对话里找`} title={t`在对话里找`} onClick={() => {
            setFinding(!finding);
            see({ words: "" });
          }}><Icon name="search" /></button>
          <button type="button" className="ibtn sb-fold-tree" data-folded={allShut} disabled={flat || spread || !shown.length} aria-label={allShut ? t`全部展开` : t`全部收起`} title={allShut ? t`全部展开` : t`全部收起`} onClick={() => store(Object.fromEntries(shown.map(({ g }) => [g.key, !allShut])))}><Icon name="collapseAll" /></button>
          <button ref={sort} type="button" className="ibtn sb-sort-btn" aria-haspopup="menu" aria-expanded={sorting} aria-label={t`分组 · ${groupName}`} title={t`分组 · ${groupName}`} onClick={() => setSorting(!sorting)}><Icon name="sort" /></button>
        </div>
        {finding && <Find words={narrow.words} onType={(words) => words.trim() ? setNarrow({ ...narrow, words }) : see({ words })} onClose={() => {
          setFinding(false);
          finder.current!.focus();
        }} />}
        <div className="sb-group-mode"><Filters filter={quick ? undefined : filter} count={ready ? count : undefined} onPick={pick} /></div>
        {(narrow.node || narrow.place || scope || quick === "done") && (
          <div className="hm-narrow">
            {scope && <Only name={scope.name} icon="folder" onDrop={() => setScope(undefined)} />}
            {quick === "done" && <Only name={STATES.done} icon="checks" onDrop={() => setQuick("")} />}
            {narrow.node && <Only name={nodes.find((n) => n.ID === narrow.node)?.Name || narrow.node} icon="monitor" onDrop={() => see({ node: "" })} />}
            {narrow.place && <Only name={narrow.place === "groups" ? t`群里的` : t`已归档`} icon="chat" onDrop={() => see({ place: "" })} />}
          </div>
        )}
        {words && failed && <p role="alert" className="companion-host-empty">{t`说过的话现在搜不了，只按标题找了`} <button type="button" className="hm-rest" onClick={list.onRetry}>{t`重试`}</button></p>}
        <div className="hm-tree-list">
          {progress && notes.length > 0 && <DeskNotes data={progress} items={notes} />}
          <Slides of={order} ms={320} fresh find={() => rows().map((el) => [el.dataset.node!, el] as const)}>
            <div ref={box} className="sb-wb-tree" id="hm-threads" role="tree" aria-label={t`对话`} data-reordering={!!place.drag || undefined} onPointerDown={(e) => { onPointerDown(e); place.onPointerDown(e); }} onKeyDown={onKeyDown} onFocus={(e) => {
              const { node } = (e.target as HTMLElement).dataset;
              if (node) setRoving(node);
            }}>
              {pins.length > 0 && (
                <div className="hm-pins" role="group" aria-label={t({ message: "置顶", context: "左栏里的一区" })}>
                  <div className="sh" aria-hidden="true">{t({ message: "置顶", context: "左栏里的一区" })}</div>
                  {pins.map((talk) => <Leaf key={talk.id} depth={1} {...rowOf(talk, { current, colorOf, onAsk, onPin, asking: asked.open ? asked.node : undefined })} />)}
                </div>
              )}
              {flat ? groups.flatMap((g) => g.talks).map((talk) => (
                <Leaf key={talk.id} depth={1} {...rowOf(talk, { current, colorOf, onAsk, onPin, asking: asked.open ? asked.node : undefined })} />
              )) : shown.map(({ g, talks: list }, i) => (
                <Bunch key={g.key} g={g} runs={recent ? running.get(g.id) ?? 0 : undefined} onRuns={() => {
                  pick("run");
                  setScope({ id: g.id, name: g.name });
                }} place={canOrder && g.id ? { id: g.id, held: place.drag?.id === g.id, line: place.drag?.to === i ? "before" : place.drag?.to === i + 1 && !shown[i + 1]?.g.id ? "after" : undefined } : undefined} talks={list} by={by} open={groupOpen(g)} holds={list.some(isCurrent)} drop={by === "project" ? drag && (drag.over === g.id && drag.from !== g.id ? "over" : "may") : undefined} color={colorOf(g.id)} filing={filing?.for.includes(g.id) ? filing : undefined} onTurn={() => !spread && store({ [g.key]: groupOpen(g) })} onRecolor={recolor} onBegin={by === "project" && g.id ? () => {
                  onNew?.();
                  begin(g.id);
                } : undefined}>
                  <Twigs recent={recent} {...{ group: g.key, talks: selectedIn(list) && !groupOpen(g) ? list.filter(isCurrent) : list, first: spread ? Infinity : recent ? 5 : first, by, current, only, colorOf, isOpen: twigOpen, asking: asked.open ? asked.node : undefined, onAsk, onPin: canPin ? onPin : undefined }} whole={wholeProject} more={more.includes(g.key)} onMore={() => setMore([...more, g.key])}
                    onTurn={(twig) => !spread && store({ [twig.key]: twigOpen(twig) })} />
                </Bunch>
              ))}
              {!shown.length && !pins.length && !notes.length && !elsewhere && (failed
                ? !words && <p className="companion-host-empty">{t`没读到`} <button type="button" className="hm-rest" onClick={list.onRetry}>{t`再读一次`}</button></p>
                : <p className="companion-host-empty" data-empty-run={emptyRun || undefined}>
                    {ready ? none : t`加载中…`}
                    {(emptyRun || recent) && <button type="button" className="hm-rest hm-show-all" onClick={() => pick("all")}>{t`查看全部对话`}</button>}
                  </p>)}
            </div>
          </Slides>
          {elsewhere > 0 && <Link href="/progress?show=owner" className="hm-rest hm-earlier">{shown.length || pins.length ? t`还有 ${elsewhere} 件在「全部进度」里` : t`${elsewhere} 件在「全部进度」里`}</Link>}
          {ready && rest > 0 && <button type="button" className="hm-rest hm-earlier" disabled={busy} data-thread-more onClick={list.onMore}>{t`更早的 ${rest} 条`}</button>}
        </div>
      </div>
      <Menu open={sorting} onClose={() => setSorting(false)} anchor={sort} title={t`分组`}>
        {recent ? [false, true].map((value) => <Item key={String(value)} icon={value ? "clock" : "folder"} name={value ? t`平铺` : t`按项目`} on={flat === value} onPick={() => {
          setSorting(false);
          save({ tree: { ...layout.tree, by: savedBy, shut: shut ?? {}, recent_flat: value } });
        }} />) : WAYS.map(([way, name, icon]) => <Item key={way} icon={icon} name={name} on={by === way} onPick={() => {
          setSorting(false);
          save({ tree: { ...layout.tree, by: way, shut: shut ?? {} } });
        }} />)}
        <Line />
        <Item icon="checks" name={STATES.done} on={quick === "done"} onPick={() => {
          setSorting(false);
          setScope(undefined);
          setQuick(quick === "done" ? "" : "done");
        }} />
        {nodes.length > 1 && (
          <>
            <Line />
            <Head>{t`只看一台设备`}</Head>
            <Item icon="suites" name={t`全部设备`} on={!narrow.node} onPick={() => see({ node: "" })} />
            {nodes.map((n) => <Item key={n.ID} icon="monitor" name={n.Name || n.ID} on={narrow.node === n.ID} onPick={() => see({ node: n.ID })} />)}
          </>
        )}
        <Line />
        <Head>{t`平常不在这里的`}</Head>
        <Item icon="chat" name={t`群里的`} on={narrow.place === "groups"} onPick={() => see({ place: narrow.place === "groups" ? "" : "groups" })} />
        <Item icon={<Archive className="i sm" aria-hidden="true" />} name={t`已归档`} on={narrow.place === "archived"} onPick={() => see({ place: narrow.place === "archived" ? "" : "archived" })} />
      </Menu>
      {/* 刚归到一起的摊开给他看，不然归完就缩进一行里去了。 */}
      <TopicMenu open={asked.open} thread={asked.thread} topic={asked.topic} own={asked.thread && { archived: narrow.place === "archived", handover: asked.thread.handover, pinned: asked.thread.pinned, onPin: canPin ? () => onPin(asked.thread!.id, !asked.thread!.pinned) : undefined, filing: canPin && !asked.thread.group ? { now: asked.thread.project } : undefined }} anchor={dots} onDone={(topic) => topic && store({ ["t:" + topic.id]: false })} onClose={() => {
        ask({ ...asked, open: false });
        // 那个按钮跟着就收走了，停不住焦点。
        dots.current?.closest<HTMLElement>("[data-node]")?.focus({ preventScroll: true });
      }} />
      <Menu open={hue.open} onClose={() => setHue({ ...hue, open: false })} anchor={dot} title={t`「${hue.name}」`}>
        <Item icon="plus" name={t`新建对话`} onPick={() => {
          setHue({ ...hue, open: false });
          onNew?.();
          begin(hue.id);
        }} />
        <Line />
        {canOrder && ([[t`上移`, "up", place.nudge(hue.id, -1)], [t`下移`, "down", place.nudge(hue.id, 1)]] as const).map(([name, icon, go]) => <Item key={icon} icon={icon} name={name} disabled={!go} onPick={() => {
          setHue({ ...hue, open: false });
          go?.();
        }} />)}
        {projects.length > 1 && <Item icon="branch" name={t`合并到别的项目…`} onPick={() => {
          setHue({ ...hue, open: false });
          setMerging({ open: true, id: hue.id, name: hue.name });
        }} />}
        <Line />
        <Head>{t`颜色`}</Head>
        {COLORS.map(([color, name]) => <Item key={color} icon={<span className="hm-pd" data-c={color} aria-hidden="true" />} name={name} on={colorOf(hue.id) === color} onPick={() => {
          setHue({ ...hue, open: false });
          paint(hue.id, color);
          const drop = dot.current?.closest("[data-node]")?.querySelector(".hm-pd");
          if (drop) play(drop, [{ transform: "scale(1)" }, { transform: "scale(1.4)" }, { transform: "scale(1)" }], { duration: 280 });
        }} />)}
      </Menu>
      <MergeProject project={merging} open={merging.open} onOpenChange={(open) => setMerging({ ...merging, open })} />
    </>
  );
}

/** 在对话里找：标题、说过的话、群和机器人的名字。整棵树只留对得上的。 */
function Find({ words, onType, onClose }: { words: string; onType: (words: string) => void; onClose: () => void }) {
  return (
    <div className="input-wrap hm-seek" onKeyDown={(e) => {
      if (e.key !== "Escape" || e.nativeEvent.isComposing) return;
      e.stopPropagation();
      if (words) onType("");
      else onClose();
    }}>
      <Icon name="search" className="xs" />
      <input autoFocus aria-label={t`搜索对话`} placeholder={t`按标题或说过的话找`} value={words} onChange={(e) => onType(e.target.value)} />
      {words && <button type="button" className="ibtn sm" aria-label={t`清除搜索`} onClick={() => onType("")}><Icon name="x" className="xs" /></button>}
    </div>
  );
}
/** 现在只看着哪些，点一下就不只看它了。 */
const Only = ({ name, icon, onDrop }: { name: string; icon: IconName; onDrop: () => void }) => (
  <button type="button" className="btn xs" aria-label={t`不再只看「${name}」`} title={t`不再只看「${name}」`} onClick={onDrop}><Icon name={icon} className="xs" /><span className="ell">{name}</span><Icon name="x" className="xs" /></button>
);

/** 上面那一排：按眼下怎么样筛。底下那块跟着选中的滑过去。等你和进行中写着有几件，没有也写 0；清单还没读到时先不写。 */
function Filters({ filter, count, onPick }: { filter?: Filter; count?: (f: Filter) => number | undefined; onPick: (f: Filter) => void }) {
  const box = useRef<HTMLDivElement>(null);
  const [at, setAt] = useState<CSSProperties>();
  const [moves, setMoves] = useState(false);
  useLayoutEffect(() => {
    const place = () => {
      const on = box.current!.querySelector<HTMLElement>("[aria-pressed=true]");
      if (!on) return setAt(undefined);
      if (on.offsetWidth) setAt({ "--tw": `${on.offsetWidth}px`, "--th": `${on.offsetHeight}px`, "--tx": `${on.offsetLeft}px`, "--ty": `${on.offsetTop}px` } as CSSProperties);
    };
    place();
    const room = new ResizeObserver(place);
    for (const el of box.current!.querySelectorAll("button")) room.observe(el);
    const id = requestAnimationFrame(() => setMoves(!reducedMotion()));
    return () => {
      room.disconnect();
      cancelAnimationFrame(id);
    };
  }, [filter]);
  return (
    <div ref={box} className="seg lite sb-seg" role="group" aria-label={t`按状态筛选`} data-thumb-ready={!!at} data-animated={moves}>
      <span className="sb-seg-thumb" aria-hidden="true" data-ready={!!at} style={at} />
      {FILTERS.map(([f, name]) => {
        const n = count?.(f);
        return (
          <button key={f} type="button" data-v={f} aria-pressed={f === filter} onClick={() => onPick(f)}>
            <span className="sb-seg-lbl">{name}</span>
            {n !== undefined && <span className="num" data-none={n === 0 || undefined}>{n}</span>}
          </button>
        );
      })}
    </div>
  );
}

const deep = (d: number) => ({ "data-d": d, style: { "--d": d } as CSSProperties });
/** 从上一层连下来的线。path 是正看着的那条在下面还是就是它，线加深。 */
const guide = (kind: string, g: number, path?: boolean) => <i className={`guide ${kind}`} data-g={g} aria-hidden="true" style={{ "--g": g } as CSSProperties} data-path={path ? "" : undefined} />;
function Elbow({ g, last, path }: { g: number; last: boolean; path: Path }) {
  return (
    <>
      <svg className={`elbow ${last ? "end" : "mid"}`} viewBox="0 0 9 12" fill="none" data-g={g} aria-hidden="true" style={{ "--g": g } as CSSProperties} data-path={path === "to" ? "" : undefined}><path d={last ? "M 0.5 0 V 2.5 C 0.5 6.5 2.8 9 6.5 9 H 8" : "M 0.5 2 C 0.5 6.5 2.8 9 6.5 9 H 8"} /></svg>
      {guide(last ? "up end" : "up", g, path !== "off")}
      {!last && guide("tail", g, path === "by")}
    </>
  );
}
/** 正看着的在它下面，线从旁边过；就是它；不经过它。 */
type Path = "by" | "to" | "off";
const pathOf = (n: number, at: number): Path => (at < 0 || n > at ? "off" : n < at ? "by" : "to");

function Collapse({ open, children }: { open: boolean; children: ReactNode }) {
  const stays = useStays(open, FOLDING);
  return <div className="sb-collapse" data-open={open} inert={!open}><div className="sb-collapse-inner"><div className="sb-flip">{stays && children}</div></div></div>;
}
const Chevron = ({ open, name }: { open: boolean; name: string }) => <button type="button" className="row-chev" data-open={open} aria-label={open ? t`收起${name}` : t`展开${name}`} tabIndex={-1}><Icon name="chev" /></button>;

/** 一组：项目、设备，或者一种状态。holds 是正看着的那条在里面。 */
function Bunch({ g, runs, onRuns, place, talks, by, open, holds, drop, filing, color, onTurn, onRecolor, onBegin, children }: { g: Group; runs?: number; onRuns: () => void; /** 能拖着排的：正拖着的是不是它，要落在它的哪一边 */ place?: { id: string; held: boolean; line?: "before" | "after" }; talks: Talk[]; by: By; open: boolean; holds: boolean; /** 正拖着一条：能放这儿，就在它上面 */ drop?: "may" | "over"; /** 正把最近的对话往里归：看过几条，一共几条 */ filing?: { seen: number; of: number }; color: string; onTurn: () => void; onRecolor: (id: string, name: string, from: HTMLElement) => void; onBegin?: () => void; children: ReactNode }) {
  const waits = waiting(talks);
  const dotted = by === "project" && !!g.id, row = useRef<HTMLDivElement>(null);
  const hue = (e: MouseEvent) => {
    e.stopPropagation();
    e.preventDefault();
    const from = e.currentTarget as HTMLElement;
    onRecolor(g.id, g.name, from.matches("button") ? from : row.current!.querySelector(".hm-pd-b")!);
  };
  const colorName = COLORS.find(([c]) => c === color)?.[1] ?? "";
  return (
    <div className="sb-ws-group" data-drop={drop && g.id} data-over={drop === "over" || undefined} data-place={place?.id} data-dragging={place?.held || undefined} data-line-at={place?.line}>
      <div ref={row} className="row ws" role="treeitem" {...deep(1)} data-node={g.key} title={by === "folder" ? g.id || undefined : undefined} aria-expanded={open} aria-level={1} aria-label={filing ? t`${g.name}，${talks.length} 条对话，正在归最近的对话` : waits && !open ? t`${g.name}，${talks.length} 条对话，${waits} 件等你` : t`${g.name}，${talks.length} 条对话`} onClick={(e) => (e.target as Element).closest("[data-begin], [data-more]") || onTurn()} onContextMenu={dotted ? hue : undefined}>
        {open && guide("stem", 2, holds)}
        <span className="row-pill">
          <span className="ws-two"><span className="l1">
            {dotted ? <button type="button" className="wim hm-pd-b" aria-haspopup="menu" aria-label={t`换「${g.name}」的颜色，现在是${colorName}`} title={t`换颜色`} tabIndex={-1} onClick={hue}><span className="hm-pd" data-c={color} aria-hidden="true" /></button>
              : <span className="wim" aria-hidden="true">{by === "project" ? <span className="hm-pd" data-c="none" /> : by === "state" ? <span className="hm-stdot" data-s={g.id} /> : <Icon name={GROUP_ICON[by]!} />}</span>}
            <span className="n">{g.name}</span>
          </span></span>
          {waits > 0 && !open && by !== "state" && <span className="hm-gw">{t`等你 ${waits}`}</span>}
          {filing && <span className="hm-filing num" title={t`正在看最近的对话，看过 ${filing.seen}/${filing.of} 条`}><Spin />{filing.seen}/{filing.of}</span>}
          {runs !== undefined ? runs > 0 && (
            <button type="button" className="hm-runs num" aria-label={t`查看「${g.name}」进行中的 ${runs} 条对话`} onClick={(e) => { e.stopPropagation(); onRuns(); }}>
              <span aria-hidden="true" />{runs}
            </button>
          ) : !(filing && !talks.length) && <span className="row-meta-slot"><span className="row-meta-in"><span className="meta ws-count h">{talks.length}</span></span></span>}
          {(dotted || onBegin) && <span className="hov"><span className="hov-in">{dotted && <button type="button" className="ibtn" data-more aria-haspopup="menu" aria-label={t`「${g.name}」的更多操作`} title={t`更多`} tabIndex={-1} onClick={hue}><Icon name="more" /></button>}{onBegin && <button type="button" className="ibtn" data-begin aria-label={t`在「${g.name}」里新建对话`} title={t`在「${g.name}」里新建对话`} tabIndex={-1} onClick={onBegin}><Icon name="plus" /></button>}</span></span>}
          <Chevron open={open} name={g.name} />
        </span>
      </div>
      {/* 收起项目时，最近里正在读的那一条仍是续聊入口。 */}
      <Collapse open={open || (runs !== undefined && holds)}>{children}</Collapse>
    </div>
  );
}

/** 问的是哪条对话、哪件事。 */
type Asked = { thread?: { id: string; title: string; no_matter?: boolean; handover: boolean; pinned: boolean; project?: Talk["project"]; group?: string }; topic?: Talk["topic"] };
interface Branches {
  recent: boolean;
  group: string;
  talks: Talk[];
  first: number;
  by: By;
  current?: string;
  /** 总台上正只看着的那件，写的是它里面一条对话的编号 */
  only: string;
  colorOf: (id: string) => string;
  isOpen: (twig: Twig) => boolean;
  onTurn: (twig: Twig) => void;
  /** 没有筛、也没有按别的分开：一件事有几条照它自己的数写，早的还没取来的也算 */
  whole: boolean;
  more: boolean;
  onMore: () => void;
  /** 正开着选单的那一行 */
  asking?: string;
  onAsk: (of: Asked, e: MouseEvent<HTMLElement>) => void;
  /** 归档的里面不能置顶，就没有 */
  onPin?: (id: string, on: boolean) => void;
}
/** 归到哪件事、只看这件事，都从这里点开。右键整行、键盘 Shift+F10 是同一张。children 是它前面别的按钮，手机上没有悬停，都在选单里。 */
const Ask = ({ name, open, onClick, children }: { name: string; open: boolean; onClick: (e: MouseEvent<HTMLElement>) => void; children?: ReactNode }) => (
  <span className="hov"><span className="hov-in">{children}<button type="button" className="ibtn" data-ask aria-haspopup="menu" aria-expanded={open} aria-label={t`「${name}」的更多操作`} title={t`更多`} tabIndex={-1} onClick={onClick}><Icon name="more" /></button></span></span>
);
/** 已读回复只露时间，完整状态仍在悬停说明和读屏名称里。 */
function When({ children, at, status, replied }: { children: string; at?: number; status?: Talk["mark"]; replied?: boolean }) {
  const time = at === undefined ? undefined : when(at);
  return (
    <span className="row-meta-slot"><span className="row-meta-in">
      <span className="hm-when num" data-thread-state={status} title={time && `${children} · ${time}`}>
        {replied ? <span className="hm-replied"><Reply size={12} aria-hidden="true" />{time}</span> : children}
      </span>
    </span></span>
  );
}
/** 一条对话在清单里要写的那些。by 是按什么分的，按项目分时上面已经写着项目了。 */
const rowOf = (talk: Talk, { by, current, colorOf, asking, onAsk, onPin }: Pick<Branches, "current" | "colorOf" | "asking" | "onAsk" | "onPin"> & { by?: By }) => ({
  talk, current: talk.id === current, where: talk.group ?? (by === "project" ? undefined : talk.project?.name), color: talk.group || !talk.project ? undefined : colorOf(talk.project.id), asking: talk.id === asking,
  onAsk: (e: MouseEvent<HTMLElement>) => onAsk({ thread: { id: talk.id, title: talk.title, no_matter: talk.no_matter, handover: talk.handover, pinned: !!talk.pinned, project: talk.project, group: talk.group }, topic: talk.topic }, e),
  onPin: onPin && (() => onPin(talk.id, !talk.pinned)),
});
/** 能拖进项目的一行。群里的不归项目。 */
const liftOf = ({ id, group, project, outside }: Talk, name: string) => (group || outside ? {} : { "data-lift": id, "data-lift-from": project?.id ?? "", "data-lift-name": name });
function Twigs({ recent, group, talks, first, by, current, only, colorOf, isOpen, onTurn, whole, more, onMore, asking, onAsk, onPin }: Branches) {
  const all: Twig[] = recent ? talks.map((talk) => ({ key: talk.id, talks: [talk] })) : twigs(talks);
  const has = (twig: Twig) => twig.talks.some((x) => x.id === current);
  const list = more || (!recent && all.length <= first + 1) ? all : all.filter((twig, i) => i < first || has(twig) || (!recent && twig.talks.some((x) => active(x) || justFiled(x))));
  const hidden = all.length - list.length, at = list.findIndex(has);
  const row = (talk: Talk) => rowOf(talk, { by, current, colorOf, asking, onAsk, onPin });
  return (
    <>
      {list.map((twig, i) => {
        const last = i === list.length - 1 && !hidden, path = pathOf(i, at);
        if (!twig.topic) return <Leaf key={twig.key} depth={2} last={last} path={path} {...row(twig.talks[0])} />;
        const open = isOpen(twig), { topic } = twig, n = whole ? topic.n : twig.talks.length, state = together(twig.talks), flag = owedTogether(twig.talks), unread = twig.talks.some((x) => x.unread), latest = Math.max(...twig.talks.map((x) => x.at));
        const summary = flag === "wait" ? STATES.wait : flag === "failed" ? STATES.failed : state === "running" ? STATES.run
          : state === "held" ? twig.talks.find((talk) => talk.mark === state)?.status ?? ""
          : unread ? STATES.fresh : t`本轮已结束`;
        const inner = twig.talks.findIndex((x) => x.id === current), about = (e: MouseEvent<HTMLElement>) => onAsk({ topic }, e);
        return (
          <div key={twig.key} className="sb-agent-node" data-depth="2">
            <div className={"row agent has-kids" + (state === "running" ? " is-running" : "")} role="treeitem" {...deep(2)} data-node={twig.key} data-topic={topic.id} aria-expanded={open} aria-level={2} aria-current={(!!only && (topic.id === only || twig.talks.some((x) => x.id === only))) || undefined} aria-label={label(topic.title, summary, unread, t`${n} 条`)} title={topic.title} {...liftOf(twig.talks[0]!, topic.title)} onClick={() => onTurn(twig)} onContextMenu={about}>
              <Elbow g={2} last={last} path={path} />
              {open && guide("stem", 3, inner >= 0)}
              <span className="row-pill">
                <span className="idtw" aria-hidden="true"><Mark icon="suites" state={open ? "" : flag} /></span>
                <span className="lbl"><span className="t">{topic.title}</span><span className="s">{t`${n} 条`}</span></span>
                {open ? <When>{when(latest)}</When> : <When at={latest} status={flag || state}>{summary}</When>}
                <Ask name={topic.title} open={twig.key === asking} onClick={about} />
                <Chevron open={open} name={topic.title} />
              </span>
            </div>
            <Collapse open={open}>
              {twig.talks.map((talk, k) => <Leaf key={talk.id} depth={3} last={k === twig.talks.length - 1} path={pathOf(k, inner)} beside={last ? undefined : path === "by"} {...row(talk)} />)}
            </Collapse>
          </div>
        );
      })}
      {hidden > 0 && (
        <div className="sb-agent-node" data-depth="2">
          <div className="row agent" role="treeitem" {...deep(2)} data-node={group + "+"} aria-level={2} aria-label={t`还有 ${hidden} 条`} onClick={onMore}>
            <Elbow g={2} last path="off" />
            <span className="row-pill"><span className="idtw" aria-hidden="true"><Icon name="more" /></span><span className="lbl"><span className="t hm-hid">{t`还有 ${hidden} 条`}</span></span></span>
          </div>
        </div>
      )}
    </>
  );
}

const label = (name: string, status: string, unread: boolean, more = "") => [name, more, status, unread && status !== STATES.fresh && STATES.fresh].filter(Boolean).join(t`，`);

/** 一条对话。整行是一个链接，中键能另开一页。置顶的在第一层，上面没有东西连下来，也就没有 path。 */
function Leaf({ talk, depth, last = false, path, beside, current, where, color, asking, onAsk, onPin }: { talk: Talk; depth: 1 | 2 | 3; last?: boolean; path?: Path; beside?: boolean; current: boolean; where?: string; color?: string; asking: boolean; onAsk: (e: MouseEvent<HTMLElement>) => void; onPin?: () => void }) {
  const { id, title, mark, unread, outside } = talk, flag = owed(talk), pin = talk.pinned ? t`取消置顶` : t`置顶`;
  const status = flag === "failed" && talk.failed ? t`失败` : talk.status;
  return (
    <div className="sb-agent-node" data-depth={depth}>
      <div className={"row agent" + (depth === 3 ? " is-child" : "") + (mark === "running" ? " is-running" : "")} role="treeitem" {...deep(depth)} data-node={id} {...(outside ? { "data-outside": outside } : { "data-thread": id })} aria-level={depth} aria-current={current || undefined} aria-label={label(title, status, unread)} title={`${title}\n${[talk.note, talk.device, when(talk.at)].filter(Boolean).join(" · ")}`} {...liftOf(talk, title)} onContextMenu={outside ? undefined : onAsk}>
        {beside !== undefined && guide("", 2, beside)}
        {path && <Elbow g={depth} last={last} path={path} />}
        <span className="row-pill">
          <span className="idtw" aria-hidden="true"><Mark harness={talk.harness} state={flag} /></span>
          <span className="lbl"><span className="t">{title}</span>{where && <span className="s">{color && <span className="hm-pd is-xs" data-c={color} aria-hidden="true" />}<span className="ell">{where}</span></span>}</span>
          <When at={talk.at} status={flag || mark} replied={talk.replied}>{status}</When>
          {!outside && <Ask name={title} open={asking} onClick={onAsk}>
            {onPin && <button type="button" className="ibtn" data-pin aria-label={talk.pinned ? t`取消置顶「${title}」` : t`置顶「${title}」`} title={pin} tabIndex={-1} onClick={onPin}><Icon name="pin" /></button>}
          </Ask>}
          {depth < 3 && <span className="hm-nochev" />}
          {/* 点一下是看一眼，标签下次就让给别的；双击留下来。第二下不再多记一步，后退一次就回得去。 */}
          {outside ? <Link href={outside} replace={current} className="hm-open" tabIndex={-1} aria-hidden="true" draggable={false} />
            : <Link href={`/c/${id}`} state={{ glance: true }} replace={current} className="hm-open" tabIndex={-1} aria-hidden="true" draggable={false} onDoubleClick={() => keep(id)} />}
        </span>
      </div>
    </div>
  );
}
