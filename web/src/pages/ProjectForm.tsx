import { t } from "@lingui/core/macro";
import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useLocation } from "wouter";
import { api, type Project, type ProjectDraft, type RepoSelection } from "@/api/client";
import { HubError } from "@/api/webAccess";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { Issue, small, useRefreshWork } from "@/components/MissionActions";
import { NewDirectory, useNewDirectory } from "./NewDirectory";
import { ChosenPlaces, PickPlaces, settled, type Places } from "./ProjectPlaces";

export type Where = "new" | "have" | "none";

function ProjectFields({ name, description, setName, setDescription }: {
  name: string;
  description: string;
  setName: (name: string) => void;
  setDescription: (description: string) => void;
}) {
  return (
    <>
      <TextField label={t`项目名称`} value={name} onChange={(e) => setName(e.target.value)} placeholder={t`例如，个人学习`} />
      <TextField
        label={t`项目说明`}
        optional
        labels={{ optional: t`可选` }}
        value={description}
        onChange={(e) => setDescription(e.target.value)}
        placeholder={t`这个项目做什么`}
        hint={t`Alex 靠它把相关的对话归进来。`}
      />
    </>
  );
}

export function EditProject({ project, onClose }: { project: Project; onClose: () => void }) {
  const refresh = useRefreshWork();
  const [, navigate] = useLocation();
  const [{ id, revision }] = useState(project);
  const [name, setName] = useState(project.name);
  const [description, setDescription] = useState(project.description);
  const save = useMutation({
    mutationFn: () => api.editProject({ id, revision, name: name.trim(), description: description.trim() }),
    onSuccess: async () => {
      await refresh();
      onClose();
      navigate("/projects/" + id);
    },
  });
  return (
    <Dialog open title={t`编辑项目`} onOpenChange={(open) => { if (!open) onClose(); }}
      footer={<div className="flex justify-end gap-2">
        <Button variant="secondary" onClick={onClose}>{t`取消`}</Button>
        <Button disabled={!name.trim()} loading={save.isPending} onClick={() => save.mutate()}>{t`保存项目`}</Button>
      </div>}>
      <div className="flex min-w-0 flex-col gap-4">
        <ProjectFields name={name} description={description} setName={setName} setDescription={setDescription} />
        <Issue error={save.error} />
      </div>
    </Dialog>
  );
}

