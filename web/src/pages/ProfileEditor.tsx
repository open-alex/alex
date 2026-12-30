import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft } from "lucide-react";
import { useRef, useState } from "react";
import { Link, useLocation, useParams } from "wouter";
import { api, type KnowledgeEntry } from "@/api/client";
import { blankProfile, profilesApi, type ProfileContent, type ProfileDraft, type ProfileInfo, type ProfileItem, type ProfileModel, type ProfileTool, type ProfileVersion } from "@/api/profiles";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { AlertDialog } from "@/components/affect/dialog-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Select } from "@/components/affect/select-clean";
import { Switch } from "@/components/affect/switch-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { useAvailability } from "@/components/models/availability";
import { formatRelativeTime, harnessDisplayName } from "@/components/models/modelUtils";
import { useAskBeforeLeaving } from "@/lib/leaving";
import { ProfileBot } from "./ProfileBot";
import { Picks, type Choice } from "./ProfilePicks";
import { InGroups, join, quote, useProfiles } from "./ProfilesPage";

const byId = (one: ProfileItem) => one.id;
const byName = (one: ProfileItem) => one.name;
const toolKey = (one: ProfileTool) => `${one.service}\n${one.tool}`;
const toolName = (one: ProfileTool) => `${one.service} · ${one.tool}`;
const modelKey = (one: ProfileModel) => `${one.harness}\n${one.model}`;
const modelName = (one: ProfileModel) => `${harnessDisplayName(one.harness)} · ${one.model || t`默认模型`}`;

function contentOf(p: ProfileContent): ProfileContent {
  return Object.fromEntries(Object.keys(blankProfile).map((key) => [key, p[key as keyof ProfileContent]])) as unknown as ProfileContent;
}

/** 每一项写成一行字，用来说清两版差在哪里。 */
function inWords(c: ProfileContent): [string, string][] {
  return [
    [t`名字`, c.name],
    [t`解决什么`, c.solves],
    [t`不管什么`, c.not_for],
    [t`说话方式和规矩`, c.style],
    [t`技能`, join(c.skills)],
    [t({ message: "工具", context: "几个" }), join(c.tools.map((x) => `${toolName(x)} (${x.changes ? t`会改` : t`只查`})`))],
    [t`仓库`, join(c.repos.map(byName))],
    [t`资料`, join(c.docs.map(byName))],
    [t`代码细节`, c.code_details ? t`可以讲` : t`不讲`],
    [t`等多久没人回答`, t`${c.wait_minutes} 分钟`],
    [t({ message: "设备", context: "导航" }), join(c.devices.map(byName))],
    [t({ message: "模型", context: "导航" }), join(c.models.map(modelName))],
  ];
}

/** 说话方式、工具和资料，不管共用的是哪一半，和谁共用只说一遍。 */
const sharers = (...both: { style_with: ProfileItem[]; sources_with: ProfileItem[] }[]) => [...new Map(both.flatMap((one) => [...one.style_with, ...one.sources_with]).map((p) => [p.id, p])).values()];

/** 改了和谁共用，或者重新勾了变过的资料，各写成一句。 */
function otherChanges(v: ProfileVersion, before: ProfileVersion): string[] {
  const names = (one: ProfileVersion) => one.docs.map(byName).join();
  const same = (a: ProfileItem[], b: ProfileItem[]) => a.map(byId).join() === b.map(byId).join();
  return [
    same(v.style_with, before.style_with) ? "" : v.style_with.length ? t`和${quote(v.style_with)}共用说话方式` : t`说话方式不再共用`,
    names(v) === names(before) && v.docs.map((d) => d.digest).join() !== before.docs.map((d) => d.digest).join() ? t`重新勾了变过的资料` : "",
    same(v.sources_with, before.sources_with) ? "" : v.sources_with.length ? t`和${quote(v.sources_with)}共用工具和资料` : t`工具和资料不再共用`,
  ].filter(Boolean);
}

/** 纠正过的资料换了编号，跟到现在的那一条。 */
function current(entries: KnowledgeEntry[], id: string): string {
  const seen = new Set<string>();
  for (let one = entries.find((e) => e.id === id); one?.status === "superseded" && one.replaced_by && !seen.has(one.id); ) {
    seen.add(one.id);
    id = one.replaced_by;
    one = entries.find((e) => e.id === id);
  }
  return id;
}

