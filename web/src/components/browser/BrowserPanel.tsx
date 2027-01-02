import { t } from "@lingui/core/macro";
import { ArrowLeft, ArrowRight, Download, Ellipsis, Globe, Keyboard, Maximize2, Minimize2, MousePointer2, Plus, RotateCw, Star, X } from "lucide-react";
import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type MouseEvent, type ReactNode } from "react";
import { useKeyboard } from "@/components/chat/useKeyboard";
import { Button, IconButton, Spinner } from "@/components/kit/button";
import { usePhone } from "@/components/look/Look";
import { Item, Menu } from "@/components/look/Menu";
import { toast } from "@/components/shell/Toast";
import { goTo, short } from "./address";
import { ImportSignIns } from "./ImportSignIns";
import { keyOf, mods } from "./keys";
import { useBrowser, type Picture, type Place, type Step, type Tab } from "./useBrowser";
import "./browser.css";

/** 它上一步做完这么久还没有下一步，就当它在想，页面让人直接用。 */
const PAUSE = 15_000;
const ZOOMS = [0.5, 0.67, 0.8, 0.9, 1, 1.1, 1.25, 1.5];
const zoomBy = (now: number, by: number) => ZOOMS[Math.min(Math.max(ZOOMS.indexOf(now) + by, 0), ZOOMS.length - 1)]!;
const BUTTONS = ["left", "middle", "right"];

/** 导入之后说清带进来了什么，哪些没进来。 */
function broughtWords(got: import("@/api/client").BrowserBrought): string {
  const bits: string[] = [];
  if (got.sites.length) bits.push(t`${got.sites.length} 个站点的登录`);
  if (got.logins) bits.push(t`${got.logins} 个密码`);
  if (got.history) bits.push(t`浏览记录`);
  if (got.marks) bits.push(t`书签`);
  let text = bits.length ? t`已导入：${bits.join("、")}` : t`没有可导入的`;
  if (got.failed.length) text += t`。${got.failed.join("、")} 的登录没带过来`;
  if (got.none?.length) text += t`。${got.none.join("、")} 在那个浏览器里没有登录`;
  if (got.without) text += t`。${got.without}`;
  return text;
}

const doing = (step: Step) => {
  const what = step.target && step.name === "browser_navigate" ? short(step.target) : step.target;
  const name = ({
    browser_navigate: t`打开`, browser_navigate_back: t`返回上一页`, browser_click: t`点击`, browser_type: t`输入`, browser_fill_form: t`填表`, browser_press_key: t`按键`,
    browser_hover: t`移到`, browser_drag: t`拖动`, browser_select_option: t`选择`, browser_snapshot: t`读页面`, browser_take_screenshot: t`截图`, browser_wait_for: t`等待`,
    browser_tabs: t`切换标签`, browser_resize: t`调整窗口`, browser_file_upload: t`上传文件`, browser_handle_dialog: t`处理弹窗`,
  } as Record<string, string>)[step.name] ?? t`操作页面`;
  return what ? `${name} ${what}` : name;
};

