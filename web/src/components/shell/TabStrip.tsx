import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import { useLocation, useSearch } from "wouter";
import { api } from "@/api/client";
import { useAlex } from "@/api/meet";
import { AlexFace } from "@/components/AlexFace";
import { stripTitleMarkdown } from "@/components/chat/chatUtils";
import { Icon } from "@/components/look/Icon";
import { Item, Line, Menu, Note, Seek } from "@/components/look/Menu";
import { useDots } from "./dots";
import { SplitItems } from "./SplitItems";
import { aimAt, dropAim, matesAt, usePanes } from "./panes";
import { Badge, Mark, type Sign } from "./Mark";
import { Slides } from "./motion";
import { HOME, pageAt, pageOf } from "./pages";
import { blocks, FRESH, keep, PAGE, useTabs, type Tab } from "./tabs";
import { toast } from "./Toast";
import { owed, stateOf, type Talk } from "./twigs";
import { useNewTalk } from "./useNewTalk";
import { useTabDrag } from "./useTabDrag";

/** 标签上的记号：等他的最要紧，再是在跑的，再是有新回复。 */
const signOf = (talk: Talk): Exclude<Sign, "held"> => {
  const flag = owed(talk);
  return flag === "wait" || flag === "failed" ? flag : talk.mark === "running" ? "running" : talk.unread ? "fresh" : "";
};
const FOLDING = 260;

