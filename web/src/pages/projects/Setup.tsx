import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type HandIn, type Project, type ProjectPolicy } from "@/api/client";
import { Button } from "@/components/kit/button";
import { AreaField, ChipsField, PickField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Row, Tag } from "@/components/kit/parts";
import { Reading } from "@/components/Unread";
import { useDoing } from "@/components/kit/useDoing";

export function Setup({ project: p, onEdit, onMerge, onDelete }: { project: Project; onEdit: () => void; onMerge?: () => void; onDelete: () => void }) {
  return (
    <>
      <Sec name={t`名称和说明`} note={t`Alex 靠说明把相关的对话归进来`} acts={<Button onClick={onEdit}>{t`编辑`}</Button>}>
        <Row title={p.name} note={p.description || t`还没有说明`} />
      </Sec>
      <Deliver key={JSON.stringify(p.hand_in)} project={p} />
      <Check project={p} />
      <Sec name={t`整理`}>
        {onMerge && <Row title={t`合并到别的项目`} note={t`对话、事项和仓库都转过去，合并以后不能一键拆开`} control={[<Button key="merge" onClick={onMerge}>{t`合并`}</Button>]} />}
        <Row title={t`删除项目`} note={t`只去掉归类，文件和在跑的任务都保留`} control={[<Button key="delete" onClick={onDelete}>{t`删除`}</Button>]} />
      </Sec>
    </>
  );
}

/** 做完、提交以后去哪。推送和上线只有本人能在这里放行，每一轮开工时告诉执行器。 */
function Deliver({ project: p }: { project: Project }) {
  const qc = useQueryClient(), { busy, run } = useDoing(), was: HandIn = p.hand_in ?? { to: "" };
  const [to, setTo] = useState(was.to), [how, setHow] = useState(was.how ?? "");
  const git = p.folders.some((f) => f.vcs === "git"), next: HandIn = to === "release" ? { to, how: how.trim() } : { to };
  const same = next.to === was.to && (next.how ?? "") === (was.how ?? "");
  const note = {
    "": t`提交留在设备上的仓库里，不推送。做出的东西里写明「没有推送」。`,
    pr: t`推对话自己的分支并开 PR，不推主分支，也不合并。那台设备要能推送这个仓库，推不上去会写明原因。`,
    release: t`提交以后照下面的办法上线，核实后告诉你在哪看。`,
  }[to];
  return (
    <Sec name={t`做完怎么交`} note={t`改完、验证过、提交以后做到哪一步`}>
      <ChipsField name={t`做到`} label={t`做完怎么交`} value={to || "commit"} onChange={(v) => setTo(v === "commit" ? "" : v)} note={note}
        of={[{ value: "commit", label: t`只提交` }, { value: "pr", label: t`推分支开 PR`, disabled: !git, title: git ? undefined : t`项目里有 Git 目录以后才能选` }, { value: "release", label: t`上线` }]} />
      {to === "release" && <AreaField name={t`怎么上线`} value={how} onChange={setHow} maxLength={2000} placeholder={t`例如：合进 main 以后运行 make deploy，再打开首页确认`} note={t`写命令或步骤，也可以写「照仓库里某个文件做」。凭据只写放在哪，不写值。`} />}
      {!same && (
        <Flex className="justify-end px-3 pt-1">
          <Button variant="ghost" disabled={busy} onClick={() => { setTo(was.to); setHow(was.how ?? ""); }}>{t`不改了`}</Button>
          <Button variant="primary" loading={busy} disabled={to === "release" && !next.how} onClick={() => run(async () => {
            await api.saveHandIn(p.id, next);
            await qc.invalidateQueries({ queryKey: ["projects"] });
          }, t`从下一句起照这个交`)}>{t`保存`}</Button>
        </Flex>
      )}
    </Sec>
  );
}

// How the work of Alex in this project is checked, and what follows. The device has the
// last word: it says which checks it allows in a directory.
function Check({ project: p }: { project: Project }) {
  const policies = useQuery({ queryKey: ["projectPolicies"], queryFn: api.projectPolicies }), saved = policies.data?.find((it) => it.ID === p.id);
  const git = p.folders.some((f) => f.vcs === "git");
  return (
    <Sec name={t`自动检查`}>
      {!git ? <Row title={t`还不能自动检查`} note={t`项目里有 Git 目录以后才能打开。在「仓库与目录」里加一个。`} />
        : !policies.data ? <Reading of={policies} />
        : saved?.check === "regression" ? <Row title={t`用专门的检查`} note={t`这个项目用 Alex 自己的完整回归检查，在设备上登记，不在这里改。`} value={<Tag tone="good">{t`已打开`}</Tag>} />
        : <CheckForm key={JSON.stringify(saved)} project={p} saved={saved} />}
    </Sec>
  );
}

