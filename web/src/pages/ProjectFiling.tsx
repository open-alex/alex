import { t } from "@lingui/core/macro";
import { useQueryClient } from "@tanstack/react-query";
import { Check, X } from "lucide-react";
import type { Project } from "@/api/client";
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
