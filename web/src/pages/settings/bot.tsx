import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft } from "lucide-react";
import { useRef, useState } from "react";
import { useLocation } from "wouter";
import { blankProfile, profilesApi, type ProfileContent, type ProfileDraft, type ProfileInfo, type ProfileItem, type ProfileVersion } from "@/api/profiles";
import { Button, Jump } from "@/components/kit/button";
import { Confirm, Dialog } from "@/components/kit/dialog";
import { AreaField, Chips, PickField, SwitchField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Detail, Notice, SaveBar, Sec } from "@/components/kit/page";
import { Menu, Row } from "@/components/kit/parts";
import { usePhone } from "@/components/look/Look";
import { formatRelativeTime } from "@/components/models/modelUtils";
import { Reading } from "@/components/Unread";
import { useAskBeforeLeaving } from "@/lib/leaving";
import { byId, byName, current, modelKey, modelName, Picks, toolKey, toolName, useChoices } from "./botPicks";
import { join, quote, State, useProfiles } from "./bots";
import { Trouble } from "./capability";
import { masked, Scan } from "./feishuScan";
import { CannotAnswer, useGroups } from "./groups";

export const BOTS = "/settings?section=bots";
type Shown = { open: boolean; onOpenChange: (open: boolean) => void };
const contentOf = (p: ProfileContent) => Object.fromEntries(Object.keys(blankProfile).map((key) => [key, p[key as keyof ProfileContent]])) as unknown as ProfileContent;

/** Each thing as one line of words, to say how two versions differ. */
const inWords = (c: ProfileContent): [string, string][] => [
  [t`名字`, c.name], [t`解决什么`, c.solves], [t`不管什么`, c.not_for], [t`说话方式和规矩`, c.style], [t`技能`, join(c.skills)],
  [t({ message: "工具", context: "几个" }), join(c.tools.map((x) => toolName(x) + does(x.changes)))], [t`仓库`, join(c.repos.map(byName))], [t`资料`, join(c.docs.map(byName))],
  [t`代码细节`, c.code_details ? t`可以讲` : t`不讲`], [t`等多久没人回答`, t`${c.wait_minutes} 分钟`], [t({ message: "设备", context: "导航" }), join(c.devices.map(byName))], [t({ message: "模型", context: "导航" }), join(c.models.map(modelName))],
];
const does = (changes: boolean) => changes ? t`（会改）` : t`（只查）`;
const differ = (a: ProfileContent, b: ProfileContent) => { const now = inWords(b); return inWords(a).map(([name, was], i) => ({ name, was, now: now[i]![1] })).filter((x) => x.was !== x.now); };
/** Whichever half is shared, each of the others is named once. */
const sharers = (...both: { style_with: ProfileItem[]; sources_with: ProfileItem[] }[]) => [...new Map(both.flatMap((one) => [...one.style_with, ...one.sources_with]).map((p) => [p.id, p])).values()];
/** What is not seen in the words: who it is shared with, and a document that was chosen again after it changed. */
function otherChanges(v: ProfileVersion, before: ProfileVersion) {
  const names = (one: ProfileVersion) => one.docs.map(byName).join(), prints = (one: ProfileVersion) => one.docs.map((d) => d.digest).join(), same = (a: ProfileItem[], b: ProfileItem[]) => a.map(byId).join() === b.map(byId).join();
  return [
    !same(v.style_with, before.style_with) && (v.style_with.length ? t`和${quote(v.style_with)}共用说话方式` : t`说话方式不再共用`),
    names(v) === names(before) && prints(v) !== prints(before) && t`重新勾了变过的资料`,
    !same(v.sources_with, before.sources_with) && (v.sources_with.length ? t`和${quote(v.sources_with)}共用工具和资料` : t`工具和资料不再共用`),
  ].filter((it) => it !== false);
}

/** One profile, at /profiles/<id>. "new" is one that is not kept yet. */
export function BotPage({ id }: { id: string }) {
  const q = useProfiles(), [, go] = useLocation(), profile = q.data?.find((p) => p.id === id);
  if (q.data && (profile || id === "new")) return <Editor key={id} profile={profile} others={q.data.filter((p) => p.id !== id)} />;
  return <Detail title={t({ message: "机器人档案", context: "导航" })}>{q.data ? <Notice title={t`这份机器人档案不在了。`} act={<Button onClick={() => go(BOTS)}>{t`回到列表`}</Button>} /> : <Reading of={q} />}</Detail>;
}

