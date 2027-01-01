import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useRef } from "react";
import { api, type OwnerChoice } from "@/api/client";
import { plain } from "@/components/chat/Asks";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Button, Spinner } from "@/components/kit/button";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Panel } from "@/components/kit/parts";
import { Icon } from "@/components/look/Icon";
import { Badge } from "@/components/ui/badge";
import { Button as Base } from "@/components/ui/button";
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
    <Stack ref={box} onClickCapture={guard} className="kit w-full outline-none" as="section" data-row={c.id} data-choice={c.id} aria-label={t`等你选：${c.question}`}>
      <Panel title={<MarkdownMessage content={c.question} />} note={t`选完就开始`} tone="warn">
        <Stack data-choices className="gap-1.5">
          {c.options.map((o, i) => (
            <Base key={o.name} variant="ghost" aria-disabled={off || undefined} aria-busy={busy && which === i} onClick={() => !off && press(i)}
              className="hm-way h-auto min-h-10 w-full flex-col items-start gap-0.5 rounded-md bg-fill px-3 py-2 text-left whitespace-normal hover:bg-fill-2 aria-disabled:cursor-default">
              <Flex wrap className="gap-x-2 gap-y-0.5 font-medium">{busy && which === i && <Spinner />}<span className="min-w-0 [overflow-wrap:anywhere]">{o.name}</span>{o.recommended && <Badge variant="secondary" className="rounded-[4px] px-1.5 font-normal">{t`推荐`}</Badge>}</Flex>
              {o.result && <Text size="xs" tone="soft" className="font-normal [overflow-wrap:anywhere]">{o.result}</Text>}
            </Base>
          ))}
          {/* 提示写在「先放着」旁边，不占地方：卡要是跟着变高，又算挪了一次。 */}
          <Flex className="mt-1">
            <Button variant="ghost" className="-ml-2 aria-disabled:cursor-default" aria-disabled={off || undefined} loading={busy && which === -1} onClick={() => !off && press(-1)}>{t`先放着`}</Button>
            {early === c.id && !busy && <Text size="xs" tone="warn" role="status" data-early>{t`清单刚变过，这一下没算，请再按一次`}</Text>}
          </Flex>
        </Stack>
        {wrong && !busy && <Text size="xs" tone="bad" role="alert" block className="mt-2">{wrong}</Text>}
      </Panel>
    </Stack>
  );
}
