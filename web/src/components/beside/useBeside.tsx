import { t } from "@lingui/core/macro";
import { useEffect, useRef, useState, type ReactNode } from "react";
import type { MessageInfo, ToolRunSummary, Ways } from "@/api/client";
import { BrowserPanel } from "@/components/browser/BrowserPanel";
import { usePhone } from "@/components/look/Look";
import { Button } from "@/components/kit/button";
import { BesideTerminal } from "@/components/terminal/BesideTerminal";
import { Side } from "./Side";

const ASKS = "browser_hand_over";
/** 设备只把自己那个浏览器的步骤写成这样。 */
const stepOf = (run: ToolRunSummary) => (/^browser_\w+$/.test(run.tool ?? "") ? run.tool : undefined);
export type Beside = "browser" | "terminal";
/** 哪几条对话旁边开着什么。换去别的对话再回来，还是开着的。 */
const shown = new Map<string, Beside>();

/**
 * 对话旁边的那一格，一次放一样：浏览器，它一用就自己展开，他收起以后这一轮不再弹；
 * 终端，他自己开的，开着的时候浏览器不来抢。
 */
export function useBeside({ thread, device, ways, busy, runs, messages, tell }: {
  thread?: string;
  /** 它在哪台设备上 */
  device?: string;
  /** 那台设备能用哪些方式连上。不是本人的页面就没有。 */
  ways?: Ways;
  busy: boolean;
  runs: ToolRunSummary[];
  messages: MessageInfo[];
  /** 替他在对话里说一句 */
  tell: (text: string) => void;
}): { shown?: Beside; browser?: () => void; terminal?: () => void; openTerminal: () => void; panel: ReactNode; hint: ReactNode; given: () => void } {
  const phone = usePhone();
  const [, draw] = useState(0);
  const [full, setFull] = useState(false);
  const shut = useRef<string>(undefined), fresh = useRef(false);
  const set = (to?: Beside) => {
    if (!thread) return;
    if (to) shown.set(thread, to);
    else shown.delete(thread);
    shut.current = to ? undefined : thread;
    fresh.current = to === "terminal";
    draw((n) => n + 1);
  };
  const can = ways?.browser === "open";
  const asked = messages.filter((it) => it.SenderType === "user" && !it.Recalled).at(-1)?.ID;
  const last = can ? runs.filter((run) => stepOf(run) && (!run.turn || run.turn === asked)).at(-1) : undefined;
  const uses = busy && !!last, waits = !!last && stepOf(last) === ASKS;
  useEffect(() => {
    if (!busy) shut.current = undefined;
  }, [busy, thread]);
  useEffect(() => {
    if (uses && !phone && thread && shut.current !== thread && !shown.has(thread)) set("browser");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [uses, phone, thread]);

  const kept = thread ? shown.get(thread) : undefined, on = kept === "browser" && !can ? undefined : kept;
  const held = useRef(() => {});
  return {
    shown: on,
    browser: can && thread ? () => set(on === "browser" ? undefined : "browser") : undefined,
    terminal: ways && thread ? () => set(on === "terminal" ? undefined : "terminal") : undefined,
    openTerminal: () => set("terminal"),
    given: () => held.current(),
    panel: on && thread && (
      <Side key={thread + on} full={full || phone} onFull={phone ? undefined : () => setFull(!full)}>
        {(over, onFull) => on === "terminal"
          ? <BesideTerminal thread={thread} ways={ways} fresh={fresh} full={over} onFull={onFull} onClose={() => set()} />
          : <BrowserPanel at={"threads/" + thread} device={device} busy={busy} full={over} onFull={onFull} onClose={() => set()} give={held}
              onGiven={() => {
                tell(t`浏览器交还给你了，接着做`);
                if (phone) set();
              }} />}
      </Side>
    ),
    hint: phone && on !== "browser" && (uses || waits) && (
      <p role="status" data-browser-hint className="hm-note bw-hint"><span>{waits ? t`Alex 等你在浏览器里操作` : t`Alex 正在用浏览器`}</span><Button onClick={() => set("browser")}>{waits ? t`去操作` : t`查看`}</Button></p>
    ),
  };
}
