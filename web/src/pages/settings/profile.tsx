import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import { api, type PersonalSettings } from "@/api/client";
import { meetApi, useMeeting, useMeetingHistory } from "@/api/meet";
import { Button, Go } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { SwitchField, TextField, WriteField } from "@/components/kit/form";
import { Stack, Text } from "@/components/kit/layout";
import { Notice, SaveBar, Sec } from "@/components/kit/page";
import { Row, Rows } from "@/components/kit/parts";
import { useBeginMeeting } from "@/components/Meet";
import { isUnread, Reading } from "@/components/Unread";
import { locale } from "@/i18n";
import { FACETS, linesIn, stale } from "@/lib/facets";

const KEY = ["personalSettings"];
const fields = [
  ...FACETS.map(([, field, label]) => [field, label, field === "preferences" ? 2000 : 1000] as const),
  ["style", t`助理风格`, 1000],
  ["tools", t`常用工具`, 1000],
  ["projects", t`各项目的约定`, 2000],
] as const;
const all = ["name", "assistant", ...fields.map(([key]) => key)] as const;
const linesOf = (p: PersonalSettings) => all.flatMap((key) => linesIn(p[key]));

function useForm() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: KEY, queryFn: api.settings, retry: false, gcTime: 0, refetchOnWindowFocus: false });
  const saved = q.data, [edits, setEdits] = useState<PersonalSettings | null>(null), draft = edits ?? saved;
  const dirty = !!draft && !!saved && (draft.on !== saved.on || all.some((key) => (draft[key] ?? "") !== (saved[key] ?? "")));
  useEffect(() => { if (!dirty) setEdits(null); }, [dirty, edits]);
  const save = useMutation({
    mutationFn: api.saveSettings,
    onMutate: () => ({ was: saved?.on }),
    onSuccess: (result) => {
      setEdits(null);
      qc.setQueryData(KEY, result);
      void qc.invalidateQueries({ queryKey: ["look"] });
    },
  });
  const edit = (changes: Partial<PersonalSettings>) => {
    save.reset();
    setEdits((was) => ({ ...(was ?? saved!), ...changes }));
  };
  const undo = () => { save.reset(); setEdits(null); };
  return { q, saved, draft, dirty, save, edit, undo };
}
const Form = createContext<ReturnType<typeof useForm> | null>(null);
/** One draft for everything about the owner, kept while another part of the settings is open. */
export const ProfileForm = ({ children }: { children: ReactNode }) => <Form value={useForm()}>{children}</Form>;

/** What needs the profile, once it has been read. And under it, what is typed but not saved. */
export function WithProfile({ children }: { children: (form: { saved: PersonalSettings; draft: PersonalSettings; dirty: boolean; edit: (changes: Partial<PersonalSettings>) => void }) => ReactNode }) {
  const form = useContext(Form)!, { q, saved, draft, dirty } = form;
  if (q.isError && !saved) return <Notice tone="bad" title={t`个人设置暂不可用`} act={<Button loading={q.isFetching} onClick={() => void q.refetch()}>{t`重试`}</Button>}>{q.error.message}</Notice>;
  if (!saved || !draft) return <Reading of={q} />;
  return <>{children({ saved, draft, dirty, edit: form.edit })}<Save form={form} saved={saved} draft={draft} /></>;
}

function Save({ form: { dirty, save, undo }, saved, draft }: { form: ReturnType<typeof useForm>; saved: PersonalSettings; draft: PersonalSettings }) {
  // Someone who never touched the switch and gives a name most likely wants it used. Someone who turned it off is not asked again.
  const first = !saved.name && !!draft.name.trim() && !draft.on, unused = save.isSuccess && !dirty && !saved.on, closed = unused && save.context?.was;
  const turnOn = () => save.mutate({ ...draft, on: true });
  if (!dirty && save.isIdle) return null;
  const note = save.isError ? save.error.message
    : dirty ? first ? t`有未保存的更改。启用后，网页和飞书私聊都会用你的称呼、偏好和相关记忆。` : t`有未保存的更改`
    : closed ? t`已保存，下轮起不再带上你的资料`
    : save.isSuccess ? saved.on ? t`已保存，下轮生效` : t`已保存，还没有用起来。打开后，网页和飞书私聊都会用你的称呼、偏好和相关记忆。`
    : t`正在保存…`;
  return (
    <SaveBar note={note} tone={save.isError ? "bad" : undefined}>
      {/* Beside the words and not where 保存设置 stood: pressing that twice does not turn it on. */}
      {unused && !closed && <Button onClick={turnOn}>{t`打开「对我生效」`}</Button>}
      {dirty && <Button variant="ghost" disabled={save.isPending} onClick={undo}>{t`撤销更改`}</Button>}
      <Button variant={first ? "secondary" : "primary"} disabled={!dirty} loading={save.isPending && !first} onClick={() => save.mutate(draft)}>{t`保存设置`}</Button>
      {first && <Button variant="primary" loading={save.isPending} onClick={turnOn}>{t`保存并启用`}</Button>}
    </SaveBar>
  );
}

const focusNote = (at: string) => stale(at) ? t`${at} 记下，已经过期，不再带进对话。改一改就重新算起。` : t`${at} 记下，只说明最近在忙什么，满 30 天不再带进对话。`;

