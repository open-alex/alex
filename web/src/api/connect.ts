import { HubError } from "./webAccess";

/**
 * 网页和一台设备之间的一条连接：终端、浏览器、远程桌面都走它。
 * 先拿一张只能用一次的票，再用票连上；断了自己接回，别处拿走了、设备不给了就停下。
 * 新加一种连接方式，只要给出怎么拿票和怎么读它说的话。
 */
export type Link = { at: "opening" | "live" | "away" | "taken" } | { at: "failed"; why: string };
/** 这些是断了，不是不给。 */
const CUT = ["away", "behind", "ended"];

export interface Line {
  /** 现在送不出去就是 false。 */
  send: (what: string | ArrayBufferView<ArrayBuffer>) => boolean;
  /** 马上再连一次：拿回来、重试、网络恢复。 */
  again: () => void;
  close: () => void;
}

export function connect({ way, ticket, open, hear, link: tell }: {
  way: "terminal" | "browser" | "desktop";
  /** 空的是还没好，过一会儿再来拿。自己已经说明白了为什么不连，就回 null。 */
  ticket: () => Promise<string | undefined | null>;
  /** 连上了，先说的第一句 */
  open?: (say: Line["send"]) => void;
  /** 第一次听到它的话以后才算连好，由它自己说 live */
  hear: (said: string | ArrayBuffer, live: () => void) => void;
  link: (now: Link) => void;
}): Line {
  let socket: WebSocket | undefined, timer = 0, tries = 0, gone = false, at: Link["at"] = "opening";
  const link = (now: Link) => {
    at = now.at;
    tell(now);
  };
  const send: Line["send"] = (what) => {
    if (socket?.readyState !== WebSocket.OPEN) return false;
    socket.send(what);
    return true;
  };
  const later = (ms: number) => {
    window.clearTimeout(timer);
    if (!gone) timer = window.setTimeout(reach, ms);
  };
  const away = () => {
    link({ at: "away" });
    later(Math.min(1000 * 2 ** tries++, 10_000));
  };
  const live = () => {
    tries = 0;
    link({ at: "live" });
  };
  async function reach() {
    window.clearTimeout(timer);
    let got: Awaited<ReturnType<typeof ticket>>;
    try {
      got = await ticket();
    } catch (e) {
      if (gone) return;
      const status = e instanceof HubError ? e.status : 0;
      return status === 0 || status >= 500 ? away() : link({ at: "failed", why: (e as Error).message });
    }
    if (gone || got === null) return;
    if (!got) return later(700);
    const ws = new WebSocket(`${location.origin.replace(/^http/, "ws")}/api/v1/connect`, ["alex." + way, "alex.ticket." + got]);
    socket = ws;
    ws.binaryType = "arraybuffer";
    ws.onopen = () => open?.(send);
    ws.onmessage = ({ data }) => socket === ws && !gone && hear(data as string | ArrayBuffer, live);
    ws.onclose = ({ code, reason }) => {
      if (gone || socket !== ws) return;
      if (code !== 4000 || CUT.includes(reason)) away();
      else link(reason === "taken" ? { at: "taken" } : { at: "failed", why: reason });
    };
  }
  // 手机锁屏再打开、网络回来了，不用等到下一次重试。
  const back = () => {
    if (document.visibilityState === "visible" && at === "away" && socket?.readyState !== WebSocket.CONNECTING) {
      tries = 0;
      later(0);
    }
  };
  addEventListener("online", back);
  document.addEventListener("visibilitychange", back);
  void reach();
  return {
    send,
    again: () => {
      tries = 0;
      link({ at: "opening" });
      later(0);
    },
    close: () => {
      gone = true;
      window.clearTimeout(timer);
      removeEventListener("online", back);
      document.removeEventListener("visibilitychange", back);
      socket?.close();
    },
  };
}
