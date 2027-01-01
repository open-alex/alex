import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState } from "react";
import { api, type RouteQuestion, type SendChatResult } from "@/api/client";
import { Small } from "@/components/home/Failed";
import { Button, Spinner } from "@/components/kit/button";
import { Pick } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Panel, Row, Rows } from "@/components/kit/parts";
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
  const busy = pick.isPending, pending = q.parts?.some((part) => part.sent);
  const choose = (choice: string) => !busy && pick.mutate(choice);
  return (
    <Stack ref={box} className="kit w-full scroll-mb-4">
      <Panel title={q.text} note={t`你说的：「${q.said}」`} label={q.parts?.length ? t`分开做吗？${q.said}` : t`没听准：${q.said}`} hooks={{ "data-route-question": "" }}
        foot={<Flex wrap role="group" aria-label={t`选一件`} className="gap-1.5">
          {q.parts && q.options.map((o, n) => <Button key={o.choice} variant={n ? "secondary" : "primary"} disabled={busy} loading={busy && pick.variables === o.choice} onClick={() => choose(o.choice)}>{o.label}</Button>)}
          <Button variant="ghost" disabled={busy} loading={busy && pick.variables === ""} onClick={() => choose("")}>{pending ? t`剩下的不发了` : t`不发了`}</Button>
        </Flex>}>
        {q.parts ? <Rows label={t`这句话里的几件事`}>{q.parts.map((_, i) => <PartRow key={i} q={q} i={i} busy={busy} onTurn={(to) => pick.mutate({ part: i + 1, to })} />)}</Rows>
          : <Rows label={t`选一件`}>{q.options.map((o) => <Row key={o.choice} title={o.label} value={busy && pick.variables === o.choice && <Spinner />} onOpen={() => choose(o.choice)} />)}</Rows>}
        {pick.isError && <Small bad>{pick.error.message}</Small>}
      </Panel>
    </Stack>
  );
}

/** 拆开的一件：原话的这一段，交给哪条对话。还没发出去的能改。 */
function PartRow({ q, i, busy, onTurn }: { q: RouteQuestion; i: number; busy: boolean; onTurn: (to: string) => void }) {
  const part = q.parts![i], number = i + 1;
  const other = q.parts![1 - i].choice.replace(/^stop_/, "say_");
  const options = q.destinations?.filter((o) => o.choice === "say_new" || o.choice !== other) ?? [];
  const canChange = !part.sent && !part.choice.startsWith("stop_") && options.some((o) => o.choice !== part.choice);
  const of = options.map((o) => ({ value: o.choice, label: o.label }));
  return (
    <Row title={<Text data-split-part="" className="whitespace-pre-wrap break-words">{part.text}</Text>}
      note={canChange ? undefined : <Text size="xs" tone="soft" data-split-to="">{part.sent && t`已发送 · `}{part.label}</Text>}
      control={[canChange && <Pick label={t`第 ${number} 件的去向`} value={part.choice} disabled={busy} onChange={onTurn}
        of={of.some((o) => o.value === part.choice) ? of : [{ value: part.choice, label: part.label, disabled: true }, ...of]} />]} />
  );
}
