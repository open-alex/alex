import { language, locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ShieldPlus, UserRound } from "lucide-react";
import { useState } from "react";
import { api, type FeishuConfig, type FeishuRuntimeStatus } from "@/api/client";
import { ChannelLogo } from "@/components/brand/ProductLogo";
import { Button } from "@/components/kit/button";
import { Confirm, Dialog } from "@/components/kit/dialog";
import { ChipsField, PickField, SettledField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Notice, Sec } from "@/components/kit/page";
import { Code, Fold, Glyph, Row, Tag, type Tone } from "@/components/kit/parts";
import { useUnavailableTiers } from "@/components/models/availability";
import { toast } from "@/components/shell/Toast";
import { Reading } from "@/components/Unread";
import { useProfiles } from "./bots";
import { Trouble } from "./capability";
import { masked } from "./feishuScan";
import { Connect, Manual, Mend, sendTest } from "./feishuSetup";

/** Saving replaces the whole record, and commands from Feishu edit it too. So each change starts from the latest copy, one at a time. */
export function useFeishuChange() {
  const qc = useQueryClient();
  return useMutation({
    scope: { id: "feishu-config" },
    mutationFn: async (change: Partial<FeishuConfig> | ((now: FeishuConfig) => Partial<FeishuConfig>)) => { const now = await api.feishuConfig(); return api.updateFeishuConfig({ ...now, ...(typeof change === "function" ? change(now) : change) }); },
    onSuccess: (saved) => { qc.setQueryData(["feishu", "config"], saved); for (const key of ["feishu", "progress"]) void qc.invalidateQueries({ queryKey: [key] }); },
  });
}
export const useFeishu = () => ({ status: useQuery({ queryKey: ["feishu", "status"], queryFn: api.feishuStatus, refetchInterval: 5000 }), config: useQuery({ queryKey: ["feishu", "config"], queryFn: api.feishuConfig }) });

/** The bot that is Alex itself: whether it is there, whom it listens to and how it answers. */
export function Feishu() {
  const { status, config } = useFeishu(), wait = [status, config].find((it) => !it.data);
  const [open, setOpen] = useState<"" | "scan" | "manual" | "mend" | "off" | "me">(""), [n, setN] = useState(0), show = (what: typeof open) => { setN((was) => was + 1); setOpen(what); }, bind = (what: typeof open) => ({ open: open === what, onOpenChange: (to: boolean) => setOpen(to ? what : "") });
  if (wait) return <Sec name={t`主连接`} bare><Reading of={wait} /></Sec>;
  return (
    <>
      {status.data!.configured ? <Connected now={status.data!} config={config.data!} show={show} /> : (
        <Stack className="gap-2">
          <Sec name={t`主连接`} note={t`在手机上派活、审批、看进展`}>
            <Row lead={<Glyph big><ChannelLogo channel="feishu" size="md" variant="glyph" /></Glyph>} title={t`飞书 / Lark 机器人`} note={t`扫码就能建好机器人，权限一起配好。不需要公网域名，也不用另装软件。`}
              control={[<Button key="manual" onClick={() => show("manual")}>{t`手动接入`}</Button>, <Button key="scan" variant="primary" onClick={() => show("scan")}>{t`扫码接入`}</Button>]} />
          </Sec>
          <Text block size="xs" tone="soft">{t`密钥加密保存在 Alex 所在的设备上，不再显示，也不会交给执行器。`}</Text>
        </Stack>
      )}
      <Connect {...bind("scan")} onManual={() => show("manual")} />
      <Manual key={n} {...bind("manual")} config={config.data!} scopes={status.data!.scopes_json} onScan={() => show("scan")} />
      <Mend {...bind("mend")} />
      <Unbind {...bind("off")} />
      <Me key={"me" + n} {...bind("me")} now={config.data!.owner_open_id ?? ""} />
    </>
  );
}

