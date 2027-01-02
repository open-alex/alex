import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "@/api/client";
import { HubError } from "@/api/webAccess";

export interface Tab { id: string; title: string; url: string; loading?: boolean; crashed?: boolean; back?: boolean; ahead?: boolean; fixed?: boolean }
export interface Step { name: string; target?: string }
/** 一条对话的浏览器现在是什么样，由设备说。 */
export interface Seen {
  tabs: Tab[];
  at?: string;
  step?: Step;
  last?: Step;
  /** 要他在这里做的事 */
  asks?: string;
  /** 他接管着 */
  held?: boolean;
  /** 他接管的时候，它来过又走了 */
  owed?: boolean;
  cursor?: { x: number; y: number; down?: boolean };
  dialog?: { type: string; message: string; preset?: string };
}
/** 去过或者收藏过的网页。 */
export interface Place { url: string; title?: string; folder?: string; marked?: boolean }
export type Link = { at: "opening" | "live" | "away" } | { at: "failed"; why: string };
export interface Picture { bitmap: ImageBitmap; w: number; h: number }

/** 连着一条对话的浏览器。画面交给 draw，画完设备才发下一张。断了自己接回。 */
export function useBrowser(thread: string, draw: (it: Picture) => void) {
  const [seen, setSeen] = useState<Seen>();
  const [link, setLink] = useState<Link>({ at: "opening" });
  const socket = useRef<WebSocket>(undefined), again = useRef(() => {}), copied = useRef<(text: string) => void>(undefined), found = useRef<(it: Place[]) => void>(undefined);
  const drawing = useRef(draw);
  drawing.current = draw;
  const size = useRef<object>(undefined);

  const say = useCallback((what: { do: string; [key: string]: unknown }) => {
    if (what.do === "size") size.current = what;
    if (socket.current?.readyState === WebSocket.OPEN) socket.current.send(JSON.stringify(what));
  }, []);
  const copy = useCallback(() => new Promise<string>((done) => {
    copied.current = done;
    say({ do: "copy" });
  }), [say]);
  /** 网址里写到一半，去过和收藏过的有哪些。什么都没写就是收藏的。 */
  const find = useCallback((text: string, done: (it: Place[]) => void) => {
    found.current = done;
    say(text.trim() ? { do: "find", text } : { do: "marks" });
  }, [say]);

  useEffect(() => {
    let gone = false, timer = 0, tries = 0;
    const later = () => {
      setLink({ at: "away" });
      window.clearTimeout(timer);
      if (!gone) timer = window.setTimeout(connect, Math.min(1000 * 2 ** tries++, 10_000));
    };
    async function connect() {
      let ticket: string;
      try {
        ({ ticket } = await api.openBrowser(thread));
      } catch (e) {
        if (gone) return;
        const status = e instanceof HubError ? e.status : 0;
        return status === 0 || status >= 500 ? later() : setLink({ at: "failed", why: (e as Error).message });
      }
      if (gone) return;
      const ws = new WebSocket(`${location.origin.replace(/^http/, "ws")}/api/v1/threads/${encodeURIComponent(thread)}/browser/stream`, ["alex.browser", "alex.ticket." + ticket]);
      socket.current = ws;
      ws.binaryType = "arraybuffer";
      ws.onopen = () => size.current && ws.send(JSON.stringify(size.current));
      ws.onmessage = async ({ data }) => {
        if (typeof data === "string") {
          const said = JSON.parse(data) as Seen & { copied?: string; found?: Place[]; for?: string; marks?: Place[] };
          if (said.copied !== undefined) return copied.current?.(said.copied);
          if (said.found || said.marks) return found.current?.((said.found ?? said.marks!).slice(0, 7));
          tries = 0;
          setLink({ at: "live" });
          return setSeen(said);
        }
        const head = new DataView(data as ArrayBuffer);
        try {
          const bitmap = await createImageBitmap(new Blob([new Uint8Array(data as ArrayBuffer, 4)], { type: "image/jpeg" }));
          if (!gone) drawing.current({ bitmap, w: head.getUint16(0), h: head.getUint16(2) });
          bitmap.close();
        } finally {
          if (ws.readyState === WebSocket.OPEN) ws.send('{"do":"drawn"}');
        }
      };
      ws.onclose = ({ code, reason }) => {
        if (gone || socket.current !== ws) return;
        if (code === 4000 && !["away", "behind", "ended"].includes(reason)) setLink({ at: "failed", why: reason });
        else later();
      };
    }
    again.current = () => {
      tries = 0;
      setLink({ at: "opening" });
      window.clearTimeout(timer);
      void connect();
    };
    void connect();
    return () => {
      gone = true;
      window.clearTimeout(timer);
      socket.current?.close();
      socket.current = undefined;
    };
  }, [thread]);

  return { seen, link, say, copy, find, again: useCallback(() => again.current(), []) };
}
