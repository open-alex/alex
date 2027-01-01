import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type FrontDesk, type InstructionHistory, type InstructionVersion } from "@/api/client";
import { meetApi, useAlex } from "@/api/meet";
import { AlexFace, DRAWN } from "@/components/AlexFace";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { useDeskDetail } from "@/components/home/DeskControls";
import { Button, Go, Jump } from "@/components/kit/button";
import { Confirm, Dialog } from "@/components/kit/dialog";
import { AreaField, Chips, Field, FilePick, SwitchField, TextField } from "@/components/kit/form";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Notice, SaveBar, Sec } from "@/components/kit/page";
import { Facts, Fold, Glyph, Row, Rows, Tag } from "@/components/kit/parts";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { toast } from "@/components/shell/Toast";
import { Reading } from "@/components/Unread";
import { locale } from "@/i18n";
import { initialPermission, permissionTiers, tierName, tierNote, type Tier } from "@/lib/permission";
import { squarePicture } from "@/lib/squarePicture";
import { WithProfile } from "./profile";

const Problem = ({ error }: { error?: Error | null }) => error ? <Text size="xs" tone="bad" role="alert">{error.message}</Text> : null;

/** What the owner calls Alex, what it looks like, and what it is to everybody. */
export function Identity() {
  return (
    <>
      <WithProfile>{({ draft, edit }) => <Look name={draft.assistant ?? ""} change={(assistant) => edit({ assistant })} />}</WithProfile>
      <Versioned assistant />
    </>
  );
}
function Look({ name, change }: { name: string; change: (name: string) => void }) {
  const qc = useQueryClient(), { face } = useAlex(), shown = name.trim() || "Alex";
  const set = useMutation({
    mutationFn: async (to: string | File) => meetApi.setFace(typeof to === "string" ? to : await squarePicture(to)),
    onSuccess: (look) => qc.setQueryData(["look"], look),
  });
  return (
    <Sec name={t`Alex 的名字和头像`}>
      <TextField name={t`你怎么叫它`} maxLength={24} placeholder="Alex" value={name} onChange={change} note={t`用在网页和你的飞书私聊里`} />
      <Field name={t`头像`} error={set.error?.message}>
        <Flex wrap className="min-h-8">
          <Chips label={t`挑一个头像`} value={face.startsWith("data:") ? "picture" : face || "letter"} disabled={set.isPending} onChange={(id) => { if (id !== "picture") set.mutate(id === "letter" ? "" : id); }}
            of={[...["", ...Object.keys(DRAWN)].map((id, i) => ({ value: id || "letter", title: id ? t`图案 ${i}` : t`用名字的头一个字`, label: <AlexFace name={shown} face={id} size={18} round /> })), ...(face.startsWith("data:") ? [{ value: "picture", title: t`你传的图`, label: <AlexFace name={shown} face={face} size={18} round /> }] : [])]} />
          <Grow /><FilePick label={t`传一张图片当头像`} accept="image/*" disabled={set.isPending} onPick={([file]) => set.mutate(file!)}>{set.isPending ? t`正在换…` : t`传一张`}</FilePick>
        </Flex>
      </Field>
      <Text size="xs" tone="soft" className="px-3 pt-1 leading-5"><Trans>飞书里机器人的头像是应用图标，要到 open.feishu.cn 的应用里换「应用图标」，再发布一个版本才会生效。</Trans></Text>
    </Sec>
  );
}

const keyOf = (assistant: boolean) => [assistant ? "assistantDescription" : "ownerInstructions"];
const none: InstructionVersion = { revision: 0, markdown: "", on: true };
const stateOf = (v: InstructionVersion, assistant: boolean) => v.on ? assistant ? t`已启用` : t`对我生效` : t`已停用`;
export const Instructions = () => <Versioned assistant={false} />;

