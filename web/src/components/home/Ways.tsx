import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useRef } from "react";
import { api, type OwnerChoice } from "@/api/client";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Way } from "@/components/home/Need";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";

/** 拿不准时问他的一个问题，排在问它的那一轮下面。定了以后只留一行：问的什么，怎么定的。 */
export function Ways({ of }: { of: OwnerChoice }) {
  const qc = useQueryClient();
  const told = useRef<HTMLParagraphElement>(null);
  const answer = useMutation({
    mutationFn: async (option: number) => (option < 0 ? { ...(await api.dismissChoice(of.id)), status_text: "" } : api.pickChoice(of.id, option)),
    // 在别处先答了的，也是重读一遍就对了。
    onSettled: () => {
      for (const key of ["timeline", "progress", "thread", "threads"]) void qc.invalidateQueries({ queryKey: [key] });
    },
  });
  const c = of.state === "open" ? (answer.data?.choice ?? of) : of;
  const open = c.state === "open", busy = answer.isPending;
  // 按的那个按钮没了，焦点留在写着结果的地方，不掉回页面开头。
  const pressed = useRef(false);
  useLayoutEffect(() => {
    if (!open && pressed.current && document.activeElement === document.body) told.current?.focus({ preventScroll: true });
  }, [open]);
  if (!open)
    return (
      <p ref={told} tabIndex={-1} data-choice={c.id} data-over="" className="hm-way-over hm-sub">
        <Icon name="branch" className="xs" /><span className="ell" title={c.question}>{c.question}</span><b>{c.note}</b>
        {answer.data?.status_text && <span>{answer.data.status_text}</span>}
      </p>
    );
  const press = (option: number) => {
    pressed.current = true;
    answer.mutate(option);
  };
  return (
    <section data-choice={c.id} className="companion-panel-card is-attention hm-card hm-ask" aria-label={t`等你选：${c.question}`}>
      <div className="md hm-c hm-way-q"><MarkdownMessage content={c.question} /></div>
      <div className="hm-acts hm-ways">
        {c.options.map((o, i) => <Way key={o.name} label={o.name} result={o.result} recommended={o.recommended} busy={busy && answer.variables === i} off={busy} run={() => press(i)} />)}
        <button type="button" className="btn sm ghost" disabled={busy} onClick={() => press(-1)}>{busy && answer.variables === -1 && <Spin />}{t`先放着`}</button>
      </div>
      {answer.isError && <p role="alert" className="hm-note hm-bad">{answer.error.message}</p>}
    </section>
  );
}
