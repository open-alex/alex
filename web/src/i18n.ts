import { i18n } from "@lingui/core";
import { messages as en } from "./locales/en.po";
import { messages as zh } from "./locales/zh.po";

export type Language = "zh" | "en";
const KEY = "alex-language";

export const language: Language = localStorage.getItem(KEY) === "en" ? "en" : "zh";
/** 日期和数字跟着界面语言走。 */
export const locale = language === "en" ? "en-GB" : "zh-CN";

i18n.loadAndActivate({ locale: language, messages: language === "en" ? en : zh });
document.documentElement.lang = locale;
export { i18n };

/** 语言存在 Alex 里，每台设备打开都一样。和这个浏览器记着的不同就重新载入。 */
export function followLanguage(wanted: Language) {
  if (wanted === language) return;
  localStorage.setItem(KEY, wanted);
  if (localStorage.getItem(KEY) === wanted) window.location.reload();
}
