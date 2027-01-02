/** 经过 Alex 服务器来的画面，一张一张自己解。直连的由浏览器解，不走这里。 */
export interface Pictures {
  el: HTMLVideoElement | HTMLCanvasElement;
  take: (raw: ArrayBuffer, arrived: number) => void;
  /** 收到到解好，毫秒 */
  cost: () => number;
  close: () => void;
}

// 有它就能把解好的直接交给 <video>，不经过画布。Safari 和 Firefox 还没有。
declare const MediaStreamTrackGenerator: undefined | (new (of: { kind: "video" }) => MediaStreamTrack & { writable: WritableStream<VideoFrame> });
const HEAD = 18; // kind, number, whole, time, size：见 internal/desktop/session.go

export const mayDecode = () => typeof VideoDecoder !== "undefined";

export function screenOf(stream?: MediaStream) {
  const el = document.createElement("video");
  el.muted = el.autoplay = el.playsInline = true;
  el.disablePictureInPicture = true;
  if (stream) el.srcObject = stream;
  return el;
}

/** whole 是请设备重新发一张完整的，shown 是又出来一张。 */
export function pictures(whole: () => void, shown: () => void): Pictures {
  let el: Pictures["el"], show: (frame: VideoFrame) => void, decoder: VideoDecoder | undefined, last = 0, cost = 0, gone = false, next: VideoFrame | undefined;
  const came = new Map<number, number>();
  if (typeof MediaStreamTrackGenerator !== "undefined") {
    const track = new MediaStreamTrackGenerator({ kind: "video" }), to = track.writable.getWriter();
    el = screenOf(new MediaStream([track]));
    show = (frame) => void to.write(frame).catch(() => frame.close());
  } else {
    const canvas = el = document.createElement("canvas"), on = canvas.getContext("2d", { alpha: false, desynchronized: true })!;
    show = (frame) => {
      if (next) next.close();
      else requestAnimationFrame(() => {
        const it = next!;
        next = undefined;
        if (canvas.width !== it.displayWidth || canvas.height !== it.displayHeight) Object.assign(canvas, { width: it.displayWidth, height: it.displayHeight });
        on.drawImage(it, 0, 0);
        it.close();
      });
      next = frame;
    };
  }
  const fresh = () => {
    const it = new VideoDecoder({
      output: (frame) => {
        const from = came.get(frame.timestamp);
        for (const at of came.keys()) if (at <= frame.timestamp) came.delete(at);
        if (from !== undefined) cost = cost ? cost * 0.9 + (performance.now() - from) * 0.1 : performance.now() - from;
        if (gone) return frame.close();
        show(frame);
        shown();
      },
      error: () => {
        if (decoder !== it) return;
        decoder = undefined;
        if (!gone) whole();
      },
    });
    it.configure({ codec: "avc1.640034", optimizeForLatency: true });
    return it;
  };
  return {
    el,
    take: (raw, arrived) => {
      const head = new DataView(raw), n = head.getUint32(1), key = head.getUint8(5) === 1, at = Number(head.getBigUint64(6));
      // 中间缺了一张，后面的就都靠不住，等下一张完整的。
      const broken = !decoder || n !== last + 1;
      if (!key && broken) {
        if (last) whole();
        last = 0;
        return;
      }
      last = n;
      decoder ??= fresh();
      came.set(at, arrived);
      decoder.decode(new EncodedVideoChunk({ type: key ? "key" : "delta", timestamp: at, data: new Uint8Array(raw, HEAD) }));
    },
    cost: () => cost,
    close: () => {
      gone = true;
      next?.close();
      next = undefined;
      if (decoder && decoder.state !== "closed") decoder.close();
      el.remove();
    },
  };
}
