import type { Say } from "./link";

/** 画面怎么摆在框里：fit 是整个放得下，full 是原始大小。手机上可以再放大。 */
export class Eye {
  zoom = 1;
  private x = 0;
  private y = 0;
  mode: "fit" | "full" = "fit";
  /** 那块屏有多少像素、多少点 */
  of = { pw: 0, ph: 0, w: 0 };
  constructor(readonly stage: HTMLElement, readonly screen: HTMLElement) {}

  size() {
    const { clientWidth: w, clientHeight: h } = this.stage, { pw, ph } = this.of;
    const by = (this.mode === "full" ? 1 / window.devicePixelRatio : Math.min(w / pw, h / ph)) * this.zoom;
    return { w, h, cw: pw * by, ch: ph * by, over: pw * by > w + 1 || ph * by > h + 1 };
  }
  /** 屏上的一个点，在这边有几个像素大 */
  get scale() { return this.size().cw / this.of.w; }
  draw() {
    if (!this.of.pw) return;
    const { w, h, cw, ch } = this.size(), keep = (at: number, room: number, long: number) => long <= room ? (room - long) / 2 : Math.min(0, Math.max(room - long, at));
    this.x = keep(this.x, w, cw);
    this.y = keep(this.y, h, ch);
    Object.assign(this.screen.style, { width: `${cw}px`, height: `${ch}px`, transform: `translate3d(${this.x}px, ${this.y}px, 0)` });
  }
  pan(dx: number, dy: number) {
    this.x += dx;
    this.y += dy;
    this.draw();
  }
  /** 鼠标走到哪一边，就看到哪一边。 */
  follow(x: number, y: number) {
    const { w, h, cw, ch, over } = this.size();
    if (!over) return;
    const { left, top } = this.stage.getBoundingClientRect(), part = (at: number, room: number) => Math.min(Math.max(at / room, 0), 1);
    this.x = -part(x - left, w) * (cw - w);
    this.y = -part(y - top, h) * (ch - h);
    this.draw();
  }
  /** 以 x、y 那一点为中心放大 */
  grow(to: number, x: number, y: number) {
    const { left, top } = this.stage.getBoundingClientRect(), was = this.zoom;
    this.zoom = Math.min(Math.max(to, 1), 8);
    const by = this.zoom / was, px = x - left, py = y - top;
    this.x = px - (px - this.x) * by;
    this.y = py - (py - this.y) * by;
    this.draw();
  }
  /** 在屏上的什么位置，从 0 到 1 */
  at(x: number, y: number) {
    const box = this.screen.getBoundingClientRect(), part = (at: number) => Math.round(Math.min(Math.max(at, 0), 1) * 1e5) / 1e5;
    return { x: part((x - box.left) / box.width), y: part((y - box.top) / box.height) };
  }
}

const LONG = 450, FAR = 8;
const middle = (e: TouchEvent) => {
  const [a, b] = [e.touches[0]!, e.touches[1]!];
  return { x: (a.clientX + b.clientX) / 2, y: (a.clientY + b.clientY) / 2, d: Math.hypot(a.clientX - b.clientX, a.clientY - b.clientY) };
};

