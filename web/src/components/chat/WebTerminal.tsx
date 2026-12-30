import { t } from "@lingui/core/macro";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useEffect, useRef, useState } from "react";
import { api } from "@/api/client";
import { HubError } from "@/api/webAccess";
import { useKeyboard } from "@/components/chat/useKeyboard";
import { Spin } from "@/components/look/Fold";
import { usePhone } from "@/components/look/Look";

/** 画完这么多就说一声，设备才接着发。 */
const DRAWN = 32 << 10;
const typed = new TextEncoder();
const colors = {
  background: "#17181c", foreground: "#d8dae0", cursor: "#d8dae0", cursorAccent: "#17181c", selectionBackground: "#3d4966",
  black: "#2a2c33", red: "#f07178", green: "#8ccf7e", yellow: "#e5c76b", blue: "#7aa7f0", magenta: "#c792ea", cyan: "#6cc4d4", white: "#c9ccd4",
  brightBlack: "#7d8290", brightRed: "#ff8b92", brightGreen: "#a5e396", brightYellow: "#f5dc8a", brightBlue: "#9cc0ff", brightMagenta: "#ddb0f7", brightCyan: "#8cdbe8", brightWhite: "#ffffff",
};

type Now = { at: "opening" | "stopping" | "live" | "away" | "taken" } | { at: "failed"; why: string } | { at: "ended"; code: number; cut: boolean };

/** 手机键盘上没有的几个键。 */
const KEYS: [string, string][] = [["Esc", "\x1b"], ["Tab", "\t"], ["↑", "\x1b[A"], ["↓", "\x1b[B"], ["←", "\x1b[D"], ["→", "\x1b[C"], ["⏎", "\r"]];

/**
 * 设备上的一个终端。id 是已经开着的那个，没有就新开一个；断了只接回原来那个，不会悄悄再开。
 * 换到别的标签、关掉网页，终端里的程序都接着跑。
 */
