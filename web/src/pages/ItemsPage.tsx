import { t } from "@lingui/core/macro";
import { CircleCheck, Plus, Rows3, SearchX, SquareStack, Target } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Redirect, useLocation, useParams, useSearch } from "wouter";
import { BatchBar } from "@/components/items/Batch";
import { Gallery } from "@/components/items/Gallery";
import { ItemGroups, Older, panes, type Picking } from "@/components/items/ItemList";
import { One, TABS, type Tab } from "@/components/items/One";
import { Button, Go, IconButton, Retry } from "@/components/kit/button";
import { Chips, Find, Pick } from "@/components/kit/form";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Column, Filter, Labeled, Notice, Page, Split, Tools } from "@/components/kit/page";
import { Empty } from "@/components/kit/parts";
import { usePhone } from "@/components/look/Look";
import { NewMission } from "@/components/MissionActions";
import { OwnerAsk } from "@/components/OwnerAsk";
import { OwnerReceipt } from "@/components/OwnerList";
import { toast } from "@/components/shell/Toast";
import { Reading, Unread } from "@/components/Unread";
import { find, OLD_WORDS, oldState, shipName, shipOf, SHIPS, stateName, STATES, VIEWS, viewOf, type Item, type ItemState, type ItemView } from "@/lib/items";
import { itemLine, itemText } from "@/lib/itemWords";
import { can, itemKey } from "@/components/items/useItemActs";
import { useProjects, useWaiting } from "@/components/items/useWaiting";
import { useItems } from "@/lib/useItems";
import { stateName as oldName } from "@/lib/workStatus";

