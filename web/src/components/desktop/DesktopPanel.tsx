import { t } from "@lingui/core/macro";
import { Keyboard, Maximize2, Minimize2, Monitor } from "lucide-react";
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import type { Link } from "@/api/connect";
import { useKeyboard } from "@/components/chat/useKeyboard";
import { Button, IconButton, Spinner } from "@/components/kit/button";
import { SwitchField } from "@/components/kit/form";
import { Menu } from "@/components/kit/parts";
import { usePhone } from "@/components/look/Look";
import { toast } from "@/components/shell/Toast";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { DesktopSetup } from "./DesktopSetup";
import { Eye, pointing } from "./hands";
import { chords, EXTRA, STICKY, typing } from "./keys";
import { reach, type Cursor, type Numbers, type Seen } from "./link";
import { mayDecode } from "./pictures";
import "./desktop.css";

const RELAY = "alex-desktop-relay", FULL = "alex-desktop-full-size";
type Lane = ReturnType<typeof reach>;
const ms = (it: number) => (it < 10 ? it.toFixed(1) : String(Math.round(it)));
const speed = (bits: number) => (bits >= 1e6 ? `${(bits / 1e6).toFixed(1)} Mbps` : `${Math.round(bits / 1e3)} kbps`);

/** 那边的鼠标样子画在这边，跟手，不等画面回来。 */
function cursorOf({ png, w, x, y }: Cursor, done: (css: string) => void) {
  const url = `url(data:image/png;base64,${png})`, img = new Image();
  img.onload = () => done(img.naturalWidth > w ? `image-set(${url} ${img.naturalWidth / w}x) ${Math.round(x)} ${Math.round(y)}, default` : `${url} ${Math.round(x)} ${Math.round(y)}, default`);
  img.src = `data:image/png;base64,${png}`;
}

