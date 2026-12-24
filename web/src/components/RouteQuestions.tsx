import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronDown, ChevronRight, CircleHelp } from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import { api, type RouteQuestion, type SendChatResult } from "@/api/client";
import { Button } from "@/components/affect/button-clean";

/** Alex 没听准的话都留在这里，刷新、换设备都还在，选了才办。只有最近一句摊开，早先的收成一行。 */
export function RouteQuestions({ onPicked }: { onPicked: (res: SendChatResult, said: string) => void }) {
  const list = useQuery({ queryKey: ["routeQuestions"], queryFn: api.routeQuestions }).data ?? [];
  const [open, setOpen] = useState(false);
  const Icon = open ? ChevronDown : ChevronRight;
  return (
    <>
      {list.slice(0, open ? undefined : 1).map((q) => <Question key={q.id} q={q} onPicked={onPicked} />)}
      {list.length > 1 && (
        <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} data-more-questions
          className="-mt-3 inline-flex items-center gap-1 self-start rounded-md px-2 py-1 text-[12.5px] text-[var(--ink-2)] hover:bg-[var(--fill)] hover:text-[var(--ink)] pointer-coarse:py-2.5">
          <Icon className="size-3.5 shrink-0" strokeWidth={1.75} />
          {open ? t`收起早先没听准的` : t`还有 ${list.length - 1} 句没听准`}
        </button>
      )}
    </>
  );
}

function Question({ q, onPicked }: { q: RouteQuestion; onPicked: (res: SendChatResult, said: string) => void }) {
  const qc = useQueryClient();
  const box = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    box.current?.scrollIntoView({ block: "nearest" });
  }, []);
  const pick = useMutation({
    mutationFn: (choice: string) => api.pickRoute(q.id, choice),
    onSuccess: (res) => {
      if (res.route_action !== "dropped") onPicked(res, q.said);
    },
    onSettled: () => {
      for (const key of ["routeQuestions", "threads", "status"]) void qc.invalidateQueries({ queryKey: [key] });
    },
  });
  return (
    <section ref={box} aria-label={t`没听准：${q.said}`} data-route-question className="flex items-start gap-2.5 rounded-xl border border-[var(--attention)]/35 bg-[var(--attention-soft)] px-4 py-3 text-[13px]">
      <CircleHelp className="mt-0.5 size-4 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
      <div className="min-w-0 flex-1">
        <p className="m-0 line-clamp-3 break-words font-medium text-[var(--ink)]">「{q.said}」</p>
        <p className="mt-1 mb-2.5 text-[12.5px] text-[var(--ink-2)]">{q.text}</p>
        <div className="flex flex-wrap gap-2">
          {q.options.map((o) => (
            <Button key={o.choice} variant="secondary" size="sm" disabled={pick.isPending} loading={pick.isPending && pick.variables === o.choice} onClick={() => pick.mutate(o.choice)}>
              {o.label}
            </Button>
          ))}
          <Button variant="ghost" size="sm" disabled={pick.isPending} onClick={() => pick.mutate("")}>{t`不发了`}</Button>
        </div>
        {pick.isError && <p role="alert" className="mt-2 mb-0 text-[12px] text-[var(--danger-fg)]">{pick.error.message}</p>}
      </div>
    </section>
  );
}
