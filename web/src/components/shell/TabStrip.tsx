import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import { useLocation } from "wouter";
import { api } from "@/api/client";
import { useAlex } from "@/api/meet";
import { AlexFace } from "@/components/AlexFace";
import { stripTitleMarkdown } from "@/components/chat/chatUtils";
import { Icon } from "@/components/look/Icon";
import { Item, Menu, Note, Seek } from "@/components/look/Menu";
import { Mark } from "./Mark";
import { HOME, pageAt, pageOf } from "./pages";
import { FRESH, PAGE, useTabs, type Tab } from "./tabs";
import type { Talk } from "./twigs";
import { useNewTalk } from "./useNewTalk";
import { useTabDrag } from "./useTabDrag";

/** 顶上开着的那些，用起来和 Chrome 的标签一样：一样宽，拖着排，最后面的加号开新对话，最前面的箭头里找。总台固定在最前；放不下先变窄，再横着滚，选中的总看得见。 */
export function TabStrip({ talks, listed, owner, left, onLeft }: { talks: Talk[]; listed: boolean; /** 有几件在等他，左栏收着的时候写在打开它的按钮上 */ owner: number; left: RefObject<HTMLButtonElement | null>; onLeft: () => void }) {
  const { tabs, current, close, learn, move } = useTabs();
  const [, navigate] = useLocation();
  const alex = useAlex();
  const newTalk = useNewTalk();
  const strip = useRef<HTMLDivElement>(null), bar = useRef<HTMLDivElement>(null);

  const edge = () => {
    const el = strip.current!;
    bar.current!.toggleAttribute("data-more", el.scrollLeft + el.clientWidth < el.scrollWidth - 1);
  };
  const see = () => {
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
  const drag = useTabDrag(strip, move);
  // 用鼠标连着关几个时先不变宽，下一个叉就在手底下；指针离开标签栏再放开。关的是最后一个，就不用等。
  const loose = () => {
    strip.current!.style.removeProperty("--tab-w");
    delete strip.current!.dataset.held;
  };
  const shut = (key: string) => {
    const el = strip.current!;
    if (key === tabs.at(-1)?.key) loose();
    else {
      el.style.setProperty("--tab-w", Math.min(...[...el.querySelectorAll<HTMLElement>(".tab:not([data-tid=home])")].map((it) => it.offsetWidth)) + "px");
      el.dataset.held = "";
    }
    close(key);
  };
  const go = (tab: Tab) => tab.key !== current && navigate(tab.path);
  const onKeyDown = (e: KeyboardEvent) => {
    const at = all.findIndex((tab) => tab.key === (e.target as HTMLElement).dataset.key);
    if (at < 0) return;
    if (e.altKey) {
      if (at === 0 || (e.key !== "ArrowLeft" && e.key !== "ArrowRight")) return;
      move(all[at]!.key, at - 1 + (e.key === "ArrowLeft" ? -1 : 1));
      e.preventDefault();
      return;
    }
    const to = { ArrowLeft: all[(at + all.length - 1) % all.length], ArrowRight: all[(at + 1) % all.length], Home: all[0], End: all.at(-1) }[e.key];
    if (to) {
      navigate(to.path);
      strip.current!.querySelector<HTMLElement>(`[data-key="${CSS.escape(to.key)}"]`)?.focus();
    } else if (e.key === "Delete" && at > 0) close(all[at]!.key);
    else return;
    e.preventDefault();
  };
  const frame = (tab: Tab, name: string, icon: ReactNode) => (
    <div key={tab.key} className="tab" role="tab" data-tid={tab.key === HOME ? "home" : tab.key} data-key={tab.key} aria-selected={tab.key === current} tabIndex={tab.key === current ? 0 : -1} title={name} aria-label={name}
      aria-keyshortcuts={tab.key === HOME ? undefined : "Alt+ArrowLeft Alt+ArrowRight Delete"}
      onPointerDown={(e) => {
        // 按下就选中，接着拖就是排。手指要等抬起来，不然滑一下标签栏就换了页。
        if (e.button || e.ctrlKey || e.pointerType === "touch" || (e.target as Element).closest(".x")) return;
        go(tab);
        if (tab.key !== HOME) drag(e, tab.key);
      }}
      onClick={() => go(tab)} onMouseDown={(e) => e.button === 1 && e.preventDefault()} onAuxClick={(e) => e.button === 1 && tab.key !== HOME && shut(tab.key)}>
      <div className="tab-content">
        {icon}<span className="tt">{name}</span>
        {tab.key !== HOME && <button type="button" className="x" aria-label={t`关闭 ${name}`} tabIndex={-1} onClick={(e) => {
          e.stopPropagation();
          shut(tab.key);
        }}><Icon name="x" className="xs" /></button>}
      </div>
    </div>
  );
  return (
    <div ref={bar} className="tabs" onPointerLeave={loose}>
      <button ref={left} type="button" className="ibtn hm-lt" data-act="toggle-left" aria-pressed="false" aria-label={owner > 0 ? t`打开左侧栏，等你 ${owner} 件` : t`打开左侧栏`} title={t`打开左侧栏 (⌘B)`} onClick={onLeft}><Icon name="panelL" />{owner > 0 && <span className="hm-count" data-owner-count aria-hidden="true">{owner}</span>}</button>
      <Finder all={all} current={current} nameOf={(tab) => named(tab, talks)} onPick={go} />
      <div ref={strip} className="strip" role="tablist" aria-label={t`打开着的`} data-rows="1" onScroll={edge} onKeyDown={onKeyDown}>
        {all.map((tab) => {
          if (tab.key === HOME) return frame(tab, pageOf(HOME).name, <span className="companion-tab-av"><AlexFace {...alex} size={16} tile /></span>);
          if (tab.key === PAGE) {
            const { name, icon } = pageAt(tab.path.split("?")[0]!);
            return frame(tab, name, <Icon name={icon} className="" />);
          }
          if (tab.key === FRESH) return frame(tab, t`新对话`, <Icon name="chat" className="" />);
          return <ThreadTab key={tab.key} tab={tab} talk={talks.find((x) => x.id === tab.key)} listed={listed} learn={learn} frame={frame} />;
        })}
      </div>
      <button type="button" className="ibtn hm-tab-btn" data-act="new-tab" aria-label={t`新标签`} title={t`新标签`} onClick={newTalk}><Icon name="plus" /></button>
    </div>
  );
}

/** 一条对话的标签。名字先看列表，列表里没有的（归档的、群里的、太早的）去问这一条。 */
function ThreadTab({ tab, talk, listed, learn, frame }: { tab: Tab; talk?: Talk; listed: boolean; learn: (key: string, title: string, harness?: string) => void; frame: (tab: Tab, name: string, icon: ReactNode) => ReactNode }) {
  const { data } = useQuery({ queryKey: ["thread", tab.key, ""], queryFn: ({ signal }) => api.threadDetail(tab.key, "", signal), enabled: !talk && !tab.title && listed });
  const title = talk?.title ?? (data && stripTitleMarkdown(data.thread.Title)), harness = talk?.harness ?? data?.session?.Harness ?? tab.harness;
  // 每次画完都看一眼：刚开出来的这一格，第一次还没有记下来，写不进去。
  useEffect(() => {
    if (title && (title !== tab.title || harness !== tab.harness)) learn(tab.key, title, harness);
  });
  return frame(tab, title || tab.title || t`对话`, <Mark harness={harness} />);
}

const named = (tab: Tab, talks: Talk[]) =>
  tab.key === HOME || tab.key === PAGE ? pageAt(tab.path.split("?")[0]!).name : tab.key === FRESH ? t`新对话` : talks.find((x) => x.id === tab.key)?.title || tab.title || t`对话`;

/** 开着的多了，标签上的名字写不全，在这里看全名、按名字找。 */
function Finder({ all, current, nameOf, onPick }: { all: Tab[]; current: string; nameOf: (tab: Tab) => string; onPick: (tab: Tab) => void }) {
  const button = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false), [query, setQuery] = useState("");
  const shown = all.filter((tab) => nameOf(tab).toLowerCase().includes(query.trim().toLowerCase()));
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
          const icon = tab.key === HOME ? "home" : tab.key === PAGE ? pageAt(tab.path.split("?")[0]!).icon : tab.key === FRESH ? "chat" : <Mark harness={tab.harness} />;
          return <Item key={tab.key} icon={icon} name={nameOf(tab)} on={tab.key === current} onPick={() => pick(tab)} />;
        })}
        {!shown.length && <Note>{t`没有这个名字的标签`}</Note>}
      </Menu>
    </>
  );
}
