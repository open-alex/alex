import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useLocation } from "wouter";
import { api, type Project } from "@/api/client";
import { AlertDialog } from "@/components/affect/dialog-clean";
import { Select } from "@/components/affect/select-clean";
import { Issue } from "@/components/MissionActions";
import { toast } from "@/components/shell/Toast";

/** 把一个项目整个并进另一个。并之前把什么过去、什么不留说清楚，因为拆不回来。左栏和项目页用的是同一个。 */
export function MergeProject({ project, open, onOpenChange }: { project: Pick<Project, "id" | "name">; open: boolean; onOpenChange: (open: boolean) => void }) {
  const qc = useQueryClient();
  const [pathname, navigate] = useLocation();
  const others = (useQuery({ queryKey: ["projects"], queryFn: api.projects }).data ?? []).filter((p) => p.id !== project.id);
  const checked = useQuery({ queryKey: ["projectPolicies"], queryFn: api.projectPolicies, enabled: open }).data?.some((p) => p.ID === project.id);
  const [picked, pick] = useState("");
  const [missing, setMissing] = useState(false);
  const into = others.find((p) => p.id === picked) ?? (others.length === 1 ? others[0] : undefined);
  const merge = useMutation({
    mutationFn: (to: Project) => api.mergeProject(project.id, to.id),
    onSuccess: (_, to) => {
      onOpenChange(false); // 项目页跟着就换成另一个项目了，这个框等不到自己关
      if (pathname === "/projects/" + project.id) navigate("/projects/" + to.id, { replace: true });
      qc.setQueryData<Project[]>(["projects"], (was) => was?.filter((p) => p.id !== project.id));
      for (const key of ["projects", "projectPolicies", "filing", "missions", "mission", "threads", "thread", "progress", "triggers"]) void qc.invalidateQueries({ queryKey: [key] });
      toast(t`「${project.name}」并进「${to.name}」了`);
    },
  });
  const change = (next: boolean) => {
    if (!next) {
      pick("");
      setMissing(false);
      merge.reset();
    }
    onOpenChange(next);
  };
  return (
    <AlertDialog
      open={open}
      onOpenChange={change}
      size="md"
      title={t`合并项目「${project.name}」`}
      description={t`里面的东西都放进你选的项目，「${project.name}」这个归类就没有了。`}
      confirmLabel={t`合并`}
      cancelLabel={t`取消`}
      onConfirm={() => {
        if (into) return merge.mutateAsync(into);
        setMissing(true);
        return Promise.reject(new Error("no project"));
      }}
    >
      <Select label={t`合并到`} placeholder={t`选一个项目`} value={into?.id ?? null} error={missing && !into ? t`先选合并到哪个项目` : undefined}
        options={others.map((p) => ({ value: p.id, label: p.name }))} onChange={(id) => { pick(id); merge.reset(); }} />
      <ul className="m-0 mt-4 flex list-disc flex-col gap-1.5 pl-5 text-[13px] leading-relaxed text-[var(--ink-2)]">
        <li>{t`对话和事项都过去，正在跑的接着跑。`}</li>
        <li>{t`关联的仓库和目录也过去，文件不动。原来的事项还在原来的目录里做。`}</li>
        {checked && <li>{t`「${project.name}」的自动检查会停，还没提交的改动留在目录里。`}</li>}
        <li>{t`「${project.name}」的名称、说明和颜色不保留。合并以后不能一键拆开。`}</li>
      </ul>
      {merge.error && <div className="mt-3"><Issue error={merge.error} /></div>}
    </AlertDialog>
  );
}
