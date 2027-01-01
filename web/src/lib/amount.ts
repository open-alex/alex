import { locale } from "@/i18n";

const compact = new Intl.NumberFormat(locale, { notation: "compact", maximumFractionDigits: 1 });
const word = (n: number) => compact.formatToParts(n).find((part) => part.type === "compact")?.value.trim() ?? "";
/** 大数照语言来写：23.5 亿、2.4bn。中文的单位和数字之间空一格。 */
export const many = (n: number) => compact.formatToParts(n).map((part) => part.type === "compact" && locale === "zh-CN" ? " " + part.value.trim() : part.value).join("");

const STEPS = locale === "zh-CN" ? [1e8, 1e4] : [1e9, 1e6, 1e3];
/** 一张图上的数共用一个单位，按最大的那个挑。 */
export function unitFor(max: number) {
  const by = STEPS.find((step) => max >= step) ?? 1;
  return { by, word: by === 1 ? "" : word(by) };
}
