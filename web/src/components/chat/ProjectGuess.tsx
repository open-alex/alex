import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { fileIn } from "@/components/shell/useFiling";
import { Filing } from "@/components/topics/TopicMenu";
import { Button } from "@/components/kit/button";

/** 归项目没把握时列最像的几个让他点。点了哪个、点了不归，都记作他自己选的，以后不再问。 */
export function ProjectGuess({ thread, guesses }: { thread: { id: string; title: string }; guesses: { id: string; name: string }[] }) {
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const other = useRef<HTMLButtonElement>(null);
  const file = useMutation({ mutationFn: (to?: { id: string; name: string }) => fileIn(qc, thread, to) });
  return (
    <div data-project-guess role="group" aria-label={t`归到哪个项目？`} className="hm-guess">
      <span className="hm-sub">{t`归到哪个项目？`}</span>
      {guesses.map((p) => <Button key={p.id} size="xs" disabled={file.isPending} title={p.name} onClick={() => file.mutate(p)}><span className="ell">{p.name}</span></Button>)}
      <Button ref={other} variant="ghost" size="xs" aria-haspopup="menu" aria-expanded={open} disabled={file.isPending} onClick={() => setOpen(!open)}>{t`其他…`}</Button>
      <Button variant="ghost" size="xs" disabled={file.isPending} onClick={() => file.mutate(undefined)}>{t`不归项目`}</Button>
      {file.error && <span role="alert" className="hm-note hm-bad">{file.error.message}</span>}
      <Filing open={open} onClose={() => setOpen(false)} anchor={other} thread={thread} />
    </div>
  );
}
