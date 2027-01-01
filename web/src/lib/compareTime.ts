// Date.parse rounds to milliseconds, but two events can arrive in the same ms.
export function compareTime(a?: string, b?: string) {
  if (!a || !b) return 0;
  const ms = Date.parse(a) - Date.parse(b);
  if (ms !== 0) return ms;
  const ns = (s: string) => Number((s.match(/\.(\d+)/)?.[1] ?? "").padEnd(9, "0"));
  return ns(a) - ns(b);
}
