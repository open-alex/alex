import { t } from "@lingui/core/macro";
import { ChevronUp, Pause, Play } from "lucide-react";
import { useEffect, useState } from "react";
import type { ThreadGoal } from "@/api/client";
import { Button, Go, IconButton } from "@/components/kit/button";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Mark, Menu } from "@/components/kit/parts";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { formatTokens } from "@/components/models/modelUtils";
import { elapsed } from "@/lib/workStatus";
import { kindOf } from "./kinds";
import { beingChecked, ROUNDS, standing, underWay, useSteer } from "./usePursuit";

const KEPT = "alex-goal-open";
const wasOpen = () => { try { return localStorage.getItem(KEPT) === "1"; } catch { return false; } };
const useNow = () => {
  const [now, setNow] = useState(Date.now);
  useEffect(() => { const tick = window.setInterval(() => setNow(Date.now()), 30_000); return () => window.clearInterval(tick); }, []);
  return now;
};

/** What the conversation is to come to, on top of the box he writes in: how far it is, and the one button that holds it or has it go on. */
export function GoalBar({ of, thread }: { of: ThreadGoal; thread: string }) {
  const { pursuit: p, standards } = of, steer = useSteer(of.mission_id, thread), now = useNow();
  const [open, setOpen] = useState(wasOpen), fold = (to: boolean) => { setOpen(to); try { localStorage.setItem(KEPT, to ? "1" : "0"); } catch { /* it is open here all the same */ } };
  const count = standards?.count ?? 0, total = standards?.total ?? 0, going = underWay(p), at = p && standing(p, total ? count / total : 0), done = p?.state === "reached";
  // That it looks done is said, and asked about, in the conversation right above.
  const line = steer.error?.message ?? (beingChecked(p) ? p!.reason : p && !done && p.state !== "pursuing" ? p.reason || (p.state === "holding" ? t`好了自动接上。` : at!.word) : undefined);
  const page = `/missions/${of.mission_id}?tab=check`;
  return (
    <Collapsible open={open} onOpenChange={fold} asChild>
      <Stack as="section" aria-label={t`这条对话的目标`} className="kit k-goal mx-4 rounded-t-lg bg-raise px-3 max-md:mx-3" data-goal-bar={p?.state ?? "set"}>
        <Flex className="min-h-10">
          <Mark {...at ?? { tone: "calm", dashed: true }} />
          <Text strong className="shrink-0 tabular-nums">{total ? t`目标 ${count}/${total}` : t`目标`}</Text>
          <Text clip tone="soft" className="flex-1" title={of.goal}>{of.goal.split("\n")[0]}</Text>
          {p && <Text size="xs" tone="faint" className="shrink-0 tabular-nums max-md:hidden" data-goal-round={p.round}>{t`第 ${p.round} 轮 · ${elapsed(p.since, now)}`}</Text>}
          {done ? <Go size="xs" variant="secondary" to={page}>{t`去确认`}</Go>
            : going ? <Button size="xs" icon={<Pause />} loading={steer.isPending} onClick={() => steer.mutate({ action: "pause" })}>{t`暂停`}</Button>
            : <Button size="xs" icon={<Play />} loading={steer.isPending} title={p ? undefined : t`一轮轮接着做，到做完或者要你定的时候`} onClick={() => steer.mutate({ action: "resume" })}>{p ? t`继续` : t`一直推到做完`}</Button>}
          <CollapsibleTrigger asChild><IconButton size="xs" label={open ? t`收起目标` : t`展开目标`} icon={<ChevronUp className="transition-transform duration-200 motion-reduce:transition-none in-data-[state=open]:rotate-180" />} /></CollapsibleTrigger>
        </Flex>
        {line && <Text size="xs" tone={steer.error ? "bad" : at?.tone === "warn" ? "warn" : "soft"} role={steer.error ? "alert" : "status"} block className="-mt-1 pb-2 pl-5.5" data-goal-line>{line}</Text>}
        <CollapsibleContent className="overflow-hidden [--radix-accordion-content-height:var(--radix-collapsible-content-height)] data-open:animate-accordion-down data-closed:animate-accordion-up motion-reduce:animate-none">
          <Stack role="list" aria-label={t`完成标准`} className="max-h-[38vh] gap-0.5 overflow-y-auto pb-1 pl-5.5">
            {!total && <Text size="xs" tone="soft" block className="py-1">{going ? t`还没有列完成标准，它会先列出来再往下做。` : t`没有列完成标准。`}</Text>}
            {standards?.items?.map((x) => (
              <Flex key={x.number} role="listitem" className="min-h-7 items-start py-1" data-criterion={x.number} data-proved={!!x.evidence}>
                <span className="flex h-5 items-center"><Mark {...x.evidence ? { tone: "good", value: 1 } : { tone: "calm", dashed: true }} /></span>
                <Text tone={x.evidence ? "soft" : "ink"} className="flex-1 leading-5">{x.text}</Text>
                {x.made?.[0]
                  ? <Go size="xs" className="max-w-[45%] min-w-0 font-normal" to={`/results/${x.made[0].result_id}`}><Text size="xs" tone="faint" className="shrink-0">{kindOf(x.made[0]).name}</Text><Text size="xs" tone="soft" clip>{x.made.length > 1 ? t`${x.made[0].title} 等 ${x.made.length} 样` : x.made[0].title}</Text></Go>
                  : <Text size="xs" tone="faint" className="shrink-0 leading-5">{x.evidence ? t`有证据` : x.lost ? t`证据失效了` : t`还没有证据`}</Text>}
              </Flex>
            ))}
          </Stack>
          <Flex className="k-head pb-1.5 pl-5.5">
            {p && !done && <Menu label={t`多少轮问我一次`} trigger={<Button size="xs" variant="ghost" className="font-normal">{t`满 ${p.limit} 轮问我`}</Button>}
              items={ROUNDS.map((n) => ({ label: t`每 ${n} 轮问我一次`, checked: p.every === n, onSelect: () => steer.mutate({ action: "every", every: n }) }))} />}
            {!!p?.tokens && <Text size="xs" tone="faint" className="tabular-nums" data-goal-used>{t`用了 ${formatTokens(p.tokens)} token`}</Text>}
            <Grow /><Go size="xs" to={page}>{t`目标与验收`}</Go>
          </Flex>
        </CollapsibleContent>
      </Stack>
    </Collapsible>
  );
}
