import { t } from "@lingui/core/macro";
import { useState } from "react";
import { Link, useLocation } from "wouter";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Check, X } from "lucide-react";
import { api, type Filing, type Project } from "@/api/client";
import { Issue } from "@/components/MissionActions";
import { TextField } from "@/components/affect/text-field-clean";
import { Button } from "@/components/affect/button-clean";
import { closeFiling, filedNews, useFilingNow } from "@/components/shell/filed";

/** 建了项目以后，最近的对话归到哪一步了；归完写一句归进来几条，能撤回。刷新、换一台设备打开都还在。 */
export function ProjectFiling({ project, projects }: { project: Project; projects: Project[] }) {
  const qc = useQueryClient();
  const f = useFilingNow();
  if (!f?.for.includes(project.id)) return null;
  if (f.running) {
    const here = f.moved.filter((one) => one.to === project.id).length;
    return (
      <div className="ax-filing" data-running>
        <span className="ax-filing-spin" aria-hidden="true" />
        <p role="status">{t`正在看最近的对话，和这个项目有关的归进来`}</p>
        <span className="ax-filing-n">{here > 0 ? t`看过 ${f.seen}/${f.of} 条，归进来 ${here} 条` : t`看过 ${f.seen}/${f.of} 条`}</span>
        <i role="progressbar" aria-label={t`看过的对话`} aria-valuemin={0} aria-valuemax={f.of} aria-valuenow={f.seen}><i style={{ transform: `scaleX(${f.of ? f.seen / f.of : 0})` }} /></i>
      </div>
    );
  }
  const { text, ids } = filedNews(f, projects, project.id);
  return (
    <div className="ax-filing">
      <Check size={15} className="ax-filing-done" aria-hidden="true" />
      <p role="status">{text}</p>
      {ids.length > 0 && <Button size="sm" variant="secondary" onClick={() => closeFiling(qc, project.id, ids)}>{t`撤回`}</Button>}
      <button type="button" className="ax-filing-x" aria-label={t`知道了`} title={t`知道了`} onClick={() => void closeFiling(qc, project.id)}><X size={14} /></button>
    </div>
  );
}

/** 项目名单里，正在归的那个旁边转着一个小圈。 */
export function FilingDot({ project }: { project: string }) {
  const f = useFilingNow();
  return f?.running && f.for.includes(project) ? <span className="ax-filing-spin" role="img" aria-label={t`正在归最近的对话`} /> : null;
}

export function ProjectSuggestion() {
  const suggestion = useFilingNow()?.suggestion;
  return suggestion ? <Suggestion key={suggestion.key} suggestion={suggestion} /> : null;
}

function Suggestion({ suggestion }: { suggestion: NonNullable<Filing["suggestion"]> }) {
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const [name, setName] = useState(suggestion.titles[0]);
  const answer = useMutation({
    mutationFn: (create: boolean) => api.answerProjectSuggestion(suggestion.key, create ? name.trim() : undefined),
    onSuccess: ({ id }) => {
      if (id) navigate("/projects/" + id);
    },
    onSettled: () => Promise.all(["filing", "projects", "threads", "thread"].map((key) => qc.invalidateQueries({ queryKey: [key] }))),
  });
  return (
    <section aria-label={t`建议新建项目`} className="mb-5 rounded-xl bg-[var(--fill)] p-4 text-[13px]">
      <h2 className="mb-1 font-semibold">{t`建议新建项目`}</h2>
      <p className="text-[var(--ink-2)]">{t`这两条对话可能属于同一个项目。创建后只归类对话，工作目录不变。`}</p>
      <ul className="my-2 list-disc pl-5">
        {suggestion.threads.map((id, i) => (
          <li key={id}><Link className="text-[var(--working-fg)] hover:underline" href={"/c/" + id}>{suggestion.titles[i]}</Link></li>
        ))}
      </ul>
      <div className="flex flex-wrap items-end gap-2">
        <div className="min-w-0 flex-[1_1_220px]">
          <TextField label={t`项目名称`} value={name} onChange={(e) => setName(e.target.value)} />
        </div>
        <Button disabled={!name.trim() || answer.isPending} onClick={() => answer.mutate(true)}>{t`创建并归入`}</Button>
        <Button variant="ghost" disabled={answer.isPending} onClick={() => answer.mutate(false)}>{t`忽略建议`}</Button>
      </div>
      <Issue error={answer.error} />
    </section>
  );
}