function Versioned({ assistant }: { assistant: boolean }) {
  const q = useQuery({ queryKey: keyOf(assistant), queryFn: assistant ? api.assistantDescription : api.instructions, retry: false, gcTime: 0, refetchOnWindowFocus: false });
  return q.data ? <Editor assistant={assistant} history={q.data} /> : <Sec name={assistant ? t`助理身份` : t`全局指令`} bare><Reading of={q} /></Sec>;
}

/** Written as Markdown, read over before it goes out, and every version that went out can come back. */
function Editor({ history, assistant }: { history: InstructionHistory; assistant: boolean }) {
  const current = history.versions[0] ?? none, client = useQueryClient();
  const [draft, setDraft] = useState(current), [review, setReview] = useState<InstructionVersion | null>(null);
  const [incoming, setIncoming] = useState<string | null>(null), [warning, setWarning] = useState(""), [older, setOlder] = useState(false);
  const publish = useMutation({
    mutationFn: assistant ? api.publishDescription : api.publishInstructions,
    onSuccess: (result) => {
      client.setQueryData(keyOf(assistant), result);
      setDraft(result.versions[0]!);
      setReview(null); setOlder(false);
      toast(t`已发布，下一轮生效`);
    },
  });
  const preview = (v: InstructionVersion) => { publish.reset(); setReview({ revision: draft.revision, markdown: v.markdown.trim(), on: v.on }); };
  const changed = draft.markdown.trim() !== current.markdown || draft.on !== current.on;
  const read = async ([file]: File[]) => {
    if (file!.size > 16384 || !/[.](md|markdown)$/i.test(file!.name)) return setWarning(t`请选择 16 KiB 以内的 Markdown 文件。`);
    try { const text = await file!.text(); setWarning(""); setIncoming((v) => v === null ? null : text); } catch { setWarning(t`文件读取失败，请重试。`); }
  };
  return (
    <>
      <Sec name={assistant ? t`助理身份` : t`全局指令`} note={assistant ? t`群聊也会看到，请勿填写私人信息` : t`只对你在网页和飞书私聊里说的话生效`}
        acts={<>
          <Button variant="ghost" onClick={() => { setWarning(""); setIncoming(""); }}>{t`导入`}</Button>
          {history.versions.length > 0 && <Button variant="ghost" onClick={() => setOlder(true)}>{t`版本历史 · ${history.versions.length}`}</Button>}
        </>}>
        <SwitchField name={assistant ? t`启用助理身份（含群聊）` : t`对我生效`} note={current.revision ? t`当前版本 ${current.revision} · ${stateOf(current, assistant)}` : t`尚未发布`} checked={draft.on} onChange={(on) => setDraft({ ...draft, on })} />
        <AreaField name={assistant ? t`助理身份说明` : t`Markdown 指令`} rows={6} maxLength={16000} value={draft.markdown} placeholder={t`例如，使用中文。交付时列出验证证据和未完成项。`} onChange={(markdown) => { publish.reset(); setDraft({ ...draft, markdown }); }}
          note={assistant ? t`说明 Alex 的角色、判断原则和工作边界。你的个人档案和全局指令仍只用于本人任务。` : t`群聊和没认出是你的消息不带。`} />
        {assistant && !draft.markdown && <Flex className="px-3"><Button onClick={() => setDraft({ ...draft, markdown: t`你是 Alex，协助用户把事情办成。先给结论和依据，核实执行结果，说明尚未验证的部分。遇到错误前提要指出原因。涉及删除、花费或对外发送时先确认授权。` })}>{t`填入示例，预览后再发布`}</Button></Flex>}
      </Sec>
      {changed && (
        <SaveBar note={draft.on && !draft.markdown.trim() ? t`启用前先写上内容` : t`有未发布的更改`}>
          <Button variant="ghost" onClick={() => setDraft(current)}>{t`放弃修改`}</Button>
          <Button variant="primary" disabled={draft.on && !draft.markdown.trim()} onClick={() => preview(draft)}>{t`预览变更`}</Button>
        </SaveBar>
      )}
      <Dialog open={incoming !== null} onOpenChange={() => setIncoming(null)} hold title={t`导入 Markdown`} note={t`可选 AGENTS.md、CLAUDE.md 或粘贴选段。文件只在浏览器读取，请移除凭据。`}
        foot={<><Button onClick={() => setIncoming(null)}>{t`取消`}</Button><Button variant="primary" disabled={!incoming?.trim() || !!warning} onClick={() => { setDraft({ ...draft, markdown: [draft.markdown.trim(), incoming?.trim()].filter(Boolean).join("\n\n") }); setIncoming(null); }}>{t`加入编辑区`}</Button></>}>
        <Flex><FilePick label={t`选择 Markdown 文件`} accept=".md,.markdown,text/markdown" onPick={read}>{t`选择文件`}</FilePick></Flex>
        <AreaField name={t`保留的段落`} rows={6} value={incoming ?? ""} error={warning} onChange={(v) => { setWarning(""); setIncoming(v); }} />
      </Dialog>
      <Dialog open={older} onOpenChange={setOlder} size="lg" title={t`版本历史`} note={t`退回哪一版，都先给你看变更，再发布成新版本。`}>
        <Stack className="px-3"><Rows>{history.versions.map((v, i) => (
          <Row key={v.revision} title={t`版本 ${v.revision}`} value={i === 0 ? t`当前` : undefined}
            note={<Stack className="gap-1"><Text size="xs" tone="soft">{[v.published_at && new Date(v.published_at).toLocaleString(locale), stateOf(v, assistant)].filter(Boolean).join(" · ")}</Text><Text size="xs" className="leading-5 whitespace-pre-wrap wrap-anywhere">{v.markdown || t`空指令`}</Text></Stack>}
            control={i > 0 ? [<Button key="back" onClick={() => preview(v)}>{t`回滚到版本 ${v.revision}`}</Button>] : undefined} />
        ))}</Rows></Stack>
      </Dialog>
      <Dialog open={review !== null} onOpenChange={() => { if (!publish.isPending) setReview(null); }} size="lg" title={assistant ? t`预览助理身份变更` : t`预览全局指令变更`}
        note={t`发布后从下一轮生效。每条对话的执行器都会换新会话，之前的上下文会丢掉，只带上最初的要求、改过的文件和最近几轮。对话记录保留。`}
        foot={<><Button disabled={publish.isPending} onClick={() => setReview(null)}>{t`取消`}</Button><Button variant="primary" loading={publish.isPending} onClick={() => review && publish.mutate(review)}>{t`发布新版本`}</Button></>}>
        {review && <>
          <Side name={t`原版本 · ${current.revision ? stateOf(current, assistant) : t`尚未发布`}`} text={current.markdown} />
          <Side name={t`新版本 · ${stateOf(review, assistant)}`} text={review.markdown} />
          <Problem error={publish.error} />
        </>}
      </Dialog>
    </>
  );
}
const Side = ({ name, text }: { name: string; text: string }) => <Stack className="gap-1.5"><Text size="xs" tone="soft">{name}</Text><Text block className="rounded-lg bg-fill p-3 leading-6 whitespace-pre-wrap wrap-anywhere">{text || t`无`}</Text></Stack>;

