/** 预览里只要字，不要 Markdown 的记号。 */
export const plain = (md: string) => md
  .replace(/^\s*```.*$/gm, "").replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1").replace(/^\s*(?:#{1,6}|>|[-*+]|\d+\.)\s+/gm, "")
  .replace(/^\s*\|?[\s:|-]+\|\s*$/gm, "").replace(/\s*\|\s*/g, " ").replace(/\*\*|__|`/g, "").replace(/\s+/g, " ").trim();