/** 能选的都来自现有的页面，这里只负责列出来。 */
function useChoices() {
  const once = { retry: false } as const;
  const services = useQuery({ queryKey: ["connectors"], queryFn: api.connectors, ...once });
  const skills = useQuery({ queryKey: ["managedSkills"], queryFn: api.managedSkills, ...once });
  const repos = useQuery({ queryKey: ["repositoryMap"], queryFn: api.repositoryMap, ...once });
  const docs = useQuery({ queryKey: ["knowledge"], queryFn: api.knowledge, ...once });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, ...once });
  const models = new Map<string, Choice<ProfileModel>>();
  const available = useAvailability(nodes.data ?? []);
  for (const h of available.nodes.flatMap((n) => n.Harnesses ?? [])) {
    const group = harnessDisplayName(h.Harness);
    const list = h.Capabilities?.catalog?.models ?? [];
    for (const m of list.length || h.defaultRemoved ? list : [{ id: "", label: t`默认模型` }]) {
      const value = { harness: h.Harness, model: m.id };
      models.set(modelKey(value), { key: modelKey(value), label: m.label || m.id, group, value });
    }
  }
  const kinds: Record<string, string> = { memory: t`记忆`, archive: t`归档` };
  return {
    entries: docs.data,
    tools: {
      error: services.error?.message,
      choices: services.data && Object.entries(services.data.Items).flatMap(([service, s]) =>
        (s.Tools ?? []).filter((x) => s.Allowed[x.Name]).map((x): Choice<ProfileTool> => {
          const value = { service, tool: x.Name, digest: x.Digest, changes: true };
          return { key: toolKey(value), label: x.Name, group: service, note: join([s.Paused ? t`这个服务暂停着` : "", s.Reads[x.Name] ? t`只读` : t`会改东西，群里不能用`].filter(Boolean)), value };
        })),
    },
    skills: { error: skills.error?.message, choices: skills.data?.library.items.map((s): Choice<string> => ({ key: s.name, label: s.name, note: s.description, value: s.name })) },
    repos: { error: repos.error?.message, choices: repos.data && (repos.data.Groups ?? []).map((g): Choice<ProfileItem> => ({ key: g.ID, label: g.Name, note: g.Remote, value: { id: g.ID, name: g.Name } })) },
    docs: {
      error: docs.error?.message,
      choices: docs.data?.filter((d) => d.status === "active").map((d): Choice<ProfileItem> => ({ key: d.id, label: d.title, group: d.shared ? t`共享` : (kinds[d.kind] ?? t`文档`), value: { id: d.id, name: d.title, digest: d.digest } })),
    },
    devices: { error: nodes.error?.message, choices: nodes.data?.map((n): Choice<ProfileItem> => ({ key: n.ID, label: n.Name, note: n.Status === "online" ? t`在线` : t`离线`, value: { id: n.ID, name: n.Name } })) },
    models: { error: nodes.error?.message, choices: nodes.data && [...models.values()] },
  };
}

function Sharing({ label, value, shared, others, onChange }: { label: string; value: string; shared: ProfileItem[]; others: ProfileInfo[]; onChange: (next: string) => void }) {
  if (others.length === 0) return null;
  const inside = new Set(shared.map(byId));
  return (
    <Select
      aria-label={label}
      size="sm"
      align="end"
      listMinWidth={220}
      value={value}
      onChange={onChange}
      options={[
        shared.length ? { value: "", label: t`和${quote(shared)}共用` } : { value: "", label: t`自己的` },
        ...(shared.length ? [{ value: "own", label: t`分开，改成自己的` }] : []),
        ...others.filter((p) => !inside.has(p.id)).map((p) => ({ value: p.id, label: t`沿用「${p.name}」` })),
      ]}
    />
  );
}

const quiet = "m-0 text-[12px] leading-relaxed text-[var(--ink-3)]";

