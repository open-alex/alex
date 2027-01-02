import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { api } from "@/api/client";
import { language } from "@/i18n";
import { useUnavailableTiers } from "./availability";

/** The tiers to pick from, those without anybody left in them closed. */
export function useTierOptions() {
  const tiers = useQuery({ queryKey: ["tiers"], queryFn: api.tiers }).data?.tiers ?? [], gone = useUnavailableTiers(tiers);
  const note = (id: string) => language === "en" ? id : undefined;
  return tiers.length
    ? tiers.map((tier) => ({ value: tier.id, label: tier.is_default ? t`${tier.name} · 默认` : tier.name, note: note(tier.id), disabled: gone.has(tier.id) }))
    : [["fast", t`便宜快速`], ["workhorse", t`日常主力`], ["review", t`独立把关`], ["frontier", t`最强推理`]].map(([value, label]) => ({ value, label, note: note(value) }));
}