/** 对话旁边的浏览器：看着 Alex 操作，随时接过来自己用。 */
export function BrowserPanel({ at: of, device, busy = false, full = true, onFull, onClose, onGiven, give: later, lead }: {
  /** 看的是谁的，见 api.openBrowser */
  at: string;
  device?: string;
  /** 这条对话正在做 */
  busy?: boolean;
  /** 占满，不和对话并排 */
  full?: boolean;
  onFull?: () => void;
  onClose?: () => void;
  /** 它停下来等过他，现在交还了 */
  onGiven?: () => void;
  /** 他在对话里说话了，也算交还 */
  give?: { current: () => void };
  /** 标签前面的，例如回到哪 */
  lead?: ReactNode;
}) {
  const phone = usePhone();
  const stage = useRef<HTMLDivElement>(null), canvas = useRef<HTMLCanvasElement>(null), box = useRef<HTMLTextAreaElement>(null), root = useRef<HTMLElement>(null);
  const [page, setPage] = useState({ w: 0, h: 0 });
  const [room, setRoom] = useState({ w: 0, h: 0 });
  const [zoom, setZoom] = useState(1);
  const [typing, setTyping] = useState(false);
  const [importing, setImporting] = useState(false);
  useKeyboard(root, phone, typing);

  const { seen, link, say, copy, find, again } = useBrowser(of, useCallback(({ bitmap, w, h }: Picture) => {
    const to = canvas.current;
    if (!to) return;
    if (to.width !== bitmap.width || to.height !== bitmap.height) Object.assign(to, { width: bitmap.width, height: bitmap.height });
    to.getContext("2d")!.drawImage(bitmap, 0, 0);
    setPage((was) => (was.w === w && was.h === h ? was : { w, h }));
  }, []));
  const tab = seen?.tabs.find((it) => it.id === seen.at);

  useLayoutEffect(() => {
    const el = stage.current!;
    let timer = 0;
    const fit = () => {
      const { clientWidth: w, clientHeight: h } = el;
      if (!w || !h) return;
      setRoom({ w, h });
      window.clearTimeout(timer);
      timer = window.setTimeout(() => say({ do: "size", w: Math.round(w / zoom), h: Math.round(h / zoom), dpr: Math.min(window.devicePixelRatio * zoom, 2) }), 120);
    };
    const seenSize = new ResizeObserver(fit);
    seenSize.observe(el);
    return () => {
      seenSize.disconnect();
      window.clearTimeout(timer);
    };
  }, [say, zoom]);

  // 它在不在用：正在做一步，或者刚做完一步、这一轮还没完。
  const [lately, setLately] = useState(false);
  const step = seen?.step, last = seen?.last;
  useEffect(() => {
    if (step) return setLately(true);
    const timer = window.setTimeout(() => setLately(false), PAUSE);
    return () => window.clearTimeout(timer);
  }, [step]);
  const held = !!seen?.held, asks = seen?.asks ?? "";
  const drives = !held && !asks && (!!step || (busy && lately));
  const give = () => {
    const waited = !!asks || (!!seen?.owed && !busy);
    say({ do: "give" });
    if (waited) onGiven?.();
  };

  useEffect(() => {
    if (!later) return;
    later.current = () => held && say({ do: "give" });
    return () => void (later.current = () => {});
  }, [later, held, say]);

  // 网页跟着这里的大小走，来回那一下不缩放，不然键盘一出来画面就抖。它自己定了大小，或者别处也开着、大小跟了那边，才缩到放得下。
  const same = Math.abs(page.w * zoom - room.w) < 2 && Math.abs(page.h * zoom - room.h) < 2;
  const [other, setOther] = useState(false);
  useEffect(() => {
    const timer = window.setTimeout(() => setOther(!same), same ? 0 : 600);
    return () => window.clearTimeout(timer);
  }, [same]);
  const scale = page.w && (tab?.fixed || (other && !same)) ? Math.min(room.w / page.w, room.h / page.h) || zoom : zoom;
  const at = (x: number, y: number) => {
    const { left, top } = canvas.current!.getBoundingClientRect();
    return { x: (x - left) / scale, y: (y - top) / scale };
  };
  const mine = !!tab && !drives && link.at === "live" && !seen?.dialog;
  const now = useRef({ mine, at });
  now.current = { mine, at };

  const moving = useRef<{ raf: number; what?: object }>({ raf: 0 });
  const soon = (what: { do: string }) => {
    moving.current.what = what;
    moving.current.raf ||= requestAnimationFrame(() => {
      moving.current.raf = 0;
      if (moving.current.what) say(moving.current.what as { do: string });
      moving.current.what = undefined;
    });
  };
  const flush = () => {
    if (moving.current.what) say(moving.current.what as { do: string });
    moving.current.what = undefined;
  };
  const press = (e: MouseEvent) => {
    if (!mine) return;
    e.preventDefault();
    const here = at(e.clientX, e.clientY), button = BUTTONS[e.button] ?? "left";
    Object.assign(box.current!.style, { left: `${here.x * scale}px`, top: `${here.y * scale}px` });
    box.current!.focus({ preventScroll: true });
    flush();
    say({ do: "mouse", type: "mousePressed", ...here, button, down: e.buttons, clicks: e.detail, mods: mods(e) });
    window.addEventListener("mouseup", (up) => {
      flush();
      say({ do: "mouse", type: "mouseReleased", ...now.current.at(up.clientX, up.clientY), button, down: up.buttons, clicks: e.detail, mods: mods(up) });
    }, { once: true });
  };

  // 滚轮和手指都要拦住自己这一页的滚动，所以不走 React 的监听。
  useEffect(() => {
    const el = stage.current!;
    let rolled = { dx: 0, dy: 0 }, raf = 0, from: { x: number; y: number; far: boolean } | undefined;
    const roll = (x: number, y: number, dx: number, dy: number) => {
      rolled = { dx: rolled.dx + dx, dy: rolled.dy + dy };
      raf ||= requestAnimationFrame(() => {
        raf = 0;
        say({ do: "mouse", type: "mouseWheel", ...now.current.at(x, y), ...rolled });
        rolled = { dx: 0, dy: 0 };
      });
    };
    const ours = (e: Event) => !now.current.mine || !!(e.target as Element).closest(".bw-note");
    const wheel = (e: WheelEvent) => {
      if (ours(e)) return;
      e.preventDefault();
      const by = e.deltaMode === 1 ? 16 : 1;
      roll(e.clientX, e.clientY, e.deltaX * by, e.deltaY * by);
    };
    const touch = (e: TouchEvent) => {
      const one = e.changedTouches[0]!;
      if (ours(e) || e.touches.length > 1) return void (from = undefined);
      e.preventDefault();
      if (e.type === "touchstart") from = { x: one.clientX, y: one.clientY, far: false };
      else if (e.type === "touchmove" && from) {
        const dx = from.x - one.clientX, dy = from.y - one.clientY;
        if (!from.far && Math.hypot(dx, dy) < 8) return;
        roll(one.clientX, one.clientY, dx, dy);
        from = { x: one.clientX, y: one.clientY, far: true };
      } else if (e.type === "touchend" && from) {
        if (!from.far) {
          const here = now.current.at(one.clientX, one.clientY);
          for (const type of ["mouseMoved", "mousePressed", "mouseReleased"]) say({ do: "mouse", type, ...here, button: type === "mouseMoved" ? "" : "left", down: type === "mousePressed" ? 1 : 0, clicks: 1 });
        }
        from = undefined;
      }
    };
    el.addEventListener("wheel", wheel, { passive: false });
    for (const name of ["touchstart", "touchmove", "touchend"] as const) el.addEventListener(name, touch, { passive: false });
    return () => {
      cancelAnimationFrame(raf);
      el.removeEventListener("wheel", wheel);
      for (const name of ["touchstart", "touchmove", "touchend"] as const) el.removeEventListener(name, touch);
    };
  }, [say]);

  const key = (e: KeyboardEvent<HTMLTextAreaElement>, type: "keyDown" | "keyUp") => {
    if (!mine || e.nativeEvent.isComposing || e.keyCode === 229) return;
    const cmd = e.metaKey || e.ctrlKey;
    if (cmd && (e.key === "v" || e.key === "c" || e.key === "x")) {
      if (type === "keyDown" && e.key !== "v") {
        e.preventDefault();
        const cuts = e.key === "x";
        void copy().then(async (text) => {
          if (!text) return;
          await navigator.clipboard.writeText(text).catch(() => toast(t`这个浏览器不让写剪贴板`, { bad: true }));
          if (cuts) for (const type of ["rawKeyDown", "keyUp"]) say({ do: "key", type, key: "Backspace", code: "Backspace", vk: 8 });
        });
      }
      return;
    }
    const what = keyOf(e, type);
    if (e.metaKey && !what.edit) return; // 这一页自己的快捷键
    e.preventDefault();
    e.stopPropagation();
    say(what);
  };
  // 输入法和手机键盘只说写了什么，不说按了哪个键。
  const write = (el: HTMLTextAreaElement, kind: string) => {
    if (kind.startsWith("deleteContent")) for (const type of ["rawKeyDown", "keyUp"]) say({ do: "key", type, key: "Backspace", code: "Backspace", vk: 8 });
    else if (kind === "insertLineBreak") for (const type of ["keyDown", "keyUp"]) say({ do: "key", type, key: "Enter", code: "Enter", vk: 13, text: type === "keyDown" ? "\r" : "" });
    else if (el.value.trimStart() || el.value === "  ") say({ do: "text", text: el.value.slice(1) });
    el.value = " ";
  };

  // 点这一条上的按钮，键盘先别收：一收它就挪走了，点不中。
  const stay = (e: MouseEvent) => e.preventDefault();
  // 人在浏览器里的时候，这几个键管的是它，不是外面这一页。
  const shortcut = (e: KeyboardEvent) => {
    if (!(e.metaKey || e.ctrlKey) || e.altKey || e.nativeEvent.isComposing) return;
    const act = ({
      l: () => root.current?.querySelector<HTMLInputElement>(".bw-bar > input")?.focus(),
      r: () => !drives && say({ do: "reload" }),
      "[": () => !drives && say({ do: "back" }),
      "]": () => !drives && say({ do: "ahead" }),
      "=": () => setZoom(zoomBy(zoom, 1)), "+": () => setZoom(zoomBy(zoom, 1)), "-": () => setZoom(zoomBy(zoom, -1)), 0: () => setZoom(1),
    } as Record<string, () => unknown>)[e.key];
    if (!act) return;
    e.preventDefault();
    e.stopPropagation();
    act();
  };
  const words = link.at === "opening" ? t`正在打开浏览器` : link.at === "away" ? t`连接断了，正在接回。页面还在` : "";
  return (
    <section ref={root} className="bw" onKeyDownCapture={shortcut} aria-label={t`浏览器`} data-browser={link.at} data-drives={drives || undefined} data-held={held || undefined}>
      <Tabs lead={lead} tabs={seen?.tabs ?? []} at={seen?.at} say={say} tools={<>
        {onFull && <IconButton label={full ? t`和对话并排` : t`占满`} icon={full ? <Minimize2 /> : <Maximize2 />} onClick={onFull} />}
        {onClose && <IconButton label={t`收起浏览器`} icon={<X />} onClick={onClose} />}
      </>} />
      <Bar key={tab?.id ?? ""} tab={tab} locked={drives} say={say} find={find} zoom={zoom} onZoom={setZoom} onDone={() => box.current?.focus({ preventScroll: true })} onImport={() => setImporting(true)}
        keys={phone ? () => box.current?.focus({ preventScroll: true }) : undefined} />
      <div ref={stage} className="bw-stage" data-blank={!tab || undefined}>
        {tab && (
          <div className="bw-page" style={{ width: page.w * scale || "100%", height: page.h * scale || "100%" }}
            onMouseDown={press} onContextMenu={(e) => e.preventDefault()} onMouseMove={(e) => mine && soon({ do: "mouse", type: "mouseMoved", ...at(e.clientX, e.clientY), down: e.buttons, button: BUTTONS[[0, 0, 2, 0, 1][e.buttons] ?? 0], mods: mods(e) } as { do: string })}>
            <canvas ref={canvas} />
            <textarea ref={box} aria-label={t`在网页里输入`} defaultValue=" " autoCapitalize="off" autoCorrect="off" autoComplete="off" spellCheck={false} tabIndex={mine ? 0 : -1}
              onFocus={(e) => { setTyping(true); e.currentTarget.setSelectionRange(1, 1); }} onBlur={() => setTyping(false)} onKeyDown={(e) => key(e, "keyDown")} onKeyUp={(e) => key(e, "keyUp")}
              onPaste={(e) => { e.preventDefault(); if (mine) say({ do: "text", text: e.clipboardData.getData("text/plain") }); }}
              onInput={(e) => { const it = e.nativeEvent as InputEvent; if (!it.isComposing) write(e.currentTarget, it.inputType); }}
              onCompositionEnd={(e) => write(e.currentTarget, "insertText")} />
            {drives && seen?.cursor && (
              <span className="bw-cursor" data-down={seen.cursor.down || undefined} style={{ transform: `translate(${seen.cursor.x * scale}px, ${seen.cursor.y * scale}px)` }} aria-hidden="true"><MousePointer2 /></span>
            )}
            {drives && <button type="button" className="bw-take" aria-label={t`接管浏览器`} onClick={() => say({ do: "take" })} />}
            {seen?.dialog && <Asked key={seen.dialog.message} it={seen.dialog} onAnswer={(yes, text) => say({ do: "answer", yes, text })} />}
          </div>
        )}
        {!tab && link.at === "live" && <div className="bw-empty"><Globe /><p>{t`还没有打开网页。在上面写网址，或者让 Alex 去看`}</p><Button variant="secondary" onClick={() => setImporting(true)}><Download />{t`从你的浏览器导入登录`}</Button></div>}
        {tab?.crashed && <div className="bw-empty">{t`这个网页崩溃了`}<Button onClick={() => say({ do: "reload" })}>{t`重新加载`}</Button></div>}
        {link.at !== "live" && (
          <div className="bw-note" role={link.at === "failed" ? "alert" : "status"}>
            {words && <><Spinner /><span>{words}</span></>}
            {link.at === "failed" && <><span>{link.why}</span><Button onClick={again}>{t`重试`}</Button></>}
          </div>
        )}
        {link.at === "live" && (drives ? (
          <div className="bw-note" onMouseDown={stay} data-note="drives"><i className="bw-dot" /><span className="ell">{step ? t`Alex：${doing(step)}` : last ? t`Alex 刚才：${doing(last)}` : t`Alex 在用`}</span><Button onClick={() => say({ do: "take" })}>{t`接管`}</Button></div>
        ) : asks ? (
          <div className="bw-note" onMouseDown={stay} data-note="asks" role="status"><span>{t`等你：${asks}`}</span><Button variant="primary" onClick={give}>{t`做好了`}</Button></div>
        ) : held ? (
          <div className="bw-note" onMouseDown={stay} data-note="held" role="status"><span>{seen?.owed ? t`你在操作，Alex 等着` : t`你在操作`}</span><Button variant="primary" onClick={give}>{t`交还给 Alex`}</Button></div>
        ) : null)}
      </div>
      <ImportSignIns at={of} here={device} open={importing} onOpenChange={setImporting} onDone={(got) => {
        toast(broughtWords(got), got.failed.length || got.none?.length || got.without ? { bad: true } : {});
        // 开着的正是刚导入的站点，就重新打开，登录马上看得见。
        const host = tab && !drives ? URL.parse(tab.url)?.hostname ?? "" : "";
        if (got.sites.some((it) => host === it || host.endsWith("." + it))) say({ do: "reload" });
      }} />
    </section>
  );
}