function Versions({ profile, locked }: { profile: ProfileInfo; locked: boolean }) {
  const qc = useQueryClient();
  const [picked, setPicked] = useState<ProfileVersion>();
  const [open, setOpen] = useState(false);
  const versions = useQuery({ queryKey: ["profiles", "versions", profile.id, profile.revision], queryFn: () => profilesApi.versions(profile.id), retry: false });
  const back = useMutation({
    mutationFn: (v: ProfileVersion) => profilesApi.goBack(profile.id, profile.revision, v.revision),
    onSuccess: (list) => qc.setQueryData(["profiles"], list),
  });
  const list = versions.data ?? [];
  const parted = picked ? sharers(picked, profile) : [];
  const differs = (a: ProfileContent, b: ProfileContent) => inWords(a).map(([name, was], i) => ({ name, was, now: inWords(b)[i][1] })).filter((x) => x.was !== x.now);
  return (
    <Card as="section" aria-label={t`改动记录`}>
      <CardHeader titleAs="h2" title={t`改动记录`} />
      <CardContent>
        {versions.error && <p role="alert" className="m-0 text-[12.5px] text-[var(--danger-fg)]">{versions.error.message}</p>}
        <ol className="m-0 flex max-h-[340px] list-none flex-col divide-y divide-[var(--hairline)] overflow-y-auto p-0">
          {list.map((v, i) => {
            const changed = list[i + 1] ? join([...differs(v, list[i + 1]).map((x) => x.name), ...otherChanges(v, list[i + 1])]) : t`新建`;
            return (
              <li key={v.revision} className="flex items-center gap-2 py-2 text-[12.5px]">
                <div className="min-w-0 flex-1">
                  <div className="font-medium">{t`第 ${v.revision} 版`}<span className="ml-2 font-normal text-[var(--ink-3)]">{formatRelativeTime(v.at)}</span></div>
                  <div className="text-[12px] leading-relaxed text-[var(--ink-3)]">{changed || t`内容没变`}</div>
                </div>
                {i === 0 ? (
                  <span className="shrink-0 text-[12px] text-[var(--ink-3)]">{t`现在这版`}</span>
                ) : (
                  <Button size="sm" variant="secondary" disabled={locked} title={locked ? t`先保存或放弃现在的改动` : undefined} aria-label={t`退回第 ${v.revision} 版`} onClick={() => { back.reset(); setPicked(v); setOpen(true); }}>{t`退回`}</Button>
                )}
              </li>
            );
          })}
        </ol>
      </CardContent>
      <AlertDialog
        open={open}
        onOpenChange={setOpen}
        size="md"
        title={picked ? t`退回第 ${picked.revision} 版？` : ""}
        description={t`只改这一份 profile，算一次新的改动，现在这版还能再退回来。`}
        confirmLabel={t`退回`}
        cancelLabel={t`取消`}
        onConfirm={() => back.mutateAsync(picked!)}
      >
        {parted.length > 0 && <p className="m-0 mb-3 text-[12.5px] font-medium">{t`退回后是自己的一份，不再和${quote(parted)}共用。`}</p>}
        <dl className="m-0 flex flex-col gap-3 text-[12.5px]">
          {picked && differs(picked, profile).map((x) => (
            <div key={x.name} className="flex flex-col gap-0.5">
              <dt className="font-medium">{x.name}</dt>
              <dd className="m-0 break-words text-[var(--ink-3)] line-through">{x.now || t`空着`}</dd>
              <dd className="m-0 break-words">{x.was || t`空着`}</dd>
            </div>
          ))}
          {picked && differs(picked, profile).length === 0 && <div className="text-[var(--ink-3)]">{t`和现在的内容一样。`}</div>}
          {back.error && <div role="alert" className="text-[var(--danger-fg)]">{back.error.message}</div>}
        </dl>
      </AlertDialog>
    </Card>
  );
}

function Remove({ profile }: { profile: ProfileInfo }) {
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const [open, setOpen] = useState(false);
  const remove = useMutation({
    mutationFn: () => profilesApi.remove(profile.id),
    onSuccess: (list) => { navigate("/profiles", { replace: true }); qc.setQueryData(["profiles"], list); },
  });
  const shared = sharers(profile);
  return (
    <>
      <Button className="self-start" size="sm" variant="destructive" onClick={() => { remove.reset(); setOpen(true); }}>{t`删除这份 profile`}</Button>
      <AlertDialog
        open={open}
        onOpenChange={setOpen}
        danger
        size="md"
        title={t`删除「${profile.name}」？`}
        description={t`删了找不回来。`}
        confirmLabel={t`删除`}
        cancelLabel={t`取消`}
        onConfirm={() => remove.mutateAsync()}
      >
        <ul className="m-0 flex list-disc flex-col gap-1.5 pl-5 text-[12.5px] leading-relaxed text-[var(--ink-2)]">
          <li>{t`内容和 ${profile.revision} 版改动记录一起删掉。`}</li>
          {profile.bot && <li>{t`机器人马上断开，不再回话，正在答的也停掉，它的密钥也删掉。`}</li>}
          {profile.bot && <li>{t`飞书里的应用还在，要你自己到开发者后台删。`}</li>}
          {shared.length > 0 && <li>{t`和${quote(shared)}共用的部分留给对方。`}</li>}
          <li>{t`已经有的对话还在。`}</li>
        </ul>
        {remove.error && <p role="alert" className="m-0 mt-3 text-[12.5px] text-[var(--danger-fg)]">{remove.error.message}</p>}
      </AlertDialog>
    </>
  );
}