export function WebTerminal({ thread, shell, id, onOpened, onEnded, onLeave }: {
  thread: string;
  shell: boolean;
  id?: string;
  onOpened: () => void;
  /** 里面的程序退出了。clean 是正常退出，没什么可看的。 */
  onEnded: (clean: boolean) => void;
  onLeave: () => void;
}) {
  const box = useRef<HTMLDivElement>(null);
  const phone = usePhone();
  const [now, setNow] = useState<Now>({ at: "opening" });
  const [ctrl, setCtrl] = useState(false);
  const [focused, setFocused] = useState(false);
  useKeyboard(box, phone, focused);
  const held = useRef(false);
  held.current = ctrl;
  const send = useRef<(text: string) => void>(() => {});
  const again = useRef<() => void>(() => {});
  const calls = useRef({ onOpened, onEnded });
  calls.current = { onOpened, onEnded };
  const known = useRef(id);

  useEffect(() => {
    const term = new Terminal({ theme: colors, fontFamily: getComputedStyle(document.documentElement).getPropertyValue("--aui-font-mono") || "monospace", fontSize: phone ? 12 : 13, lineHeight: 1.15, cursorBlink: true, scrollback: 10000, macOptionIsMeta: true });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.loadAddon(new WebLinksAddon());
    term.open(box.current!);
    fit.fit();
    let socket: WebSocket | undefined, timer = 0, tries = 0, gone = false, over = false;
    /** 重放以前的画面时，里面的询问会让终端自己答话，那些不能发过去。 */
    let replaying = 0, drawn = 0;
    const tell = (what: object) => socket?.readyState === WebSocket.OPEN && socket.send(JSON.stringify(what));
    const type = (text: string) => {
      if (replaying > 0 || socket?.readyState !== WebSocket.OPEN) return;
      socket.send(typed.encode(text));
    };
    const later = (ms: number) => {
      window.clearTimeout(timer);
      if (!gone) timer = window.setTimeout(connect, ms);
    };
    const away = () => {
      setNow({ at: "away" });
      later(Math.min(1000 * 2 ** tries++, 10_000));
    };
    // 以前的画面补完了才收打的字。
    const ready = () => {
      if (gone || over) return;
      setNow({ at: "live" });
      if (!phone) term.focus();
    };
    async function connect() {
      const opens = !known.current;
      let got: Awaited<ReturnType<typeof api.openTerminal>>;
      try {
        got = await api.openTerminal(thread, { id: known.current, shell, cols: term.cols, rows: term.rows });
      } catch (e) {
        if (gone) return;
        const status = e instanceof HubError ? e.status : 0;
        if (status === 410) {
          over = true;
          setNow({ at: "ended", code: 0, cut: true });
          return calls.current.onEnded(false);
        }
        if (!opens && (status === 0 || status >= 500)) return away();
        return setNow({ at: "failed", why: (e as Error).message });
      }
      if (gone) return;
      if (got.stopping) {
        setNow({ at: "stopping" });
        return later(700);
      }
      known.current = got.id;
      if (opens) calls.current.onOpened();
      const ws = new WebSocket(`${location.origin.replace(/^http/, "ws")}/api/v1/terminals/${encodeURIComponent(got.id!)}/stream`, ["alex.terminal", "alex.ticket." + got.ticket]);
      socket = ws;
      ws.binaryType = "arraybuffer";
      ws.onopen = () => tell({ cols: term.cols, rows: term.rows });
      ws.onmessage = ({ data }) => {
        if (typeof data === "string") {
          const said = JSON.parse(data) as { replay?: number | null; ended?: { code: number; cut?: boolean } | null };
          if (typeof said.replay === "number") {
            term.reset();
            replaying = said.replay;
            drawn = tries = 0;
            if (replaying <= 0) ready();
          }
          if (said.ended) {
            over = true;
            const { code, cut = false } = said.ended;
            term.options.cursorBlink = false;
            setNow({ at: "ended", code, cut });
            calls.current.onEnded(code === 0 && !cut);
          }
          return;
        }
        const part = new Uint8Array(data as ArrayBuffer);
        term.write(part, () => {
          if (replaying > 0 && (replaying -= part.length) <= 0) ready();
          drawn += part.length;
          if (drawn < DRAWN && replaying > 0) return;
          tell({ ack: drawn });
          drawn = 0;
        });
      };
      ws.onclose = ({ code, reason }) => {
        if (gone || over || socket !== ws) return;
        if (code === 4000 && reason === "taken") setNow({ at: "taken" });
        else away();
      };
    }
    send.current = type;
    again.current = () => {
      tries = 0;
      setNow({ at: "opening" });
      later(0);
    };
    term.onData((text) => {
      if (held.current && text.length === 1) {
        setCtrl(false);
        text = String.fromCharCode(text.toUpperCase().charCodeAt(0) & 31);
      }
      type(text);
    });
    term.onBinary((bytes) => {
      if (replaying <= 0 && socket?.readyState === WebSocket.OPEN) socket.send(Uint8Array.from(bytes, (c) => c.charCodeAt(0)));
    });
    term.onResize(({ cols, rows }) => tell({ cols, rows }));
    const seen = new ResizeObserver(() => box.current?.offsetWidth && fit.fit());
    seen.observe(box.current!);
    // 在终端里打的键归终端，页面自己的快捷键只留带 ⌘ 的。
    const host = box.current!, own = (e: KeyboardEvent) => e.metaKey || e.stopPropagation();
    host.addEventListener("keydown", own);
    void connect();
    return () => {
      gone = true;
      window.clearTimeout(timer);
      host.removeEventListener("keydown", own);
      seen.disconnect();
      socket?.close();
      term.dispose();
    };
    // 终端只跟着哪条对话、哪一种走，别的换了不重开。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [thread, shell]);

  const words = now.at === "opening" ? t`正在打开终端` : now.at === "stopping" ? t`正在停下这一轮，停好就打开` : now.at === "away" ? t`连接断了，正在接回。终端里的程序还在跑` : "";
  return (
    <section className="hm-term" aria-label={shell ? t`命令行` : t`终端`} data-web-terminal={now.at}>
      <div ref={box} className="hm-term-screen" onFocus={() => setFocused(true)} onBlur={() => setFocused(false)} />
      {now.at !== "live" && (
        <div className="hm-term-note" role={now.at === "failed" ? "alert" : "status"}>
          {words && <><Spin /><span>{words}</span></>}
          {now.at === "taken" && <><span>{t`这个终端已在别处打开`}</span><button type="button" className="btn sm primary" onClick={() => again.current()}>{t`拿回来`}</button></>}
          {now.at === "failed" && <><span>{now.why}</span><button type="button" className="btn sm" onClick={() => again.current()}>{t`重试`}</button><button type="button" className="btn sm ghost" onClick={onLeave}>{t`回到对话`}</button></>}
          {now.at === "ended" && <><span>{now.cut ? t`终端已断开，不知道里面做到了哪一步` : t`程序退出了，返回 ${now.code}`}</span><button type="button" className="btn sm" onClick={onLeave}>{t`回到对话`}</button></>}
        </div>
      )}
      {phone && now.at === "live" && (
        <div className="hm-term-keys" role="toolbar" aria-label={t`终端按键`}>
          <button type="button" aria-pressed={ctrl} onPointerDown={(e) => e.preventDefault()} onClick={() => setCtrl(!ctrl)}>Ctrl</button>
          {KEYS.map(([name, key]) => <button key={name} type="button" onPointerDown={(e) => e.preventDefault()} onClick={() => send.current(key)}>{name}</button>)}
        </div>
      )}
    </section>
  );
}
