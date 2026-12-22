import { Link } from "wouter";
import type { ProgressItem } from "@/api/client";
import { clockTime } from "@/lib/workStatus";

/** 等你的事有没有发到飞书。没送到时点一下去渠道页处理。 */
export function OwnerNotice({ notice }: { notice: NonNullable<ProgressItem["notice"]> }) {
  return (
    <span data-owner-notice>
      {notice.failed ? (
        <Link href="/channels" className="text-[var(--attention-fg)] no-underline hover:underline">
          {notice.text}
        </Link>
      ) : (
        notice.text
      )}
      {notice.at && ` ${clockTime(notice.at)}`}
    </span>
  );
}
