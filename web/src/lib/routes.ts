/** 这句话去哪儿，是谁定的。 */
export function routedBy(by?: string): string {
  if (by === "rule") return "按固定规则";
  if (by === "owner") return "你指定的";
  return by ? `${by} 判断` : "";
}
