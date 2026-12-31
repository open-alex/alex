import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useRef } from "react";
import { api, type OwnerChoice } from "@/api/client";
import { plain } from "@/components/chat/Asks";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Way } from "@/components/home/Need";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { useStill } from "@/lib/useOwnerRows";

/** 拿不准时问他的一个问题，排在问它的那一轮下面。选项已经作为本人的话发出，收起后只留问题和状态。 */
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
  if (!open) {
    const question = plain(c.question);
    return (
      <p ref={told} tabIndex={-1} data-choice={c.id} data-over="" className="hm-way-over hm-sub">
        <Icon name="branch" className="xs" /><span className="ell" title={question}>{question}</span><b>{c.state === "picked" ? t`已选择` : c.note}</b>
        {answer.data?.status_text && <span>{answer.data.status_text}</span>}
      </p>
    );
  }
  const press = (option: number) => {
    pressed.current = true;
    answer.mutate(option);
  };
  return <Asking c={c} busy={busy} which={answer.variables} wrong={answer.error?.message} press={press} />;
}

/** 还等着他选的。别的对话在写字，线会带着这张卡走：刚挪动过的那一会儿不收点击，免得按到旁边那个。 */
function Asking({ c, busy, which, wrong, press }: { c: OwnerChoice; busy: boolean; which?: number; wrong?: string; press: (option: number) => void }) {
  const box = useRef<HTMLDivElement>(null);
  const { still, early, guard } = useStill(box), off = busy || !still(c.id);
  return (
    <div ref={box} onClickCapture={guard} className="hm-ask-at">
      <section data-row={c.id} data-choice={c.id} className="companion-panel-card is-attention hm-card hm-ask" aria-label={t`等你选：${c.question}`}>
        <div className="md hm-c hm-way-q"><MarkdownMessage content={c.question} /></div>
        <div data-choices className="hm-acts hm-ways">
          {c.options.map((o, i) => <Way key={o.name} label={o.name} result={o.result} recommended={o.recommended} busy={busy && which === i} off={off} run={() => press(i)} />)}
          {/* 提示写在「先放着」旁边，不占地方：卡要是跟着变高，又算挪了一次。 */}
          <div className="hm-ways-end">
            <button type="button" className="btn sm ghost" aria-disabled={off || undefined} onClick={() => !off && press(-1)}>{busy && which === -1 && <Spin />}{t`先放着`}</button>
            {early === c.id && !busy && <span role="status" data-early className="hm-early">{t`清单刚变过，这一下没算，请再按一次`}</span>}
          </div>
        </div>
        {wrong && !busy && <p role="alert" className="hm-note hm-bad">{wrong}</p>}
      </section>
    </div>
  );
}