/** 顶上开着的那些，用起来和 Chrome 的标签一样：一样宽，拖着排，右键一次关几个，最后面的加号开新对话，最前面的箭头里找。同一个项目开着两个以上就成一组，点组名收起。总台固定在最前；放不下先变窄，再横着滚，选中的总看得见。 */
export function TabStrip({ talks, listed, owner, left, onLeft }: { talks: Talk[]; listed: boolean; /** 有几件在等他，左栏收着的时候写在打开它的按钮上 */ owner: number; left: RefObject<HTMLButtonElement | null>; onLeft: () => void }) {
  const { tabs, current, folded, fold, close, undo, learn, move } = useTabs(talks);
  const { colorOf } = useDots();
  const [pathname, navigate] = useLocation(), search = useSearch();
  const mates = matesAt(usePanes().groups, pathname + (search && "?" + search)).map((key) => (key.startsWith(FRESH) ? FRESH : key));
  const alex = useAlex();
  const newTalk = useNewTalk();
  const strip = useRef<HTMLDivElement>(null), bar = useRef<HTMLDivElement>(null);

  const edge = () => {
    const el = strip.current!;
    bar.current!.toggleAttribute("data-more", el.scrollLeft + el.clientWidth < el.scrollWidth - 1);
  };
  const see = () => {
    // 正在收起、摊开一组：他看的是那一组，不往别处滚。
    if (strip.current!.dataset.folding !== undefined) return edge();
    const el = strip.current!, on = el.querySelector<HTMLElement>("[aria-selected=true]")!;
    // 总台粘在左边，别的滚到它底下就看不见了。
    const home = Math.ceil(el.querySelector<HTMLElement>("[data-tid=home]")!.getBoundingClientRect().width);
    el.style.setProperty("--pinned-tab-width", home + "px");
    if (on.dataset.tid !== "home") {
      const from = on.offsetLeft, to = from + on.offsetWidth;
      if (from < el.scrollLeft + home) el.scrollLeft = from - home;
      else if (to > el.scrollLeft + el.clientWidth) el.scrollLeft = to - el.clientWidth;
    }
    edge();
  };
  const latest = useRef(see);
  useLayoutEffect(() => {
    latest.current = see;
  });
  const names = tabs.map((tab) => tab.key + (tab.title ?? "")).join();
  useLayoutEffect(() => latest.current(), [current, names]);
  // 新开的那一格是慢慢变宽的，一路跟着。
  useEffect(() => {
    const wide = new ResizeObserver(() => latest.current());
    wide.observe(strip.current!.querySelector("[aria-selected=true]")!);
    return () => wide.disconnect();
  }, [current]);
  // 多出来的才从窄变宽。刚打开页面时的那些、用了别人那一格的，直接就在原位。
  const count = useRef(tabs.length), grows = tabs.length > count.current;
  useEffect(() => void (count.current = tabs.length), [tabs.length]);
  useEffect(() => {
    const el = strip.current!, room = new ResizeObserver(() => latest.current());
    room.observe(el);
    room.observe(el.querySelector("[data-tid=home]")!);
    // 鼠标滚轮是竖着的，这一条只能横着走。
    const wheel = (e: WheelEvent) => {
      if (el.scrollWidth <= el.clientWidth || e.deltaX) return;
      el.scrollLeft += e.deltaY;
      e.preventDefault();
    };
    el.addEventListener("wheel", wheel, { passive: false });
    return () => {
      room.disconnect();
      el.removeEventListener("wheel", wheel);
    };
  }, []);

  const all: Tab[] = [{ key: HOME, path: HOME }, ...tabs];
  const talkOf = new Map(talks.map((talk) => [talk.id, talk]));
  const groups = blocks(tabs).filter((block) => block.length > 1);
  const groupOf = (tab: Tab) => groups.find((block) => block.includes(tab))?.[0]!.project;
  /** 收起来的一组里只露出正看着的那个，换到别处它也收进去。 */
  const hidden = (tab: Tab) => tab.key !== current && folded.includes(groupOf(tab)?.id ?? "");
  const signs = (tab: Tab) => {
    const talk = talkOf.get(tab.key), sign = talk ? signOf(talk) : "";
    return sign === "fresh" && tab.key === current ? "" : sign;
  };
  /** 按下标签之前看着的 */
  const before = useRef({ key: HOME, path: HOME });
  const pathOf = (key: string) => tabs.find((tab) => tab.key === key)!.path;
  const drag = useTabDrag(strip, move, {
    // 能分着看的只有对话。
    name: (key) => {
      const tab = tabs.find((it) => it.key === key);
      return !tab || key === PAGE ? undefined : named(tab);
    },
    // 按下的那一刻就换过去了；要和原来看着的那条放在一起，先换回去。
    out: (key) => before.current.key !== key && navigate(before.current.path, { replace: true }),
    step: (key, x, y) => aimAt(x, y, key),
    end: (key, held) => {
      if (held) {
        keep(key);
        keep(before.current.key);
      }
      return dropAim(pathOf(key), held);
    },
  });
  /** 分着看的都留下，不让给下一条。 */
  const keepBoth = (key: string) => {
    keep(key);
    keep(current);
  };
  // 用鼠标连着关几个时先不变宽，下一个叉就在手底下；指针离开标签栏再放开。关的是最后一个，就不用等。
  const loose = () => {
    strip.current!.style.removeProperty("--tab-w");
    delete strip.current!.dataset.held;
  };
  const shut = (key: string) => {
    const el = strip.current!;
    if (key === tabs.at(-1)?.key) loose();
    else {
      el.style.setProperty("--tab-w", Math.min(...[...el.querySelectorAll<HTMLElement>(".tab:not([data-tid=home], [data-folded])")].map((it) => it.offsetWidth)) + "px");
      el.dataset.held = "";
    }
    close([key]);
  };
  const turn = useRef(0);
  useEffect(() => () => window.clearTimeout(turn.current), []);
  const turnGroup = (id: string) => {
    const el = strip.current!;
    window.clearTimeout(turn.current);
    el.dataset.folding = "";
    turn.current = window.setTimeout(() => {
      delete el.dataset.folding;
      edge();
    }, FOLDING);
    fold(id);
  };

  const [asked, ask] = useState<{ key: string; open: boolean }>({ key: HOME, open: false });
  const from = useRef<HTMLElement>(null);
  const about = (tab: Tab, el: HTMLElement) => {
    from.current = el;
    ask({ key: tab.key, open: true });
  };
  const nth = tabs.findIndex((tab) => tab.key === asked.key);
  const seen = (tab: Tab) => {
    const talk = talkOf.get(tab.key);
    return !!talk && tab.key !== current && ["done", "replied"].includes(stateOf(talk)) && !talk.unread;
  };
  const undoing = useRef(undo);
  useLayoutEffect(() => void (undoing.current = undo));
  const done = () => {
    ask({ ...asked, open: false });
    // 点开它的那一格可能刚关掉，焦点落到选中的那个。
    requestAnimationFrame(() => !from.current?.isConnected && strip.current?.querySelector<HTMLElement>("[aria-selected=true]")?.focus({ preventScroll: true }));
  };
  const shutAll = (some: Tab[]) => {
    loose();
    close(some.map((tab) => tab.key));
    done();
    if (some.length > 1) toast(t`关了 ${some.length} 个标签`, { act: { name: t`撤销`, run: () => undoing.current?.() } });
  };
  const choice = (name: string, some: Tab[], icon?: "x") => <Item icon={icon} name={name} disabled={!some.length} onPick={() => shutAll(some)} />;

  const go = (tab: Tab) => tab.key !== current && navigate(tab.path);
  const onKeyDown = (e: KeyboardEvent) => {
    const el = e.target as HTMLElement, group = el.dataset.group;
    const shown = all.filter((tab) => !hidden(tab)), at = shown.findIndex((tab) => tab.key === el.dataset.key);
    const name = el.matches(".tab-group") ? group : at > 0 ? shown[at]!.key : undefined;
    if (e.altKey) {
      if (!name || (e.key !== "ArrowLeft" && e.key !== "ArrowRight")) return;
      move(name, e.key === "ArrowLeft" ? -1 : 1);
      e.preventDefault();
      return;
    }
    if (at < 0) return;
    const to = { ArrowLeft: shown[(at + shown.length - 1) % shown.length], ArrowRight: shown[(at + 1) % shown.length], Home: shown[0], End: shown.at(-1) }[e.key];
    if (to) {
      navigate(to.path);
      strip.current!.querySelector<HTMLElement>(`[data-key="${CSS.escape(to.key)}"]`)?.focus();
    } else if (e.key === "Delete" && at > 0) close([shown[at]!.key]);
    else if (e.key === "ContextMenu" || (e.key === "F10" && e.shiftKey)) about(shown[at]!, el);
    else return;
    e.preventDefault();
  };
  const frame = (tab: Tab, name: string, icon: ReactNode) => {
    const sign = signs(tab), group = groupOf(tab), away = hidden(tab);
    const more = [sign && talkOf.get(tab.key)!.status, tab.glance && t`只看一眼，双击留下来`].filter(Boolean).join(" · ");
    return (
      <div key={tab.key} className="tab" role="tab" data-tid={tab.key === HOME ? "home" : tab.key} data-key={tab.key} aria-selected={tab.key === current} tabIndex={tab.key === current ? 0 : -1} title={more ? `${name}\n${more}` : name} aria-label={name} aria-description={more || undefined}
        aria-keyshortcuts={tab.key === HOME ? undefined : "Alt+ArrowLeft Alt+ArrowRight Delete"} aria-haspopup="menu"
        data-glance={tab.glance ? "" : undefined} data-sign={sign || undefined} data-group={group?.id} data-folded={away ? "" : undefined} aria-hidden={away || undefined} style={group && tint(colorOf(group.id))}
        data-mate={(mates.includes(tab.key) && tab.key !== current) || undefined}
        onPointerDown={(e) => {
          if (e.button === 0 && asked.open) ask({ ...asked, open: false });
          // 按下就选中，接着拖就是排。手指要等抬起来，不然滑一下标签栏就换了页。
          if (e.button || e.ctrlKey || e.pointerType === "touch" || (e.target as Element).closest(".x")) return;
          go(tab);
          before.current = { key: current, path: pathname + (search && "?" + search) };
          if (tab.key !== HOME) drag(e, tab.key);
        }}
        onClick={() => go(tab)} onDoubleClick={(e) => !(e.target as Element).closest(".x") && keep(tab.key)} onMouseDown={(e) => e.button === 1 && e.preventDefault()} onAuxClick={(e) => e.button === 1 && tab.key !== HOME && shut(tab.key)}
        onContextMenu={(e) => {
          e.preventDefault();
          about(tab, e.currentTarget);
        }}>
        <div className="tab-content">
          {icon}<span className="tt">{name}</span>
          {tab.key !== HOME && <button type="button" className="x" aria-label={t`关闭 ${name}`} tabIndex={-1} onClick={(e) => {
            e.stopPropagation();
            shut(tab.key);
          }}><Icon name="x" className="xs" /></button>}
        </div>
      </div>
    );
  };
  const draw = (tab: Tab) => {
    if (tab.key === HOME) return frame(tab, pageOf(HOME).name, <span className="companion-tab-av"><AlexFace {...alex} size={16} tile /></span>);
    if (tab.key === PAGE) {
      const { name, icon } = pageAt(tab.path.split("?")[0]!);
      return frame(tab, name, <Icon name={icon} className="" />);
    }
    if (tab.key === FRESH) return frame(tab, t`新对话`, <Icon name="chat" className="" />);
    return <ThreadTab key={tab.key} tab={tab} listed={listed} sign={signs(tab)} known={talkOf.has(tab.key)} learn={learn} frame={frame} />;
  };
  const label = (block: Tab[]) => {
    const { id, name } = block[0]!.project!, off = folded.includes(id), n = block.length, color = colorOf(id);
    // 收起来以后，里面最要紧的那个记号写在组名上。
    const inside = off ? block.filter(hidden).map(signs) : [], sign = (["wait", "failed", "running", "fresh"] as const).find((it) => inside.includes(it));
    const what = t`项目「${name}」，${n} 个标签`;
    return (
      <button key={"g:" + id} type="button" className="tab-group" data-group={id} aria-expanded={!off} aria-label={what} title={what} aria-keyshortcuts="Alt+ArrowLeft Alt+ArrowRight" style={tint(color)}
        onPointerDown={(e) => !e.button && !e.ctrlKey && e.pointerType !== "touch" && drag(e, id)} onClick={() => turnGroup(id)}>
        <span className="hm-pd" data-c={color} aria-hidden="true" /><span className="ell">{name}</span>
        {off && <span className="num">{n}</span>}{sign && <Badge state={sign} />}
      </button>
    );
  };
  return (
    <div ref={bar} className="tabs" onPointerLeave={loose}>
      <button ref={left} type="button" className="ibtn hm-lt" data-act="toggle-left" aria-pressed="false" aria-label={owner > 0 ? t`打开左侧栏，等你 ${owner} 件` : t`打开左侧栏`} title={t`打开左侧栏 (⌘B)`} onClick={onLeft}><Icon name="panelL" />{owner > 0 && <span className="hm-count" data-owner-count aria-hidden="true">{owner}</span>}</button>
      <Finder all={all} current={current} signs={signs} onPick={go} />
      <Slides across of={all.map((tab) => tab.key + (groupOf(tab)?.id ?? "")).join()} ms={220} skip={() => strip.current!.dataset.held !== undefined || strip.current!.dataset.dropped !== undefined}
        find={() => [...strip.current!.querySelectorAll<HTMLElement>(".tab:not([data-folded]), .tab-group")].map((el) => [el.dataset.key ?? "g:" + el.dataset.group, el] as const)}>
        <div ref={strip} className="strip" role="tablist" aria-label={t`打开着的`} data-rows="1" data-grows={grows ? "" : undefined} onScroll={edge} onKeyDown={onKeyDown}>
          {draw(all[0]!)}
          {blocks(tabs).flatMap((block) => (block.length > 1 ? [label(block), ...block.map(draw)] : block.map(draw)))}
        </div>
      </Slides>
      <button type="button" className="ibtn hm-tab-btn" data-act="new-tab" aria-label={t`新标签`} title={t`新标签`} onClick={newTalk}><Icon name="plus" /></button>
      <Menu key={asked.key} open={asked.open} onClose={() => ask({ ...asked, open: false })} anchor={from} title={t`标签`}>
        {asked.key !== HOME && asked.key !== PAGE && nth >= 0 && <SplitItems id={asked.key} path={asked.key === current ? "/c" : tabs[nth]!.path} onPick={() => {
          if (asked.key !== current) keepBoth(asked.key);
          done();
        }} />}
        {choice(t`关闭`, tabs.slice(nth, nth + 1), "x")}
        {choice(t`关闭其他`, tabs.filter((tab) => tab.key !== asked.key))}
        {choice(t`关闭左侧全部`, tabs.slice(0, Math.max(0, nth)))}
        {choice(t`关闭右侧全部`, tabs.slice(nth + 1))}
        {choice(t`关闭做完且看过的`, tabs.filter(seen))}
        <Line />
        <Item icon="undo" name={t`撤销关闭`} disabled={!undo} onPick={() => {
          undo?.();
          done();
        }} />
      </Menu>
    </div>
  );
}