/** The browser's own way back cannot be held up. What was not saved stays here, and is there again when they return. */
const unsaved = new Map<string, ProfileDraft>();

function Editor({ profile, others }: { profile?: ProfileInfo; others: ProfileInfo[] }) {
  const qc = useQueryClient(), [, navigate] = useLocation(), phone = usePhone(), there = useChoices(), groups = useGroups().data, id = profile?.id ?? "new";
  const [edit, putEdit] = useState(() => unsaved.get(id)), setEdit = (next?: ProfileDraft) => { if (next) unsaved.set(id, next); else unsaved.delete(id); putEdit(next); };
  const v = edit ?? { ...contentOf(profile ?? blankProfile), base: profile?.revision ?? 0, style_of: "", sources_of: "" };
  const save = useMutation({
    mutationFn: async () => {
      const now = new Map(there.docs.choices?.map((c) => [c.key, c.value])), same = (d: ProfileItem) => { const one = there.entries && now.get(current(there.entries, d.id)); return one?.digest === d.digest ? one : undefined; };
      const draft = { ...v, docs: v.docs.map((d) => same(d) ?? d) };
      if (profile) return qc.setQueryData(["profiles"], await profilesApi.save(profile.id, draft));
      const made = await profilesApi.create(draft);
      await qc.invalidateQueries({ queryKey: ["profiles"] });
      navigate("/profiles/" + made.id, { replace: true });
    },
    onSuccess: () => setEdit(undefined),
  });
  const set = (patch: Partial<ProfileDraft>) => { save.reset(); setEdit({ ...v, ...patch }); };
  const [leaving, setLeaving] = useState(false), [removing, setRemoving] = useState(false), onward = useRef(() => {});
  useAskBeforeLeaving(!!edit && !save.isPending, (next) => { onward.current = next; setLeaving(true); });
  const styleFrom = others.find((p) => p.id === v.style_of), sourcesFrom = others.find((p) => p.id === v.sources_of), style = styleFrom ?? v, sources = sourcesFrom ?? v;
  const name = profile?.name ?? t`新建机器人档案`, fine = Number.isInteger(v.wait_minutes) && v.wait_minutes >= 1 && v.wait_minutes <= 1440;
  // While the answer to saving is on its way the list may have the new version already. Nobody else made that one.
  const stale = !save.isPending && !!edit && !!profile && edit.base !== profile.revision, wrong = save.error?.message ?? (stale ? t`这份机器人档案刚刚在别处改过。点「放弃」看最新的，再改一次。` : "");
  return (
    <Detail title={name} acts={<>{!phone && <Button variant="ghost" icon={<ArrowLeft />} onClick={() => navigate(BOTS)}>{t`回到列表`}</Button>}{profile && <Menu label={t`${name}，更多操作`} items={[{ label: t`删除这份机器人档案`, danger: true, onSelect: () => setRemoving(true) }]} />}</>}>
      <Stack inert={save.isPending} className="gap-8">
        {profile && groups && <CannotAnswer of={groups} />}
        {profile && <TheBot profile={profile} />}
        <Sec name={t`它是谁`}>
          <TextField name={t`名字`} note={t`机器人在飞书里的名字和头像，扫码时再定，以后在飞书里改。`} maxLength={32} value={v.name} onChange={(name) => set({ name })} />
          <AreaField name={t`解决什么`} note={t`它照这两栏判断该不该回答。进群时用这一栏介绍自己。`} value={v.solves} onChange={(solves) => set({ solves })} />
          <AreaField name={t`不管什么`} value={v.not_for} onChange={(not_for) => set({ not_for })} />
        </Sec>
        <Sec name={t`怎么说话`}>
          <Sharing name={t`说话方式用谁的`} value={v.style_of} shared={profile?.style_with ?? []} others={others} onChange={(style_of) => set({ style_of })} />
          <AreaField name={t`说话方式和规矩`} readOnly={!!styleFrom} rows={4} value={style.style} onChange={(to) => set({ style: to })} />
          <Picks {...there.skills} name={t`技能`} hint={t`群里照这些技能写的做法回答，附带的文件用不上。`} picked={style.skills} readOnly={!!styleFrom} keyOf={(s) => s} nameOf={(s) => s} onChange={(skills) => set({ skills })}
            nothing={<Trans>还没有技能，先到<Jump to="/settings?section=skills">技能</Jump>里添。</Trans>} />
        </Sec>
        <Sec name={t`能用什么`} note={t`它在群里只用得上这里选的，和标成「可对外」的知识。`}>
          <Sharing name={t`工具和资料用谁的`} value={v.sources_of} shared={profile?.sources_with ?? []} others={others} onChange={(sources_of) => set({ sources_of })} />
          <Picks {...there.tools} name={t({ message: "工具", context: "几个" })} hint={t`只有在 MCP 服务里授权为「只读」、在这里选为「只查」的工具，群里才能用。`} note={t`新选的先算「会改」，群里用不上。确定它只查，选好后把它标成「只查」。`}
            picked={sources.tools} readOnly={!!sourcesFrom} keyOf={toolKey} nameOf={toolName} word={(one) => does(one.changes)} onChange={(tools) => set({ tools })}
            nothing={<Trans>还没有允许过的工具，先到<Jump to="/settings?section=mcp">MCP 服务</Jump>里接上。</Trans>} stale={(one, now) => !now ? t`已经不能用了` : now.digest !== one.digest ? t`服务改过它，去掉再选一次` : ""}
            extra={(one, put) => <Chips label={t`${one.tool} 查还是改`} value={one.changes ? "changes" : "reads"} onChange={(to) => put({ ...one, changes: to === "changes" })} of={[{ value: "reads", label: t`只查` }, { value: "changes", label: t`会改` }]} />} />
          <Picks {...there.repos} name={t`仓库`} picked={sources.repos} readOnly={!!sourcesFrom} keyOf={byId} nameOf={byName} onChange={(repos) => set({ repos })}
            hint={sources.repos.length > 0 && v.models.length > 0 && v.models.every((m) => m.harness === "codex") ? t`模型只选了 Codex，它在群里看不到仓库。要看仓库，再选上一个 Claude 的模型。` : undefined}
            nothing={<Trans>还没有仓库，先到<Jump to="/nodes?view=repo">仓库</Jump>里找一遍。</Trans>} />
          <Picks {...there.docs} name={t`资料`} picked={sources.docs} readOnly={!!sourcesFrom} nameOf={byName} keyOf={(d) => there.entries ? current(there.entries, d.id) : d.id} onChange={(docs) => set({ docs })}
            stale={(one, now) => !now ? t`已经不在了` : now.digest !== one.digest ? t`内容变了，重新勾一次` : ""} renew={(one, now) => <Button aria-label={t`重新勾上 ${one.name}`} onClick={() => set({ docs: v.docs.map((d) => d === one ? now : d) })}>{t`重新勾上`}</Button>}
            nothing={<Trans>还没有资料，先到<Jump to="/knowledge">知识库</Jump>里添。</Trans>} />
        </Sec>
        <Sec name={t`回答的时候`}>
          <SwitchField name={t`可以讲代码细节`} note={t`关着的时候只讲用的人自己会碰到的：页面、命令、结果和规则。源码、函数、表和内部地址不讲，问到了先来问你。`} checked={v.code_details} onChange={(code_details) => set({ code_details })} />
          <TextField name={t`多久没人回答就接`} note={t`单位是分钟。先存着，没人 @ 它也自己接，这一步还没做。`} error={fine ? undefined : t`填 1 到 1440`} type="number" inputMode="numeric" min={1} max={1440} value={Number.isNaN(v.wait_minutes) ? "" : String(v.wait_minutes)} onChange={(to) => set({ wait_minutes: to ? Number(to) : NaN })} />
        </Sec>
        <Sec name={t`用谁来跑`} note={t`可以不选，由 Alex 自己挑；选了就只用选中的。`}>
          <Picks {...there.devices} name={t({ message: "设备", context: "导航" })} picked={v.devices} keyOf={byId} nameOf={byName} nothing={t`还没有设备。`} onChange={(devices) => set({ devices })} />
          <Picks {...there.models} name={t({ message: "模型", context: "导航" })} picked={v.models} keyOf={modelKey} nameOf={modelName} nothing={t`还没有设备报来模型。`} onChange={(models) => set({ models })} />
        </Sec>
        {profile && <Versions profile={profile} locked={!!edit} />}
      </Stack>
      {(edit || !profile) && <SaveBar tone={wrong ? "bad" : undefined} note={wrong || (profile ? t`有改动没保存` : t`保存以后，在这里扫码建机器人。`)}>
        {edit && <Button variant="ghost" disabled={save.isPending} onClick={() => { save.reset(); setEdit(undefined); }}>{t`放弃`}</Button>}
        <Button variant="primary" disabled={!edit || !v.name.trim() || !fine} loading={save.isPending} onClick={() => save.mutate()}>{t`保存`}</Button>
      </SaveBar>}
      <Confirm danger open={leaving} onOpenChange={setLeaving} title={t`改动还没保存`} note={t`现在离开，这些改动就没了。`} yes={t`不保存，离开`} no={t`留下`} onYes={() => { setEdit(undefined); onward.current(); }} />
      {profile && <Remove profile={profile} open={removing} onOpenChange={setRemoving} onGone={() => setEdit(undefined)} />}
    </Detail>
  );
}

