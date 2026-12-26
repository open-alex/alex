import { t } from "@lingui/core/macro";
import { createContext, useContext, useEffect, useState, type CSSProperties, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { Icon } from "@/components/look/Icon";
import { useDark } from "@/lib/appearance";
import { useMedia } from "@/lib/useMedia";

/** 和 styles/look 里两份样式的分界是同一个宽度。 */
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

/** 右栏开着还是收着，记在这个浏览器里。没动过就看窗口够不够宽。 */
const SEAT = "alex-side";
function useSeat() {
  const roomy = useMedia("(min-width: 1180px)");
  const [chosen, setChosen] = useState(() => localStorage.getItem(SEAT));
  const open = chosen ? chosen === "on" : roomy;
  return [open, () => { const to = open ? "off" : "on"; localStorage.setItem(SEAT, to); setChosen(to); }] as const;
}

/**
 * 新界面的根和外框。样式全从原型裁来（scripts/look.mjs），只在这里面生效；类名、层次照原型写。
 * 左栏和能切换的标签栏还没有搬：左栏收着，标签栏只有这一页的名字。
 */
export function Look({ title, top, side, sideName, waiting = 0, open: wanted, onOpened, children, className }: {
  /** 这一页叫什么。标签栏来之前，它占着第一个标签的位置。手机上没有这一格 */
  title: ReactNode;
  /** 桌面顶上靠右的那几样；手机上是整条顶栏 */
  top?: ReactNode;
  /** 桌面的右栏。手机没有右栏，同样的内容由页面自己放进抽屉 */
  side?: ReactNode;
  sideName?: string;
  /** 右栏收着的时候，按钮上写还有几件等他 */
  waiting?: number;
  /** 页面里的按钮要打开右栏时给 true，打开了就告诉它 */
  open?: boolean;
  onOpened?: () => void;
  children: ReactNode;
  className?: string;
}) {
  const phone = usePhone(), dark = useDark();
  const [layer, setLayer] = useState<HTMLElement | null>(null);
  const [seated, turn] = useSeat();
  const open = !phone && !!side && seated;
  useEffect(() => {
    if (!wanted || phone) return;
    if (!seated) turn();
    onOpened?.();
  });
  const kind = phone ? phoneWindow : wideWindow;
  const width = open ? "304px" : "0px";
  const pane = (
    <section className="pane" data-pane="p1" data-focus="true">
      {!phone && <div className="tabs"><div className="strip"><h1 className="tab" data-tid="home" aria-selected="true"><div className="tab-content">{title}</div></h1></div></div>}
      <div className="pane-body flex"><div style={{ display: "flex", flex: "1 1 0%", minHeight: 0, minWidth: 0, flexDirection: "column" }}>{children}</div></div>
    </section>
  );
  return (
    <div className={`look ${className ?? ""}`} data-appearance={dark ? "dark" : "light"} {...both} {...kind} style={{ colorScheme: dark ? "only dark" : "only light" }}>
      <Layer value={layer}>
        <div className="app" {...seats} {...kind} data-vh-band="tall" data-runtime="electron" data-os="macos" data-left="off" data-right={open ? "on" : "off"}
          data-compact={phone ? "true" : "false"} data-left-seat={phone ? "sheet" : "dock"} data-right-seat={phone ? "bottom-sheet" : "dock"} data-companion-talk={phone ? "true" : undefined}
          style={{ "--sbw-v": "0px", "--sbw-target": "304px", "--rbw-v": width, "--rbw-target": "304px" } as CSSProperties}>
          {!phone && (
            <div className="topbar">
              {top}
              {side && (
                <div className="tb-cluster tb-util">
                  <button type="button" className={`ibtn hm-rt ${open ? "" : "is-closed"}`} data-act="toggle-right" aria-pressed={open} aria-label={sideName} title={sideName} onClick={turn}>
                    <Icon name="panelR" />
                    <span className="hm-count" hidden={!waiting}>{waiting}</span>
                  </button>
                </div>
              )}
            </div>
          )}
          {!phone && side && (
            <div className="hd-right">
              <div className="hd-right-in">
                <span className="rtitle hm-rtitle">{t`现在`}</span>
                <button type="button" className="ibtn sm rclose" aria-label={t`关闭右侧栏`} onClick={turn}><Icon name="x" /></button>
              </div>
            </div>
          )}
          <div className="stage">
            <div data-stage-scope="companion@home" data-stage-active="true">
              <div className="grp" data-multi="false" data-flat-panes={phone ? undefined : "true"}>
                {/* 手机和桌面一样三层，转屏时这一页不重画，写到一半的光标还在。 */}
                <div className={phone ? "pane-slot" : "grp-stage"}><div className={phone ? "pane-slot" : "grp-panes"}><div className={phone ? "pane-slot" : "pane-host"} style={{ "--p-l": "0px", "--p-t": "0px", "--p-w": "100%", "--p-h": "100%" } as CSSProperties}>{pane}</div></div></div>
              </div>
            </div>
          </div>
          {!phone && side && (
            <aside className="rb" aria-label={sideName} inert={!open}>
              <div className="rb-in"><div className="rbody" data-rb-dest="companion" data-rb-active="true"><div className="rb-wb companion-panel"><div className="companion-activity"><div className="companion-activity-body">{side}</div></div></div></div></div>
            </aside>
          )}
        </div>
        <div ref={setLayer} />
      </Layer>
    </div>
  );
}