/** 一组的底边是项目自己的颜色，没选颜色的用灰的。 */
const tint = (color: string) => ({ "--group": color === "none" ? "var(--pd-gray)" : `var(--pd-${color})` }) as CSSProperties;

/** 一条对话的标签。名字先看列表，列表里没有的（归档的、群里的、太早的）去问这一条。 */
function ThreadTab({ tab, known, listed, sign, learn, frame }: { tab: Tab; /** 在列表里 */ known: boolean; listed: boolean; sign: Sign; learn: (key: string, title: string, harness?: string) => void; frame: (tab: Tab, name: string, icon: ReactNode) => ReactNode }) {
  const { data } = useQuery({ queryKey: ["thread", tab.key, ""], queryFn: ({ signal }) => api.threadDetail(tab.key, "", signal), enabled: !known && !tab.title && listed });
  const title = !known && data ? stripTitleMarkdown(data.thread.Title) : tab.title, harness = (!known && data?.session?.Harness) || tab.harness;
  // 每次画完都看一眼：刚开出来的这一格，第一次还没有记下来，写不进去。
  useEffect(() => {
    if (title && (title !== tab.title || harness !== tab.harness)) learn(tab.key, title, harness);
  });
  return frame(tab, title || t`对话`, <Mark harness={harness} state={sign} />);
}

