import { useSyncExternalStore } from "react";

/** 外观只记在这个浏览器里，手机和电脑各记各的。载入时就用上，页面露面前已经是对的。 */
const root = document.documentElement;
const listeners = new Set<() => void>();
const watch = (changed: () => void) => {
  listeners.add(changed);
  return () => listeners.delete(changed);
};
const tell = () => listeners.forEach((changed) => changed());

/** 没选过就跟着系统走，系统白天黑夜自己变，这里也跟着变。 */
export type Theme = "system" | "light" | "dark";
const night = matchMedia("(prefers-color-scheme: dark)");
const chosen = localStorage.getItem("alex-theme");
let theme: Theme = chosen === "dark" || chosen === "light" ? chosen : "system";
const isDark = () => theme === "dark" || (theme === "system" && night.matches);

function paint() {
  root.dataset.theme = isDark() ? "dark" : "light";
  root.classList.toggle("dark", isDark());
  tell();
}
paint();
night.addEventListener("change", paint);

export function setTheme(to: Theme) {
  theme = to;
  if (to === "system") localStorage.removeItem("alex-theme");
  else localStorage.setItem("alex-theme", to);
  paint();
}
export const useTheme = () => useSyncExternalStore(watch, () => theme);
export const useDark = () => useSyncExternalStore(watch, isDark);

/** 两类字各调各的，按原来大小的百分比记。界面其余的字交给浏览器自己的缩放。 */
export type Lettering = "text" | "code";
export const smallest = 85, largest = 150, step = 5;

const percent: Record<Lettering, number> = { text: 100, code: 100 };
function size(kind: Lettering, to: number) {
  percent[kind] = to >= smallest && to <= largest ? to : 100;
  if (percent[kind] === 100) root.style.removeProperty("--type-scale-" + kind);
  else root.style.setProperty("--type-scale-" + kind, String(percent[kind] / 100));
}
size("text", Number(localStorage.getItem("alex-size-text")));
size("code", Number(localStorage.getItem("alex-size-code")));

export function setSize(kind: Lettering, to: number) {
  size(kind, to);
  if (percent[kind] === 100) localStorage.removeItem("alex-size-" + kind);
  else localStorage.setItem("alex-size-" + kind, String(percent[kind]));
  tell();
}
export const useSize = (kind: Lettering) => useSyncExternalStore(watch, () => percent[kind]);
