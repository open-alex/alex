import { t } from "@lingui/core/macro";
import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useState, type CSSProperties, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { Icon } from "@/components/look/Icon";
import { useDark } from "@/lib/appearance";
import { useMedia } from "@/lib/useMedia";

/** 和 styles/look/responsive.css 里手机样式的分界是同一个宽度。 */
export const PHONE = "(max-width: 767.98px)";
export const usePhone = () => useMedia(PHONE);

/* 搬来的样式靠根上这些记号认窗口和设备。它们说的是样式选哪一套，不是这台机器真的是什么。 */
const both = {
  "data-theme": "neutral", "data-backdrop": "none", "data-text-scale": "standard", "data-density": "standard", "data-reading-width": "standard",
  "data-code-ligatures": "on", "data-font-smoothing": "antialiased", "data-vh-band": "tall", "data-runtime": "electron", "data-os": "macos", "data-corner-fit": "off",
};
const wideWindow = { "data-tier": "wide", "data-form-factor": "desktop", "data-pointer": "fine", "data-hover": "hover", "data-kbd-mode": "hardware" };
const phoneWindow = { "data-tier": "mobile", "data-form-factor": "phone", "data-pointer": "coarse", "data-hover": "none", "data-kbd-mode": "virtual" };
const seats = {
  "data-left-peek": "off", "data-right-peek": "off", "data-rail": "off", "data-sheet": "off", "data-right-sheet": "off",
  "data-has-sidebar": "true", "data-platform": "desktop", "data-lights": "off",
};

const Layer = createContext<HTMLElement | null>(null);
/** 菜单、抽屉、提示都挂在这里，不挂在 body 上：出了 `.look` 就没有样式了。 */
export function LookPortal({ children }: { children: ReactNode }) {
  const layer = useContext(Layer);
  return layer && createPortal(children, layer);
}

/** 左右两栏开着还是收着，各记在这个浏览器里。没动过就看窗口够不够宽；usual 是 false 的页面，没动过就收着。 */
export function useSeat(side: "left" | "side", room: string, usual = true) {
  const roomy = useMedia(`(min-width: ${room})`), key = "alex-" + side;
  const [chosen, setChosen] = useState(() => localStorage.getItem(key));
  const open = chosen ? chosen === "on" : usual && roomy;
  const turn = useCallback(() => {
    const to = open ? "off" : "on";
    localStorage.setItem(key, to);
    setChosen(to);
  }, [key, open]);
  return [open, turn] as const;
}
export const LEFT_WIDTH = "var(--nav-width, 256px)";
export const RIGHT_WIDTH = "352px";

/** 页面往外壳里送的东西放在哪儿：右栏，和顶上开关它的按钮。sit 是告诉外壳右栏开没开。giveWay 有的时候，右边的地方正让给打开的文件，按它就收起来。 */
export const Seats = createContext<{ right: HTMLElement | null; bar: HTMLElement | null; sit: (open: boolean) => void; giveWay?: () => void }>({ right: null, bar: null, sit: () => {} });

/** 新界面的根。样式全从原型裁来（scripts/look.mjs），只在这里面生效；类名、层次照原型写。 */
export function LookRoot({ className = "", place, left, right, children }: { className?: string; /** 桌面的外壳顶上放着什么 */ place?: string; left: boolean; right: boolean; children: ReactNode }) {
  const phone = usePhone(), dark = useDark();
  const [layer, setLayer] = useState<HTMLElement | null>(null);
  const kind = phone ? phoneWindow : wideWindow, on = (open: boolean, width: string) => open ? width : "0px";
  return (
    <div className={`look ${className}`} data-appearance={dark ? "dark" : "light"} {...both} {...kind} style={{ colorScheme: dark ? "only dark" : "only light" }}>
      <Layer value={layer}>
        <div className="app" data-place={place} {...seats} {...kind} data-vh-band="tall" data-runtime="electron" data-os="macos" data-left={left ? "on" : "off"} data-right={right ? "on" : "off"}
          data-compact={phone ? "true" : "false"} data-left-seat={phone ? "sheet" : "dock"} data-right-seat={phone ? "bottom-sheet" : "dock"} data-companion-talk={phone ? "true" : undefined}
          style={{ "--sbw-v": on(left, LEFT_WIDTH), "--sbw-target": LEFT_WIDTH, "--rbw-v": on(right, RIGHT_WIDTH), "--rbw-target": RIGHT_WIDTH } as CSSProperties}>
          {children}
        </div>
        <div ref={setLayer} />
      </Layer>
    </div>
  );
}

