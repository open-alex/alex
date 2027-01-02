import { t } from "@lingui/core/macro";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { Terminal, type ITheme } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { ClipboardPaste } from "lucide-react";
import { useEffect, useRef, useState, type RefObject } from "react";
import { api } from "@/api/client";
import { connect, type Link } from "@/api/connect";
import { HubError } from "@/api/webAccess";
import { useKeyboard } from "@/components/chat/useKeyboard";
import { Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { AreaField } from "@/components/kit/form";
import { Spin } from "@/components/look/Fold";
import { usePhone } from "@/components/look/Look";
import { useDark, useSize } from "@/lib/appearance";
import "./terminal.css";

/** 画完这么多就说一声，设备才接着发。 */
const DRAWN = 32 << 10;
/** 一次粘贴可以很长，分开送。 */
const PART = 64 << 10;
const typed = new TextEncoder();
const MAC = /Mac|iP(hone|ad|od)/.test(navigator.platform);

const dark: ITheme = {
  selectionBackground: "#3d4966",
  black: "#2a2c33", red: "#f07178", green: "#8ccf7e", yellow: "#e5c76b", blue: "#7aa7f0", magenta: "#c792ea", cyan: "#6cc4d4", white: "#c9ccd4",
  brightBlack: "#7d8290", brightRed: "#ff8b92", brightGreen: "#a5e396", brightYellow: "#f5dc8a", brightBlue: "#9cc0ff", brightMagenta: "#ddb0f7", brightCyan: "#8cdbe8", brightWhite: "#ffffff",
};
const light: ITheme = {
  selectionBackground: "#c9d8f2",
  black: "#2b2d33", red: "#b3261e", green: "#2f7a33", yellow: "#8a6100", blue: "#2559b8", magenta: "#8a3fa8", cyan: "#16717f", white: "#6a6e78",
  brightBlack: "#5d616b", brightRed: "#c93a31", brightGreen: "#3a8a3f", brightYellow: "#9a6d00", brightBlue: "#3569cc", brightMagenta: "#9c50ba", brightCyan: "#1f8292", brightWhite: "#3c3f47",
};
/** 底色和字跟着页面的主题走。里面的程序自己定的颜色在浅色底上看不清的，由终端调深。 */
function themed(box: HTMLElement, night: boolean) {
  const { backgroundColor: background, color: foreground } = getComputedStyle(box.parentElement!);
  return { theme: { ...(night ? dark : light), background, foreground, cursor: foreground, cursorAccent: background }, minimumContrastRatio: night ? 1 : 4.5 };
}

type Now = Link | { at: "stopping" } | { at: "ended"; code: number; cut: boolean; why?: string };
/** 手机键盘上没有的几个键。方向键在全屏程序里换一种说法。 */
const KEYS: [name: string, label: string, key: string][] = [["Esc", "Esc", "\x1b"], ["Tab", "Tab", "\t"]];
const MORE: typeof KEYS = [["↑", t`上`, "A"], ["↓", t`下`, "B"], ["←", t`左`, "D"], ["→", t`右`, "C"]];

/** 画面里的字：选中的，没有选就是全部。 */
export type Reads = RefObject<(() => string) | undefined>;

/**
 * 设备上的一个终端。断了只接回原来那个，不会悄悄再开。换到别的标签、关掉网页，里面的程序都接着跑。
 * 接管一条对话的那种给 takeover，第一次打开时先停下那条对话正在跑的一轮。
 */
export function Screen({ id, node, takeover, shown = true, off, leave, reads, onEnded }: {
  id?: string;
  node?: string;
  takeover?: string;
  /** 现在看着的就是它 */
  shown?: boolean;
  /** 那台设备没有连着 */
  off?: boolean;
  /** 结束以后、打不开的时候，离开这里去哪 */
  leave: { name: string; go: () => void };
  reads?: Reads;
  /** 里面的程序退出了。clean 是没什么可看的：正常退出，或者命令行用了一阵以后退的，那时它报的是最后一条命令的结果。 */
  onEnded: (clean: boolean) => void;
}) {
  const box = useRef<HTMLDivElement>(null), term = useRef<Terminal>(undefined);
  const phone = usePhone(), night = useDark(), size = useSize("code");
  const [now, setNow] = useState<Now>({ at: "opening" });
  const [ctrl, setCtrl] = useState(false), [focused, setFocused] = useState(false), [pasting, setPasting] = useState(false);
  useKeyboard(box, phone && shown, focused);
  const held = useRef(false);
  held.current = ctrl;
  const acts = useRef({ type: (_: string) => {}, again: () => {} });
  const calls = useRef({ onEnded, shown });
  calls.current = { onEnded, shown };
  const known = useRef(id), font = (phone ? 12 : 13) * size / 100;

  useEffect(() => {
    const it = new Terminal({ ...themed(box.current!, night), fontFamily: getComputedStyle(document.documentElement).getPropertyValue("--aui-font-mono") || "monospace", fontSize: font, lineHeight: 1.15, cursorBlink: true, scrollback: 10000, macOptionIsMeta: true });
    term.current = it;
    const fit = new FitAddon();
    it.loadAddon(fit);
    it.loadAddon(new WebLinksAddon());
    it.open(box.current!);
    if (box.current!.offsetWidth) fit.fit();
    let gone = false, over = false;
    const born = performance.now();
    /** 重放以前的画面时，里面的询问会让终端自己答话，那些不能发过去。 */
    let replaying = 0, drawn = 0;
    const end = (code: number, cut: boolean, why?: string) => {
      over = true;
      setNow({ at: "ended", code, cut, why });
      calls.current.onEnded(!cut && (code === 0 || (!takeover && performance.now() - born > 3000)));
    };
    const fits = () => ({ cols: it.cols, rows: it.rows });
    const line = connect({
      way: "terminal",
      ticket: async () => {
        const first = !known.current;
        try {
          const got = known.current ? await api.enterTerminal(known.current, node) : await api.takeOver(takeover!, fits());
          if (gone) return null;
          if ("stopping" in got && got.stopping) return setNow({ at: "stopping" }), undefined;
          known.current = got.id;
          return got.ticket;
        } catch (e) {
          if (gone) return null;
          if (e instanceof HubError && e.status === 410) return end(0, true, e.message), null;
          // 开没开成不知道，不能自己再开一个。
          if (first) return setNow({ at: "failed", why: (e as Error).message }), null;
          throw e;
        }
      },
      open: (send) => send(JSON.stringify(fits())),
      link: (now) => !over && setNow(now),
      hear: (data, live) => {
        // 以前的画面补完了才收打的字。
        const ready = () => {
          if (gone || over) return;
          live();
          if (!matchMedia("(pointer: coarse)").matches && calls.current.shown) it.focus();
        };
        if (typeof data === "string") {
          const said = JSON.parse(data) as { replay?: number | null; ended?: { code: number; cut?: boolean } | null };
          if (typeof said.replay === "number") {
            it.reset();
            replaying = said.replay;
            drawn = 0;
            if (replaying <= 0) ready();
          }
          if (said.ended) {
            it.options.cursorBlink = false;
            end(said.ended.code, said.ended.cut ?? false);
            line.close();
          }
          return;
        }
        const part = new Uint8Array(data);
        it.write(part, () => {
          if (replaying > 0 && (replaying -= part.length) <= 0) ready();
          drawn += part.length;
          if (drawn < DRAWN && replaying > 0) return;
          line.send(JSON.stringify({ ack: drawn }));
          drawn = 0;
        });
      },
    });
    const type = (text: string) => {
      if (replaying > 0) return;
      const all = typed.encode(text);
      for (let at = 0; at < all.length; at += PART) line.send(all.slice(at, at + PART));
    };
    acts.current = { type, again: line.again };
    if (reads) reads.current = () => {
      if (it.hasSelection()) return it.getSelection();
      const { active } = it.buffer, lines: string[] = [];
      for (let at = 0; at < active.length; at++) {
        const row = active.getLine(at)!, text = row.translateToString(true);
        if (row.isWrapped && lines.length) lines[lines.length - 1] += text;
        else lines.push(text);
      }
      return lines.join("\n").trimEnd();
    };
    it.onData((text) => {
      if (held.current && text.length === 1) {
        setCtrl(false);
        text = String.fromCharCode(text.toUpperCase().charCodeAt(0) & 31);
      }
      type(text);
    });
    it.onBinary((bytes) => {
      if (replaying <= 0) line.send(Uint8Array.from(bytes, (c) => c.charCodeAt(0)));
    });
    it.onResize((to) => line.send(JSON.stringify(to)));
    // 没有 ⌘ 的键盘上，选中了字再按 Ctrl+C 是复制，没选中才是中断。
    it.attachCustomKeyEventHandler((e) => {
      if (MAC || e.type !== "keydown" || !e.ctrlKey || e.altKey || e.key.toLowerCase() !== "c" || !it.hasSelection()) return true;
      void navigator.clipboard.writeText(it.getSelection());
      it.clearSelection();
      e.preventDefault();
      return false;
    });
    const seen = new ResizeObserver(() => box.current?.offsetWidth && fit.fit());
    seen.observe(box.current!);
    // 在终端里打的键归终端，页面自己的快捷键只留带 ⌘ 的。
    const host = box.current!, own = (e: KeyboardEvent) => e.metaKey || e.stopPropagation();
    host.addEventListener("keydown", own);
    return () => {
      gone = true;
      host.removeEventListener("keydown", own);
      seen.disconnect();
      line.close();
      it.dispose();
    };
    // 是哪一个终端在打开时就定了，别的换了不重开。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  useEffect(() => {
    const it = term.current!;
    Object.assign(it.options, themed(box.current!, night));
    it.options.fontSize = font;
  }, [night, font]);
  useEffect(() => {
    if (shown && !phone) term.current?.focus();
  }, [shown, phone]);

  const words = now.at === "opening" ? t`正在打开终端` : now.at === "stopping" ? t`正在停下这一轮，停好就打开` : now.at !== "away" ? "" : off ? t`设备断开了，连上以后自动接回。关机的话，里面的程序也就停了` : t`连接断了，正在接回。终端里的程序还在跑`;
  const gone = now.at === "ended" && now.why || t`这个终端已经结束了`;
  // 点这一条上的键，键盘先别收。
  const stay = (e: { preventDefault: () => void }) => e.preventDefault();
  const paste = (text: string) => {
    term.current?.paste(text);
    term.current?.focus();
  };
  const key = ([name, label, what]: (typeof KEYS)[number], arrow?: boolean) => (
    <button key={name} type="button" aria-label={label} onPointerDown={stay} onClick={() => acts.current.type(arrow ? (term.current?.modes.applicationCursorKeysMode ? "\x1bO" : "\x1b[") + what : what)}>{name}</button>
  );
  return (
    <section className="hm-term" hidden={!shown} aria-label={t`终端画面`} data-web-terminal={now.at}>
      <div ref={box} className="hm-term-screen" onFocus={() => setFocused(true)} onBlur={() => setFocused(false)} />
      {now.at !== "live" && (
        <div className="hm-term-note" role={now.at === "failed" ? "alert" : "status"}>
          {words && <><Spin /><span>{words}</span></>}
          {now.at === "taken" && <><span>{t`这个终端已在别处打开`}</span><Button variant="primary" onClick={() => acts.current.again()}>{t`拿回来`}</Button></>}
          {now.at === "failed" && <><span>{now.why}</span><Button onClick={() => acts.current.again()}>{t`重试`}</Button><Button variant="ghost" onClick={leave.go}>{leave.name}</Button></>}
          {now.at === "ended" && <><span>{!now.cut ? t`程序退出了，返回 ${now.code}` : takeover ? t`${gone}，不知道里面做到了哪一步` : gone}</span><Button onClick={leave.go}>{leave.name}</Button></>}
        </div>
      )}
      {phone && now.at === "live" && (
        <div className="hm-term-keys" role="toolbar" aria-label={t`终端按键`}>
          {KEYS.map((it) => key(it))}
          <button type="button" aria-pressed={ctrl} onPointerDown={stay} onClick={() => setCtrl(!ctrl)}>Ctrl</button>
          {MORE.map((it) => key(it, true))}
          <button type="button" aria-label={t`粘贴`} onPointerDown={stay} onClick={() => void (navigator.clipboard?.readText?.() ?? Promise.reject()).then(paste, () => setPasting(true))}><ClipboardPaste aria-hidden="true" /></button>
          {key(["⏎", t`回车`, "\r"])}
        </div>
      )}
      {pasting && <PasteBox onPaste={paste} close={() => setPasting(false)} />}
    </section>
  );
}

/** 浏览器不让读剪贴板的时候，先贴在这里。 */
function PasteBox({ onPaste, close }: { onPaste: (text: string) => void; close: () => void }) {
  const [text, setText] = useState("");
  return (
    <Dialog open onOpenChange={(open) => !open && close()} title={t`粘贴到终端`} note={t`这个浏览器不让网页读剪贴板，请长按下面的框粘贴。`}
      foot={<Button variant="primary" disabled={!text} onClick={() => { close(); onPaste(text); }}>{t`送进终端`}</Button>}>
      <AreaField name={t`要粘贴的`} value={text} onChange={setText} rows={5} />
    </Dialog>
  );
}
