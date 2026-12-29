import { t } from "@lingui/core/macro";
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type HTMLAttributes, type MouseEvent, type ReactNode, type RefObject } from "react";
import { flushSync } from "react-dom";
import { locale } from "@/i18n";
import { Icon } from "@/components/look/Icon";
import { usePhone } from "@/components/look/Look";
import type { usePlace } from "./usePlace";

/** 气泡的底色由它算出来，见 styles/look。 */
export const tint = { "--companion-tint": "#eceff5", "--companion-tint-2": "#515b6e" } as CSSProperties;

const dayOf = (at: string) => new Date(at).toDateString();

function dayName(at: string) {
  const day = new Date(at);
  const today = new Date();
  if (day.toDateString() === today.toDateString()) return t`今天`;
  if (day.toDateString() === new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1).toDateString()) return t`昨天`;
  const date = day.toLocaleDateString(locale, { month: "long", day: "numeric", ...(day.getFullYear() !== today.getFullYear() && { year: "numeric" }) });
  return `${date} ${day.toLocaleDateString(locale, { weekday: "short" })}`;
}

/** 和上一行不在同一天，就先写一行日期。 */
export function Day({ at, before }: { at: string; before?: string }) {
  if (before && dayOf(before) === dayOf(at)) return null;
  const name = dayName(at);
  return <div className="companion-vrow is-date" data-day={name}><div className="companion-date-marker">{name}</div></div>;
}

interface Props extends HTMLAttributes<HTMLDivElement> {
  place: ReturnType<typeof usePlace>;
  /** 对话上面的几条提示。 */
  notices?: ReactNode;
  /** 浮在最上面的一条，见 Timeline 的「你离开的这段时间」。 */
  hint?: ReactNode;
  /** 下面还有没看到的，按一下去最下面。要他先去别处的，换成那一处。 */
  jump?: { on: boolean; name: string; caption: string; lit: boolean; /** 去的是哪儿，写成 data-to-… */ mark?: string; go: () => void };
  /** 贴着左边的提问刻度。 */
  rail?: ReactNode;
  /** 一句都没有。 */
  none?: boolean;
  children: ReactNode;
}

/** 一条对话滚动的那一块。首页的线和点开的一条对话是同一个：跟到底、往上翻不动、浮着的日期、回到最新。 */
export function Stream({ place, notices, hint, jump = { on: place.more, name: t`滚动到最新消息`, caption: t`回到最新`, lit: false, go: () => place.toEnd() }, rail, none, children, ...rest }: Props) {
  const phone = usePhone();
  const { pane, flow } = place;
  useLayoutEffect(() => {
    const box = pane.current, stage = box?.closest<HTMLElement>(".companion-talk-stage");
    if (!box || !stage) return;
    // The transcript reserves symmetric gutters on desktop. Overlay scrollbars
    // take no space; keep the sibling composer on the same actual reading rail.
    const measure = () => stage.style.setProperty("--companion-scroll-gutter", `${box.offsetWidth - box.clientWidth}px`);
    const observer = new ResizeObserver(measure);
    measure();
    observer.observe(box);
    return () => {
      observer.disconnect();
      stage.style.removeProperty("--companion-scroll-gutter");
    };
  }, [pane]);
  /** 手机上没有悬停，点一下气泡才出来引用、复制那几样。 */
  const reveal = (e: MouseEvent) => {
    const on = e.target as Element, bubble = on.closest(".companion-msg-user-bubble, .companion-msg-bubble");
    if (!phone || !bubble || on.closest("a, button, summary, input")) return;
    const row = bubble.closest<HTMLElement>(".companion-vrow")!, shown = row.dataset.shown;
    for (const el of flow.current!.querySelectorAll<HTMLElement>("[data-shown]")) delete el.dataset.shown;
    if (!shown) row.dataset.shown = "true";
  };
  const { day, onHand } = useFloatingDay(pane, place.gap);
  return (
    <div className="companion-stream-host">
      {notices}
      <div className="companion-talk-capsule hm-date" data-on={day.on} data-here={day.here || undefined} aria-hidden="true"><span>{day.name}</span></div>
      {hint}
      <div className="companion-stream-wrap" data-backdrop="none" data-scroll-top={place.above} data-scroll-bottom={place.more} style={tint}>
        <div ref={pane} {...rest} className={"companion-stream-scroll" + (none ? " is-empty" : "")} tabIndex={0} role="region" aria-label={t`对话记录`}
          onScroll={() => place.onScroll() && onHand()} onClick={reveal} onClickCapture={(e) => {
            const at = (e.target as Element).closest("[aria-expanded], summary");
            // 打开选单不算展开，字没有多出来。
            if (at && !at.matches("[aria-haspopup]")) place.hold(at);
          }}>
          <div ref={flow} className={"companion-stream-inner" + (none ? " is-empty" : "")}>{children}</div>
        </div>
        {!phone && rail}
        <div className="jump-dock" data-visible={jump.on}>
          <button type="button" className={"jump-target " + (jump.lit ? "is-new" : "is-bare")} disabled={!jump.on} tabIndex={jump.on ? 0 : -1} aria-hidden={!jump.on} onClick={jump.go} aria-label={jump.name} {...("mark" in jump && jump.mark && { ["data-to-" + jump.mark]: "" })}>
            <span className="jump"><Icon name="down" /><span className="jump-caption">{jump.caption}</span></span>
          </button>
        </div>
      </div>
    </div>
  );
}

/** 他往上翻的时候，上面浮着写翻到了哪一天，停下来就收走。那一天开头的一行就在眼前时不写，两个会叠在一起。 */
function useFloatingDay(pane: RefObject<HTMLDivElement | null>, gap: () => number) {
  const [day, setDay] = useState({ name: "", on: false, here: false });
  const still = useRef(0);
  useEffect(() => () => window.clearTimeout(still.current), []);
  const onHand = () => {
    const box = pane.current!, from = box.getBoundingClientRect().top + (parseFloat(getComputedStyle(box).scrollPaddingTop) || 0);
    window.clearTimeout(still.current);
    const off = (here = false) => setDay((was) => (was.on || was.here !== here ? { ...was, on: false, here } : was));
    if (gap() <= 500 || box.scrollTop <= 40) return off();
    const at = [...box.querySelectorAll<HTMLElement>("[data-day]")].filter((el) => el.getBoundingClientRect().top <= from + 40).at(-1);
    if (!at) return off();
    // 这一帧就收走，等下一帧就已经叠上了。
    if (at.lastElementChild!.getBoundingClientRect().bottom > from) return flushSync(() => off(true));
    const name = at.dataset.day!;
    setDay((was) => (was.on && was.name === name ? was : { name, on: true, here: false }));
    still.current = window.setTimeout(off, 1100);
  };
  return { day, onHand };
}
