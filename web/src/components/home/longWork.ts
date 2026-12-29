import { t } from "@lingui/core/macro";
import type { TimelineWhole } from "@/api/client";
import { turnParts } from "@/components/chat/LiveExecutionTimeline";

/** 做了这么久，他多半已经走开了，回来要看的是做到哪儿，不是正在跑哪条命令。 */
const LONG = 120_000;
/** 这么久一点动静都没有，就照实写它没动静，不再拿之前说的那句顶着。 */
const SILENT = 60_000;

/** 它最近说的一句，去掉排版记号。表格和代码念不成一句，不拿来写。 */
export function lastSaid({ before = [], tool_runs, text }: Pick<TimelineWhole, "before" | "tool_runs" | "text">) {
  const { groups, final } = turnParts(tool_runs ?? [], text, true);
  const wrote = [...before.map((part) => part.text), ...groups.map((g) => g.text), final].filter((it) => it?.trim()).at(-1) ?? "";
  let code = false;
  const lines = wrote.split("\n").map((it) => it.trim()).filter((it) => {
    if (/^(```|~~~)/.test(it)) code = !code;
    else if (!code) return it && !/^(\||[-*_=]{3,}$)/.test(it);
    return false;
  });
  return (lines.at(-1) ?? "").replace(/^(#{1,6}|[-*+>]|\d+[.)])\s+/, "").replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1").replace(/\*\*|__|`/g, "");
}

/** 做得久的一件，写明现在在做、它最近说的那一句；没说过、或者很久没动静了，照原来的 doing 写。 */
export function longWork(whole: Parameters<typeof lastSaid>[0], { since, heard, still, doing }: { since: string; heard: number; still: boolean; doing: string }) {
  const now = Date.now(), asked = Date.parse(since);
  if (now - asked < LONG || (still && now - Math.max(asked, heard) >= SILENT)) return doing;
  const said = lastSaid(whole);
  return said ? t`现在在做：${said}` : doing;
}
