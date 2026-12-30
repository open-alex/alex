import { t } from "@lingui/core/macro";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Project, type ProjectSpares as Spares } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Issue, field, small, stack } from "@/components/MissionActions";
import { Reading } from "@/components/Unread";

/** 代码只在一台设备上时，让别的设备也能接这个项目的活。 */
export function ProjectSpares({ project }: { project: Project }) {
  const spares = useQuery({
    queryKey: ["projectSpares", project.id],
    queryFn: () => api.projectSpares(project.id),
    // 第一次要把整个仓库取过去，做好了这里自己变。
    refetchInterval: (q) => (q.state.data?.devices.some((d) => d.on && d.online && !d.ready && !d.problem) ? 3000 : false),
  });
  if (!project.folders.some((f) => f.vcs === "git") || spares.data?.able === false) return null;
  return (
    <Card>
      <CardHeader
        title={t`哪些设备能接`}
        description={t`选中的设备可从共享远端取代码。确认是私有仓库且有写权限时，Alex 会自动同步任务分支。其他情况会在对话里说明提交留在哪。`}
      />
      <CardContent>
        {spares.data ? <SparesForm key={project.id + spares.data.branch + spares.data.devices.map((d) => d.id + d.on)} project={project} saved={spares.data} /> : <Reading of={spares} />}
      </CardContent>
    </Card>
  );
}

function SparesForm({ project, saved }: { project: Project; saved: Spares }) {
  const before = saved.devices.filter((d) => d.on).map((d) => d.id);
  const [on, setOn] = useState(before);
  const [branch, setBranch] = useState(saved.branch);
  const qc = useQueryClient();
  const save = useMutation({
    mutationFn: () => api.saveProjectSpares(project.id, on, branch.trim()),
    onSuccess: (now) => qc.setQueryData(["projectSpares", project.id], now),
  });
  const changed = branch.trim() !== saved.branch || on.length !== before.length || on.some((id) => !before.includes(id));
  const state = (d: Spares["devices"][number]) => {
    if (!d.on) return d.online ? "" : t`不在线`;
    if (d.problem) return d.ready ? t`能接活，但代码没更新成：${d.problem}` : t`还不能接：${d.problem}`;
    if (!d.online) return t`不在线`;
    return d.ready ? t`代码备好了` : t`正在准备代码…`;
  };
  return (
    <form className={stack} onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
      <p className={small}>{t`「${saved.name}」在 ${saved.home} 上。选中的设备会留一份代码。`}</p>
      {saved.devices.map((d) => (
        <label key={d.id} className="flex min-w-0 items-start gap-2 text-[13px]">
          <input
            type="checkbox"
            className="mt-0.5 shrink-0"
            checked={on.includes(d.id)}
            onChange={(e) => setOn(e.target.checked ? [...on, d.id] : on.filter((id) => id !== d.id))}
          />
          <span className="min-w-0 flex-1">
            <span className="break-all">{d.name}</span>
            {state(d) && <span className={small + " block break-words"}>{state(d)}</span>}
          </span>
        </label>
      ))}
      <label className="flex min-w-0 flex-col gap-1 text-[13px]">
        {t`从哪个分支开始`}
        <input className={field} value={branch} placeholder={t`仓库的默认分支`} onChange={(e) => setBranch(e.target.value)} />
      </label>
      <Issue error={save.error} />
      <Button type="submit" size="sm" className="self-start" disabled={!changed || save.isPending}>{t`保存`}</Button>
    </form>
  );
}
