import { Button } from "@/components/affect/button-clean";
import { Button as Act } from "@/components/kit/button";
import { Switch } from "@/components/affect/switch-clean";
import { t } from "@lingui/core/macro";
import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type RefObject } from "react";
import { Link } from "wouter";
import { useStays } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { LookPortal } from "@/components/look/Look";
import { Item, Line, Menu, Sheet, useFocus, useKeys, useOutside } from "@/components/look/Menu";
import { Slides } from "./motion";
import { arranged, BAR, CUT, cut, HOME, listed, menuOf, pageOf, relisted, same, TALKS, usual, type Page } from "./pages";
import { toast } from "./Toast";
import { useLayout } from "./useLayout";
import { flipped, moved, slots, useSorting } from "./useSorting";

/** 左栏上面的菜单。能拖着排，能收进「更多」；排成什么样存在 Alex 那里，换一个浏览器也是这样。 */
export function Nav({ at, owner }: { at: Page; owner: number }) {
  const { layout, save } = useLayout();
  const whole = arranged(layout.menu), kept = listed(whole), opened = !!layout.menu?.open;
  const box = useRef<HTMLElement>(null), row = useRef<HTMLElement>(null);
  const [said, setSaid] = useState("");
  const [menu, setMenu] = useState({ open: false, path: HOME });
  const [setting, setSetting] = useState(false);

  const store = (list: string[], open: boolean) => save({ menu: menuOf(relisted(list, whole), open) });
  const put = (list: string[] | undefined, path?: string) => {
    if (!list) return;
    store(list, opened);
    if (!path) return;
    const [order, more] = cut(list), { name } = pageOf(path);
    setSaid(more.includes(path) ? t`${name}，在更多里，第 ${more.indexOf(path) + 1} 个` : t`${name}，第 ${order.indexOf(path) + 1} 个`);
  };
  const { list, dragging, onPointerDown } = useSorting(box, kept, put);
  const [order, more] = cut(list);

  // 拖过「更多」它自己打开，放下以后再合上。正看着的那一页在里面也打开，除非他自己合上了。
  const [peek, setPeek] = useState(false);
  if (dragging && more.includes(dragging) && !peek) setPeek(true);
  useEffect(() => {
    if (dragging || !peek) return;
    const timer = window.setTimeout(() => setPeek(false), 700);
    return () => window.clearTimeout(timer);
  }, [dragging, peek]);
  const here = at.under ?? at.path;
  const [shutAt, setShutAt] = useState("");
  // 全部留在常用区时，隐藏「更多」，仍保留末尾的调整入口。
  const open = !more.length || opened || peek || (more.includes(here) && shutAt !== here);
  useEffect(() => setShutAt((was) => (was === here ? was : "")), [here]);
  const turn = () => {
    setShutAt(open ? here : "");
    store(kept, !open);
  };

  // 用键盘挪了一格，那一行可能换了地方，焦点跟过去。
  const follow = useRef("");
  useLayoutEffect(() => {
    if (!follow.current) return;
    box.current!.querySelector<HTMLElement>(`[data-p="${follow.current}"]`)?.focus({ preventScroll: true });
    follow.current = "";
  });
  const onKeyDown = (e: KeyboardEvent, path: string) => {
    const by = e.altKey && !e.metaKey && !e.ctrlKey ? ({ ArrowUp: -1, ArrowDown: 1 } as const)[e.key] : undefined;
    if (!by) return;
    e.preventDefault();
    follow.current = path;
    put(moved(kept, path, by), path);
  };

  const line = (path: string) => {
    const { name, icon } = pageOf(path);
    return (
      <Link key={path} href={path} className="act" draggable={false} data-p={path} data-drag={dragging === path ? "" : undefined} aria-current={path === here && (open || order.includes(path)) ? "page" : undefined} aria-keyshortcuts="Alt+ArrowUp Alt+ArrowDown"
        onKeyDown={(e) => onKeyDown(e, path)} onContextMenu={(e) => {
          e.preventDefault();
          row.current = e.currentTarget;
          setMenu({ open: true, path });
        }}>
        <span className="act-ic"><Icon name={icon} className="" /></span><span className="act-t">{name}</span>
        {path === "/missions" && <OwnerCount n={owner} />}
      </Link>
    );
  };
  const close = () => setMenu((was) => ({ ...was, open: false }));
  const step = (by: -1 | 1) => moved(kept, menu.path, by);
  return (
    <>
    <Slides of={list.join() + !!dragging} ms={210} find={() => [...slots(box.current!), ...[box.current!.querySelector<HTMLElement>(".hm-nav-set"), document.querySelector<HTMLElement>(".look .sb > .sbb")].flatMap((el, i) => (el ? [["below " + i, el] as const] : []))]}>
      <nav ref={box} className="sb-top hm-nav" data-sorting={dragging ? "" : undefined} aria-label={t`页面`} onPointerDown={onPointerDown}>
        <div className="hm-nav-list" data-l="top">{order.map(line)}</div>
        <Button variant="ghost" size="sm" className="act hm-nav-more" data-p={CUT} hidden={!more.length && !dragging} aria-expanded={open} aria-controls="hm-nav-rest" aria-current={!open && more.includes(here) ? "page" : undefined} onClick={turn}>
          <span className="act-ic"><Icon name="chev" /></span><span className="act-t">{t`更多`}</span>{!open && more.includes("/missions") && <OwnerCount n={owner} />}
        </Button>
        <div className="hm-fold" id="hm-nav-rest" data-open={open} inert={!open}>
          <div className="hm-nav-list" data-l="rest">
            {more.map(line)}
            <Button variant="ghost" size="sm" className="act hm-nav-set" aria-haspopup="dialog" aria-expanded={setting} onClick={(e) => {
              row.current = e.currentTarget;
              setSetting(!setting);
            }}>
              <span className="act-ic"><Icon name="sort" /></span><span className="act-t">{t`调整菜单`}</span>
            </Button>
          </div>
        </div>
        <span className="sr-only" aria-live="polite">{said}</span>
      </nav>
    </Slides>
        <Menu open={menu.open} onClose={close} anchor={row} title={pageOf(menu.path).name}>
          {([["up", t`上移`, -1], ["down", t`下移`, 1]] as const).map(([icon, name, by]) => (
            <Item key={icon} icon={icon} name={name} disabled={!step(by)} onPick={() => {
              close();
              put(step(by), menu.path);
            }} />
          ))}
          {menu.path !== HOME && <Item icon={order.includes(menu.path) ? "more" : "pin"} name={order.includes(menu.path) ? t`收进更多` : t`放到菜单里`} onPick={() => {
            close();
            put(flipped(kept, menu.path), menu.path);
          }} />}
          <Line />
          <Item icon="sort" name={t`调整菜单`} onPick={() => {
            close();
            setSetting(true);
          }} />
        </Menu>
        <NavSet open={setting} onClose={() => setSetting(false)} anchor={row} nav={box} list={kept} put={put} />
    </>
  );
}

