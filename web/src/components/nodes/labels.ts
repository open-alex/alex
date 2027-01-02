import { t } from "@lingui/core/macro";
import type { NodeInfo } from "@/api/client";

export type Labels = Record<string, string>;

const SYSTEM: Labels = { darwin: "macOS", linux: "Linux", windows: "Windows" };
const MAKER: Labels = { apple: "Apple", nvidia: "NVIDIA", amd: "AMD" };
/** 一个标签照人的说法写。Alex 自己认出来的那几样有固定的叫法，别的照原样。 */
export function labelWord(key: string, value: string): string {
  switch (key) {
    case "os": return SYSTEM[value] ?? value;
    case "arch": return value;
    case "alias": return t`也叫 ${value}`;
    case "gpu": return MAKER[value] ? `${MAKER[value]} GPU` : `gpu=${value}`;
    case "display": return value === "gui" ? t`有桌面` : value === "headless" ? t`无桌面` : `display=${value}`;
    case "browser": return value === "yes" ? t`有浏览器` : `browser=${value}`;
    default: return `${key}=${value}`;
  }
}

/** 先是他自己写的，再是设备自己是什么样的。 */
export const USUAL = ["os", "arch", "gpu", "display", "browser"];
const inOrder = (labels: Labels | null) => Object.entries(labels ?? {}).sort(([a], [b]) => USUAL.indexOf(a) - USUAL.indexOf(b) || a.localeCompare(b));
export type Label = { id: string; key: string; word: string; own: boolean };
export const labelList = (labels: Labels | null): Label[] => inOrder(labels).map(([key, v]) => ({ id: key + "=" + v, key, word: labelWord(key, v), own: !USUAL.includes(key) }));
export const sameLabels = (a: Labels, b: Labels) => Object.keys(a).length === Object.keys(b).length && Object.entries(a).every(([k, v]) => b[k] === v);

/** 清单里那一行写得下的：主机名和设备名说的是一回事，随总台跑的那台另有记号，别名是叫法，都不列。 */
const APART = ["host", "local", "alias"];
export const shownLabels = (n: NodeInfo) => labelList(n.Labels).filter(({ key }) => !APART.includes(key));
