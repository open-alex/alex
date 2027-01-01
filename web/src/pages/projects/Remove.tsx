import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useLocation } from "wouter";
import { api, type Project } from "@/api/client";
import { Confirm } from "@/components/kit/dialog";
import { Row, Rows } from "@/components/kit/parts";
import { toast } from "@/components/shell/Toast";

/** 删的只是归类。删之前把留下什么、不再有什么说清楚。 */
export function Remove({ project: p, onClose }: { project: Project; onClose: () => void }) {
  const qc = useQueryClient(), [, navigate] = useLocation();
  const checked = useQuery({ queryKey: ["projectPolicies"], queryFn: api.projectPolicies }).data?.some((it) => it.ID === p.id);
  const remove = async () => {
    await api.deleteProject(p.id);
    navigate("/projects", { replace: true });
    qc.setQueryData<Project[]>(["projects"], (was) => was?.filter((it) => it.id !== p.id));
    for (const key of ["projects", "projectPolicies", "filing", "missions", "mission", "threads", "thread", "progress"]) void qc.invalidateQueries({ queryKey: [key] });
    toast(t`项目「${p.name}」删掉了，里面的对话和事项都还在`);
  };
  return (
    <Confirm open danger onOpenChange={(open) => { if (!open) onClose(); }} title={t`删除项目「${p.name}」？`} note={t`删掉的只是这个归类，里面的东西都不删。`} yes={t`删除项目`} onYes={remove}>
      <Rows label={t`删掉以后`}>
        <Row title={t`对话和事项都留着`} note={t`回到「没归项目」，正在跑的接着跑。建项目时自动带的「启动」事项没用过的话，一起删掉。`} />
        <Row title={t`目录和里面的文件不动`} />
        {checked && <Row title={t`自动检查会停`} note={t`还没提交的改动留在目录里。`} />}
        <Row title={t`说明和关联不保留`} note={t`项目说明、关联了哪些仓库和目录，要用得重新建。`} />
      </Rows>
    </Confirm>
  );
}