export function ProfileEditor() {
  const { profileId } = useParams<{ profileId: string }>();
  const profiles = useProfiles();
  const profile = profiles.data?.find((p) => p.id === profileId);
  const isNew = profileId === "new";
  if (!profiles.data || (!profile && !isNew)) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3 px-6 text-center text-[13px] text-[var(--ink-2)]">
        {profiles.error ? <p role="alert" className="m-0">{profiles.error.message}</p> : profiles.data ? <p className="m-0">{t`这份 profile 不在了。`}</p> : <p role="status" className="m-0">{t`正在读取…`}</p>}
        {(profiles.data || profiles.error) && <Link href="/profiles">{t`回到列表`}</Link>}
      </div>
    );
  }
  return <Editor key={profileId} profile={profile} others={profiles.data.filter((p) => p.id !== profileId)} />;
}

/** 浏览器自己的后退拦不住，没保存的改动留在这里，回来还能接着改。 */
const unsaved = new Map<string, ProfileDraft>();

function Editor({ profile, others }: { profile?: ProfileInfo; others: ProfileInfo[] }) {
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const there = useChoices();
  const id = profile?.id ?? "new";
  const [edit, putEdit] = useState(() => unsaved.get(id));
  const setEdit = (next?: ProfileDraft) => { if (next) unsaved.set(id, next); else unsaved.delete(id); putEdit(next); };
  const saved: ProfileDraft = { ...contentOf(profile ?? blankProfile), base: profile?.revision ?? 0, style_of: "", sources_of: "" };
  const v = edit ?? saved;
  const set = (patch: Partial<ProfileDraft>) => { save.reset(); setEdit({ ...v, ...patch }); };
  const save = useMutation({
    mutationFn: async () => {
      const now = new Map(there.docs.choices?.map((c) => [c.key, c.value]));
      const same = (d: ProfileItem) => { const one = there.entries && now.get(current(there.entries, d.id)); return one?.digest === d.digest ? one : undefined; };
      const draft = { ...v, docs: v.docs.map((d) => same(d) ?? d) };
      if (profile) return qc.setQueryData(["profiles"], await profilesApi.save(profile.id, draft));
      const { id } = await profilesApi.create(draft);
      await qc.invalidateQueries({ queryKey: ["profiles"] });
      navigate("/profiles/" + id, { replace: true });
    },
    onSuccess: () => setEdit(undefined),
  });
  const [leaving, setLeaving] = useState(false);
  const go = useRef(() => {});
  useAskBeforeLeaving(!!edit && !save.isPending, (next) => { go.current = next; setLeaving(true); });
  const styleFrom = others.find((p) => p.id === v.style_of);
  const sourcesFrom = others.find((p) => p.id === v.sources_of);
  const style = styleFrom ?? v;
  const sources = sourcesFrom ?? v;
  const styleWith = v.style_of ? [] : (profile?.style_with ?? []);
  const sourcesWith = v.sources_of ? [] : (profile?.sources_with ?? []);
  const wait = Number.isInteger(v.wait_minutes) && v.wait_minutes >= 1 && v.wait_minutes <= 1440;
  // 保存的答复回来之前，列表里可能已经是新的一版，那不是别人改的。
  const stale = !save.isPending && !!edit && !!profile && edit.base !== profile.revision;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="page-head">
        <IconButton label={t`回到列表`} icon={<ArrowLeft className="size-4" strokeWidth={1.75} />} onClick={() => navigate("/profiles")} />
        <h1 className="m-0 min-w-0 flex-1 truncate text-[13.5px] font-semibold">{profile?.name ?? t`新建 profile`}</h1>
        {edit && <span className="shrink-0 text-[12px] text-[var(--ink-3)] max-md:hidden">{t`有改动没保存`}</span>}
        {edit && <Button size="sm" variant="ghost" disabled={save.isPending} onClick={() => { save.reset(); setEdit(undefined); }}>{t`放弃`}</Button>}
        <Button size="sm" variant="primary" disabled={!edit || !v.name.trim() || !wait} loading={save.isPending} onClick={() => save.mutate()}>{t`保存`}</Button>
      </header>
      <div inert={save.isPending} className="page-body">
        <div className="mx-auto flex max-w-[1120px] flex-col gap-4">
          <InGroups />
          {(save.error || stale) && (
            <p role="alert" className="m-0 rounded-xl border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-4 py-2.5 text-[12.5px] text-[var(--danger-fg)]">
              {save.error?.message ?? t`这份 profile 刚刚在别处改过。点「放弃」看最新的，再改一次。`}
            </p>
          )}
          <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,1fr)_340px] lg:grid-rows-[auto_1fr]">
            <div className="flex min-w-0 flex-col gap-4 lg:row-span-2">
              <Card as="section" aria-label={t`它是谁`}>
                <CardHeader titleAs="h2" title={t`它是谁`} />
                <CardContent className="flex flex-col gap-4">
                  <TextField label={t`名字`} hint={t`机器人在飞书里的名字和头像，扫码时再定，以后在飞书里改。`} maxLength={32} value={v.name} onChange={(e) => set({ name: e.target.value })} />
                  <TextArea label={t`解决什么`} hint={t`它照这两栏判断该不该回答。进群时用这一栏介绍自己。`} minRows={2} maxRows={10} value={v.solves} onChange={(e) => set({ solves: e.target.value })} />
                  <TextArea label={t`不管什么`} minRows={2} maxRows={10} value={v.not_for} onChange={(e) => set({ not_for: e.target.value })} />
                </CardContent>
              </Card>
              <Card as="section" aria-label={t`怎么说话`}>
                <CardHeader titleAs="h2" title={t`怎么说话`} action={<Sharing label={t`说话方式用谁的`} value={v.style_of} shared={profile?.style_with ?? []} others={others} onChange={(style_of) => set({ style_of })} />} />
                <CardContent className="flex flex-col gap-4">
                  {styleFrom && <p className={quiet}>{t`保存以后和「${styleFrom.name}」用同一份，改哪边两边都变。`}</p>}
                  {styleWith.length > 0 && <p className={quiet}>{t`和${quote(styleWith)}共用，这里一改，对方也变。`}</p>}
                  <TextArea label={t`说话方式和规矩`} readOnly={!!styleFrom} minRows={3} maxRows={14} value={style.style} onChange={(e) => set({ style: e.target.value })} />
                  <Picks
                    {...there.skills} title={t`技能`} hint={t`群里照这些技能写的做法回答，附带的文件用不上。`} picked={style.skills} readOnly={!!styleFrom} keyOf={(s) => s} nameOf={(s) => s}
                    nothing={<Trans>还没有技能，先到<Link href="/settings?section=skills">设置</Link>里添。</Trans>}
                    onChange={(skills) => set({ skills })}
                  />
                </CardContent>
              </Card>
              <Card as="section" aria-label={t`能用什么`}>
                <CardHeader titleAs="h2" title={t`能用什么`} description={t`它在群里只用得上这里选的，和标成「可对外」的知识。`} action={<Sharing label={t`工具和资料用谁的`} value={v.sources_of} shared={profile?.sources_with ?? []} others={others} onChange={(sources_of) => set({ sources_of })} />} />
                <CardContent className="flex flex-col gap-5">
                  {sourcesFrom && <p className={quiet}>{t`保存以后和「${sourcesFrom.name}」用同一份，改哪边两边都变。`}</p>}
                  {sourcesWith.length > 0 && <p className={quiet}>{t`和${quote(sourcesWith)}共用，这里一改，对方也变。`}</p>}
                  <Picks
                    {...there.tools} title={t({ message: "工具", context: "几个" })} hint={t`只有在 MCP 设置里授权为「只读」、在这里选为「只查」的工具，群里才能用。`}
                    note={t`新选的先算「会改」，群里用不上。确定它只查，选好后把它标成「只查」。`}
                    picked={sources.tools} readOnly={!!sourcesFrom} keyOf={toolKey} nameOf={toolName}
                    nothing={<Trans>还没有允许过的工具，先到<Link href="/settings?section=mcp">设置</Link>里接上服务。</Trans>}
                    stale={(one, now) => (!now ? t`已经不能用了` : now.digest !== one.digest ? t`服务改过它，去掉再选一次` : "")}
                    extra={(one, put) => (
                      <SegmentedControl
                        size="sm" variant="tray" aria-label={t`${one.tool} 查还是改`} value={one.changes ? "changes" : "reads"}
                        onChange={(next) => put({ ...one, changes: next === "changes" })}
                        options={[{ value: "reads", label: t`只查` }, { value: "changes", label: t`会改` }]}
                      />
                    )}
                    onChange={(tools) => set({ tools })}
                  />
                  <Picks
                    {...there.repos} title={t`仓库`} picked={sources.repos} readOnly={!!sourcesFrom} keyOf={byId} nameOf={byName}
                    hint={sources.repos.length > 0 && v.models.length > 0 && v.models.every((m) => m.harness === "codex") ? t`模型只选了 Codex，它在群里看不到仓库。要看仓库，再选上一个 Claude 的模型。` : undefined}
                    nothing={<Trans>还没有仓库，先到<Link href="/repositories">仓库</Link>页找一遍。</Trans>}
                    onChange={(repos) => set({ repos })}
                  />
                  <Picks
                    {...there.docs} title={t`资料`} picked={sources.docs} readOnly={!!sourcesFrom} nameOf={byName}
                    keyOf={(d) => (there.entries ? current(there.entries, d.id) : d.id)}
                    stale={(one, now) => (!now ? t`已经不在了` : now.digest !== one.digest ? t`内容变了，重新勾一次` : "")}
                    extra={(one, put, now) => now && now.digest !== one.digest && <Button size="sm" variant="secondary" aria-label={t`重新勾上 ${one.name}`} onClick={() => put(now)}>{t`重新勾上`}</Button>}
                    nothing={<Trans>还没有资料，先到<Link href="/knowledge">知识库</Link>里添。</Trans>}
                    onChange={(docs) => set({ docs })}
                  />
                </CardContent>
              </Card>
              <Card as="section" aria-label={t`回答的时候`}>
                <CardHeader titleAs="h2" title={t`回答的时候`} />
                <CardContent className="flex flex-col gap-5">
                  <Switch placement="end" size="sm" label={t`可以讲代码细节`} description={t`关着的时候只讲用的人自己会碰到的：页面、命令、结果和规则。源码、函数、表和内部地址不讲，问到了先来问你。`} checked={v.code_details} onChange={(e) => set({ code_details: e.target.checked })} />
                  <TextField
                    label={t`多久没人回答就接`} hint={t`先存着。没人 @ 它也自己接，这一步还没做。`} suffix={t`分钟`} type="number" inputMode="numeric" min={1} max={1440} fieldStyle={{ maxWidth: 220 }}
                    error={wait ? undefined : t`填 1 到 1440`} value={Number.isNaN(v.wait_minutes) ? "" : v.wait_minutes} onChange={(e) => set({ wait_minutes: e.target.valueAsNumber })}
                  />
                </CardContent>
              </Card>
              <Card as="section" aria-label={t`用谁来跑`}>
                <CardHeader titleAs="h2" title={t`用谁来跑`} description={t`在群里回答时用。可以不选，由 Alex 自己挑；选了就只用选中的。`} />
                <CardContent className="flex flex-col gap-5">
                  <Picks {...there.devices} title={t({ message: "设备", context: "导航" })} picked={v.devices} keyOf={byId} nameOf={byName} nothing={t`还没有设备。`} onChange={(devices) => set({ devices })} />
                  <Picks {...there.models} title={t({ message: "模型", context: "导航" })} picked={v.models} keyOf={modelKey} nameOf={modelName} nothing={t`还没有设备报来模型。`} onChange={(models) => set({ models })} />
                </CardContent>
              </Card>
            </div>
            <div className="flex min-w-0 flex-col gap-4 max-lg:order-first">
              {profile ? <ProfileBot profile={profile} /> : (
                <Card as="section" aria-label={t`飞书机器人`}>
                  <CardHeader titleAs="h2" title={t`飞书机器人`} />
                  <CardContent><p className={quiet}>{t`保存以后，在这里扫码建机器人。`}</p></CardContent>
                </Card>
              )}
            </div>
            {profile && (
              <div className="flex min-w-0 flex-col gap-4">
                <Versions profile={profile} locked={!!edit} />
                <Remove profile={profile} />
              </div>
            )}
          </div>
        </div>
      </div>
      <AlertDialog
        open={leaving}
        onOpenChange={setLeaving}
        danger
        title={t`改动还没保存`}
        description={t`现在离开，这些改动就没了。`}
        confirmLabel={t`不保存，离开`}
        cancelLabel={t`留下`}
        onConfirm={() => { setEdit(undefined); go.current(); }}
      />
    </div>
  );
}
