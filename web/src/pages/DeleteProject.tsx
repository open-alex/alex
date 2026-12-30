import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useLocation } from "wouter";
import { api, type Project } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { AlertDialog } from "@/components/affect/dialog-clean";
import { Issue } from "@/components/MissionActions";
import { toast } from "@/components/shell/Toast";

/** 删的只是归类。删之前把留下什么、不再有什么说清楚。 */
export function DeleteProject({ project }: { project: Project }) {
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const [open, setOpen] = useState(false);
  const checked = useQuery({ queryKey: ["projectPolicies"], queryFn: api.projectPolicies }).data?.some((p) => p.ID === project.id);
  const remove = useMutation({
    mutationFn: () => api.deleteProject(project.id),
    onSuccess: () => {
      navigate("/projects", { replace: true });
      qc.setQueryData<Project[]>(["projects"], (was) => was?.filter((p) => p.id !== project.id));
      for (const key of ["projects", "projectPolicies", "filing", "missions", "mission", "threads", "thread", "progress"]) void qc.invalidateQueries({ queryKey: [key] });
      toast(t`项目「${project.name}」删掉了，里面的对话和事项都还在`);
    },
  });
  return (
    <>
      <Button size="sm" variant="ghost" onClick={() => { remove.reset(); setOpen(true); }}>{t`删除项目`}</Button>
      <AlertDialog
        open={open}
        onOpenChange={setOpen}
        danger
        size="md"
        title={t`删除项目「${project.name}」？`}
        description={t`删掉的只是这个归类，里面的东西都不删。`}
        confirmLabel={t`删除项目`}
        cancelLabel={t`取消`}
        onConfirm={() => remove.mutateAsync()}
      >
        <ul className="m-0 flex list-disc flex-col gap-1.5 pl-5 text-[13px] leading-relaxed text-[var(--ink-2)]">
          <li>{t`对话都留着，回到「没归项目」。正在跑的接着跑。`}</li>
          <li>{t`事项都留着，不再属于哪个项目。建项目时自动带的「启动」事项没用过的话，一起删掉。`}</li>
          <li>{t`目录和里面的文件不动。`}</li>
          {checked && <li>{t`这个项目的自动检查会停，还没提交的改动留在目录里。`}</li>}
          <li>{t`项目说明和关联了哪些仓库、目录不保留，要用得重新建。`}</li>
        </ul>
        {remove.error && <div className="mt-3"><Issue error={remove.error} /></div>}
      </AlertDialog>
    </>
  );
}
