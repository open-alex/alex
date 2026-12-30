import { useLayoutEffect } from "react";

/** 手机键盘出来的时候：上面那一条先收着，输入框贴着键盘。 */
export function useKeyboard(editor: { current: HTMLElement | null }, phone: boolean, focused: boolean) {
  useLayoutEffect(() => {
    const look = editor.current?.closest<HTMLElement>(".look");
    if (!phone || !look) return;
    const view = window.visualViewport;
    const inset = () => view && view.scale === 1 ? Math.max(0, Math.round(window.innerHeight - view.height - view.offsetTop)) : 0;
    // 点发送后焦点可能先走，键盘还在收。等可见区域恢复才把底栏放回来。
    const fit = () => {
      const height = inset();
      if (!focused && !height) return clear();
      look.dataset.kbOpen = "true";
      look.style.setProperty("--hm-kb", `${height}px`);
    };
    const clear = () => {
      delete look.dataset.kbOpen;
      look.style.removeProperty("--hm-kb");
      view?.removeEventListener("resize", fit);
      view?.removeEventListener("scroll", fit);
    };
    if (!focused && !inset()) return;
    fit();
    view?.addEventListener("resize", fit);
    view?.addEventListener("scroll", fit);
    return clear;
  }, [editor, phone, focused]);
}
