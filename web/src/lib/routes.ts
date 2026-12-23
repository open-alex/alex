import { t } from "@lingui/core/macro";
/** 这句话去哪儿，是谁定的。 */
export function routedBy(by?: string): string {
  if (by === "rule") return t`按固定规则`;
  if (by === "owner") return t`你指定的`;
  return by ? t`${by} 判断` : "";
}
