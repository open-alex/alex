import { t } from "@lingui/core/macro";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "wouter";
import { Folder, GitBranch } from "lucide-react";
import { api, type Project } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { directoryKind } from "@/components/ProjectDirectoryBrowser";
import { small } from "@/components/MissionActions";
import { ProjectRecognition } from "./ProjectRecognition";

/** 项目页上的「在哪里做」：仓库和目录列在一起，默认的写明。 */
export function ProjectWhere({ project, edit, make }: { project: Project; edit: () => void; make: () => void }) {
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const [asking, ask] = useState(false);
  const repos = project.repositories ?? [];
  const loose = project.folders.filter((f) => !f.repository_id);
  const leads = repos.find((r) => r.primary)?.id;
  const several = repos.length + loose.length > 1;
  const none = !repos.length && !loose.length;
  const device = (id: string) => nodes.data?.find((n) => n.ID === id)?.Name ?? t`设备不可用`;
  const dir = (f: Project["folders"][number], kind = false) => (
    <div key={f.node_id + f.path} className={small + " break-all"}>
      {device(f.node_id)} · <code>{f.path}</code>{kind && f.vcs !== "none" && <> · {directoryKind(f.vcs)}</>}
    </div>
  );
  const tag = <span className="ml-2 text-[12px] font-normal text-[var(--ink-2)]">{t`默认在这里做`}</span>;
  const row = "flex min-w-0 items-start gap-2.5 border-t border-[var(--hairline)] py-2.5 text-[13px] first:border-t-0";
  return (
    <Card>
      <CardHeader title={t`在哪里做`} action={
        <div className="ax-project-acts">
          <Button size="sm" variant="ghost" onClick={() => ask(true)}>{t`让 Agent 找相关仓库`}</Button>
          {!none && <Button size="sm" variant="secondary" onClick={edit}>{t`添加或调整`}</Button>}
        </div>
      } />
      <CardContent>
        {none && (
          <div className="flex flex-wrap items-center gap-2">
            <p className={small + " min-w-[220px] flex-1"}>{t`还没有目录。每条对话的文件各放各的，建一个就能放在一起。`}</p>
            <Button size="sm" onClick={make}>{t`建目录`}</Button>
            <Button size="sm" variant="secondary" onClick={edit}>{t`用已有的`}</Button>
          </div>
        )}
        {repos.map((r) => (
          <div key={r.id} className={row}>
            <GitBranch size={15} className="mt-0.5 shrink-0 text-[var(--ink-3)]" />
            <div className="min-w-0 flex-1">
              <Link className="break-all font-medium hover:underline" href={"/repositories?repo=" + encodeURIComponent(r.id)}>{r.alias || r.name}</Link>
              {several && r.id === leads && tag}
              <div className={small + " break-all"}>{r.remote || t`本地仓库`}{r.metadata_only && " · " + t`仅资料关联，还不能在那里做`}</div>
              {r.reason && <div className={small}>{t`关联依据 · ${r.reason}`}</div>}
              {project.folders.filter((f) => f.repository_id === r.id).map((f) => dir(f))}
            </div>
          </div>
        ))}
        {loose.map((f) => (
          <div key={f.node_id + f.path} className={row}>
            <Folder size={15} className="mt-0.5 shrink-0 text-[var(--ink-3)]" />
            <div className="min-w-0 flex-1">
              <span className="break-all font-medium">{f.path.split("/").filter(Boolean).pop() || f.path}</span>
              {several && !leads && project.folders[0] === f && tag}
              {dir(f, true)}
            </div>
          </div>
        ))}
      </CardContent>
      {asking && <ProjectRecognition project={project} onClose={() => ask(false)} />}
    </Card>
  );
}
