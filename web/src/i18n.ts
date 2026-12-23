import { i18n } from "@lingui/core";

export type Language = "zh" | "en";
const KEY = "alex-language";

export const language: Language = localStorage.getItem(KEY) === "en" ? "en" : "zh";
/** 日期和数字跟着界面语言走。 */
export const locale = language === "en" ? "en-GB" : "zh-CN";

/** 在载入页面代码之前调用，这样写在组件外面的文字也是对的。 */
export async function startLanguage() {
  const { messages } = language === "en" ? await import("./locales/en.po") : await import("./locales/zh.po");
  i18n.loadAndActivate({ locale: language, messages });
  document.documentElement.lang = locale;
}

/** 语言存在 Alex 里，每台设备打开都一样。和这个浏览器记着的不同就重新载入。 */
export function followLanguage(wanted: Language) {
  if (wanted === language) return;
  localStorage.setItem(KEY, wanted);
  if (localStorage.getItem(KEY) === wanted) window.location.reload();
}