/** 新建项目时一起选地方。已有项目只调整关联。 */
export function ProjectForm({ initial, value: original, proposal, where: first, onClose }: {
  initial?: RepoSelection[];
  value?: Project;
  proposal?: ProjectDraft;
  where?: Where;
  onClose: () => void;
}) {
  // 和选中的目录一起保留打开时的版本，后台刷新不能替旧草稿更新版本号。
  const [value] = useState(original);
  const [, navigate] = useLocation();
  const refresh = useRefreshWork();
  const inventory = useQuery({ queryKey: ["repositoryMap"], queryFn: api.repositoryMap, retry: false, gcTime: 0 });
  const [name, setName] = useState(value?.name || proposal?.name || "");
  const [suggested] = useState(proposal?.description?.trim());
  const reviewDescription = !!value && !!suggested && suggested !== value.description;
  const [description, setDescription] = useState(suggested || value?.description || "");
  const [where, setWhere] = useState<Where>(first ?? (value || initial || proposal ? "have" : "new"));
  const existing = value?.repositories ?? [];
  const [places, setPlaces] = useState<Places>(() => {
    const repos = [...existing, ...(initial ?? [])];
    for (const id of proposal?.repository_ids ?? []) {
      if (repos.some((r) => r.id === id)) continue;
      repos.push({ id, alias: inventory.data?.Groups?.find((g) => g.ID === id)?.Name ?? "", primary: false, reason: proposal!.reasons[id] });
    }
    return settled({
      repos: repos.map((r) => ({ ...r, primary: proposal?.primary_id ? r.id === proposal.primary_id : r.primary })),
      folders: value?.folders ?? [],
    });
  });
  const dir = useNewDirectory(name, where === "new");
  const added = places.repos.filter((r) => !existing.some((v) => v.id === r.id && (!v.metadata_only || r.metadata_only)));
  const changed = !!proposal && inventory.data?.State.Revision !== proposal.revision;
  const chosen = !value && where !== "have" ? { repos: [], folders: [] } : places;
  const save = useMutation({
    mutationFn: (reuse: boolean) =>
      api.saveProject({
        id: value?.id || "",
        name: name.trim(),
        description: value && !reviewDescription ? value.description : description.trim(),
        revision: value?.revision,
        repositories: chosen.repos,
        folders: chosen.folders,
        map_revision: inventory.data?.State.Revision,
        repository_ids: chosen.repos.length ? added.map((r) => r.id) : [],
        make: where === "new" ? { ...dir.make, reuse } : undefined,
      }),
    onSuccess: async (res) => {
      await refresh();
      onClose();
      navigate("/projects/" + res.id);
    },
  });
  /** 改过什么，上一次没存成的原因就不算数了。 */
  const put = <T,>(set: (value: T) => void) => (value: T) => {
    save.reset();
    set(value);
  };
  const occupied = where === "new" && save.error instanceof HubError && save.error.status === 412;
  const blank = !name.trim() || (where === "new" && !dir.ready) || (!value && where === "have" && !places.repos.length && !places.folders.length);
  const waiting = changed || (added.length > 0 && !inventory.data);
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={value ? t`在哪里做` : t`新建项目`}
      description={value?.name}
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={onClose}>{t`取消`}</Button>
          <Button disabled={blank || waiting || occupied} loading={save.isPending} onClick={() => save.mutate(false)}>
            {where === "new" ? (value ? t`建目录并保存` : t`建目录并创建项目`) : reviewDescription ? t`保存项目` : value ? t`保存关联` : t`创建项目`}
          </Button>
        </div>
      }
    >
      <div className="flex min-w-0 flex-col gap-4">
        {!value && <ProjectFields name={name} description={description} setName={put(setName)} setDescription={put(setDescription)} />}
        {reviewDescription && (
          <div className="flex min-w-0 flex-col gap-2">
            <p className={small + " whitespace-pre-wrap break-words"}>{t`原说明`} · {value.description || t`无`}</p>
            <TextField label={t`项目说明`} value={description} onChange={(e) => put(setDescription)(e.target.value)} />
          </div>
        )}
        <section className="flex min-w-0 flex-col gap-3" aria-label={t`在哪里做`}>
          {!value && <b className="text-[13px]">{t`在哪里做`}</b>}
          {proposal && <p className="rounded-lg bg-[var(--working-soft)] p-3 text-[13px]">{t`这是助理的关联建议。请核对依据和默认的那个，保存后才生效。`}</p>}
          {value && <ChosenPlaces places={places} update={put(setPlaces)} saved={value} />}
          <SegmentedControl
            aria-label={value ? t`再加一个` : t`在哪里做`}
            variant="tray"
            fullWidth
            value={where}
            onChange={put(setWhere)}
            options={value
              ? [{ value: "have" as Where, label: t`加已有的` }, { value: "new" as Where, label: t`新建目录` }]
              : [{ value: "new" as Where, label: t`新建目录` }, { value: "have" as Where, label: t`用已有的` }, { value: "none" as Where, label: t`先不定` }]}
          />
          {!value && where === "have" && <ChosenPlaces places={places} update={put(setPlaces)} />}
          {where === "new" && <NewDirectory dir={dir} touch={save.reset} />}
          {where === "have" && <PickPlaces name={name} description={description} project={value} places={places} update={put(setPlaces)} />}
          {where === "none" && <p className={small}>{t`只用来归类对话和事项。每条对话的文件各放各的，互相看不到。要放在一起时，到项目页点「建目录」。`}</p>}
        </section>
        {changed && <p role="alert">{t`建议对应的仓库清单已变化，请重新识别。`}</p>}
        {occupied ? (
          <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-[var(--fill)] p-3 text-[13px]">
            <span className="min-w-0 flex-1">{t`已经有这个目录，里面有内容。直接用它不会改动里面的东西，也可以换个名字。`}</span>
            <Button size="sm" variant="secondary" loading={save.isPending} onClick={() => save.mutate(true)}>{t`直接用它`}</Button>
          </div>
        ) : (
          <Issue error={save.error || inventory.error} />
        )}
      </div>
    </Dialog>
  );
}
