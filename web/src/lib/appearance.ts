import { useSyncExternalStore } from "react";
import { palette, parseSkin, presetOf, serializeSkin, validSkin, type Mode, type Skin } from "./skin";
import { presets } from "./skin-presets";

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

const key = (mode: Mode) => "alex-skin-" + mode;
// The house theme used to be Codex. A browser that still has it saved as it came moves along, once; choosing it again stays.
if (!localStorage.getItem("alex-skin-house")) {
  for (const mode of ["light", "dark"] as const) {
    const saved = parseSkin(mode, localStorage.getItem(key(mode)));
    if (saved && presetOf(mode, saved) === "codex") localStorage.removeItem(key(mode));
  }
  localStorage.setItem("alex-skin-house", "graphite");
}
const readSkin = (mode: Mode) => parseSkin(mode, localStorage.getItem(key(mode))) ?? presets[mode].graphite;
const skins = { light: readSkin("light"), dark: readSkin("dark") };
let pointer = localStorage.getItem("alex-pointer") !== "off";

function paint() {
  const mode = isDark() ? "dark" : "light";
  const skin = skins[mode];
  root.dataset.theme = mode;
  root.classList.toggle("dark", mode === "dark");
  root.dataset.skin = presetOf(mode, skin);
  root.dataset.translucent = String(skin.translucent);
  root.dataset.pointer = String(pointer);
  for (const [name, color] of Object.entries(palette(mode, skin))) root.style.setProperty(name, color);
  root.dataset.diagramTheme = JSON.stringify([mode, skin.background, skin.foreground, skin.contrast, skin.uiFont]);
  tell();
}
paint();
// 刷新期间切换系统外观，浏览器可能更新了媒体查询却没有发 change。
// 同时观察 CSS 媒体查询的变化，两个通知只重绘一次，手动选的明暗不受影响。
function syncSystemTheme() {
  if (theme === "system" && isDark() !== (root.dataset.theme === "dark")) paint();
}
night.addEventListener("change", syncSystemTheme);
const systemTheme = document.getElementById("system-theme");
if (systemTheme) new ResizeObserver(syncSystemTheme).observe(systemTheme);

export const useSkin = (mode: Mode) => useSyncExternalStore(watch, () => skins[mode]);
export const usePointer = () => useSyncExternalStore(watch, () => pointer);

export function setSkin(mode: Mode, skin: Skin) {
  if (!validSkin(mode, skin)) return false;
  localStorage.setItem(key(mode), serializeSkin(mode, skin));
  skins[mode] = skin;
  paint();
  return true;
}

export function setPointer(on: boolean) {
  localStorage.setItem("alex-pointer", on ? "on" : "off");
  pointer = on;
  paint();
}

window.addEventListener("storage", (event) => {
  if (event.storageArea !== localStorage) return;
  // An already-open conversation should follow the settings tab, without
  // reloading its messages or recomputing the theme on every slider tick.
  if (event.key === null || event.key === "alex-size-text" || event.key === "alex-size-code") {
    readSizes();
    if (event.key !== null) {
      tell();
      return;
    }
  }
  if (event.key !== null && !["alex-theme", "alex-pointer", key("light"), key("dark")].includes(event.key)) return;
  const choice = localStorage.getItem("alex-theme");
  theme = choice === "light" || choice === "dark" ? choice : "system";
  pointer = localStorage.getItem("alex-pointer") !== "off";
  skins.light = readSkin("light");
  skins.dark = readSkin("dark");
  paint();
});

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
function readSizes() {
  size("text", Number(localStorage.getItem("alex-size-text")));
  size("code", Number(localStorage.getItem("alex-size-code")));
}
readSizes();

export function setSize(kind: Lettering, to: number) {
  size(kind, to);
  if (percent[kind] === 100) localStorage.removeItem("alex-size-" + kind);
  else localStorage.setItem("alex-size-" + kind, String(percent[kind]));
  tell();
}
export const useSize = (kind: Lettering) => useSyncExternalStore(watch, () => percent[kind]);