/** 有几件在等他。 */
function OwnerCount({ n }: { n: number }) {
  return n > 0 && <span className="hm-count is-soft" data-owner-count aria-hidden="true">{n}</span>;
}

interface Setting {
  open: boolean;
  onClose: () => void;
  anchor: RefObject<HTMLElement | null>;
  list: string[];
  put: (list: string[] | undefined, path?: string) => void;
}
type Beside = Setting & { /** 左栏里的那份菜单，面板贴着它开，改了旁边当场看得到 */ nav: RefObject<HTMLElement | null> };

function NavSet(props: Beside) {
  const stays = useStays(props.open, 110);
  return stays && <LookPortal><NavSetBox {...props} /></LookPortal>;
}

function NavSetBox({ open, onClose, anchor, nav, list, put }: Beside) {
  const box = useRef<HTMLDivElement>(null);
  const [at, setAt] = useState({ left: 0, top: 0 });
  useLayoutEffect(() => {
    const by = nav.current!.getBoundingClientRect(), own = box.current!;
    setAt({
      left: Math.max(12, Math.min(by.right + 8, innerWidth - own.offsetWidth - 12)),
      top: Math.max(12, Math.min(by.top, innerHeight - own.offsetHeight - 12)),
    });
  }, [nav]);
  useFocus(open, box, anchor);
  useOutside(open, box, anchor, onClose);
  const keys = useKeys(box, onClose, "dialog");
  return (
    <div ref={box} className="pop hm-navset" role="dialog" aria-label={t`调整菜单`} tabIndex={-1} data-side="bottom" data-align="start" inert={!open} onKeyDown={keys} style={{ ...at, ...(!open && { opacity: 0, transition: "opacity .11s" }) }}>
      <div className="hm-ns-head">
        <b>{t`调整菜单`}</b>
        <Usual list={list} put={put} onDone={() => box.current!.focus()} />
        <Button variant="ghost" size="sm" className="ibtn sm" data-first aria-label={t`关闭`} onClick={onClose}><Icon name="x" /></Button>
      </div>
      <p className="hm-ns-note">{t`拖动排顺序，关掉的收进「更多」。在左栏里直接拖也行。手机底栏放前 ${BAR} 个。`}</p>
      <Rows list={list} put={put} grip=".hm-ns-grip, .act-ic, .act-t" />
    </div>
  );
}