function Tabs({ lead, tabs, at, say, tools }: { lead?: ReactNode; tabs: Tab[]; at?: string; say: (what: { do: string; id?: string }) => void; tools: ReactNode }) {
  const on = useRef<HTMLDivElement>(null);
  useEffect(() => void on.current?.scrollIntoView({ block: "nearest", inline: "nearest" }), [at]);
  return (
    <div className="bw-top">
      {lead}
      <div className="bw-tabs" role="tablist" aria-label={t`网页标签`}>
        {tabs.map((it) => {
          const name = it.title || short(it.url) || t`新标签页`;
          return (
            <div key={it.id} ref={it.id === at ? on : undefined} className="bw-tab" data-on={it.id === at || undefined}>
              <button type="button" role="tab" aria-selected={it.id === at} title={name} onClick={() => say({ do: "tab", id: it.id })}>{it.loading ? <Spinner /> : <Globe />}<span className="ell">{name === "about:blank" ? t`新标签页` : name}</span></button>
              <IconButton size="xs" label={t`关闭 ${name}`} icon={<X />} onClick={() => say({ do: "close", id: it.id })} />
            </div>
          );
        })}
        <IconButton label={t`打开新标签页`} icon={<Plus />} onClick={() => say({ do: "new" })} />
      </div>
      {tools}
    </div>
  );
}

