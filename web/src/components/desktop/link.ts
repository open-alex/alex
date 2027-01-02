import { api } from "@/api/client";
import { connect, type Link } from "@/api/connect";
import { mayDecode, pictures, screenOf, type Pictures } from "./pictures";
import { halfOf, type Lock } from "./seal";

/** 设备上的一块屏。x、y、w、h 是它自己的点，pw、ph 是像素。 */
export interface Screen { id: number; x: number; y: number; w: number; h: number; pw: number; ph: number; main?: boolean; builtin?: boolean }
export interface Cursor { png: string; w: number; h: number; x: number; y: number }
/** 走哪条路，和一路上各花多少毫秒。 */
export interface Numbers { route: "direct" | "relay"; /** 网络一来一回 */ net: number; /** 设备截屏和压缩 */ there: number; /** 这边收下和解开 */ here: number; pictures: number; bits: number }
export interface Seen { screens: Screen[]; at: number; locked: boolean; /** 鼠标和键盘能不能用 */ types: boolean }
export type Say = (what: { do: string; [more: string]: unknown }) => void;

const TEXT = 1, PICTURE = 2;
const safari = /^((?!chrome|android|crios|fxios).)*safari/i.test(navigator.userAgent);

/**
 * 看着一台设备的桌面。先经过 Alex 服务器马上出画面，同时找直连的路，通了就换过去，断了再换回来。
 * 键盘鼠标跟着画面走同一条路。
 */
