import { i18n } from "@lingui/core";

export type Language = "zh" | "en";
const KEY = "alex-language";

export const language: Language = localStorage.getItem(KEY) === "en" ? "en" : "zh";
/** 日期和数字跟着界面语言走。 */
export const locale = language === "en" ? "en-GB" : "zh-CN";

/** 只取用得到的那一份。页面里写在组件外面的文字，载入时就要知道用哪种语言，所以页面等它到了才载入，见 index.html。 */
export const words = (language === "en" ? import("./locales/en.po") : import("./locales/zh.po"))
  .then(({ messages }) => i18n.loadAndActivate({ locale: language, messages }));
document.documentElement.lang = locale;
export { i18n };

/** 语言存在 Alex 里，每台设备打开都一样。和这个浏览器记着的不同就重新载入。 */
export function followLanguage(wanted: Language) {
  if (wanted === language) return;
  localStorage.setItem(KEY, wanted);
  if (localStorage.getItem(KEY) === wanted) window.location.reload();
}
