/** 同一个模型，各设备的网关给它起的名字不一样：这里叫 claude-opus-5-6，那里叫 px/claude/claude-opus-5-6。
 *  和 Hub 的 model_names.go 是同一套规则，两边用同一份例子核对。 */
export const plainName = (id: string) => id.trim().toLowerCase().split("/").pop()!.replace(/[._]/g, "-");

const wayTo = (id: string) => id.slice(0, id.lastIndexOf("/") + 1);

/** 在一台设备的清单里找这个模型，返回第几个，没有是 -1。原名优先，其次是那台设备平时走的那条路，再其次是最短的。 */
export function nameAmong(ids: string[], usual: string, model: string) {
  const exact = ids.findIndex((id) => id.toLowerCase() === model.trim().toLowerCase());
  if (exact >= 0) return exact;
  let best = -1, rank = 0;
  ids.forEach((id, i) => {
    if (plainName(id) !== plainName(model)) return;
    const r = wayTo(id) === wayTo(usual) ? 0 : id.split("/").length;
    if (best < 0 || r < rank) [best, rank] = [i, r];
  });
  return best;
}
