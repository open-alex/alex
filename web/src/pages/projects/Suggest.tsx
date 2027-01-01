import { t } from "@lingui/core/macro";
import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useLocation } from "wouter";
import { api, type Filing } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { TextField } from "@/components/kit/form";
import { Group, Row, Rows } from "@/components/kit/parts";
import { useFilingNow } from "@/components/shell/filed";
import { useDoing } from "@/components/kit/useDoing";

/** 有几条对话像是同一个项目。要本人点了才建。 */
export function Suggested() {
  const suggestion = useFilingNow()?.suggestion;
  return suggestion ? <Suggestion key={suggestion.key} of={suggestion} /> : null;
}

function Suggestion({ of: s }: { of: NonNullable<Filing["suggestion"]> }) {
  const qc = useQueryClient(), [, navigate] = useLocation(), { busy, doing, run } = useDoing();
  const [open, setOpen] = useState(false), [name, setName] = useState(s.titles[0]!);
  const answer = (create: boolean) => run(async () => {
    try {
      const { id } = await api.answerProjectSuggestion(s.key, create ? name.trim() : undefined);
      if (id) navigate("/projects/" + id);
    } finally {
      await Promise.all(["filing", "projects", "threads", "thread"].map((key) => qc.invalidateQueries({ queryKey: [key] })));
    }
  }, undefined, create ? "yes" : "no");
  return (
    <Group name={t`建议`} count={1}>
      <Row hooks={{ "data-suggestion": true }} title={s.titles[0]!} note={t`${s.threads.length} 条对话像是同一个项目`}
        control={[<Button key="new" onClick={() => setOpen(true)}>{t`新建`}</Button>]} menu={[{ label: t`忽略建议`, disabled: busy, onSelect: () => answer(false) }]} />
      <Dialog open={open} onOpenChange={setOpen} title={t`建议新建项目`} note={t`这几条对话可能属于同一个项目。创建后只归类对话，工作目录不变。`}
        foot={<><Button variant="ghost" className="sm:mr-auto sm:-ml-2" loading={doing === "no"} disabled={busy} onClick={() => answer(false)}>{t`忽略建议`}</Button><Button variant="primary" loading={doing === "yes"} disabled={!name.trim() || busy} onClick={() => answer(true)}>{t`创建并归入`}</Button></>}>
        <TextField name={t`项目名称`} value={name} onChange={setName} />
        <Rows label={t`会归进来的对话`}>{s.threads.map((id, i) => <Row key={id} title={s.titles[i]} leaves onOpen={() => navigate("/c/" + id)} />)}</Rows>
      </Dialog>
    </Group>
  );
}