/** 中间那一块。原型把标签栏画在它顶上，桌面的标签栏在外壳里，这里只有正文。 */
export function Stage({ bar, children }: { bar?: ReactNode; children?: ReactNode }) {
  const phone = usePhone();
  const pane = <section className="pane" data-pane="p1" data-focus="true">{bar}<div className="pane-body flex"><div style={{ display: "flex", flex: "1 1 0%", minHeight: 0, minWidth: 0, flexDirection: "column" }}>{children}</div></div></section>;
  return (
    <div className="stage">
      <div data-stage-scope="companion@home" data-stage-active="true">
        <div className="grp" data-multi="false" data-flat-panes={phone ? undefined : "true"}>
          {/* 手机和桌面一样三层，转屏时这一页不重画，写到一半的光标还在。 */}
          <div className={phone ? "pane-slot" : "grp-stage"}><div className={phone ? "pane-slot" : "grp-panes"}><div className={phone ? "pane-slot" : "pane-host"} style={{ "--p-l": "0px", "--p-t": "0px", "--p-w": "100%", "--p-h": "100%" } as CSSProperties}>{pane}</div></div></div>
        </div>
      </div>
    </div>
  );
}

/** 用新样子画的一页。外面那一圈（左栏、标签、顶栏）在外壳里，这里是正文，和要送进右栏的那些。 */
export function Look({ side, sideName, shut, waiting = 0, open: wanted, onOpened, children, className }: {
  /** 桌面的右栏。手机没有右栏，同样的内容由页面自己放进抽屉 */
  side?: ReactNode;
  sideName?: string;
  /** 他没动过右栏时，这一页让它收着。他自己开过的照旧开着。 */
  shut?: boolean;
  /** 右栏收着的时候，按钮上写还有几件等他 */
  waiting?: number;
  /** 页面里的按钮要打开右栏时给 true，打开了就告诉它 */
  open?: boolean;
  onOpened?: () => void;
  children: ReactNode;
  className?: string;
}) {
  const phone = usePhone(), { right, bar, sit, giveWay } = useContext(Seats);
  const [seated, turnSeat] = useSeat("side", "1180px", !shut);
  const open = !phone && !!side && seated && !giveWay;
  const turn = () => {
    giveWay?.();
    if (!giveWay || !seated) turnSeat();
  };
  useEffect(() => {
    if (!wanted || phone) return;
    if (!open) turn();
    onOpened?.();
  });
  useLayoutEffect(() => {
    sit(open);
    return () => sit(false);
  }, [open, sit]);
  return (
    <LookRoot className={className} left={false} right={false}>
      {!phone && side && bar && createPortal(
        <div className="tb-cluster tb-util">
          <button type="button" className={`ibtn hm-rt ${open ? "" : "is-closed"}`} data-act="toggle-right" aria-pressed={open} aria-label={sideName} title={sideName} onClick={turn}>
            <Icon name="panelR" />
            <span className="hm-count" hidden={!waiting}>{waiting}</span>
          </button>
        </div>, bar)}
      {!phone && side && right && createPortal(
        <>
          <div className="hd-right" inert={!open}>
            <div className="hd-right-in">
              <span className="rtitle hm-rtitle">{t`现在`}</span>
              <button type="button" className="ibtn sm rclose" aria-label={t`关闭右侧栏`} onClick={turn}><Icon name="x" /></button>
            </div>
          </div>
          <aside className="rb" aria-label={sideName} inert={!open}>
            <div className="rb-in"><div className="rbody" data-rb-dest="companion" data-rb-active="true"><div className="rb-wb companion-panel"><div className="companion-activity"><div className="companion-activity-body">{side}</div></div></div></div></div>
          </aside>
        </>, right)}
      <Stage>{children}</Stage>
    </LookRoot>
  );
}