/** Its own, or the same one another profile has. */
function Sharing({ name, value, shared, others, onChange }: { name: string; value: string; shared: ProfileItem[]; others: ProfileInfo[]; onChange: (to: string) => void }) {
  if (!others.length) return null;
  const inside = new Set(shared.map(byId)), from = others.find((p) => p.id === value);
  return <PickField name={name} value={value} onChange={onChange} note={from ? t`保存以后和「${from.name}」用同一份，改哪边两边都变。` : !value && shared.length ? t`和${quote(shared)}共用，这里一改，对方也变。` : undefined}
    of={[{ value: "", label: shared.length ? t`和${quote(shared)}共用` : t`自己的` }, ...(shared.length ? [{ value: "own", label: t`分开，改成自己的` }] : []), ...others.filter((p) => !inside.has(p.id)).map((p) => ({ value: p.id, label: t`沿用「${p.name}」` }))]} />;
}

function TheBot({ profile }: { profile: ProfileInfo }) {
  const qc = useQueryClient(), [scanning, setScanning] = useState(false), [replacing, setReplacing] = useState(false), bot = profile.bot, again = () => qc.invalidateQueries({ queryKey: ["profiles"] });
  // When it fails the switch may have turned all the same: only the turn it was in did not stop.
  const enable = useMutation({ mutationFn: (on: boolean) => profilesApi.enable(profile.id, on), onSuccess: (list) => qc.setQueryData(["profiles"], list), onError: again });
  const word = !bot ? t`扫一次码，飞书就给这份机器人档案建一个新的机器人，建好自动连上。`
    : bot.state === "waiting" ? t`主机器人没有连着。它连上以后，这个会跟着连上。`
    : bot.state !== "connected" ? undefined
    : bot.stranger ? t`现在能私聊它，但它认不出你：不带你的记忆，只能看，不能替你改东西。到「连接」里把主机器人接成长连接，并填上你的飞书账号，它就认得你了。`
    : t`现在就能私聊它。它记得你的事，也能替你做事，说「停下」就停。`;
  return (
    <Sec name={t`飞书机器人`}>
      <Row title={bot ? <Text mono title={bot.app_id}>{masked(bot.app_id)}</Text> : t`还没有机器人`} note={word && <Text size="xs" tone="soft" className="leading-5">{word}</Text>} value={bot && <State of={profile} />}
        control={[!bot ? <Button key="scan" variant="primary" onClick={() => setScanning(true)}>{t`扫码建机器人`}</Button> : bot.state === "failed" && <Button key="again" loading={enable.isPending} onClick={() => enable.mutate(true)}>{t`重新连接`}</Button>]} menu={bot && [{ label: t`换一个机器人`, onSelect: () => setReplacing(true) }]} />
      {bot?.problem && <Row title={<Text role="alert" size="xs" tone={bot.state === "failed" ? "bad" : "soft"} className="leading-5 [overflow-wrap:anywhere]">{t`连不上飞书：${bot.problem}`}</Text>} />}
      {bot?.nameless && <Row title={<Text role="alert" size="xs" tone="warn" className="leading-5">{bot.nameless}</Text>} />}
      {bot && <SwitchField name={t`启用`} note={t`停用后它断开，不再回话，正在答的也停掉。内容都留着。`} checked={profile.enabled} disabled={enable.isPending} onChange={(on) => enable.mutate(on)} error={enable.error?.message} />}
      <Row title={t`看它在哪些群里`} note={t`谁把它拉进群都行，@ 它才回答，只用这里选好的资料，只查不改。没有把握的留给你。`} to="/settings?section=groups" />
      <Dialog size="sm" open={scanning} onOpenChange={setScanning} title={t`扫码建机器人`} note={t`用飞书扫一下，在手机上确认。名字和头像也在那里定。`}>
        <Scan begin={() => profilesApi.scan(profile.id)} ask={(session) => profilesApi.scanned(profile.id, session)} onEnd={() => void again().then(() => setScanning(false))} />
      </Dialog>
      <Confirm open={replacing} onOpenChange={setReplacing} title={t`换一个机器人？`} note={t`扫码建好新的以后，现在这个就断开，正在答的也停掉，它的密钥也会删掉。飞书里的旧应用要你自己到开发者后台删。`} yes={t`去扫码`} onYes={() => setScanning(true)} />
    </Sec>
  );
}

