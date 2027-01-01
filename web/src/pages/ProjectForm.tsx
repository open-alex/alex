import { t } from "@lingui/core/macro";
import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useLocation } from "wouter";
import { api, type Project, type ProjectDraft, type RepoSelection } from "@/api/client";
import { HubError } from "@/api/webAccess";
import { Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { AreaField, ChipsField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { useRefreshWork } from "@/components/MissionActions";
import { NewDirectory, useNewDirectory } from "./NewDirectory";
import { ChosenPlaces, PickPlaces, settled, type Places } from "./ProjectPlaces";

export type Where = "new" | "have" | "none";

const Wrong = ({ error }: { error: Error | null }) => error && <Text block role="alert" size="xs" tone="bad" className="break-words">{error.message}</Text>;

function ProjectFields({ name, description, setName, setDescription }: {
  name: string;
  description: string;
  setName: (name: string) => void;
  setDescription: (description: string) => void;
}) {
  return (
    <>
      <TextField name={t`项目名称`} value={name} onChange={setName} placeholder={t`例如，个人学习`} />
      <AreaField name={t`项目说明`} value={description} onChange={setDescription} placeholder={t`这个项目做什么`} note={t`可以不写。Alex 靠它把相关的对话归进来。`} />
    </>
  );
}

export function EditProject({ project, onClose }: { project: Project; onClose: () => void }) {
  const refresh = useRefreshWork();
  const [{ id, revision }] = useState(project);
  const [name, setName] = useState(project.name);
  const [description, setDescription] = useState(project.description);
  const save = useMutation({
    mutationFn: () => api.editProject({ id, revision, name: name.trim(), description: description.trim() }),
    onSuccess: async () => {
      await refresh();
      onClose();
    },
  });
  return (
    <Dialog open hold title={t`编辑项目`} onOpenChange={(open) => { if (!open) onClose(); }}
      foot={<><Button onClick={onClose}>{t`取消`}</Button><Button variant="primary" disabled={!name.trim()} loading={save.isPending} onClick={() => save.mutate()}>{t`保存项目`}</Button></>}>
      <ProjectFields name={name} description={description} setName={setName} setDescription={setDescription} />
      <Wrong error={save.error} />
    </Dialog>
  );
}

/** 新建项目时一起选地方。已有项目调整关联，只往里加，或者核对助理的关联建议。 */
export function ProjectForm({ initial, value: original, proposal, where: first, add: adding = false, onClose }: {
  initial?: RepoSelection[];
  value?: Project;
  proposal?: ProjectDraft;
  where?: Where;
  /** 只往里加，已有的那些不列出来 */
  add?: boolean;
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
      if (!adding) navigate("/projects/" + res.id + (proposal ? "?tab=place" : ""));
    },
  });
  /** 改过什么，上一次没存成的原因就不算数了。 */
  const put = <T,>(set: (value: T) => void) => (value: T) => {
    save.reset();
    set(value);
  };
  const occupied = where === "new" && save.error instanceof HubError && save.error.status === 412;
  const blank = !name.trim() || (where === "new" && !dir.ready) || (!value && where === "have" && !places.repos.length && !places.folders.length);
  const same = adding && where === "have" && !added.length && places.folders.length === value?.folders.length;
  const waiting = changed || (added.length > 0 && !inventory.data);
  return (
    <Dialog open hold onOpenChange={(open) => { if (!open) onClose(); }}
      title={adding ? t`添加仓库或目录` : proposal && value ? t`核对关联建议` : value ? t`在哪里做` : t`新建项目`}
      note={adding ? t`加到「${value?.name ?? ""}」。同一个仓库在几台设备上只算一次。` : value ? value.name : t`没有目录也能用，对话和事项照样归类。`}
      foot={<>
        <Button onClick={onClose}>{t`取消`}</Button>
        <Button variant="primary" disabled={blank || waiting || occupied || same} loading={save.isPending} onClick={() => save.mutate(false)}>
          {where === "new" ? (value ? t`建目录并保存` : t`建目录并创建项目`) : reviewDescription ? t`保存项目` : adding ? t`添加` : value ? t`保存关联` : t`创建项目`}
        </Button>
      </>}>
      {!value && <ProjectFields name={name} description={description} setName={put(setName)} setDescription={put(setDescription)} />}
      {reviewDescription && <AreaField name={t`项目说明`} value={description} onChange={put(setDescription)} note={t`原说明 · ${value.description || t`无`}`} />}
      {proposal && <Text block size="xs" tone="soft">{t`这是助理的关联建议。请核对依据和默认的那个，保存后才生效。`}</Text>}
      {value && <ChosenPlaces places={places} update={put(setPlaces)} fresh={adding ? value : undefined} />}
      <ChipsField name={value ? t`从哪来` : t`在哪里做`} value={where} onChange={put(setWhere)} of={value
        ? [{ value: "have" as Where, label: t`已有的` }, { value: "new" as Where, label: t`新建目录` }]
        : [{ value: "new" as Where, label: t`新建目录` }, { value: "have" as Where, label: t`用已有的` }, { value: "none" as Where, label: t`先不定` }]} />
      {!value && where === "have" && <ChosenPlaces places={places} update={put(setPlaces)} />}
      {where === "new" && <NewDirectory dir={dir} touch={save.reset} />}
      {where === "have" && <PickPlaces name={name} description={description} project={value} places={places} update={put(setPlaces)} />}
      {where === "none" && <Text block size="xs" tone="soft">{t`只用来归类对话和事项。每条对话的文件各放各的，互相看不到。要放在一起时，到项目的「仓库与目录」里建。`}</Text>}
      {changed && <Text block role="alert" size="xs" tone="bad">{t`建议对应的仓库清单已变化，请重新识别。`}</Text>}
      {occupied ? (
        <Flex role="alert" className="justify-between gap-3 rounded-lg bg-fill p-3">
          <Stack className="flex-1"><Text size="xs">{t`已经有这个目录，里面有内容。直接用它不会改动里面的东西，也可以换个名字。`}</Text></Stack>
          <Button loading={save.isPending} onClick={() => save.mutate(true)}>{t`直接用它`}</Button>
        </Flex>
      ) : <Wrong error={save.error || inventory.error} />}
    </Dialog>
  );
}