/** A note of the model often names a conversation by its number. Here it is a word that leads there. */
const linked = (text: string) => text.split(/((?<![\w/`[])thr_[0-9A-Z]{26})/g).map((part, i) => i % 2 ? <Jump key={i} to={"/c/" + part}>{t`那条对话`}</Jump> : part);
const ITEM = { unhandled: t`没处理`, waiting: t`等你`, todo: t`放着` };
/** Who answers what is said on the first page. */
export function Desk() {
  const qc = useQueryClient(), desk = useQuery({ queryKey: ["desk"], queryFn: api.desk }), at = desk.data, sess = useDeskDetail(at?.thread_id);
  const again = (keys: string[]) => Promise.all(keys.map((key) => qc.invalidateQueries({ queryKey: [key] })));
  const save = useMutation({ mutationFn: api.switchDesk, onSuccess: () => again(["desk", "threads", "timeline", "progress"]) });
  const [asked, setAsked] = useState(false), who = sess?.session;
  const now = who && [harnessDisplayName(who.Harness), who.Model, tierName(sess.permission_mode)].filter(Boolean).join(" · ");
  return (
    <>
      {at?.on && !at.ready && <Notice title={t`现在没有能坐总台的设备`}>{t`说的话照原来的办法走。设备连上、更新到新版后就会生效。`}</Notice>}
      <Sec name={t`总台`} note={t`只管网页，飞书照旧`}>
        <SwitchField name={t`总台主会话（试用）`} label={t`总台主会话`} checked={save.isPending ? save.variables : !!at?.on} disabled={!at || save.isPending} onChange={(on) => save.mutate(on)} error={(save.error ?? desk.error)?.message}
          note={t`打开后，首页就是主会话。认准的续话直达原对话，其他没点名的话交给总台：它直接回答，或者派给新对话，做完、没做成、要你定的都会回来告诉你。`} />
        {at?.thread_id && <Row title={t`现在接待的对话`} note={now || undefined} control={[<Go key="go" to={at.on ? "/" : `/c/${at.thread_id}`}>{t`打开这条对话`}</Go>, at.on && <Button key="new" variant="ghost" onClick={() => setAsked(true)}>{t`归档并新开`}</Button>]} />}
      </Sec>
      <Inbox desk={at} />
      <Fold name={t`总台会怎么做`} start>
        <Stack className="gap-2 text-sm leading-6 text-foreground/85">
          <Text>{t`默认会做到上线并核实。只有删除数据、改密钥或权限、花钱、对外发布需要你点头。`}</Text>
          <Text>{t`它默认用「最强推理」那一档，在首页点「主会话」可更换执行器、模型和权限。每次有任务结束都会多用一轮额度。`}</Text>
          <Text>{t`想自己另开一条，在输入框的「归到哪件」里选「新开一件」。`}</Text>
        </Stack>
      </Fold>
      <Confirm open={asked} onOpenChange={setAsked} title={t`归档当前主会话？`} note={t`收件箱会保留，下一句话会开一条新的主会话。`} yes={t`归档并新开`}
        onYes={async () => { await api.changeThread(at!.thread_id!, { archived: true }); await again(["desk", "threads", "timeline"]); }} />
    </>
  );
}
function Inbox({ desk }: { desk?: FrontDesk }) {
  const qc = useQueryClient(), away = useMutation({ mutationFn: api.dismissDesk, onSettled: () => qc.invalidateQueries({ queryKey: ["desk"] }) });
  if (!desk?.on || !desk.items.length) return null;
  const count = (state: string) => desk.items.filter((it) => it.state === state).length, [lying, waits, later] = [count("unhandled"), count("waiting"), count("todo")];
  const words = [lying > 0 && t`没处理 ${lying} 件`, waits > 0 && t`等你 ${waits} 件`, later > 0 && t`放着 ${later} 件`].filter(Boolean).join(t`，`);
  return (
    <Stack data-desk-inbox>
      <Sec name={t`总台：${words}`} note={t`「不用办了」只划掉这一条，不会停任何任务`}>
        {desk.items.map((it) => <Row key={it.id} hooks={{ "data-desk-item": it.state }} title={linked(it.line)} note={it.note && linked(it.note)} value={<Tag tone={it.state === "todo" ? "calm" : "warn"}>{ITEM[it.state]}</Tag>} control={[<Button key="away" disabled={away.isPending} onClick={() => away.mutate(it.id)}>{t`不用办了`}</Button>]} />)}
      </Sec>
      <Problem error={away.error} />
    </Stack>
  );
}

/** How far new conversations go by themselves. It counts as soon as it is chosen. */
export function Permission() {
  const qc = useQueryClient(), config = useQuery({ queryKey: ["config"], queryFn: api.config });
  const programs = useQuery({ queryKey: ["capabilities"], queryFn: api.capabilities, staleTime: 60_000 });
  const [asked, setAsked] = useState(false);
  const put = async (tier: Tier) => {
    qc.setQueryData(["config"], await api.updateConfig({ ...(await api.config()), default_permission: tier, confirmed: tier === "bypass" || undefined }));
    void qc.invalidateQueries({ queryKey: ["status"] });
  };
  const save = useMutation({ mutationFn: put }), chosen = config.data && (config.data.default_permission ?? initialPermission), shown = save.isPending ? save.variables : chosen;
  const pick = (tier: Tier) => tier === chosen ? undefined : tier === "bypass" ? setAsked(true) : save.mutate(tier);
  return (
    <>
      <Stack data-permission={chosen}>
        <Sec name={t`新对话默认`} note={t`用于你在网页、已绑定的飞书私聊中新开的对话，以及你新建的任务。已有对话保留原权限。`} bare>
          <Stack className="gap-3 pt-1">
            {shown && <Chips label={t`权限`} value={shown} disabled={save.isPending} onChange={(tier) => pick(tier as Tier)} of={permissionTiers.map(({ id, name }) => ({ value: id, label: name }))} />}
            <Text size="xs" tone="soft" className="leading-5">{permissionTiers.find(({ id }) => id === shown)?.text}</Text>
            <Text size="xs" tone="soft" className="leading-5">{t`用于你在网页、已绑定的飞书私聊中新开的对话，以及你新建的任务。已有对话保留原权限。`}</Text>
            <Problem error={save.error ?? config.error} />
          </Stack>
        </Sec>
      </Stack>
      <Sec name={t`三档有什么不同`} bare>
        <Stack className="gap-2 pt-1 text-sm leading-6 text-foreground/85">
          <Text>{t`完全放开时，执行器可直接运行命令、读写账号能访问的文件。可在「执行器与目录」里移除不信任的执行器或模型。`}</Text>
          <Text>{t`「自动」可能不问你就推送到当前仓库。想在动手前批准，选「询问」。`}</Text>
          <Text>{t`选「完全放开」后，托管项目不会自动检查和交付，可以在对话里让它检查并提交。`}</Text>
          <Text>{t`群聊和外人始终只读。限定了目录的设备需要单独许可「完全放开」。其他档位下，Codex 要出目录时，「询问」来问你，「自动」由它自己审。`}</Text>
        </Stack>
      </Sec>
      {!!programs.data?.length && (
        <Sec name={t`各执行器会怎么做`} acts={<Go to="/nodes">{t`设备的目录范围`}</Go>}>
          {programs.data.map((program) => (
            <Row key={program.harness} hooks={{ "data-tier-notes": program.harness }} title={HARNESS_DISPLAY[program.harness]?.label ?? program.label} lead={<Glyph><ExecutorLogo executor={program.harness} size="xs" variant="glyph" /></Glyph>}
              note={<Facts col of={permissionTiers.map(({ id, name }) => { const does = tierNote(program, id); return [name, does && <Text size="xs" tone={does.degraded ? "warn" : "soft"}>{does.note}</Text>]; })} />} />
          ))}
        </Sec>
      )}
      <Confirm open={asked} onOpenChange={setAsked} danger title={t`换到「完全放开」？`} note={t`之后的新对话都这样做，直到你换回来。`} yes={t`换到「完全放开」`} onYes={() => put("bypass")}>
        <Stack className="gap-2 text-sm leading-6" data-full-access-confirm>
          <Text>{t`改文件、删文件、跑命令、联网、推送代码，都不再问你，也不再检查。`}</Text>
          <Text>{t`它能动那台设备上你自己能动的所有东西，不只是当前目录。`}</Text>
          <Text>{t`托管项目不会自动检查和交付，可以在对话里让它检查并提交。`}</Text>
        </Stack>
      </Confirm>
    </>
  );
}