/** 手机上的调整菜单。手指滑是滚动，按住左边那几个点才是拖。 */
export function NavSheet({ list, put, ...sheet }: Setting) {
  return (
    <Sheet {...sheet} title={t`调整菜单`} role="dialog">
      <div className="hm-navset is-sheet">
        <p className="hm-ns-note">{t`按住左边的点拖动。前 ${BAR} 个放在底栏，其余在「更多」。电脑和手机用同一份顺序。`}</p>
        <Rows list={list} put={put} grip=".hm-ns-grip" />
        <div className="hm-ns-foot"><Usual list={list} put={put} /></div>
      </div>
    </Sheet>
  );
}

function Usual({ list, put, onDone }: Pick<Setting, "list" | "put"> & { onDone?: () => void }) {
  const base = list.includes(TALKS) ? usual : listed(usual);
  return (
    <Act variant="ghost" size="xs" disabled={same(list, base)} onClick={() => {
      put(base);
      toast(t`菜单恢复成默认的样子`, { act: { name: t`撤销`, run: () => put(list) } });
      onDone?.();
    }}>{t`恢复默认`}</Act>
  );
}

/** grip 是按住哪里才算拖。 */
function Rows({ list: kept, put, grip }: Pick<Setting, "list" | "put"> & { grip: string }) {
  const rows = useRef<HTMLDivElement>(null);
  const { list, dragging, onPointerDown } = useSorting(rows, kept, put, grip);
  const shown = list.indexOf(CUT);
  // 按「上移」一直按下去：那一行挪走了，焦点还在它的按钮上。
  const follow = useRef<{ path: string; at: number }>(undefined);
  useLayoutEffect(() => {
    if (!follow.current) return;
    const own = [...rows.current!.querySelectorAll<HTMLButtonElement | HTMLInputElement>(`[data-p="${follow.current.path}"] :is(button, input)`)];
    const to = own[follow.current.at];
    (to && !to.disabled ? to : own.find((b) => !b.disabled))?.focus({ preventScroll: true });
    follow.current = undefined;
  });
  const press = (path: string, at: number, next: string[] | undefined) => {
    follow.current = { path, at };
    put(next, path);
  };
  return (
    <Slides of={list.join()} ms={210} find={() => slots(rows.current!)}>
      <div ref={rows} className="hm-ns-list" data-sorting={dragging ? "" : undefined} onPointerDown={onPointerDown}>
        {list.map((path, i) => {
          if (path === CUT) return <div key={path} className="hm-ns-cut" data-p={CUT}><span>{t({ message: "收进更多", context: "调整菜单里的分隔" })}</span></div>;
          const { name, icon } = pageOf(path), up = moved(list, path, -1), down = moved(list, path, 1);
          return (
            <div key={path} className="hm-ns-row" data-p={path} data-drag={dragging === path ? "" : undefined}>
              <span className="hm-ns-grip" aria-hidden="true"><Icon name="grip" className="" /></span>
              <span className="act-ic"><Icon name={icon} className="" /></span><span className="act-t">{name}</span>
              <Button variant="ghost" size="sm" className="ibtn sm" aria-label={t`${name} 上移`} disabled={!up} onClick={() => press(path, 0, up)}><Icon name="up" className="xs" /></Button>
              <Button variant="ghost" size="sm" className="ibtn sm" aria-label={t`${name} 下移`} disabled={!down} onClick={() => press(path, 1, down)}><Icon name="down" className="xs" /></Button>
              <Switch checked={i < shown} aria-label={t`${name} 留在菜单里`} disabled={path === HOME} title={path === HOME ? t`总台一直留在菜单里` : undefined} onChange={() => press(path, 2, flipped(list, path))} />
            </div>
          );
        })}
      </div>
    </Slides>
  );
}