export function reach(node: string, box: HTMLElement, tell: {
  link: (now: Link) => void;
  seen: (now: Seen) => void;
  numbers: (now: Numbers) => void;
  cursor: (now: Cursor) => void;
  clip: (text: string) => void;
  /** 有画面了没有 */
  shown: (now: boolean) => void;
}) {
  let lock: Lock | undefined, turn = 0, out = Promise.resolve(), into = Promise.resolve(), post: (what: Uint8Array<ArrayBuffer>) => boolean = () => false;
  let relay: Pictures | undefined, pc: RTCPeerConnection | undefined, words: RTCDataChannel | undefined, moves: RTCDataChannel | undefined, screen: HTMLVideoElement | undefined;
  let stuns: string[] | undefined, route: Numbers["route"] = "relay", only = false, tries = 0, timer = 0, gone = false;
  let room = { w: -1, h: -1, display: 0 }, net = 0, there = 0, heard = 0, was: { buffer: number; emitted: number; decode: number; frames: number; bytes: number; at: number } | undefined;

  const sealed = (what: object) => {
    const mine = turn;
    out = out.then(async () => {
      if (!lock || mine !== turn) return;
      const raw = await lock.shut(new TextEncoder().encode(JSON.stringify(what)));
      if (mine === turn) post(raw);
    });
  };
  const say: Say = (what) => {
    if (route === "direct") {
      const by = what.n && moves?.readyState === "open" ? moves : words;
      if (by?.readyState === "open") return by.send(JSON.stringify(what));
    }
    sealed(what);
  };
  /** 换过去的那一刻才撤掉原来的，中间不闪。 */
  const show = (el: Element) => {
    if (el.hasAttribute("data-on")) return;
    for (const one of [...box.children]) {
      one.toggleAttribute("data-on", one === el);
      if (one !== el && one !== relay?.el && one !== screen) one.remove();
    }
    tell.shown(true);
  };

  const hear = (said: Partial<Seen> & { displays?: Screen[]; /** 问它们从外面看是什么地址 */ stuns?: string[] | null; cursor?: Cursor; clip?: string; echo?: number; how?: { wait?: number; capture?: number; encode?: number; pictures: number; bits: number }; answer?: string; ice?: RTCIceCandidateInit }) => {
    if (said.displays || said.how) tell.seen(now = { screens: said.displays ?? now.screens, at: said.at ?? now.at, locked: !!said.locked, types: !!said.types });
    if (said.displays && !stuns) {
      stuns = said.stuns ?? [];
      void seek();
    }
    if (said.how) {
      if (said.how.encode !== undefined) there = (said.how.capture ?? 0) + said.how.encode;
      void count(said.how);
    }
    if (said.cursor) tell.cursor(said.cursor);
    if (said.clip !== undefined) tell.clip(said.clip);
    if (said.echo !== undefined) {
      const took = performance.now() - said.echo;
      net = net ? Math.min(took, net * 0.8 + took * 0.2) : took;
    }
    if (said.answer && pc?.signalingState === "have-local-offer") void pc.setRemoteDescription({ type: "answer", sdp: said.answer }).then(() => early.splice(0).forEach(add), fell);
    if (said.ice) pc?.remoteDescription ? add(said.ice) : early.push(said.ice);
  };
  let now: Seen = { screens: [], at: 0, locked: false, types: true };
  const early: RTCIceCandidateInit[] = [], add = (it: RTCIceCandidateInit) => void pc?.addIceCandidate(it).catch(() => undefined);

  /** 数一下这一秒。直连的问浏览器，中转的自己量。 */
  const count = async (how: { wait?: number; pictures: number; bits: number }) => {
    let here = relay?.cost() ?? 0;
    if (route === "direct" && pc) {
      const all = await pc.getStats();
      all.forEach((s) => {
        if (s.type !== "inbound-rtp" || s.kind !== "video") return;
        const is = { buffer: s.jitterBufferDelay ?? 0, emitted: s.jitterBufferEmittedCount ?? 0, decode: s.totalDecodeTime ?? 0, frames: s.framesDecoded ?? 0, bytes: s.bytesReceived ?? 0, at: performance.now() };
        if (was && is.frames > was.frames) heard = 1000 * ((is.buffer - was.buffer) / Math.max(is.emitted - was.emitted, 1) + (is.decode - was.decode) / (is.frames - was.frames));
        was = is;
      });
      here = heard;
    }
    if (!gone) tell.numbers({ route, net: net + (how.wait ?? 0), there, here, pictures: how.pictures, bits: how.bits });
  };

  /** 直连的路断了，或者本来就不通：回到服务器中转，过一阵再找。 */
  const fell = () => {
    window.clearTimeout(timer);
    drop();
    if (!gone && lock && !only) timer = window.setTimeout(seek, Math.min(15_000 * 2 ** tries++, 120_000));
  };
  const drop = () => {
    const had = route === "direct" || !!screen, old = pc;
    pc = words = moves = screen = was = undefined;
    early.length = heard = net = 0;
    route = "relay";
    old?.close();
    if (had) sealed({ do: "relay" });
  };
  async function seek() {
    window.clearTimeout(timer);
    if (gone || only || !lock || !stuns || typeof RTCPeerConnection === "undefined") return;
    drop();
    const mine = pc = new RTCPeerConnection({ iceServers: stuns.length ? [{ urls: stuns }] : [] }), held: RTCIceCandidateInit[] = [];
    let offered = false;
    words = mine.createDataChannel("words");
    moves = mine.createDataChannel("moves", { ordered: false, maxRetransmits: 0 });
    const line = words;
    line.onmessage = ({ data }) => pc === mine && hear(JSON.parse(data as string));
    line.onopen = () => {
      if (pc !== mine) return;
      window.clearTimeout(timer);
      route = "direct";
      net = 0;
      // 通了却没有画面，也算不通。
      timer = window.setTimeout(fell, 4000);
    };
    line.onclose = () => pc === mine && fell();
    mine.onconnectionstatechange = () => pc === mine && ["disconnected", "failed"].includes(mine.connectionState) && fell();
    mine.onicecandidate = ({ candidate }) => {
      if (!candidate || pc !== mine) return;
      if (offered) sealed({ do: "ice", ice: candidate.toJSON() });
      else held.push(candidate.toJSON());
    };
    mine.ontrack = ({ track, receiver }) => {
      if (pc !== mine) return;
      // 早到的画面不攒着，来了就放。
      if ("jitterBufferTarget" in receiver) receiver.jitterBufferTarget = 0;
      const el = screen = screenOf(new MediaStream([track]));
      box.append(el);
      const first = () => {
        if (pc !== mine) return;
        window.clearTimeout(timer);
        tries = 0;
        show(el);
      };
      if ("requestVideoFrameCallback" in el) el.requestVideoFrameCallback(first);
      else (el as HTMLVideoElement).addEventListener("loadeddata", first, { once: true });
    };
    mine.addTransceiver("video", { direction: "recvonly" });
    timer = window.setTimeout(fell, 15_000);
    try {
      await mine.setLocalDescription();
      if (pc !== mine) return;
      sealed({ do: "offer", sdp: mine.localDescription!.sdp });
      offered = true;
      for (const ice of held) sealed({ do: "ice", ice });
    } catch {
      if (pc === mine) fell();
    }
  }

  const view = () => lock && room.w >= 0 && sealed({ do: "view", ...room });
  const reset = () => {
    turn++;
    window.clearTimeout(timer);
    lock = stuns = undefined;
    const old = pc;
    pc = words = moves = was = undefined;
    route = "relay";
    net = there = heard = tries = 0;
    old?.close();
  };
  const line = connect({
    way: "desktop",
    ticket: async () => (await api.openDesktop(node)).ticket,
    open: (send) => {
      reset();
      post = send;
      const mine = turn, half = halfOf();
      into = half.then(({ near }) => { if (mine === turn) send(JSON.stringify({ do: "hello", key: near, gentle: safari })); });
      meet = async (key) => {
        const it = await (await half).meet(key);
        if (mine !== turn) return;
        lock = it;
        view();
      };
    },
    hear: (said, live) => {
      const mine = turn, arrived = performance.now();
      into = into.then(async () => {
        if (mine !== turn || gone) return;
        if (typeof said === "string") return meet(JSON.parse(said).key as string);
        if (!lock) return;
        const raw = await lock.open(said);
        if (mine !== turn || gone) return;
        const kind = new DataView(raw).getUint8(0);
        if (kind === TEXT) {
          live();
          hear(JSON.parse(new TextDecoder().decode(new Uint8Array(raw, 1))));
        } else if (kind === PICTURE) {
          sealed({ do: "drawn", n: new DataView(raw).getUint32(1), at: arrived });
          if (!mayDecode()) return;
          if (!relay) {
            relay = pictures(() => sealed({ do: "whole" }), () => route === "relay" && show(relay!.el));
            box.append(relay.el);
          }
          relay.take(raw, arrived);
        }
      }).catch(() => { if (mine === turn) line.again(); });
    },
    link: (it) => {
      if (it.at !== "live") reset();
      tell.link(it);
    },
  });
  let meet: (key: string) => Promise<void> = async () => undefined;
  const beat = window.setInterval(() => lock && say({ do: "echo", at: performance.now(), echo: net }), 1000);
  return {
    say,
    again: line.again,
    /** 画面摆多大、看哪一块屏。0 是要原始大小。 */
    view: (to: Partial<typeof room>) => {
      room = { ...room, ...to };
      view();
    },
    /** 只走中转，不找直连。 */
    only: (to: boolean) => {
      if (only === to) return;
      only = to;
      tries = 0;
      if (to) { window.clearTimeout(timer); drop(); } else void seek();
    },
    close: () => {
      gone = true;
      window.clearInterval(beat);
      reset();
      line.close();
      relay?.close();
      box.replaceChildren();
    },
  };
}
