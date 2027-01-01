import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type FeishuConfig, type FeishuRegisterPollResponse, type FeishuTestResponse } from "@/api/client";
import { Away, Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { ChipsField, PickField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Code, Facts, Fold } from "@/components/kit/parts";
import { toast } from "@/components/shell/Toast";
import { Part, Trouble } from "./capability";
import { masked, Scan } from "./feishuScan";

const SCOPES = ["im:message", "im:message:send_as_bot", "im:message:readonly", "im:message.p2p_msg:readonly", "im:message.reactions:read", "im:message.group_at_msg:readonly", "im:message.group_msg", "im:chat:read", "im:chat.members:bot_access", "im:resource", "cardkit:card:write"];
const EVENTS = ["im.message.receive_v1", "im.message.recalled_v1", "im.message.reaction.created_v1", "im.chat.member.bot.added_v1", "im.chat.member.bot.deleted_v1", "im.chat.disbanded_v1", "card.action.trigger"];
type Brand = "feishu" | "lark";
const brands = () => [{ value: "feishu" as const, label: t`飞书国内版` }, { value: "lark" as const, label: t`Lark 国际版` }];
export const sendTest = { mutationFn: api.sendFeishuTestMessage, onSuccess: () => toast(t`测试卡片已发到你的飞书。`), onError: (e: Error) => toast(e.message, { bad: true }) };

/** One scan makes the bot, gives it what it needs and connects it. */
export function Connect({ open, onOpenChange, onManual }: { open: boolean; onOpenChange: (open: boolean) => void; onManual: () => void }) {
  const qc = useQueryClient(), [brand, setBrand] = useState<Brand>("feishu"), [name, setName] = useState(t`Alex 助理`), [step, setStep] = useState<"form" | "scan" | FeishuRegisterPollResponse>("form"), test = useMutation(sendTest), done = typeof step === "object" ? step : undefined;
  const manual = <Button variant="ghost" onClick={onManual}>{t`改用手动填写`}</Button>;
  return (
    <Dialog hold={step !== "form"} open={open} onOpenChange={(to) => { onOpenChange(to); if (!to) setStep("form"); }} size={step === "scan" ? "lg" : "md"}
      title={done ? t`「${done.display_name || name}」已创建并接入` : t`扫码接入`} note={done ? t`密钥已加密保存，正在连接飞书。` : t`在飞书里确认一次，机器人就建好了，权限也一起配好。`}
      foot={done ? <><Button loading={test.isPending} onClick={() => test.mutate()}>{t`发送测试消息`}</Button><Button variant="primary" onClick={() => { onOpenChange(false); setStep("form"); }}>{t`完成`}</Button></>
        : step === "scan" ? <>{manual}<Button onClick={() => setStep("form")}>{t`上一步`}</Button></>
        : <>{manual}<Button variant="primary" onClick={() => setStep("scan")}>{t`生成二维码`}</Button></>}>
      {done ? <>
        <Facts wide of={[["App ID", <Text key="a" mono>{masked(done.app_id)}</Text>], [t`你的飞书账号`, <Text key="b" mono>{masked(done.owner_open_id)}</Text>]]} />
        <Text block className="leading-6">{t`打开飞书搜这个机器人，发一句「你好」，它只回答你本人。拉进群以后先 @ 它一次，再到「群聊」里打开那个群。`}</Text>
        <Trouble of={done.last_error} />
      </> : step === "scan" ? <Scan begin={() => api.startFeishuRegister({ bot_name: name.trim() || t`Alex 助理`, brand })} ask={api.pollFeishuRegister} onEnd={(res) => { setStep(res); void qc.invalidateQueries({ queryKey: ["feishu"] }); }} />
        : <>
          <ChipsField name={t`账号区域`} note={t`选错了也没关系，扫码后会自动换过来。`} value={brand} onChange={setBrand} of={brands()} />
          <TextField name={t`机器人名字`} value={name} onChange={setName} maxLength={32} placeholder={t`Alex 助理`} note={t`私聊和群里看到的名字，以后可以在飞书里改。`} />
          <Fold name={t`会申请哪些权限`} note={String(SCOPES.length)}><Stack className="gap-3 pt-2"><Part name={t`权限`}><Text mono className="leading-5 [overflow-wrap:anywhere]">{SCOPES.join("  ")}</Text></Part><Part name={t`事件`}><Text mono className="leading-5 [overflow-wrap:anywhere]">{EVENTS.join("  ")}</Text></Part></Stack></Fold>
          <Text block size="xs" tone="soft">{t`密钥加密保存在 Alex 所在的设备上，不再显示，也不会交给执行器。`}</Text>
        </>}
    </Dialog>
  );
}

const MODES = ["ws", "lark_cli", "http"] as const;
/** An app that is there already: its id and secret, and who the owner is. */
export function Manual({ open, onOpenChange, config, scopes, onScan }: { open: boolean; onOpenChange: (open: boolean) => void; config: FeishuConfig; scopes?: string; onScan: () => void }) {
  const qc = useQueryClient(), had = config.mode === "lark_cli" || config.mode === "http" ? config.mode : "ws";
  const [brand, setBrand] = useState<Brand>(config.brand === "lark" ? "lark" : "feishu"), [name, setName] = useState(config.display_name || t`Alex 助理`), [app, setApp] = useState(config.app_id ?? ""), [secret, setSecret] = useState(""), [owner, setOwner] = useState(config.owner_open_id ?? "");
  const [mode, setMode] = useState<(typeof MODES)[number]>(had), [base, setBase] = useState(config.base_url ?? ""), [tried, setTried] = useState<FeishuTestResponse>();
  const ready = mode === "ws" ? !!app.trim() && (!!secret.trim() || !!config.has_app_secret) : mode !== "http" || /^https?:\/\/\S+$/.test(base.trim());
  const test = useMutation({
    mutationFn: () => api.testFeishuConnection({ brand, app_id: app.trim() || undefined, app_secret: secret.trim() || undefined }),
    onSuccess: setTried, onError: (e: Error) => setTried({ ok: false, brand, error: e.message, hint: t`请检查网络，或查看 Alex 的日志。` }),
  });
  const save = useMutation({
    mutationFn: () => {
      // Feishu numbers the same person differently in every app, and lark-cli brings its own. The sandbox has no accounts,
      // but without one filled in it answers everybody.
      const stale = mode !== "http" && (app.trim() !== (config.app_id ?? "") || mode !== config.mode) && owner.trim() === config.owner_open_id;
      return api.updateFeishuConfig({
        allowed_chat_ids: config.allowed_chat_ids, bot_open_id: app.trim() === config.app_id ? config.bot_open_id : undefined, enabled: true, mode, brand, display_name: name.trim() || t`Alex 助理`, app_id: app.trim(),
        owner_open_id: stale ? "" : owner.trim(), base_url: mode === "http" ? base.trim() : "", context_window: config.context_window ?? 10, default_tier: config.default_tier || "default", show_process: config.show_process ?? false, app_secret: secret.trim() || undefined, start_now: true,
      });
    },
    onSuccess: (saved) => { qc.setQueryData(["feishu", "config"], saved); void qc.invalidateQueries({ queryKey: ["feishu"] }); toast(t`已保存，机器人已启动。`); onOpenChange(false); },
  });
  return (
    <Dialog hold size="lg" open={open} onOpenChange={onOpenChange} title={config.app_id ? t`编辑配置` : t`手动接入`} note={t`用一个已经建好的飞书或 Lark 应用。`}
      foot={<><Button variant="ghost" onClick={onScan}>{t`改用扫码`}</Button><Button variant="primary" disabled={!ready} loading={save.isPending} onClick={() => save.mutate()}>{t`保存并启动`}</Button></>}>
      <Fold start={!config.app_id} name={t`先在开放平台配好`}>
        <Stack className="gap-4 pt-2">
          <Part name={t`1. 新建企业自建应用，在「添加应用能力」里启用「机器人」`}><Flex wrap><Away href="https://open.feishu.cn/app">{t`打开飞书开放平台`}</Away><Away href="https://open.larksuite.com/app">{t`打开 Lark 控制台`}</Away></Flex></Part>
          <Part name={t`2. 在「权限管理」里批量导入这一段`}><Stack className="max-h-52 overflow-auto"><Code label="scopes.json">{scopes || JSON.stringify({ scopes: { tenant: SCOPES, user: [] } }, null, 2)}</Code></Stack></Part>
          <Part name={t`3. 在「事件与回调」里选「使用长连接接收事件」，订阅这些事件，再创建版本并发布`}><Code label={t`要订阅的事件`}>{EVENTS.join("\n")}</Code></Part>
          <Text block size="xs" tone="soft" className="leading-5 [overflow-wrap:anywhere]">{t`要让 Alex 收到私聊里的 OK，请开通 im:message.reactions:read 并订阅 im.message.reaction.created_v1。点 OK 不会批准操作，审批请用卡片上的按钮。`}</Text>
        </Stack>
      </Fold>
      <ChipsField name={t`账号区域`} value={brand} onChange={setBrand} of={brands()} />
      <TextField name={t`机器人名字`} value={name} onChange={setName} />
      <TextField name="App ID" className="font-mono text-xs" value={app} onChange={setApp} placeholder="cli_a1b2c3d4e5f6" />
      <TextField name="App Secret" type="password" autoComplete="new-password" value={secret} onChange={setSecret} placeholder={config.has_app_secret ? t`已加密保存，留空就不改` : t`输入后加密保存`} />
      <TextField name={t`你的飞书账号（OpenID）`} className="font-mono text-xs" value={owner} onChange={setOwner} placeholder={t`ou_xxx（只听这个账号的）`} note={!owner.trim() && mode !== "http" ? t`不填的话机器人谁都不理。不知道编号就先保存，再私聊机器人一句，回到这里点「这是我」。` : undefined} />
      <Fold start={had !== "ws"} name={t`高级：接入模式`}>
        <Stack className="gap-4 pt-2">
          <PickField name={t`运行模式`} value={mode} onChange={(to) => setMode(to as typeof mode)} of={[{ value: "ws", label: t`长连接（推荐）` }, { value: "lark_cli", label: t`用这台设备上的 lark-cli` }, { value: "http", label: t`HTTP（测试用）` }]} />
          {mode === "http" && <TextField name={t`测试地址`} value={base} onChange={setBase} placeholder="http://127.0.0.1:19000" />}
        </Stack>
      </Fold>
      <Flex wrap className="items-start">
        <Button loading={test.isPending} onClick={() => test.mutate()}>{t`测试连接`}</Button>
        {tried && <Text role={tried.ok ? "status" : "alert"} tone={tried.ok ? "ok" : "bad"} size="xs" className="flex-1 basis-52 pt-1 leading-5">{tried.ok ? t`测试连接通过，机器人是「${tried.bot_name || t`飞书机器人`}」` : <>{t`测试未通过：`}{tried.error}{tried.hint && <Text block size="xs" tone="soft">{tried.hint}</Text>}</>}</Text>}
      </Flex>
      <Trouble of={save.error} />
    </Dialog>
  );
}

/** What was added to new bots after this one was made. The bot stays the same, it only gets what it lacks. */
export function Mend({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const qc = useQueryClient();
  const end = (done: FeishuRegisterPollResponse) => {
    onOpenChange(false);
    const left = done.lacks?.join(" ");
    toast(left ? t`你确认了，但飞书还没给这些：${left}。过一会儿再看，还缺就到飞书开发者后台加。` : t`补好了，机器人还是这一个。`, left ? { bad: true } : undefined);
    void qc.invalidateQueries({ queryKey: ["feishu"] });
  };
  return <Dialog hold size="lg" open={open} onOpenChange={onOpenChange} title={t`补权限`} foot={<Button onClick={() => onOpenChange(false)}>{t`取消`}</Button>}>{open && <Scan again begin={() => api.startFeishuRegister({ again: true })} ask={api.pollFeishuRegister} onEnd={end} />}</Dialog>;
}
