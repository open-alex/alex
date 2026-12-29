import { t } from "@lingui/core/macro";
import type { DraftLine } from "@/api/meet";
import type { PersonalSettings } from "@/api/client";

/** 画像由这几方面组成。除了最后一个，写的都是这个人是什么样，和最近在忙什么无关。
 *  名字和顺序同 internal/protocol/meet.go 的 Facets。 */
export const FACETS = [
  ["who", "who", t`身份`],
  ["nature", "nature", t`性格`],
  ["deciding", "deciding", t`决策习惯`],
  ["taste", "taste", t`审美`],
  ["craft", "craft", t`技术取向`],
  ["working", "preferences", t`协作与节奏`],
  ["doing", "focus", t`近期关注`],
] as const satisfies readonly (readonly [DraftLine["section"], keyof PersonalSettings, string])[];

export const linesIn = (text?: string) => (text ?? "").split("\n").map((l) => l.trim()).filter(Boolean);

/** 近期关注满一个月就不再带进对话，同 focusLasts。 */
export const stale = (at: string) => !!at && Date.now() - new Date(at + "T00:00").getTime() >= 30 * 86400000;