const SOME = 5;
function Versions({ profile, locked }: { profile: ProfileInfo; locked: boolean }) {
  const qc = useQueryClient(), [picked, setPicked] = useState<ProfileVersion>(), [open, setOpen] = useState(false), [all, setAll] = useState(false);
  const q = useQuery({ queryKey: ["profiles", "versions", profile.id, profile.revision], queryFn: () => profilesApi.versions(profile.id), retry: false }), list = q.data ?? [];
  const parted = picked ? sharers(picked, profile) : [], changes = picked ? differ(picked, profile) : [];
  return (
    <Sec name={t`改动记录`}>
      {(all ? list : list.slice(0, SOME)).map((v, i) => {
        const before = list[i + 1];
        return <Row key={v.revision} title={t`第 ${v.revision} 版`} note={!before ? t`新建` : join([...differ(v, before).map((x) => x.name), ...otherChanges(v, before)]) || t`内容没变`} value={i ? formatRelativeTime(v.at) : t`现在这版`}
          control={i ? [<Button key="back" disabled={locked} title={locked ? t`先保存或放弃现在的改动` : undefined} aria-label={t`退回第 ${v.revision} 版`} onClick={() => { setPicked(v); setOpen(true); }}>{t`退回`}</Button>] : undefined} />;
      })}
      {!q.data && <Row title={<Reading of={q} />} />}
      {!all && list.length > SOME && <Flex className="px-1 pt-1"><Button variant="ghost" onClick={() => setAll(true)}>{t`再看 ${list.length - SOME} 版`}</Button></Flex>}
      <Confirm open={open} onOpenChange={setOpen} title={picked ? t`退回第 ${picked.revision} 版？` : ""} note={t`只改这一份机器人档案，算一次新的改动，现在这版还能再退回来。`} yes={t`退回`} onYes={async () => { qc.setQueryData(["profiles"], await profilesApi.goBack(profile.id, profile.revision, picked!.revision)); }}>
        {!!parted.length && <Text block strong>{t`退回后是自己的一份，不再和${quote(parted)}共用。`}</Text>}
        {changes.map((x) => <Stack key={x.name} className="gap-0.5"><Text strong>{x.name}</Text><Text tone="soft" className="line-through [overflow-wrap:anywhere]">{x.now || t`空着`}</Text><Text className="[overflow-wrap:anywhere]">{x.was || t`空着`}</Text></Stack>)}
        {!changes.length && <Text tone="soft">{t`和现在的内容一样。`}</Text>}
      </Confirm>
    </Sec>
  );
}

function Remove({ profile, onGone, ...shown }: Shown & { profile: ProfileInfo; onGone: () => void }) {
  const qc = useQueryClient(), [, navigate] = useLocation(), shared = sharers(profile);
  return (
    <Confirm danger {...shown} title={t`删除「${profile.name}」？`} note={t`删了找不回来。`} yes={t`删除`} onYes={async () => { const list = await profilesApi.remove(profile.id); onGone(); navigate(BOTS, { replace: true }); qc.setQueryData(["profiles"], list); }}>
      {[t`内容和 ${profile.revision} 版改动记录一起删掉。`, profile.bot && t`机器人马上断开，不再回话，正在答的也停掉，它的密钥也删掉。`, profile.bot && t`飞书里的应用还在，要你自己到开发者后台删。`, shared.length > 0 && t`和${quote(shared)}共用的部分留给对方。`, t`已经有的对话还在。`].filter((it) => !!it).map((line) => <Text key={line as string} block tone="soft" className="leading-6">{line}</Text>)}
    </Confirm>
  );
}
