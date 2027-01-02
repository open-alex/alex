/** 地址栏里写的是网址就去那里，不是就去搜。 */
export function goTo(text: string) {
  const it = text.trim();
  if (/^https?:\/\//i.test(it) || it === "about:blank") return it;
  const host = it.split(/[/?#]/)[0]!;
  const local = /^(localhost|\d{1,3}(\.\d{1,3}){3}|\[[\da-f:]+\])(:\d+)?$/i.test(host);
  if (!/\s/.test(it) && (local || /^[^\s:]+\.[^\s:.]{2,}(:\d+)?$/.test(host))) return (local ? "http://" : "https://") + it;
  return "https://www.google.com/search?q=" + encodeURIComponent(it);
}
/** 平时只写站点和路径，不写前面那截。 */
export const short = (url: string) => (url === "about:blank" ? "" : url.replace(/^https?:\/\/(www\.)?/, "").replace(/\/$/, ""));