function CheckForm({ project, saved }: { project: Project; saved?: ProjectPolicy }) {
  const repos = project.folders.filter((f) => f.vcs === "git"), qc = useQueryClient(), { busy, doing, run } = useDoing();
  const [at, setAt] = useState(() => Math.max(0, repos.findIndex((f) => f.node_id === saved?.node_id && f.path === saved.repository)));
  const [line, setLine] = useState(saved?.check ?? ""), [finish, setFinish] = useState(saved?.finish ?? "verify");
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const repo = repos[at]!, node = nodes.data?.find((n) => n.ID === repo.node_id), name = node?.Name ?? t`这台设备`, online = node?.Status === "online";
  const there = useQuery({ queryKey: ["projectFolder", repo.node_id, repo.path], queryFn: () => api.projectFolder(repo.node_id, repo.path), enabled: online, retry: false });
  const allowed = there.data?.check, branch = there.data?.branch, check = allowed === "command" ? line.trim() : (allowed ?? "");
  const same = !!saved && saved.node_id === repo.node_id && saved.repository === repo.path && saved.check === check && saved.finish === finish;
  const save = (on: boolean) => run(async () => {
    await api.saveProjectPolicy(project.id, on ? { node_id: repo.node_id, repository: repo.path, check, finish, branch: finish === "commit" ? branch : undefined, ci_probe: saved?.ci_probe, default: saved?.default } : null);
    await qc.invalidateQueries({ queryKey: ["projectPolicies"] });
  }, on ? t`自动检查打开了` : t`自动检查关掉了`, on ? "on" : "off");
  return (
    <>
      <Row title={saved ? t`改完文件以后自动检查` : t`没有打开`} value={saved && <Tag tone="good">{t`已打开`}</Tag>}
        note={!saved ? t`打开以后，Alex 在项目目录里改完文件就在一份干净的副本里跑一遍检查，没通过接着修。` : saved.finish === "commit" ? t`跑「${saved.check}」，通过后提交到 ${saved.branch ?? ""}。` : t`跑「${saved.check}」，通过后不提交。`} />
      {repos.length > 1 && <PickField name={t`检查哪个目录`} value={String(at)} onChange={(v) => setAt(Number(v))} of={repos.map((f, i) => ({ value: String(i), label: `${nodes.data?.find((n) => n.ID === f.node_id)?.Name ?? ""} · ${f.path}` }))} />}
      {nodes.data && !online ? <Row title={t`设备不在线`} note={t`${name} 不在线，连上以后才能改。`} />
        : !there.data ? there.error ? <Row title={t`没读到这个目录`} note={<Text size="xs" tone="bad" role="alert">{there.error.message}</Text>} /> : <Flex className="px-3"><Reading of={there} /></Flex>
        : !allowed ? <Row title={t`设备没有授权`} note={<Stack>{t`${name} 没有登记这个目录，不能自动检查。登记写在那台设备的 workspace-grant.json 里，会同时限定 Alex 在那台设备上能用哪些目录。`}</Stack>} />
        : (
          <>
            <TextField name={t`检查命令`} value={allowed === "command" ? line : allowed} readOnly={allowed !== "command"} maxLength={500} onChange={setLine} placeholder={t`例如 npm ci && npm test`}
              note={allowed === "command"
                ? t`副本里只有仓库里的文件，要装依赖就写进命令。命令能联网，改不了你的目录，也不能推送。要登录的私有源用不了。`
                : t`${name} 只登记了这一种检查。要填自己的命令，把那台设备 workspace-grant.json 里的 verification 改成 command，再重启那台设备上的 Alex。`} />
            <ChipsField name={t`通过以后`} value={finish} onChange={setFinish} of={[{ value: "verify", label: t`留给我看` }, { value: "commit", label: branch ? t`提交到 ${branch}` : t`提交`, disabled: !branch }]}
              note={!branch ? t`设备没有登记分支，所以不能自动提交。` : finish === "commit" ? t`只提交，不推送。` : t`不提交，改动留在目录里。`} />
          </>
        )}
      {(allowed || saved) && (
        <Flex className="justify-end px-3 pt-1">
          {saved && <Button variant="ghost" loading={doing === "off"} disabled={busy} onClick={() => save(false)}>{t`关闭自动检查`}</Button>}
          {allowed && <Button variant="primary" disabled={same || !check || (finish === "commit" && !branch)} loading={doing === "on"} onClick={() => save(true)}>{saved ? t`保存检查` : t`打开自动检查`}</Button>}
        </Flex>
      )}
    </>
  );
}