function Connected({ now, config, show }: { now: FeishuRuntimeStatus; config: FeishuConfig; show: (what: "scan" | "manual" | "mend" | "off" | "me") => void }) {
  const qc = useQueryClient(), tiers = useQuery({ queryKey: ["tiers"], queryFn: api.tiers }).data?.tiers ?? [], gone = useUnavailableTiers(tiers), save = useFeishuChange(), test = useMutation(sendTest), [short, setShort] = useState(false), others = useProfiles().data?.some((p) => p.enabled && p.bot);
  const turn = useMutation({ mutationFn: (on: boolean) => on ? api.startFeishu() : api.stopFeishu(), onSuccess: (next, on) => { void qc.invalidateQueries({ queryKey: ["feishu"] }); if (!next.last_error) toast(on ? t`已启动监听。` : t`已停止监听。`); } });
  const change = (to: Partial<FeishuConfig>) => save.mutate(to, { onSuccess: () => toast(t`已保存`) });
  const [tone, word]: [Tone, string] = now.last_error ? ["bad", t`连接异常`] : now.needs_owner ? ["warn", t`没填你的账号`] : now.running ? ["good", t`运行中`] : ["faint", t`已停止`], lacks = now.lacks ?? [], tier = config.default_tier || "default";
  return (
    <>
      {(now.needs_owner || now.refused_dm) && <WhoIsIt now={now} groups={!!config.allowed_chat_ids?.length} onEdit={() => show("me")} />}
      {now.last_error && (
        <Notice tone="bad" title={t`飞书连接异常，需要排查或重连`} act={<Flex><Button loading={turn.isPending} onClick={() => turn.mutate(true)}>{t`立即重连`}</Button><Button onClick={() => show("manual")}>{t`检查配置`}</Button></Flex>}>
          {t`请确认开放平台已开启「使用长连接接收事件」并发布包含所需权限的版本。`}<Fold name={t`查看原始诊断`}><Code>{now.last_error}</Code></Fold>
        </Notice>
      )}
      <Stack className="gap-1">
        <Sec name={t`主连接`}>
          <Row lead={<Glyph big><ChannelLogo channel="feishu" size="md" variant="glyph" /></Glyph>} title={now.display_name || t`Alex 飞书机器人`} note={<Text size="xs" tone="soft">{now.brand === "lark" ? t`Lark 国际版` : t`飞书国内版`}{now.app_id && <>{" · "}<Text mono tone="soft">{masked(now.app_id)}</Text></>}</Text>} value={<Tag tone={tone}>{word}</Tag>}
            control={[<Button key="test" loading={test.isPending} title={t`私聊你一张卡片`} onClick={() => test.mutate()}>{t`发送测试消息`}</Button>, <Button key="turn" loading={turn.isPending} onClick={() => turn.mutate(!now.running)}>{now.running ? t`停止监听` : t`启动监听`}</Button>]}
            menu={[{ label: t`编辑配置`, onSelect: () => show("manual") }, { label: t`重新扫码接入`, note: t`建一个新的机器人，换掉现在这个`, onSelect: () => show("scan") }, { label: t`解绑`, danger: true, divider: true, note: t`断开，并删掉存着的密钥`, onSelect: () => show("off") }]} />
          {!!lacks.length && <Row lead={<Glyph big><ShieldPlus /></Glyph>} title={t`补权限`} control={[<Button key="mend" onClick={() => show("mend")}>{t`补权限`}</Button>]}
            note={[t`这个机器人建得早，比现在新建的少 ${lacks.length} 项权限。群里后来才补上的 @、有人撤回消息、它被拉进群，这些它可能收不到。`, lacks.some((it) => it === "im:message.reactions:read" || it === "im.message.reaction.created_v1") && t`私聊里的 OK 还收不到。点 OK 不会批准操作。`].filter(Boolean).join("")} />}
          <Row lead={<Glyph big><UserRound /></Glyph>} title={t`你的飞书账号`} note={t`私聊、指令和卡片按钮只听这个账号的`} value={now.owner_open_id ? <Text mono tone="soft">{masked(now.owner_open_id)}</Text> : t`没填`} control={[<Button key="me" aria-label={t`更换你的飞书账号`} onClick={() => show("me")}>{now.owner_open_id ? t`更换` : t`填写`}</Button>]} />
        </Sec>
        {others && <Text block size="xs" tone="soft">{t`停止监听或解绑以后，其他档案绑定的机器人也一起断开。`}</Text>}
        <Trouble of={turn.error} />
      </Stack>
      <Stack className="gap-1">
        <Sec name={t`回复方式`}>
          <PickField name={t`默认执行档位`} value={tier} disabled={save.isPending} onChange={(default_tier) => change({ default_tier })} error={gone.has(tier) && t`这一档的候选都移除了，请换一档，或到「执行器与目录」恢复。`}
            of={[{ value: "default", label: t`跟随默认模型` }, ...tiers.map((it) => ({ value: it.id, label: it.name, note: language === "en" ? it.id : undefined, disabled: gone.has(it.id) }))]} />
          <ChipsField name={t`消息展示模式`} value={config.show_process ? "live" : "quiet"} disabled={save.isPending} onChange={(to) => change({ show_process: to === "live" })} of={[{ value: "live", label: t`过程卡片` }, { value: "quiet", label: t`结果卡片` }]}
            note={config.show_process ? t`边做边更新卡片，步骤可以展开，也能中途停下。` : t`做的时候用表情示意，做完发一张卡片。`} />
          <SettledField name={t`群里带上最近几条`} note={t`有人 @ 它时，一起给它看的上文。`} inputMode="numeric" value={String(config.context_window ?? 10)} error={short && t`请填正整数`} onDone={(to) => {
            const n = Number(to), fine = Number.isSafeInteger(n) && n > 0;
            setShort(!fine);
            if (fine && n !== (config.context_window ?? 10)) change({ context_window: n });
          }} />
        </Sec>
        <Text block size="xs" tone="soft"><Trans>私聊里发 <Text mono tone="soft">/process on</Text> 或 <Text mono tone="soft">/process off</Text> 也能切换卡片。</Trans></Text>
        <Trouble of={save.error} />
      </Stack>
    </>
  );
}