const named = (tab: Tab) => (tab.key === HOME || tab.key === PAGE ? pageAt(tab.path.split("?")[0]!).name : tab.key === FRESH ? t`新对话` : tab.title || t`对话`);

/** 开着的多了，标签上的名字写不全，在这里看全名、按名字找。 */
function Finder({ all, current, signs, onPick }: { all: Tab[]; current: string; signs: (tab: Tab) => Sign; onPick: (tab: Tab) => void }) {
  const button = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false), [query, setQuery] = useState("");
  const shown = all.filter((tab) => named(tab).toLowerCase().includes(query.trim().toLowerCase()));
  const pick = (tab: Tab) => {
    setOpen(false);
    onPick(tab);
  };
  return (
    <>
      <button ref={button} type="button" className="ibtn hm-tab-btn" data-act="find-tab" aria-haspopup="dialog" aria-expanded={open} aria-label={t`查找标签`} title={t`查找标签`} onClick={() => {
        setQuery("");
        setOpen(!open);
      }}><Icon name="chev" /></button>
      <Menu open={open} onClose={() => setOpen(false)} anchor={button} title={t`打开着的`} role="dialog" wide>
        <div onKeyDown={(e) => {
          if (e.key !== "Enter" || e.nativeEvent.isComposing || !shown[0]) return;
          e.preventDefault();
          pick(shown[0]);
        }}><Seek value={query} onChange={setQuery} placeholder={t`按名字找`} first /></div>
        {shown.map((tab) => {
          const icon = tab.key === HOME ? "home" : tab.key === PAGE ? pageAt(tab.path.split("?")[0]!).icon : tab.key === FRESH ? "chat" : <Mark harness={tab.harness} state={signs(tab)} />;
          return <Item key={tab.key} icon={icon} name={named(tab)} on={tab.key === current} onPick={() => pick(tab)} />;
        })}
        {!shown.length && <Note>{t`没有这个名字的标签`}</Note>}
      </Menu>
    </>
  );
}
