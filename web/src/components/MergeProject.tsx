import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useLocation } from "wouter";
import { api, type Project } from "@/api/client";
import { Confirm } from "@/components/kit/dialog";
import { PickField } from "@/components/kit/form";
import { Row, Rows } from "@/components/kit/parts";
import { toast } from "@/components/shell/Toast";

/** 把一个项目整个并进另一个。并之前把什么过去、什么不留说清楚，因为拆不回来。左栏和项目页用的是同一个。 */
export function MergeProject({ project, open, onOpenChange }: { project: Pick<Project, "id" | "name">; open: boolean; onOpenChange: (open: boolean) => void }) {
  const qc = useQueryClient();
  const [pathname, navigate] = useLocation();
  const others = (useQuery({ queryKey: ["projects"], queryFn: api.projects }).data ?? []).filter((p) => p.id !== project.id);
  const checked = useQuery({ queryKey: ["projectPolicies"], queryFn: api.projectPolicies, enabled: open }).data?.some((p) => p.ID === project.id);
  const [picked, pick] = useState("");
  const into = others.find((p) => p.id === picked) ?? (others.length === 1 ? others[0] : undefined);
  const merge = async () => {
    await api.mergeProject(project.id, into!.id);
    onOpenChange(false); // 项目页跟着就换成另一个项目了，这个框等不到自己关
    if (pathname === "/projects/" + project.id) navigate("/projects/" + into!.id, { replace: true });
    qc.setQueryData<Project[]>(["projects"], (was) => was?.filter((p) => p.id !== project.id));
    for (const key of ["projects", "projectPolicies", "filing", "missions", "mission", "threads", "thread", "progress", "triggers"]) void qc.invalidateQueries({ queryKey: [key] });
    toast(t`「${project.name}」并进「${into!.name}」了`);
  };
  return (
    <Confirm open={open} onOpenChange={(to) => { if (!to) pick(""); onOpenChange(to); }} title={t`合并项目「${project.name}」`} note={t`里面的东西都放进你选的项目，「${project.name}」这个归类就没有了。`} yes={t`合并`} ready={!!into} onYes={merge}>
      <PickField name={t`合并到`} placeholder={t`选一个项目`} value={into?.id} onChange={pick} of={others.map((p) => ({ value: p.id, label: p.name }))} />
      <Rows label={t`合并以后`}>
        <Row title={t`对话和事项都过去`} note={t`正在跑的接着跑。原来的事项还在原来的目录里做。`} />
        <Row title={t`关联的仓库和目录也过去`} note={t`文件不动。`} />
        {checked && <Row title={t`自动检查会停`} note={t`还没提交的改动留在目录里。`} />}
        <Row title={t`名称、说明和颜色不保留`} note={t`合并以后不能一键拆开。`} />
      </Rows>
    </Confirm>
  );
}
