import { t } from "@lingui/core/macro";
import type { DeskMatter } from "@/api/client";
import { waitTime } from "./workStatus";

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