/** Nobody is filled in, or the one that is may be out of date. Then the bot listens to no one in private. */
function WhoIsIt({ now, groups, onEdit }: { now: FeishuRuntimeStatus; groups: boolean; onEdit: () => void }) {
  const dm = now.refused_dm, filled = !now.needs_owner, claim = useFeishuChange();
  return (
    <Notice tone="bad" title={filled ? t`有人私聊机器人，它没有回答` : groups ? t`没填你的飞书账号，机器人现在不理任何私聊` : t`没填你的飞书账号，机器人现在谁都不理`}
      act={<Flex>{dm && <Button variant="primary" loading={claim.isPending} onClick={() => claim.mutate({ owner_open_id: dm.sender_id })}>{t`这是我`}</Button>}<Button onClick={onEdit}>{t`手动填写`}</Button></Flex>}>
      {filled ? <Trans>对方的账号和填着的 <Text mono tone="soft">{masked(now.owner_open_id)}</Text> 对不上。换过机器人或接法以后，你的账号编号也会变。</Trans> : t`它认不出哪个是你，所以私聊、指令和卡片按钮都没有反应，你自己发的也一样。`}
      {dm ? <>
        <Text block className="mt-2 [overflow-wrap:anywhere]">「{dm.text}」</Text>
        <Trans>{new Date(dm.at).toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" })} 私聊机器人，账号 <Text mono tone="soft">{masked(dm.sender_id)}</Text></Trans>
        <Text block size="xs" tone="soft" className="mt-2">{filled ? t`是你说的就点「这是我」，以后只听这个账号的。不是你说的别点，自己再私聊一句，它答了你，这条提示就会消失。` : t`是你说的就点「这是我」，以后只听这个账号的。不是你说的别点，自己再私聊一句，这里会换成新的。`}</Text>
      </> : <Text block size="xs" tone="soft" className="mt-2">{!now.running && t`先点下面的「启动监听」。`}{t`在飞书里私聊机器人随便说一句，几秒后那句话会出现在这里，点「这是我」就填好了。`}</Text>}
      {claim.error && <Trouble of={t`没保存成功：${claim.error.message}`} />}
    </Notice>
  );
}

type Shown = { open: boolean; onOpenChange: (open: boolean) => void };
function Me({ now, ...shown }: Shown & { now: string }) {
  const [id, setId] = useState(now), save = useFeishuChange();
  return (
    <Dialog size="sm" {...shown} title={t`你的飞书账号`} note={t`机器人的私聊、指令和卡片按钮只听这个账号的。`} foot={<Button variant="primary" loading={save.isPending} disabled={id.trim() === now} onClick={() => save.mutate({ owner_open_id: id.trim() }, { onSuccess: () => { shown.onOpenChange(false); toast(t`已保存`); } })}>{t`保存`}</Button>}>
      <TextField name="OpenID" className="font-mono text-xs" value={id} onChange={setId} placeholder="ou_xxx" note={t`不知道编号就私聊机器人一句，那句话会出现在「连接」这一页上，点「这是我」就行。`} />
      <Trouble of={save.error} />
    </Dialog>
  );
}
function Unbind(shown: Shown) {
  const qc = useQueryClient(), others = useProfiles().data?.filter((p) => p.enabled && p.bot).length ?? 0;
  return <Confirm danger {...shown} title={t`解绑飞书机器人？`} yes={t`确认解绑`} onYes={async () => { await api.unbindFeishu(); void qc.invalidateQueries({ queryKey: ["feishu"] }); toast(t`已解绑飞书机器人，保存的密钥也已删除。`); }}
    note={[t`只想停一会儿，用「停止监听」就够了。解绑会断开连接，并删掉存着的密钥。`, !!others && t`另外 ${others} 个档案的机器人也会一起断开。`].filter(Boolean).join("")} />;
}