const viewNames = (): Record<ItemView, string> => ({ mine: t`要你处理`, going: t`进行中`, done: t`完成`, all: t`全部` });
const kinds = () => [{ value: "", label: t`全部成果` }, { value: "page", label: t`网页` }, { value: "code", label: t`代码` }, { value: "picture", label: t`图片` }, { value: "media", label: t`音视频` }, { value: "file", label: t`文件` }, { value: "finding", label: t`结论` }, { value: "change", label: t`改动` }];
/** A link from before may carry the word as it was shown, in the language of that time. */
const named = (word: string | null) => oldState(word) ?? oldState(OLD_WORDS.find((key) => oldName(key) === word));
/** Cards in Feishu, messages and bookmarks still lead to the three pages this one is made of. */
export function OldProgress() {
  const q = new URLSearchParams(useSearch()), show = q.get("show");
  q.delete("show");
  if (show && oldState(show)) q.set("at", show);
  return <Redirect to={"/missions" + (q.size ? "?" + q : "")} replace />;
}
export function OldResults() {
  const { id } = useParams<{ id?: string }>(), q = new URLSearchParams(useSearch());
  if (!id && !q.has("view")) q.set("view", "all");
  return <Redirect to={"/missions" + (id ? "/" + encodeURIComponent(id) : "") + (q.size ? "?" + q : "")} replace />;
}
/** What he asked for, one row each: what waits for him first, then what runs, then what is done. */
export function ItemsPage() {
  const { id } = useParams<{ id?: string }>(), [, navigate] = useLocation(), params = new URLSearchParams(useSearch()), phone = usePhone();
  const [words, setWords] = useState(params.get("q") ?? ""), [making, setMaking] = useState(false);
  const state = named(params.get("state") ?? params.get("status")), kind = params.get("kind") ?? "", ship = SHIPS.find((x) => x === params.get("ship")), project = params.get("project") ?? "", at = oldState(params.get("at")), gallery = params.get("as") === "out";
  const all = useItems(words, id), { items, data } = all, projects = useProjects();
  const open = find(items, id);
  // A link that only names an item shows it among its like. It stays there when its state changes under his hands.
  const asked = params.get("view") as ItemView | null, held = useRef<{ id: string; view: ItemView }>(null);
  if (id && open && all.ready && held.current?.id !== id) held.current = { id, view: viewOf(open.state) };
  const view: ItemView = asked && asked in VIEWS ? asked : id && held.current?.id === id ? held.current.view : id && open ? viewOf(open.state) : at ? viewOf(at) : state ? viewOf(state) : "mine";

  const url = (to: string | undefined, change: Record<string, string | undefined> = {}) => {
    const next = new URLSearchParams(params);
    for (const [k, v] of Object.entries({ q: words.trim(), ...change })) if (v) next.set(k, v); else next.delete(k);
    return "/missions" + (to ? "/" + encodeURIComponent(to) : "") + (next.size ? "?" + next : "");
  };
  const set = (change: Record<string, string | undefined>) => navigate(url(undefined, { tab: undefined, at: undefined, status: undefined, ...change }), { replace: true });
  const go = (it: Item) => navigate(url(it.id, { view: asked ?? (view === "mine" ? undefined : view), at: undefined, tab: undefined, as: undefined }), { replace: !!id });

  const q = words.trim().toLowerCase().replace(/^#/, "");
  const shown = items.filter((it) => !it.apart && (VIEWS[view] as readonly ItemState[]).includes(it.state) && (!state || it.state === state) && (!ship || shipOf(it) === ship) && (!project || projects.id(it) === project)
    && (!kind || it.results.some((r) => r.products.some((p) => p.kind === kind))) && (!q || itemText(it, itemLine(it, data)).includes(q) || all.hit(it)));
  const groups = panes(shown), order = groups.flatMap((g) => g.items), on = [state, ship, kind, project].filter(Boolean).length;
  // What was open first stays open when the list moves. Another view or another search starts with its own first one.
  const waiting = useWaiting(items, data, all.readAt), { owner } = waiting, stay = useRef<Item>(undefined);
  const look = [view, state, ship, kind, project, q, at].join("\n"), first = useRef<{ look: string; id: string; n: number }>(null);
  const top = at ? order.find((it) => it.state === at) ?? order[0] : order[0];
  // Once he has dealt with it here, and it says so no more, the next one takes its place. What only moved by itself stays under his eyes.
  const was = first.current, after = !!was && !!top && waiting.acts.dealt.current.has(was.id) && !order.some((it) => it.id === was.id), next = useRef<string>(undefined);
  if (!id && all.ready && (was?.look !== look || !waiting.busy(was.id) && (after || !find(items, was.id)))) {
    first.current = top ? { look, id: top.id, n: order.indexOf(top) } : null;
    next.current = was?.look === look ? top?.id : undefined;
  }
  let show = id ? open : find(items, first.current?.id);
  if (show) stay.current = show;
  else if (stay.current && (id ? stay.current.ids.includes(id) : first.current?.id === stay.current.id) && waiting.busy(stay.current.id)) show = stay.current;
  const over = !!id && !show && !!stay.current?.ids.includes(id);
  // Said about one that is not open any more, it is said where it can still be seen.
  const told = useRef("");
  useEffect(() => {
    const key = owner.receipt ? owner.about.receipt : "", whose = waiting.whose(key), line = key + owner.receipt;
    if (!key || told.current === line) return;
    told.current = line;
    if (whose && show && whose !== show.id) toast(owner.receipt);
  });
  const there = show ? order.findIndex((it) => it.id === show.id) : -1, place = useRef(0);
  if (there >= 0) place.current = there;
  const near = (step: 1 | -1) => there >= 0 ? order[there + step] : order[step > 0 ? place.current : place.current - 1];

  const [ticked, tick] = useState<string[] | null>(null), batch = ticked !== null && !gallery;
  const may = (it: Item) => (["complete", "continue", "shelve", "archive"] as const).some((act) => can(it, act));
  const picked = ticked ? order.filter((it) => ticked.includes(itemKey(it))) : [];
  const pick: Picking = { on: batch, may, has: (it) => !!ticked?.includes(itemKey(it)), turn: (of, yes) => tick((was) => { const keys = of.map(itemKey), rest = (was ?? []).filter((k) => !keys.includes(k)); return yes ? [...rest, ...keys] : rest; }) };
  useEffect(() => { if (gallery) tick(null); }, [gallery]);

  const clear = () => { setWords(""); navigate(url(id, { q: undefined, state: undefined, status: undefined, ship: undefined, kind: undefined, project: undefined }), { replace: true }); };
  const names = viewNames(), deep = view === "done" || view === "all", loading = !all.ready && !items.length && !all.lost.length;
  // While it is read it is laid out for a list, and so it stays once he searches or filters: in another layout the field would be another one. What he types would be lost, and an open filter would close.
  const [used, use] = useState(false), pane = !gallery && (used || loading || !!order.length || !!id || !!show);
  const tools = (
    <Tools pane={pane} onFocusCapture={() => use(true)}>
      <Find grow={pane} hint={t`搜标题、编号、成果或原话`} value={words} onChange={setWords} />
      <Filter n={on} onClear={clear}>
        <Labeled name={t`项目`}><Pick label={t`按项目筛选`} value={project} onChange={(v) => set({ project: v })} of={[{ value: "", label: t`全部项目` }, ...projects.all.map((p) => ({ value: p.id, label: p.name }))]} /></Labeled>
        <Labeled name={t`状态`}><Pick label={t`按状态筛选`} value={state ?? ""} onChange={(v) => set({ state: v, view: !v || (VIEWS[view] as readonly string[]).includes(v) ? asked ?? undefined : viewOf(v as ItemState) })} of={[{ value: "", label: t`全部状态` }, ...STATES.map((s) => ({ value: s, label: stateName(s) }))]} /></Labeled>
        <Labeled name={t`上线情况`}><Pick label={t`按上线情况筛选`} value={ship ?? ""} onChange={(v) => set({ ship: v, view: v ? "all" : asked ?? undefined })} of={[{ value: "", label: t`不限` }, ...SHIPS.map((s) => ({ value: s, label: shipName(s) }))]} /></Labeled>
        <Labeled name={t`成果类型`}><Pick label={t`按成果类型筛选`} value={kind} onChange={(v) => set({ kind: v })} of={kinds()} /></Labeled>
        <Labeled name={t`显示方式`}><Chips label={t`显示方式`} value={gallery ? "out" : "list"} onChange={(v) => set({ as: v === "out" ? "out" : undefined })} of={[{ value: "list", label: t`清单`, icon: <Rows3 /> }, { value: "out", label: t`成果`, icon: <SquareStack /> }]} /></Labeled>
      </Filter>
      {gallery && <><Grow />{phone ? <IconButton label={t`回到清单`} icon={<Rows3 />} onClick={() => set({ as: undefined })} /> : <Button variant="ghost" icon={<Rows3 />} onClick={() => set({ as: undefined })}>{t`回到清单`}</Button>}</>}
      {batch && pane && <BatchBar items={order.filter(may)} picked={picked} data={data} pick={pick} onLeave={() => tick(null)} onLeft={(left) => tick(left.length ? left.map(itemKey) : null)} />}
    </Tools>
  );
  const notes = (
    <>
      {all.lost.length > 0 && <Unread of={all.lost} className="px-2 py-3" />}
      {all.unsought.length > 0 && <Flex className="px-2 pb-2"><Text size="xs" tone="bad" role="alert">{t`没搜成，只列出已经读到的`}</Text><Retry onClick={() => all.unsought.forEach((one) => void one.refetch())} /></Flex>}
    </>
  );
  const older = deep && <Older of={all.older} shown={order.length} view={look} />;
  const receipt = !show && <OwnerReceipt owner={owner} className="px-2 py-3 text-xs" />;
  const nothing = all.searching ? <Text size="xs" tone="soft" role="status" className="px-2 py-3">{t`正在找…`}</Text>
    : all.lost.length || all.unsought.length ? null
    : q || on ? <Empty icon={<SearchX />} title={t`没有匹配的事项`} note={view === "all" ? undefined : t`只找了「${names[view]}」里的。`} action={<>{view !== "all" && <Button onClick={() => set({ view: "all" })}>{t`在全部里找`}</Button>}<Button onClick={clear}>{t`清空筛选`}</Button></>} />
    : items.length ? <Empty icon={<CircleCheck />} title={view === "mine" ? t`没有要你处理的` : view === "going" ? t`没有在做的` : t`还没有完成的`} note={view === "mine" ? t`有了结果或需要你定的，会先出现在这里。` : undefined} action={view === "mine" && !id && <Button onClick={() => set({ view: "all" })}>{t`看全部`}</Button>} />
    : <Empty icon={<Target />} title={t`还没有事项`} note={t`在对话里交代一件事，做的过程和结果都会列在这里。也可以先写下目标。`} action={<><Go to="/c" variant="primary">{t`去交代一件事`}</Go><Button icon={<Plus />} onClick={() => setMaking(true)}>{t`新建事项`}</Button></>} />;
  const list = loading ? <Reading of={all.progress} /> : <>{notes}{order.length ? <ItemGroups of={groups} data={data} current={show?.id} now={id} project={projects.name} onOpen={go} pick={pick} at={at} /> : (phone || !!id) && nothing}{older}</>;
  const count = (v: ItemView) => items.filter((it) => !it.apart && (VIEWS[v] as readonly ItemState[]).includes(it.state)).length;
  return (
    <Page name={t`事项`} wide pane={pane} view={view} onView={(v) => { use(false); navigate(url(undefined, { view: v === "mine" ? undefined : v, at: undefined, tab: undefined, state: undefined, status: undefined }), { replace: true }); }}
      views={(Object.keys(VIEWS) as ItemView[]).map((v) => ({ id: v, name: names[v], n: v === "mine" || v === "going" ? count(v) : undefined }))}
      act={(items.length > 0 || !all.ready) && <Button variant="ghost" icon={<Plus />} onClick={() => setMaking(true)}>{t`新建事项`}</Button>}
      menu={[!gallery && { label: batch ? t`退出批量` : t`批量处理`, disabled: !batch && !order.some(may), onSelect: () => tick(batch ? null : []) }, { label: t`刷新进度`, disabled: all.refreshing, onSelect: () => void all.refetch() }]}>
      {!pane && tools}
      {!all.ready && !items.length && !(loading && pane) ? <Column wide>{all.lost.length ? notes : <Reading of={all.progress} />}</Column>
        : pane ? (
          <Split open={!!id} onBack={() => navigate(url(undefined, { tab: undefined, at: undefined }), { replace: true })} back={t`事项`} tools={tools} list={<Stack data-items={view}>{list}</Stack>}
            detail={show ? <One key={show.id} item={show} data={data} now={all.readAt} owner={owner} approve={waiting.approve} acts={waiting.acts} goOn={waiting.goOn} whose={waiting.whose} mineOf={(row) => waiting.of(row) === show.id} focus={next.current === show.id}
              tab={TABS.find((x) => x === params.get("tab"))} onTab={(tab: Tab) => navigate(url(show.id, { view: asked ?? (view === "mine" ? undefined : view), at: undefined, tab }), { replace: true })}
              project={projects.name(show)} projectID={projects.id(show)} at={there + 1} of={order.length} onPrev={near(-1) && (() => go(near(-1)!))} onNext={near(1) && (() => go(near(1)!))} />
              : loading ? <Column>{id && <Reading of={all.progress} />}</Column> : !id ? <Column>{receipt}{!order.length && nothing}</Column> : <Column>{receipt}{over ? <Empty icon={<CircleCheck />} title={t`这件事处理好了`} action={<Button onClick={() => navigate(url(undefined), { replace: true })}>{t`看其余的`}</Button>} /> : all.one.loading ? <Reading of={all.progress} /> : <Empty icon={<SearchX />} title={t`没找到这件事`} note={t`它可能已经收尾，或者不归你看。`} action={<><Retry onClick={all.one.again} /><Button onClick={() => navigate("/missions?view=all")}>{t`看全部`}</Button></>} />}</Column>} />
        ) : <Column wide>{gallery && order.length ? <><Stack>{notes}<Gallery items={order} kind={kind} onOpen={(it) => navigate(url(it.id, { view: asked ?? (view === "mine" ? undefined : view), as: undefined, tab: "out" }))} /></Stack>{older}</> : <>{notes}{receipt}{nothing}{older}</>}</Column>}
      {data && data.can_answer === false && view === "mine" && !id && !order.length && <Notice tone="calm">{t`这里只看得到进展。要你处理的，本人登录后才能办。`}</Notice>}
      {data && <OwnerAsk owner={owner} data={data} />}
      {making && <NewMission onClose={() => setMaking(false)} />}
    </Page>
  );
}