export function DesktopPanel({ device, name, lead }: { device: string; name: string; lead?: ReactNode }) {
  const phone = usePhone(), root = useRef<HTMLElement>(null), stage = useRef<HTMLDivElement>(null), screen = useRef<HTMLDivElement>(null), box = useRef<HTMLTextAreaElement>(null);
  const lane = useRef<Lane>(undefined), eye = useRef<Eye>(undefined), theirs = useRef("");
  const [link, setLink] = useState<Link>({ at: "opening" }), [seen, setSeen] = useState<Seen>(), [numbers, setNumbers] = useState<Numbers>(), [shown, setShown] = useState(false);
  const [only, setOnly] = useState(() => localStorage.getItem(RELAY) === "1"), [whole, setWhole] = useState(() => localStorage.getItem(FULL) !== "1");
  const [full, setFull] = useState(false), [bar, setBar] = useState(false), [writing, setWriting] = useState(false), [sticky, setSticky] = useState<string[]>([]), [setup, setSetup] = useState(false), [kept, setKept] = useState("");
  useKeyboard(root, phone, writing);
  const may = useRef(false), held = useRef(sticky);
  may.current = link.at === "live" && shown && !!seen?.types;
  held.current = sticky;
  const at = seen?.screens.find((it) => it.id === seen.at);

  useLayoutEffect(() => {
    const it = eye.current = new Eye(stage.current!, screen.current!), on = reach(device, screen.current!.querySelector<HTMLElement>(".rd-pictures")!, {
      link: (now) => { setLink(now); if (now.at !== "live") setNumbers(undefined); },
      seen: (now) => setSeen((was) => JSON.stringify(was) === JSON.stringify(now) ? was : now),
      numbers: setNumbers,
      shown: setShown,
      cursor: (now) => cursorOf(now, (css) => { if (stage.current) stage.current.style.cursor = css; }),
      clip: (text) => {
        theirs.current = text;
        navigator.clipboard?.writeText(text).then(() => setKept(""), () => setKept(text));
      },
    });
    lane.current = on;
    on.only(localStorage.getItem(RELAY) === "1");
    const ready = () => may.current;
    const hands = pointing(it, { say: on.say, may: ready, grew: () => window.dispatchEvent(new Event("alex-desktop-fit")), touched: (x, y) => {
      const el = box.current!, { left, top } = stage.current!.getBoundingClientRect();
      Object.assign(el.style, { left: `${x - left}px`, top: `${y - top}px` });
      // 手机上点一下不该弹出键盘，要打字时点「键盘」。
      if (!matchMedia("(pointer: coarse)").matches) el.focus({ preventScroll: true });
    } });
    const keys = typing(box.current!, { say: on.say, may: ready, theirs: () => theirs.current, sticky: () => {
      const now = held.current;
      if (now.length) setSticky([]);
      return now;
    } });
    return () => {
      hands();
      keys();
      on.close();
    };
  }, [device]);

  // 画面摆多大，就让设备送多大的来。
  const pw = at?.pw ?? 0, ph = at?.ph ?? 0, w = at?.w ?? 0;
  useLayoutEffect(() => {
    const it = eye.current!;
    it.of = { pw, ph, w };
    it.mode = whole ? "fit" : "full";
    if (!whole) it.zoom = 1;
    let timer = 0;
    const fit = () => {
      it.draw();
      window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        const { w: rw, h: rh, cw, ch } = it.size(), by = window.devicePixelRatio;
        // 还不知道那块屏多大的时候，先照这个框要。
        lane.current!.view(it.mode === "full" ? { w: 0, h: 0 } : pw ? { w: Math.round(cw * by), h: Math.round(ch * by) } : { w: Math.round(rw * by), h: Math.round(rh * by) });
      }, pw ? 150 : 0);
    };
    const sized = new ResizeObserver(fit);
    sized.observe(stage.current!);
    window.addEventListener("alex-desktop-fit", fit);
    return () => {
      sized.disconnect();
      window.removeEventListener("alex-desktop-fit", fit);
      window.clearTimeout(timer);
    };
  }, [pw, ph, w, whole]);

  useEffect(() => { if (shown && link.at === "live" && !phone) box.current?.focus({ preventScroll: true }); }, [shown, link.at, phone]);

  const turnFull = async (to: boolean) => {
    setFull(to);
    setBar(false);
    box.current?.focus({ preventScroll: true });
    // 全屏以后 ⌘W、⌘Tab、esc 这些也送得过去，只有 Chrome 和 Edge 给。iPhone 不给全屏，就占满这一页。
    const keys = (navigator as { keyboard?: { lock?: () => Promise<void>; unlock?: () => void } }).keyboard;
    if (to) {
      await document.documentElement.requestFullscreen?.({ navigationUI: "hide" }).catch(() => undefined);
      await keys?.lock?.().catch(() => undefined);
    } else {
      keys?.unlock?.();
      if (document.fullscreenElement) await document.exitFullscreen().catch(() => undefined);
    }
  };
  useEffect(() => {
    const left = () => { if (!document.fullscreenElement) { setFull(false); setBar(false); } };
    document.addEventListener("fullscreenchange", left);
    return () => {
      document.removeEventListener("fullscreenchange", left);
      if (document.fullscreenElement) void document.exitFullscreen();
    };
  }, []);

  const say: Lane["say"] = (what) => lane.current?.say(what), type = () => box.current?.focus({ preventScroll: true });
  // 选完菜单，键盘还是那边的。菜单自己会先把焦点还给按钮；这时又点开了别的，就不抢。
  const back = (act: () => void) => () => { act(); if (!phone) window.setTimeout(() => root.current?.querySelector(".rd-top [data-state=open]") || type(), 80); };
  const took = numbers && numbers.net + numbers.there + numbers.here, live = link.at === "live", called = numbers?.route === "direct" ? t`直连` : t`中转`;
  const screens = seen?.screens ?? [], nameOf = (it: (typeof screens)[number], i: number) => it.builtin ? t`内建显示屏` : screens.length > 1 ? t`显示器 ${i + 1}` : t`显示器`;
  const blind = live && !shown && !mayDecode();

  const tools = (
    <>
      {lead && !full && lead}
      <strong className="rd-name ell">{name}</strong>
      {screens.length > 1 && <Menu label={t`选显示器`} trigger={<Button variant="ghost" icon={<Monitor />} aria-label={t`选显示器`}><span className="max-md:hidden">{at && nameOf(at, screens.indexOf(at))}</span></Button>}
        items={screens.map((it, i) => ({ label: nameOf(it, i), note: `${it.pw} × ${it.ph}`, checked: it.id === seen?.at, onSelect: back(() => lane.current?.view({ display: it.id })) }))} />}
      <span className="flex-1" />
      {live && numbers && took !== undefined && (
        <Popover>
          <PopoverTrigger asChild>
            <button type="button" className="rd-chip" data-route={numbers.route} data-slow={took > 120 || undefined} aria-label={t`${called}，操作到画面约 ${ms(took)} 毫秒`}><i aria-hidden="true" />{called}<span className="tabular-nums">{ms(took)} ms</span></button>
          </PopoverTrigger>
          <PopoverContent align="end" className="kit flex w-72 flex-col gap-3 p-4 text-sm">
            <dl className="rd-facts">
              <dt>{t`线路`}</dt><dd>{numbers.route === "direct" ? t`和设备直连` : t`经过 Alex 服务器，它看不到画面`}</dd>
              <dt>{t`网络往返`}</dt><dd>{ms(numbers.net)} ms</dd>
              <dt>{t`设备截屏和压缩`}</dt><dd>{ms(numbers.there)} ms</dd>
              <dt>{t`这边收下和解开`}</dt><dd>{ms(numbers.here)} ms</dd>
              <dt>{t`画面`}</dt><dd>{t`每秒 ${Math.round(numbers.pictures)} 张`} · {speed(numbers.bits)}</dd>
            </dl>
            <p className="text-xs text-muted-foreground">{t`合计是从操作到看见画面的估计，不含那边的应用自己反应的时间。画面不动就不发。`}</p>
            <SwitchField name={t`只走中转`} note={t`直连时断时续的话打开它`} checked={only} onChange={(to) => {
              setOnly(to);
              localStorage.setItem(RELAY, to ? "1" : "0");
              lane.current?.only(to);
            }} />
          </PopoverContent>
        </Popover>
      )}
      {phone && live && <IconButton className="max-md:size-9" label={writing ? t`收起键盘` : t`键盘`} pressed={writing} icon={<Keyboard />} onMouseDown={(e) => e.preventDefault()} onClick={() => writing ? box.current?.blur() : type()} />}
      <Menu label={t`桌面，更多操作`} items={[
        { label: t`适应窗口`, checked: whole, onSelect: back(() => { setWhole(true); localStorage.removeItem(FULL); }) },
        { label: t`原始大小`, checked: !whole, note: whole ? undefined : t`鼠标移到边上，就看到那一边`, onSelect: back(() => { setWhole(false); localStorage.setItem(FULL, "1"); }) },
        ...chords().map((it, i) => ({ label: `${it.name}　${it.keys}`, divider: i === 0, disabled: !may.current, onSelect: back(() => say({ do: "chord", codes: it.codes })) })),
        kept ? { label: t`拿来那边复制的文字`, divider: true, onSelect: () => void navigator.clipboard.writeText(kept).then(() => { setKept(""); toast(t`复制好了`); }, () => toast(t`这个浏览器不让写剪贴板`, { bad: true })) } : undefined,
      ]} />
      <IconButton className="max-md:size-9" label={full ? t`退出全屏` : t`全屏`} icon={full ? <Minimize2 /> : <Maximize2 />} onClick={() => void turnFull(!full)} />
    </>
  );
  const note = link.at === "opening" || (live && !shown && !blind) ? t`正在打开 ${name} 的桌面` : link.at === "away" ? t`连接断了，正在接回` : "";
  return (
    <section ref={root} className="rd" aria-label={t`远程桌面`} data-desktop={live && shown ? "live" : link.at} data-route={numbers?.route} data-full={full || undefined}>
      {!full && <div className="rd-top">{tools}</div>}
      <div ref={stage} className="rd-stage" data-blank={!shown || undefined}>
        <div ref={screen} className="rd-screen"><div className="rd-pictures" /></div>
        <textarea ref={box} aria-label={t`在桌面上输入`} defaultValue=" " autoCapitalize="off" autoCorrect="off" autoComplete="off" spellCheck={false} onFocus={() => setWriting(true)} onBlur={() => { setWriting(false); setSticky([]); }} />
        {full && (
          <div className="rd-pull" data-over="" data-open={bar || undefined} onMouseEnter={() => setBar(true)} onMouseLeave={() => setBar(false)}>
            <div className="rd-top">{tools}</div>
            <button type="button" aria-label={bar ? t`收起工具栏` : t`工具栏`} aria-expanded={bar} onClick={() => setBar(!bar)}><i /></button>
          </div>
        )}
        {(note || link.at === "failed" || link.at === "taken" || blind) && (
          <div className="rd-note" data-over="" role={link.at === "failed" ? "alert" : "status"}>
            {note && <><Spinner /><span>{note}</span></>}
            {blind && <span>{t`这个浏览器解不开中转来的画面，正在找直连的路。换成新一点的 Chrome、Edge 或 Safari 就能用`}</span>}
            {link.at === "taken" && <><span>{t`别的页面在看这台设备`}</span><Button variant="primary" onClick={() => lane.current?.again()}>{t`拿回来`}</Button></>}
            {link.at === "failed" && <><span>{link.why}</span><Button onClick={() => lane.current?.again()}>{t`重试`}</Button><Button onClick={() => setSetup(true)}>{t`查看设置`}</Button></>}
          </div>
        )}
        {live && shown && seen && (seen.locked || !seen.types) && (
          <div className="rd-note" data-over="" data-low="" role="status">
            {!seen.types ? <><span>{t`现在只能看，那边还没允许 Alex 用鼠标和键盘`}</span><Button onClick={() => setSetup(true)}>{t`去允许`}</Button></> : <span>{t`屏幕锁着，点一下画面，输入那台设备的密码`}</span>}
          </div>
        )}
      </div>
      {phone && writing && live && (
        <div className="rd-keys" onMouseDown={(e) => e.preventDefault()}>
          {STICKY.map(([code, face]) => <button key={code} type="button" aria-pressed={sticky.includes(code)} onClick={() => setSticky((was) => was.includes(code) ? was.filter((it) => it !== code) : [...was, code])}>{face}</button>)}
          {EXTRA.map(([code, face]) => <button key={code} type="button" onClick={() => { say({ do: "chord", codes: [...sticky, code] }); setSticky([]); }}>{face}</button>)}
        </div>
      )}
      <DesktopSetup device={device} name={name} open={setup} onOpenChange={setSetup} onReady={() => link.at === "failed" && lane.current?.again()} />
    </section>
  );
}
