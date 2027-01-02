import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "@/api/client";
import { connect, type Line, type Link } from "@/api/connect";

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
export interface Picture { bitmap: ImageBitmap; w: number; h: number }

/** 连着一条对话的浏览器，或者设备自己的，at 见 api.openBrowser。画面交给 draw，画完设备才发下一张。断了自己接回。 */
export function useBrowser(at: string, draw: (it: Picture) => void) {
  const [seen, setSeen] = useState<Seen>();
  const [link, setLink] = useState<Link>({ at: "opening" });
  const line = useRef<Line>(undefined), copied = useRef<(text: string) => void>(undefined), found = useRef<(it: Place[]) => void>(undefined);
  const drawing = useRef(draw);
  drawing.current = draw;
  const size = useRef<object>(undefined);

  const say = useCallback((what: { do: string; [key: string]: unknown }) => {
    if (what.do === "size") size.current = what;
    line.current?.send(JSON.stringify(what));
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
    let gone = false;
    const it = line.current = connect({
      way: "browser",
      ticket: async () => (await api.openBrowser(at)).ticket,
      open: (send) => size.current && send(JSON.stringify(size.current)),
      link: setLink,
      hear: async (data, live) => {
        if (typeof data === "string") {
          const said = JSON.parse(data) as Seen & { copied?: string; found?: Place[]; for?: string; marks?: Place[] };
          if (said.copied !== undefined) return copied.current?.(said.copied);
          if (said.found || said.marks) return found.current?.((said.found ?? said.marks!).slice(0, 7));
          live();
          return setSeen(said);
        }
        const head = new DataView(data);
        try {
          const bitmap = await createImageBitmap(new Blob([new Uint8Array(data, 4)], { type: "image/jpeg" }));
          if (!gone) drawing.current({ bitmap, w: head.getUint16(0), h: head.getUint16(2) });
          bitmap.close();
        } finally {
          it.send('{"do":"drawn"}');
        }
      },
    });
    return () => {
      gone = true;
      it.close();
      line.current = undefined;
    };
  }, [at]);

  return { seen, link, say, copy, find, again: useCallback(() => line.current?.again(), []) };
}
