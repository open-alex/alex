import { t } from "@lingui/core/macro";
import type { DeskMatter } from "@/api/client";
import { waitTime } from "./workStatus";

type State = DeskMatter["state"];

export function deskNames(): Record<State, string> {
  return { owner: t`等你`, doing: t`在做`, waiting: t`有叫醒`, failed: t`失败`, undelivered: t`未交付`, delivered: t`已交付`, replied: t`已回复`, idle: t`待开始`, unverified: t`未核实上线`, answer_only: t`只是问答` };
}

/** The Hub has already resolved retries, topics and product receipts. */
export function deskGroups(list: DeskMatter[]) {
  const names = deskNames();
  return (Object.keys(names) as State[]).map((state) => ({
    state, name: names[state], items: list.filter((item) => item.state === state),
  }));
}

export function datedReply(text: string, reply?: string, live?: string) {
  return reply && live && Date.parse(reply) < Date.parse(live)
    ? t`上线前的回复 · ${waitTime(reply)}` + " · " + text
    : text;
}

export function deskDetail(item: DeskMatter) {
  return item.state === "delivered" && item.detail
    ? datedReply(item.detail, item.reply_at, item.live_at)
    : item.detail;
}
