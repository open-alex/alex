import type { RouteRecord } from "@/api/client";
import { t } from "@lingui/core/macro";
/** 这句话去哪儿，是谁定的。 */
export function routedBy(by?: string): string {
  if (by === "rule") return t`按固定规则`;
  if (by === "owner") return t`你指定的`;
  return by ? t`${by} 判断` : "";
}

export const CHOICES: Record<string, string> = {
  split: t`分开做`, say: t`接着说`, say_new: t`新开一条`, stop: t`停掉`, stop_all: t`全部停下`, overall: t`看全部进度`, recap: t`说说做过哪些事`, chat: t`放进闲聊`, unclear: t`没听准要停哪件`, which: t`没说是哪件`, quote: t`没认出引用的是哪件`, dropped: t`你没发`,
};

export function routeExplanation({ classification: c, ms }: RouteRecord) {
  if (!c) return "";
  const reason: Record<string, string> = {
    off: t`分类器未开启`, empty: t`未配置分类器`, attachments: t`带附件，跳过分类器`,
    cooldown: t`分类器暂时停用`, timeout: t`分类器超时`, error: t`分类器出错`,
    unsure: t`把握不足`, split: t`包含多件事`,
  };
  return [
    c.asked ? t`已询问分类器` : t`未询问分类器`, c.model,
    c.choice === "say_new" ? t`新事` : c.choice && CHOICES[c.choice],
    c.choice && t`把握 ${Math.round(c.sure * 100)}%`,
    c.asked && (ms ? t`${ms} 毫秒` : t`不足 1 毫秒`), reason[c.reason],
    c.reason !== "direct" && t`交给总台`,
  ].filter(Boolean).join(" · ");
}