function Bar({ tab, locked, say, find, zoom, onZoom, onDone, onImport, keys }: { tab?: Tab; locked: boolean; say: (what: { do: string; url?: string }) => void; find: (text: string, done: (it: Place[]) => void) => void; zoom: number; onZoom: (to: number) => void; onDone: () => void; onImport: () => void; keys?: () => void }) {
  const [text, setText] = useState<string>();
  const [open, setOpen] = useState(false);
  const more = useRef<HTMLButtonElement>(null), field = useRef<HTMLInputElement>(null);
  const blank = tab?.url === "about:blank";
  // 点进来先全选，接着写就是换一个。按下去会把光标放在一处，松开时再选一次。
  const fresh = useRef(false), writing = text !== undefined;
  useLayoutEffect(() => {
    if (writing) field.current?.select();
  }, [writing]);
  useEffect(() => {
    if (blank && !locked) field.current?.focus({ preventScroll: true });
  }, [blank, locked]);
  const to = (by: number) => onZoom(zoomBy(zoom, by));
  const [places, setPlaces] = useState<Place[]>([]), [on, setOn] = useState(-1), list = useId();
  const look = (words: string) => find(words, (it) => { setPlaces(it); setOn(-1); });
  const shown = writing ? places : [];
  const go = (url: string) => {
    say({ do: "go", url });
    setText(undefined);
    onDone();
  };
  return (
    <form className="bw-bar" onSubmit={(e) => {
      e.preventDefault();
      const url = shown[on]?.url ?? (text?.trim() && goTo(text));
      if (url) go(url);
    }}>
      <IconButton label={t`后退`} icon={<ArrowLeft />} disabled={!tab?.back || locked} onClick={() => say({ do: "back" })} />
      <IconButton label={t`前进`} icon={<ArrowRight />} disabled={!tab?.ahead || locked} onClick={() => say({ do: "ahead" })} />
      <IconButton label={tab?.loading ? t`停止加载` : t`重新加载`} icon={tab?.loading ? <X /> : <RotateCw />} disabled={!tab || locked} onClick={() => say({ do: tab?.loading ? "stop" : "reload" })} />
      <input ref={field} type="text" inputMode="url" aria-label={t`网址`} placeholder={t`搜索或输入网址`} disabled={locked} autoCapitalize="off" autoCorrect="off" spellCheck={false}
        value={text ?? short(tab?.url ?? "")} onFocus={() => { setText(blank ? "" : tab?.url ?? ""); fresh.current = true; setPlaces([]); if (blank || !tab) look(""); }} onBlur={() => setText(undefined)}
        onPointerUp={(e) => { const it = e.currentTarget; if (fresh.current && it.selectionStart === it.selectionEnd) it.select(); fresh.current = false; }}
        onChange={(e) => { setText(e.target.value); look(e.target.value); }}
        role="combobox" aria-expanded={shown.length > 0} aria-controls={list} aria-activedescendant={on >= 0 ? `${list}${on}` : undefined} aria-autocomplete="list"
        onKeyDown={(e) => {
          if (e.key === "Escape") return e.currentTarget.blur();
          const by = ({ ArrowDown: 1, ArrowUp: -1 } as Record<string, number>)[e.key];
          if (!by || !shown.length || e.nativeEvent.isComposing) return;
          e.preventDefault();
          setOn(on + by < -1 ? shown.length - 1 : on + by >= shown.length ? -1 : on + by);
        }} />
      {shown.length > 0 && (
        <ul id={list} className="bw-places" role="listbox" aria-label={t`去过和收藏的网页`}>
          {shown.map((it, i) => (
            <li key={it.url} id={`${list}${i}`} role="option" aria-selected={i === on} onMouseDown={(e) => e.preventDefault()} onClick={() => go(it.url)}>
              {it.marked ? <Star /> : <Globe />}<span className="ell">{it.title || short(it.url)}</span><small className="ell">{short(it.url)}</small>
            </li>
          ))}
        </ul>
      )}
      {keys && <IconButton label={t`键盘`} icon={<Keyboard />} disabled={!tab || locked} onClick={keys} />}
      <IconButton ref={more} label={t`更多`} icon={<Ellipsis />} aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(!open)} />
      <Menu open={open} onClose={() => setOpen(false)} anchor={more} title={t`浏览器`}>
        <Item icon="plus" name={t`放大`} sub={`${Math.round(zoom * 100)}%`} onPick={() => to(1)} />
        <Item icon="down" name={t`缩小`} onPick={() => to(-1)} />
        {zoom !== 1 && <Item icon="back" name={t`恢复原来大小`} onPick={() => { onZoom(1); setOpen(false); }} />}
        <Item icon={<Download />} name={t`导入登录`} onPick={() => { onImport(); setOpen(false); }} />
        {tab && !blank && <Item icon="globe" name={t`在自己的浏览器里打开`} onPick={() => { window.open(tab.url, "_blank", "noopener"); setOpen(false); }} />}
      </Menu>
    </form>
  );
}

/** 网页弹出来问的。 */
function Asked({ it, onAnswer }: { it: { type: string; message: string; preset?: string }; onAnswer: (yes: boolean, text: string) => void }) {
  const [text, setText] = useState(it.preset ?? "");
  return (
    <form className="bw-asked" role="alertdialog" aria-label={t`网页在问`} onSubmit={(e) => { e.preventDefault(); onAnswer(true, text); }}>
      <p>{it.type === "beforeunload" ? t`离开这个网页？没保存的会丢` : it.message}</p>
      {it.type === "prompt" && <input type="text" autoFocus aria-label={t`回答`} value={text} onChange={(e) => setText(e.target.value)} />}
      <div>{it.type !== "alert" && <Button variant="ghost" onClick={() => onAnswer(false, "")}>{t`取消`}</Button>}<Button type="submit" variant="primary" autoFocus={it.type !== "prompt"}>{t`确定`}</Button></div>
    </form>
  );
}