/** 鼠标和手指。grew 是手指放大缩小过，要换一张更清楚的。 */
export function pointing(eye: Eye, { say, may, touched, grew }: { say: Say; may: () => boolean; touched: (x: number, y: number) => void; grew: () => void }) {
  const { stage } = eye;
  let n = 0, last = 0, down: number[] = [];
  /** 有编号的可以丢、可以乱序，只认最新的。后面跟着要用那个位置的，就不编号，按顺序到。 */
  const move = (x: number, y: number, sure = false) => say({ do: "move", ...eye.at(x, y), ...(!sure && { n: ++n }) });
  const press = (x: number, y: number, button: number, on: boolean, clicks: number) => say({ do: "press", button, down: on, clicks, ...eye.at(x, y) });
  const ours = (e: Event) => may() && !(e.target as Element).closest("[data-over]");

  // 鼠标
  const moved = (e: PointerEvent) => {
    if (e.pointerType === "touch" || !may() || (!down.length && !stage.contains(e.target as Node))) return;
    // 中间的能送就送，不等下一帧。太密的不要，最后停在哪由 pointermove 说。
    if (e.type === "pointerrawupdate" && e.timeStamp - last < 4) return;
    last = e.timeStamp;
    if (e.type === "pointermove" && !down.length) eye.follow(e.clientX, e.clientY);
    move(e.clientX, e.clientY);
  };
  const pressed = (e: MouseEvent) => {
    if (!ours(e)) return;
    e.preventDefault();
    touched(e.clientX, e.clientY);
    const { button, detail } = e;
    down.push(button);
    press(e.clientX, e.clientY, button, true, Math.max(detail, 1));
    const up = (e: MouseEvent) => {
      if (e.button !== button) return;
      window.removeEventListener("mouseup", up, true);
      down = down.filter((it) => it !== button);
      press(e.clientX, e.clientY, button, false, Math.max(detail, 1));
    };
    window.addEventListener("mouseup", up, true);
  };
  const wheel = (e: WheelEvent) => {
    if (!ours(e)) return;
    e.preventDefault();
    if (e.ctrlKey) return; // 触控板上两指捏合，不是滚动
    const by = e.deltaMode === 1 ? 16 : 1;
    say({ do: "scroll", dx: e.deltaX * by, dy: e.deltaY * by });
  };

  // 手指：点一下是点，按住再动是拖，按住不动是右键；一根手指滚动，放大以后是挪画面，两根手指滚动或者放大。
  let how: "" | "tap" | "held" | "drag" | "roll" | "pan" | "two" | "pinch" = "", from = { x: 0, y: 0 }, at = from, timer = 0, wide = { x: 0, y: 0, d: 1, zoom: 1 }, before = { at: 0, x: 0, y: 0 }, speed = { x: 0, y: 0, at: 0 }, glide = 0;
  const roll = (dx: number, dy: number) => say({ do: "scroll", dx: dx / eye.scale, dy: dy / eye.scale });
  const coast = () => {
    speed = { ...speed, x: speed.x * 0.94, y: speed.y * 0.94 };
    if (Math.hypot(speed.x, speed.y) < 0.03) return;
    roll(speed.x * 16, speed.y * 16);
    glide = requestAnimationFrame(coast);
  };
  const touch = (e: TouchEvent) => {
    if (!ours(e)) return;
    e.preventDefault();
    cancelAnimationFrame(glide);
    const one = e.changedTouches[0]!, here = { x: one.clientX, y: one.clientY };
    if (e.type === "touchstart") {
      window.clearTimeout(timer);
      if (e.touches.length === 2) {
        if (how === "drag") press(at.x, at.y, 0, false, 1);
        how = "two";
        wide = { ...middle(e), zoom: eye.zoom };
        move(wide.x, wide.y, true);
      } else if (e.touches.length === 1) {
        how = "tap";
        from = at = here;
        timer = window.setTimeout(() => {
          if (how !== "tap") return;
          how = "held";
          navigator.vibrate?.(8);
          stage.dataset.held = "";
        }, LONG);
      }
    } else if (e.type === "touchmove") {
      if (how === "two" || how === "pinch") {
        if (e.touches.length < 2) return;
        const now = middle(e);
        if (how === "two" && Math.abs(now.d / wide.d - 1) > 0.1) how = "pinch";
        if (how === "pinch") {
          eye.pan(now.x - wide.x, now.y - wide.y);
          eye.grow((wide.zoom * now.d) / wide.d, now.x, now.y);
        } else roll(wide.x - now.x, wide.y - now.y);
        wide = { ...wide, x: now.x, y: now.y };
        return;
      }
      if ((how === "tap" || how === "held") && Math.hypot(here.x - from.x, here.y - from.y) < FAR) return;
      if (how === "tap") {
        window.clearTimeout(timer);
        how = eye.size().over ? "pan" : "roll";
        if (how === "roll") move(from.x, from.y, true);
      } else if (how === "held") {
        how = "drag";
        press(from.x, from.y, 0, true, 1);
      }
      if (how === "pan") eye.pan(here.x - at.x, here.y - at.y);
      if (how === "roll") {
        roll(at.x - here.x, at.y - here.y);
        const took = Math.max(e.timeStamp - speed.at, 1);
        speed = { x: speed.x * 0.6 + ((at.x - here.x) / took) * 0.4, y: speed.y * 0.6 + ((at.y - here.y) / took) * 0.4, at: e.timeStamp };
      }
      if (how === "drag") move(here.x, here.y);
      at = here;
    } else {
      window.clearTimeout(timer);
      delete stage.dataset.held;
      if (e.touches.length) return;
      if (how === "tap" || how === "held") {
        const button = how === "held" ? 2 : 0, twice = how === "tap" && e.timeStamp - before.at < 350 && Math.hypot(from.x - before.x, from.y - before.y) < 24;
        touched(from.x, from.y);
        move(from.x, from.y, true);
        press(from.x, from.y, button, true, twice ? 2 : 1);
        press(from.x, from.y, button, false, twice ? 2 : 1);
        before = { at: twice ? 0 : e.timeStamp, ...from };
      } else if (how === "drag") press(at.x, at.y, 0, false, 1);
      else if (how === "pinch") grew();
      else if (how === "roll" && e.timeStamp - speed.at < 60) coast();
      how = "";
      speed = { x: 0, y: 0, at: 0 };
    }
  };
  const off = new AbortController(), quiet = { passive: false, signal: off.signal } as const;
  stage.addEventListener("wheel", wheel, quiet);
  for (const name of ["touchstart", "touchmove", "touchend", "touchcancel"] as const) stage.addEventListener(name, touch, quiet);
  stage.addEventListener("mousedown", pressed, quiet);
  stage.addEventListener("contextmenu", (e) => e.preventDefault(), quiet);
  for (const name of ["pointermove", "pointerrawupdate"]) window.addEventListener(name, moved as EventListener, quiet);
  return () => {
    off.abort();
    window.clearTimeout(timer);
    cancelAnimationFrame(glide);
  };
}
