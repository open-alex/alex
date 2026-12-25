import { useEffect, useRef } from "react";
import type { AroundNavHandler } from "wouter";

let ask: ((go: () => void) => void) | undefined;

/** 离开有改动没保存的页面前先问一句。replace 是页面自己换地址，不算离开。 */
export const aroundNav: AroundNavHandler = (navigate, to, options) => {
  if (ask && !options?.replace) ask(() => navigate(to, options));
  else navigate(to, options);
};

export function useAskBeforeLeaving(unsaved: boolean, onLeave: (go: () => void) => void) {
  const latest = useRef(onLeave);
  useEffect(() => { latest.current = onLeave; });
  useEffect(() => {
    if (!unsaved) return;
    const closing = (e: BeforeUnloadEvent) => e.preventDefault();
    ask = (go) => latest.current(go);
    window.addEventListener("beforeunload", closing);
    return () => {
      ask = undefined;
      window.removeEventListener("beforeunload", closing);
    };
  }, [unsaved]);
}
