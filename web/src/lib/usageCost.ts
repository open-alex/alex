import { t } from "@lingui/core/macro";

// A previous Hub only supplied the amount. Its positive amounts are
// meaningful, but zero can also mean the adapter didn't send a price.
type UsageCost = {
  cost_usd?: number;
  total_cost_usd?: number;
  daily_spend_usd?: number;
  cost_reports?: number;
  runs?: number;
  turns?: number;
  cost_records?: number;
};

export function reportedUSD(usage?: UsageCost): number | undefined {
  const usd = usage?.cost_usd ?? usage?.total_cost_usd ?? usage?.daily_spend_usd;
  if (usd === undefined || !Number.isFinite(usd) || usd < 0) return;
  return usd > 0 || (usage?.cost_reports ?? 0) > 0 ? usd : undefined;
}

export function price(usage?: UsageCost, digits = 4): string {
  const usd = reportedUSD(usage);
  if (usd === undefined) return "—";
  // Rounding a small but positive amount to zero would look like a free run.
  if (usd > 0 && usd < 10 ** -digits) return `<$${(10 ** -digits).toFixed(digits)}`;
  return `$${usd.toFixed(digits)}`;
}

export function coverage(usage?: UsageCost): string {
  const n = usage?.cost_reports;
  // A work row can contain several reports for one turn.
  const total = usage?.runs ?? usage?.cost_records ?? usage?.turns;
  return n && total && n < total ? t`费用已报 ${n}/${total} 条` : "";
}

export function estimate(usage: UsageCost): string {
  if (reportedUSD(usage) === undefined) return "";
  const amount = price(usage, 2);
  return [t`估 ${amount}`, coverage(usage)].filter(Boolean).join(" · ");
}

export function costSuffix(usage?: UsageCost): string {
  return reportedUSD(usage) === undefined ? "" : " · " + [price(usage), coverage(usage)].filter(Boolean).join(" · ");
}

export function costCells(usage: UsageCost): [string, number | string] {
  const usd = reportedUSD(usage);
  const amount = usd === undefined ? "" : usd > 0 && usd < 0.000001 ? String(usd) : usd.toFixed(6);
  return [amount, usage.cost_reports ?? ""];
}
