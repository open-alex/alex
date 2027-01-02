import { t } from "@lingui/core/macro";
import { useEffect, useLayoutEffect, useRef, useState, type PointerEvent as Press, type ReactNode } from "react";
import type { MessageInfo, ToolRunSummary } from "@/api/client";
import { usePhone } from "@/components/look/Look";
import { Button } from "@/components/kit/button";
import { BrowserPanel } from "./BrowserPanel";

const ASKS = "browser_hand_over", WIDE = "alex-browser-wide";
/** 两边至少各这么宽，不然只放得下一边。 */
const LEAST = 360;
/** 设备只把自己那个浏览器的步骤写成这样。 */
const stepOf = (run: ToolRunSummary) => (/^browser_\w+$/.test(run.tool ?? "") ? run.tool : undefined);
/** 哪几条对话旁边开着浏览器。换去别的对话再回来，还是开着的。 */
const shown = new Set<string>();

/** 对话旁边的那个浏览器：它一用就自己展开，他收起以后这一轮不再弹。 */
export function useBeside({ thread, device, can, busy, runs, messages, tell }: {
  thread?: string;
  /** 它在哪台设备上 */
  device?: string;
  /** 这台设备有浏览器可看，这一页的人也看得了 */
  can: boolean;
  busy: boolean;
  runs: ToolRunSummary[];
  messages: MessageInfo[];
  /** 替他在对话里说一句 */
  tell: (text: string) => void;
}): { shown: boolean; full: boolean; toggle?: () => void; panel: ReactNode; hint: ReactNode; given: () => void } {
  const phone = usePhone();
  const [, draw] = useState(0);
  const [full, setFull] = useState(false);
  const shut = useRef<string>(undefined);
  const set = (on: boolean) => {
    if (!thread) return;
    shown[on ? "add" : "delete"](thread);
    shut.current = on ? undefined : thread;
    draw((n) => n + 1);
  };
  const asked = messages.filter((it) => it.SenderType === "user" && !it.Recalled).at(-1)?.ID;
  const last = can ? runs.filter((run) => stepOf(run) && (!run.turn || run.turn === asked)).at(-1) : undefined;
  const uses = busy && !!last, waits = !!last && stepOf(last) === ASKS;
  useEffect(() => {
    if (!busy) shut.current = undefined;
  }, [busy, thread]);
  useEffect(() => {
    if (uses && !phone && thread && shut.current !== thread && !shown.has(thread)) set(true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [uses, phone, thread]);

  const on = can && !!thread && shown.has(thread);
  const held = useRef(() => {});
  return {
    shown: on,
    full: on && (full || phone),
    toggle: can && thread ? () => set(!on) : undefined,
    given: () => held.current(),
    panel: on && <Side key={thread} thread={thread} device={device} busy={busy} full={full || phone} onFull={phone ? undefined : () => setFull(!full)} onClose={() => set(false)} give={held}
      onGiven={() => {
        tell(t`浏览器交还给你了，接着做`);
        if (phone) set(false);
      }} />,
    hint: phone && !on && (uses || waits) && (
      <p role="status" data-browser-hint className="hm-note bw-hint"><span>{waits ? t`Alex 等你在浏览器里操作` : t`Alex 正在用浏览器`}</span><Button onClick={() => set(true)}>{waits ? t`去操作` : t`查看`}</Button></p>
    ),
  };
}

function Side({ full, onFull, ...rest }: { thread: string; device?: string; busy: boolean; full: boolean; onFull?: () => void; onClose: () => void; onGiven: () => void; give: { current: () => void } }) {
  const box = useRef<HTMLDivElement>(null);
  const [room, setRoom] = useState(0);
  const [part, setPart] = useState(() => Number(localStorage.getItem(WIDE)) || 0.55);
  useLayoutEffect(() => {
    const all = box.current!.parentElement!;
    const seen = new ResizeObserver(() => setRoom(all.clientWidth));
    seen.observe(all);
    setRoom(all.clientWidth);
    return () => seen.disconnect();
  }, []);
  const tight = room > 0 && room < LEAST * 2, over = full || tight;
  const within = (to: number) => Math.min(Math.max(to, LEAST / room), 1 - LEAST / room);
  const save = (to: number) => {
    setPart(within(to));
    localStorage.setItem(WIDE, String(within(to)));
  };
  const drag = (e: Press<HTMLElement>) => {
    if (e.button) return;
    e.preventDefault();
    const el = e.currentTarget, right = box.current!.getBoundingClientRect().right;
    el.setPointerCapture(e.pointerId);
    el.dataset.held = "";
    const move = (to: PointerEvent) => save((right - to.clientX) / room);
    const end = () => {
      delete el.dataset.held;
      el.removeEventListener("pointermove", move);
      el.removeEventListener("lostpointercapture", end);
    };
    el.addEventListener("pointermove", move);
    el.addEventListener("lostpointercapture", end);
  };
  return (
    <div ref={box} className="bw-side" data-over={over || undefined} style={over ? undefined : { width: Math.round(within(part) * room) }}>
      <BrowserPanel {...rest} full={over} onFull={tight ? undefined : onFull} />
      {!over && <div className="sh-seam" data-dir="row" role="separator" tabIndex={0} aria-orientation="vertical" aria-valuenow={Math.round(within(part) * 100)} aria-valuemin={0} aria-valuemax={100} aria-label={t`拖动调整大小`} title={t`拖动调整大小`}
        onPointerDown={drag} onDoubleClick={() => save(0.55)} onKeyDown={(e) => {
          const by = { ArrowLeft: 1, ArrowRight: -1 }[e.key];
          if (!by) return;
          e.preventDefault();
          save(part + by * 0.03);
        }} />}
    </div>
  );
}
