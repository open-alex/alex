import { hubRequest } from "./webAccess";

// Report only elapsed times. Estimate the Hub clock at the midpoint of a
// round trip. Drop measurements before calibration and across tab suspension.
export function monitorPage() {
  const push: number[] = [],
    click: number[] = [];
  let offset: number | undefined,
    calibrated = 0,
    busy = false,
    stopped = false,
    used = Date.now();
  // 开着没人动的页面也在收更新，它慢不慢没有人在等。多久没人动了一起报上去，由 Hub 决定算不算。
  const touched = () => void (used = Date.now());
  const touches = ["pointerdown", "keydown", "wheel"] as const;
  const flush = async () => {
    if (busy || document.hidden || (!click.length && !push.length && Date.now() - calibrated < 60000)) return;
    busy = true;
    const start = Date.now();
    try {
      const r = await hubRequest("/api/v1/health/timing", {
        method: "POST",
        headers: { "X-Alex-Web": "1", "Content-Type": "application/json" },
        body: JSON.stringify({ push: push.splice(0), click: click.splice(0), idle: Math.max(0, start - used) }),
        signal: AbortSignal.timeout(5000),
      });
      if (!r.ok) return;
      const server: number = await r.json(),
        end = Date.now();
      if (end - start < 500) {
        offset = server - (start + end) / 2;
        calibrated = end;
      }
    } catch {
      /* Missing readings stay missing. */
    } finally {
      busy = false;
    }
  };
  const tapped = (ev: MouseEvent) => {
    if (!ev.isTrusted || document.hidden) return;
    const at = ev.timeStamp;
    // First task after the paint opportunity, including input queueing.
    requestAnimationFrame(() =>
      setTimeout(() => {
        const elapsed = performance.now() - at;
        if (!stopped && !document.hidden && elapsed >= 0 && elapsed < 60000 && click.length < 128) click.push(elapsed);
      }, 0),
    );
  };
  const visibility = () => {
    if (!document.hidden) touched();
    offset = undefined;
    calibrated = 0;
    push.length = click.length = 0;
    void flush();
  };
  const timer = window.setInterval(flush, 10000);
  document.addEventListener("click", tapped, true);
  for (const name of touches) document.addEventListener(name, touched, { capture: true, passive: true });
  document.addEventListener("visibilitychange", visibility);
  void flush();
  return {
    receive(id: string) {
      if (!id || document.hidden || offset == null || Date.now() - calibrated > 90000) return;
      const elapsed = Date.now() + offset - Number(id);
      if (elapsed >= 0 && elapsed <= 60000 && push.length < 128) push.push(elapsed);
    },
    stop() {
      stopped = true;
      clearInterval(timer);
      document.removeEventListener("click", tapped, true);
      for (const name of touches) document.removeEventListener(name, touched, true);
      document.removeEventListener("visibilitychange", visibility);
    },
  };
}
