import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState } from "react";
import { api, type RouteQuestion, type SendChatResult } from "@/api/client";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";

/** Alex 没听准的话都留在这里，刷新、换设备都还在，选了才办。只有最近一句摊开，早先的收成一行；本人接着说了别的，最近这句也收起。 */
export function RouteQuestions({ onPicked }: { onPicked: (res: SendChatResult, said: string) => void }) {
  const list = useQuery({ queryKey: ["routeQuestions"], queryFn: api.routeQuestions }).data ?? [];
  const [open, setOpen] = useState(false);
  const shown = open ? list.length : list.length > 0 && !list[0].passed ? 1 : 0;
  const folded = list.length - shown;
  const said = list[0]?.said ?? "";
  return (
    <>
      {list.slice(0, shown).map((q) => <Question key={q.id} q={q} onPicked={onPicked} />)}
      {(folded > 0 || (open && (list.length > 1 || list[0]?.passed))) && (
        <div className="companion-vrow">
          <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} data-more-questions className="act-line">
            <span className="act-ico"><Icon name="chat" className="" /></span>
            <span className="act-title">{open ? t`收起早先没听准的` : shown ? t`还有 ${folded} 句没听准` : folded === 1 ? t`有一句没听准：「${said}」` : t`有 ${folded} 句没听准`}</span>
            <Icon name="chev" className="xs chv" />
          </button>
        </div>
      )}
    </>
  );
}

function Question({ q, onPicked }: { q: RouteQuestion; onPicked: (res: SendChatResult, said: string) => void }) {
  const qc = useQueryClient();
  const box = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    box.current?.scrollIntoView({ block: "nearest" });
  }, []);
  const pick = useMutation({
    mutationFn: (choice: string | { part: number; to: string }) => typeof choice === "string"
      ? api.pickRoute(q.id, choice, q.revision)
      : api.pickRoute(q.id, "change_part", q.revision, choice),
    onSuccess: (res, input) => {
      if (typeof input !== "string" && res.asking) {
        const updated = res.asking;
        qc.setQueryData<RouteQuestion[]>(["routeQuestions"], (list) => list?.map((item) => item.id === updated.id ? updated : item));
      } else if (res.route_action !== "dropped") onPicked(res, q.said);
    },
    onSettled: () => {
      for (const key of ["routeQuestions", "threads", "status", "timeline"]) void qc.invalidateQueries({ queryKey: [key] });
    },
  });
  const busy = pick.isPending;
  const split = q.parts?.length;
  const pending = q.parts?.some((part) => part.sent);
  return (
    <div ref={box} role="region" aria-label={split ? t`分开做吗？${q.said}` : t`没听准：${q.said}`} data-route-question className="companion-vrow">
      <article className="companion-msg is-companion">
        <div className="companion-msg-companion-col">
          <div className="companion-msg-companion-lead">
            <div className="companion-msg-overline hm-over"><span className="hm-ansof"><Icon name="reply" className="xs" /><span className="ell">「{q.said}」</span></span></div>
            <div className="companion-msg-row is-companion"><div className="companion-msg-bubble" data-intent="question"><div className="companion-msg-body prose-a"><div className="md"><p>{q.text}</p>
              {split && <ol>
                {q.parts!.map((part, i) => {
                  const other = q.parts![1 - i].choice.replace(/^stop_/, "say_");
                  const options = q.destinations?.filter((o) => o.choice === "say_new" || o.choice !== other) ?? [];
                  const current = options.some((o) => o.choice === part.choice);
                  const canChange = !part.sent && !part.choice.startsWith("stop_") && options.some((o) => o.choice !== part.choice);
                  const number = i + 1;
                  return <li key={i}>
                    <span data-split-part className="whitespace-pre-wrap break-words">{part.text}</span>
                    {canChange ? (
                      <select aria-label={t`第 ${number} 件的去向`} value={part.choice} disabled={busy}
                        title={part.label}
                        className="my-1 block min-h-9 max-sm:min-h-[40px] max-sm:text-[16px] w-full min-w-0 max-w-full truncate rounded-lg border border-[var(--border)] bg-[var(--surface)] px-2 text-[13px] text-[var(--ink)]"
                        onChange={(e) => pick.mutate({ part: number, to: e.target.value })}>
                        {!current && <option value={part.choice} disabled>{part.label}</option>}
                        {options.map((o) => <option key={o.choice} value={o.choice}>{o.label}</option>)}
                      </select>
                    ) : <div className="hm-sub">{part.sent && t`已发送 · `}{part.label}</div>}
                  </li>;
                })}
              </ol>}
            </div></div></div></div>
          </div>
          <div className="companion-choice-row" role="group" aria-label={t`选一件`}>
            {q.options.map((o) => (
              <button key={o.choice} type="button" className="companion-choice-pill" disabled={busy} aria-pressed={busy && pick.variables === o.choice} onClick={() => pick.mutate(o.choice)}>
                {busy && pick.variables === o.choice && <Spin />}<span>{o.label}</span>
              </button>
            ))}
            <button type="button" className="companion-choice-pill is-alt" disabled={busy} onClick={() => pick.mutate("")}><span>{pending ? t`剩下的不发了` : t`不发了`}</span></button>
          </div>
          {pick.isError && <p role="alert" className="hm-note hm-bad">{pick.error.message}</p>}
        </div>
      </article>
    </div>
  );
}