export function Profile() {
  const meeting = useMeeting().data, begin = useBeginMeeting(), history = useMeetingHistory();
  const [older, setOlder] = useState(false);
  return (
    <WithProfile>{({ saved, draft, dirty, edit }) => {
      const known = linesOf(saved).length > 0, going = meeting && !["", "offered", "skipped", "done"].includes(meeting.state);
      const meet = <Button disabled={dirty} loading={begin.isPending} onClick={() => begin.mutate({ action: "begin" })}>{going ? t`接着聊` : known ? t`重新认识一下` : t`开始`}</Button>;
      return (
        <>
          {!known && <Notice tone="calm" title={t`互相认识`} act={meet}>{t`聊几句，你同意的话再看看以前的对话，写成草稿给你过目。点了保存才会写进来。`}</Notice>}
          <Rows label={t`个人档案`}><TextField name={t`我的称呼`} maxLength={64} placeholder={t`填写称呼`} value={draft.name} onChange={(name) => edit({ name })} /></Rows>
          <Sec name={t`关于你`} acts={known && <>{meet}<Button variant="ghost" onClick={() => setOlder(true)}>{t`以前的版本`}</Button></>}>
            {fields.map(([key, label, limit]) => (
              <WriteField key={key} name={label} limit={limit} placeholder={t`未填写`} value={draft[key] ?? ""} onChange={(v) => edit({ [key]: v })} note={key === "focus" && saved.focus_at ? focusNote(saved.focus_at) : undefined} />
            ))}
          </Sec>
          {begin.error && <Text size="xs" tone="bad" role="alert">{begin.error.message}</Text>}
          <Text size="xs" tone="soft" className="leading-5">{t`也可以在对话里直接说，比如「以后叫我小林」「以后回答先给结论」。Alex 照你的原话改这里，并当场告诉你改了什么。`}</Text>
          {!!history.data?.length && (
            <Sec name={t`认识记录`} note={t`未采用的草稿不会用于后续对话`}>
              {history.data.map((m) => <Seen key={m.thread_id} id={m.thread_id} at={m.at} again={m.again} done={m.state === "done"} />)}
            </Sec>
          )}
          {history.error && <Text size="xs" tone="bad" role="alert">{history.error.message}</Text>}
          {older && <Versions saved={saved} dirty={dirty} onClose={() => setOlder(false)} />}
        </>
      );
    }}</WithProfile>
  );
}
const stamp = (at: string) => new Date(at).toLocaleString(locale, { year: "numeric", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
const Seen = ({ id, at, again, done }: { id: string; at: string; again?: boolean; done: boolean }) =>
  <Row title={again ? t`重新认识一下` : t`互相认识`} note={stamp(at)} value={done ? t`已保存` : t`未采用`} control={[<Go key="go" to={"/c/" + id}>{t`看对话`}</Go>]} hooks={{ "data-met": id }} />;

/** Before going back to an older one: what returns, and what will be gone. */
function Versions({ saved, dirty, onClose }: { saved: PersonalSettings; dirty: boolean; onClose: () => void }) {
  const qc = useQueryClient(), now = linesOf(saved);
  const list = useQuery({ queryKey: ["profileVersions", saved.revision], queryFn: meetApi.versions, retry: false, gcTime: 0 });
  const back = useMutation({
    mutationFn: (id: string) => meetApi.goBack(id, saved.revision),
    onSettled: () => { for (const key of ["personalSettings", "look", "profileVersions"]) void qc.invalidateQueries({ queryKey: [key] }); },
  });
  return (
    <Dialog open onOpenChange={onClose} size="lg" title={t`以前的版本`} note={t`每次改动前的样子，留最近 5 版。退回以后，现在这一版也留着。`}>
      {back.error && <Text size="xs" tone="bad" role="alert">{back.error.message}</Text>}
      {isUnread(list) || !list.data ? <Reading of={list} /> : !list.data.length ? <Text tone="soft">{t`还没有改过`}</Text> : (
        <Stack className="px-3"><Rows label={t`以前的版本`}>{list.data.map((v) => {
          const then = linesOf(v.profile), returns = then.filter((l) => !now.includes(l)), leaves = now.filter((l) => !then.includes(l)), same = !returns.length && !leaves.length;
          const at = new Date(v.at).toLocaleString(locale, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
          return (
            <Row key={v.id} hooks={{ "data-profile-version": true }} title={t`${at} 以前`} control={[<Button key="back" disabled={dirty || back.isPending || same} loading={back.isPending && back.variables === v.id} onClick={() => back.mutate(v.id)}>{t`退回这一版`}</Button>]}
              note={same ? t`内容和现在一样` : <Stack className="gap-0.5 leading-5 wrap-anywhere">{returns.map((l) => <Text key={"+" + l} size="xs">{t`会回来：${l}`}</Text>)}{leaves.map((l) => <Text key={"-" + l} size="xs" tone="soft">{t`会没了：${l}`}</Text>)}</Stack>} />
          );
        })}</Rows></Stack>
      )}
    </Dialog>
  );
}

export function Scope() {
  return (
    <WithProfile>{({ draft, edit }) => (
      <>
        <Rows label={t`使用范围`}>
          <SwitchField name={t`对我生效`} checked={draft.on} onChange={(on) => edit({ on })} note={t`你在网页或飞书私聊里说话，Alex 都会用你的称呼、偏好和相关记忆。群聊和没认出是你的消息从来不带。`} />
          <Row title={t`「我是谁？」回答预览`} note={!draft.on ? t`未开启` : draft.name.trim() ? t`你希望我称呼你为「${draft.name.trim()}」。` : t`尚未填写称呼`} />
          <Row title={t`长期记忆`} note={t`偏好候选和记忆在知识库里确认、修改和忘记`} control={[<Go key="go" to="/knowledge">{t`去知识库`}</Go>]} />
        </Rows>
        <Text size="xs" tone="soft">{t`关掉后哪里都不带，已有记录保留。`}</Text>
      </>
    )}</WithProfile>
  );
}
