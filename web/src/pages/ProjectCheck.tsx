import { t } from "@lingui/core/macro";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Project, type ProjectPolicy } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { Issue, field, small, stack } from "@/components/MissionActions";
import { Reading } from "@/components/Unread";

// How the work of Alex in this project is checked, and what follows. The device has the
// last word: it says which checks it allows in a directory.
export function ProjectCheck({ project }: { project: Project }) {
  const policies = useQuery({ queryKey: ["projectPolicies"], queryFn: api.projectPolicies });
  const saved = policies.data?.find((p) => p.ID === project.id);
  if (!project.folders.some((f) => f.vcs === "git")) return null;
  return (
    <Card>
      <CardHeader
        title={t`自动检查`}
        description={t`Alex 在项目目录里改完文件后，另拿一份干净的副本跑一遍检查，不通过就接着修。`}
      />
      <CardContent>
        {!policies.data ? (
          <Reading of={policies} />
        ) : saved?.check === "regression" ? (
          <p className={small}>{t`这个项目用 Alex 自己的完整回归检查，在设备上登记，不在这里改。`}</p>
        ) : (
          <CheckForm key={project.id + JSON.stringify(saved)} project={project} saved={saved} />
        )}
      </CardContent>
    </Card>
  );
}

function CheckForm({ project, saved }: { project: Project; saved?: ProjectPolicy }) {
  const repos = project.folders.filter((f) => f.vcs === "git");
  const [at, setAt] = useState(() =>
    Math.max(0, repos.findIndex((f) => f.node_id === saved?.node_id && f.path === saved.repository)),
  );
  const [line, setLine] = useState(saved?.check ?? "");
  const [finish, setFinish] = useState(saved?.finish ?? "verify");
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const repo = repos[at];
  const node = nodes.data?.find((n) => n.ID === repo.node_id);
  const name = node?.Name ?? t`这台设备`;
  const online = node?.Status === "online";
  const there = useQuery({
    queryKey: ["projectFolder", repo.node_id, repo.path],
    queryFn: () => api.projectFolder(repo.node_id, repo.path),
    enabled: online,
    retry: false,
  });
  const allowed = there.data?.check;
  const branch = there.data?.branch;
  const check = allowed === "command" ? line.trim() : (allowed ?? "");
  const qc = useQueryClient();
  const save = useMutation({
    mutationFn: (on: boolean) =>
      api.saveProjectPolicy(
        project.id,
        on
          ? { node_id: repo.node_id, repository: repo.path, check, finish, branch: finish === "commit" ? branch : undefined, ci_probe: saved?.ci_probe, default: saved?.default }
          : null,
      ),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["projectPolicies"] }),
  });
  return (
    <div className={stack}>
      <p className="break-words text-[13px]">
        {!saved ? t`没有打开。` : saved.finish === "commit" ? t`已打开：跑「${saved.check}」，通过后提交到 ${saved.branch ?? ""}。` : t`已打开：跑「${saved.check}」，通过后不提交。`}
      </p>
      {repos.length > 1 && (
        <select className={field} aria-label={t`检查哪个目录`} value={at} onChange={(e) => setAt(Number(e.target.value))}>
          {repos.map((f, i) => (
            <option key={f.node_id + f.path} value={i}>
              {nodes.data?.find((n) => n.ID === f.node_id)?.Name} · {f.path}
            </option>
          ))}
        </select>
      )}
      {nodes.data && !online ? (
        <p className={small}>{t`${name} 不在线，连上以后才能改。`}</p>
      ) : !there.data ? (
        there.error ? <Issue error={there.error} /> : <Reading of={there} />
      ) : !allowed ? (
        <p className={small}>{t`${name} 没有登记这个目录，不能自动检查。登记写在那台设备的 workspace-grant.json 里，会同时限定 Alex 在那台设备上能用哪些目录。`}</p>
      ) : (
        <>
          <TextField
            label={t`检查命令`}
            value={allowed === "command" ? line : allowed}
            readOnly={allowed !== "command"}
            maxLength={500}
            onChange={(e) => setLine(e.target.value)}
            placeholder={t`例如 npm ci && npm test`}
            hint={
              allowed === "command"
                ? t`副本里只有仓库里的文件，要装依赖就写进命令。命令能联网，改不了你的目录，也不能推送。要登录的私有源用不了。`
                : t`${name} 只登记了这一种检查。要填自己的命令，把那台设备 workspace-grant.json 里的 verification 改成 command，再重启那台设备上的 Alex。`
            }
          />
          <select className={field} aria-label={t`检查通过后`} value={finish} onChange={(e) => setFinish(e.target.value)}>
            <option value="verify">{t`通过后不提交，留给我看`}</option>
            <option value="commit" disabled={!branch}>
              {branch ? t`通过后提交到 ${branch}，不推送` : t`通过后提交（设备没有登记分支）`}
            </option>
          </select>
        </>
      )}
      <Issue error={save.error} />
      <div className="flex gap-2">
        {allowed && (
          <Button size="sm" disabled={!check || (finish === "commit" && !branch)} loading={save.isPending} onClick={() => save.mutate(true)}>
            {t`保存检查`}
          </Button>
        )}
        {saved && (
          <Button size="sm" variant="secondary" disabled={save.isPending} onClick={() => save.mutate(false)}>
            {t`关闭自动检查`}
          </Button>
        )}
      </div>
    </div>
  );
}
