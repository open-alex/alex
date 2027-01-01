import { useCallback } from "react";
import { useLocation } from "wouter";
import { setApart } from "@/lib/composer";

/** 接着写，光标放进输入框。分屏时是有焦点的那一格的。 */
export const write = () => (document.querySelector<HTMLElement>("main [data-on] .composer-editor [role=textbox]") ?? document.querySelector<HTMLElement>("main .composer-editor [role=textbox]"))?.focus();

/** 另开一条对话。还没有着落的那几句归它们自己那条，框里的字不动，光标放进去。 */
export function useNewTalk() {
  const [at, navigate] = useLocation();
  return useCallback(() => {
    setApart();
    if (at !== "/c" || new URLSearchParams(window.location.search).has("from")) navigate("/c");
    requestAnimationFrame(write);
  }, [at, navigate]);
}
