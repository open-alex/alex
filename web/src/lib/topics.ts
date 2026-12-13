export type Order = "updated_at" | "created_at";
type Timed = {
  id: string;
  created_at: string;
  updated_at: string;
  last_turn_at?: string | null;
  topic?: string;
  state: string;
  source_channel: string;
  kind: string;
  space_id: string;
};
export function groupByTopic<T extends Timed>(
  threads: T[],
  space: string,
  order: Order,
  pins: string[],
  hidden: Set<string>,
  keep: Set<string>,
) {
  const map = new Map<string, T[]>(),
    archived: T[] = [];
  const tick = (s: T) => Date.parse(s[order]) || 0;
  const cmp = (a: T, b: T) => tick(b) - tick(a) || a.id.localeCompare(b.id);
  for (const s of threads) {
    if (
      s.space_id !== space ||
      s.kind === "main" ||
      hidden.has(s.id) ||
      s.source_channel.startsWith("system:")
    )
      continue;
    if (s.state === "archived" && !keep.has(s.id)) {
      archived.push(s);
      continue;
    }
    const key = s.topic?.trim() || "";
    const group = map.get(key) || [];
    group.push(s);
    map.set(key, group);
  }
  const groups = [...map]
    .map(([name, rows]) => ({ name, rows: rows.sort(cmp), pinned: pins.includes(name) }))
    .sort((a, b) => Number(b.pinned) - Number(a.pinned) || cmp(a.rows[0], b.rows[0]));
  return { groups, archived: archived.sort(cmp) };
}
export function compactTime(iso: string) {
  const date = new Date(iso),
    today = new Date();
  if (!Number.isFinite(+date)) return "暂无";
  if (date.toDateString() === today.toDateString())
    return date.toLocaleTimeString("zh-CN", { hour12: false, hour: "2-digit", minute: "2-digit" });
  today.setDate(today.getDate() - 1);
  return (
    (date.toDateString() === today.toDateString() ? "昨天" : date.getMonth() + 1 + "/" + date.getDate()) +
    " " +
    date.toLocaleTimeString("zh-CN", { hour12: false, hour: "2-digit", minute: "2-digit" })
  );
}
