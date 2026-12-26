import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { api, type QuotaTold } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { clockTime } from "@/lib/workStatus";

function nameOf({ minutes = 0, for: only }: QuotaTold) {
  const hours = Math.round(minutes / 60);
  const name = hours === 7 * 24 ? t`每周额度` : hours >= 24 ? t`${Math.round(hours / 24)} 天额度` : hours ? t`${hours} 小时额度` : t`额度`;
  return only ? t`${name}（${only}）` : name;
}

/** 只写它报过的。过了恢复时刻还没再报，就说没再报，不当它已经满了。 */
function backAt(q: QuotaTold, now: number) {
  if (!q.resets_at) return t`没报几点恢复`;
  return Date.parse(q.resets_at) > now ? t`${clockTime(q.resets_at)} 恢复` : t`报的是 ${clockTime(q.resets_at)} 恢复，之后没再报`;
}

export function QuotaCard() {
  const quotas = useQuery({ queryKey: ["quotas"], queryFn: api.quotas, refetchInterval: 15000 });
  const rows = quotas.data?.flatMap(({ harness: h, told }) => (told.length ? told : [undefined]).map((q, i) => ({ h, q, i })));
  return (
    <Card data-quotas>
      <CardHeader title={t`账号额度`} description={t`各执行器自己最近一次报的。Codex 每轮都报，Claude Code 多在快用完时才报`} />
      <CardContent>
        {quotas.isError && !rows ? (
          <div role="alert" className="flex items-center gap-3 text-[12.5px]">{t`额度没读到。`}<Button size="sm" onClick={() => void quotas.refetch()}>{t`重试`}</Button></div>
        ) : !rows?.length ? (
          <div className="text-[12.5px] text-[var(--ink-3)]">{rows ? t`没有能用的执行器。` : t`正在读取…`}</div>
        ) : (
          <ul className="m-0 flex list-none flex-col divide-y divide-[var(--hairline)] p-0 text-[12.5px]">
            {rows.map(({ h, q, i }) => (
              <li key={h + q?.name + q?.for} data-quota={h} className="flex flex-wrap items-center gap-x-4 gap-y-1 py-2.5 first:pt-0 last:pb-0">
                <span className="inline-flex w-[132px] shrink-0 items-center gap-2 font-medium max-sm:w-full">
                  {i === 0 && <><ExecutorLogo executor={h} size="xs" variant="glyph" />{HARNESS_DISPLAY[h]?.label ?? h}</>}
                </span>
                {q ? (
                  <>
                    <span className="min-w-[96px] text-[var(--ink-2)] sm:min-w-[168px]">{nameOf(q)}</span>
                    <span className="min-w-[72px] font-medium tabular-nums">{q.used === undefined ? t`没报剩多少` : t`剩 ${Math.max(0, Math.floor(100 - q.used * 100 + 1e-6))}%`}</span>
                    <span className="tabular-nums text-[var(--ink-2)]">{backAt(q, quotas.dataUpdatedAt)}</span>
                    <span className="ml-auto tabular-nums text-[var(--ink-3)] max-sm:ml-0">{t`${clockTime(q.at)} 报的`}</span>
                  </>
                ) : (
                  <span className="text-[var(--ink-3)]">{t`没报过`}</span>
                )}
              </li>
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  );
}
