import { language } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { groupsApi, type GroupInfo, type GroupsInfo } from "@/api/groups";
import { Button, Go, Jump } from "@/components/kit/button";
import { Confirm, Dialog } from "@/components/kit/dialog";
import { AreaField, Pick, PickField, Switch, SwitchField } from "@/components/kit/form";
import { Stack, Text } from "@/components/kit/layout";
import { Notice, Sec } from "@/components/kit/page";
import { Code, Facts, Fold, Row, Tag, type Tone } from "@/components/kit/parts";
import { formatTokens } from "@/components/models/modelUtils";
import { Reading } from "@/components/Unread";
import { Trouble } from "./capability";
import { useFeishu } from "./feishu";

/** What a main bot made before they were asked for has to get at Feishu itself, see feishu_registration.go. */
const GOINGS = ["im.chat.member.bot.added_v1", "im.chat.member.bot.deleted_v1", "im.chat.disbanded_v1"];
export const useGroups = () => useQuery({ queryKey: ["groups"], queryFn: groupsApi.list, refetchInterval: 10_000 });
const keyOf = (g: GroupInfo) => g.profile_id + g.chat_id, used = ({ answered, tokens }: GroupInfo["today"]) => tokens ? t`${answered} 次 · ${formatTokens(tokens)} token` : t`${answered} 次`;

/** Why no group gets an answer now, and what only the owner can do about it. */
export function CannotAnswer({ of: { problem, his_alone } }: { of: GroupsInfo }) {
  const where = his_alone.join(language === "en" ? ", " : "、");
  return <>
    {problem && <Notice tone="bad" title={t`现在哪个群都不回答：${problem}`} act={<Go variant="secondary" to="/settings?section=judge">{t`去开分类器`}</Go>} />}
    {where && <Notice title={t`${where} 上的 Claude 没有能用来回答别人的登录`}>{t`存在系统钥匙串里的读不到。在那台设备上运行 claude setup-token，把得到的 token 设成设备程序的环境变量 CLAUDE_CODE_OAUTH_TOKEN。没设之前由 Codex 来答，选了仓库的机器人档案答不了。`}</Notice>}
  </>;
}

/** The answer to a change is the new list. The main bot's groups are kept with its settings, so those are read again too. */
function useChange<T>(change: (arg: T) => Promise<GroupsInfo>) {
  const qc = useQueryClient();
  return useMutation({
    scope: { id: "groups" }, mutationFn: change,
    onSuccess: async (now) => {
      await qc.cancelQueries({ queryKey: ["groups"] }); // one asked for before this change would bring the old list back
      qc.setQueryData(["groups"], now);
      void qc.invalidateQueries({ queryKey: ["feishu"] });
    },
  });
}

/** The groups each bot is in, how much it answered there, and where it may. */
export function Groups() {
  const q = useGroups(), nameless = useFeishu().status.data?.nameless, [by, setBy] = useState(""), [asking, setAsking] = useState(false), [net, setNet] = useState<{ n: number; open: boolean }>({ n: 0, open: false }), [seen, setSeen] = useState(""), [open, setOpen] = useState(false);
  const turn = useChange(({ g, on }: { g: GroupInfo; on: boolean }) => groupsApi.turn(g, on));
  if (!q.data) return <Sec name={t`在哪些群里回答`} bare><Reading of={q} /></Sec>;
  const { groups, problem, networks } = q.data, on = groups.filter((g) => g.open).length, bots = [...new Set(groups.map((g) => g.by))], shown = groups.filter((g) => !by || !bots.includes(by) || g.by === by), one = groups.find((g) => keyOf(g) === seen);
  const state = (g: GroupInfo): [Tone, string] => g.off ? ["faint", t`机器人停用着`] : g.voice === "silent" ? ["faint", t`全群静默`] : g.voice === "other" ? ["faint", t`无发言权`] : !g.open ? ["faint", t`关着`] : problem ? ["warn", t`开着`] : ["good", g.unasked ? t`没有 @ 也答` : t`@ 它就回答`];
  return (
    <>
      <CannotAnswer of={q.data} />
      {nameless && <Notice>{nameless}</Notice>}
      <Stack className="gap-2">
        <Sec name={t`在哪些群里回答`} note={groups.length ? t`${on}/${groups.length} 个开着` : undefined} acts={<>{bots.length > 1 && <Pick label={t`按机器人看`} value={bots.includes(by) ? by : ""} onChange={setBy} of={[{ value: "", label: t`全部机器人` }, ...bots]} />}{on > 0 && <Button onClick={() => setAsking(true)}>{t`全部关掉`}</Button>}</>}>
          {shown.map((g) => {
            const [tone, word] = state(g), name = g.name || t`没取到群名`;
            return <Row key={keyOf(g)} hooks={{ "data-group": g.chat_id }} title={name} opens={t`设置「${name}」`} onOpen={() => { setSeen(keyOf(g)); setOpen(true); }} note={[g.by, g.added_by === "you" ? t`你拉进去的` : g.added_by ? t`同事拉进去的` : "", t`今天 ${used(g.today)}`, t`近 7 天 ${used(g.week)}`].filter(Boolean).join(" · ")}
              value={<Tag tone={tone}>{word}</Tag>} control={[<Switch key="on" label={t`在「${name}」里回答`} checked={g.open} disabled={turn.isPending} onChange={(to) => turn.mutate({ g, on: to })} />]} />;
          })}
          {!groups.length && <Row title={<Text tone="soft">{t`还没有进过群。`}</Text>} />}
        </Sec>
        {turn.error && <Trouble of={t`没改成：${turn.error.message}`} />}
        <Text block size="xs" tone="soft" className="leading-5">{t`在群里只查不改。发之前先检查一遍，没有把握的不进群，放到`}<Jump to="/progress?show=owner">{t`等你`}</Jump>{t`里。主机器人默认不在群里说话，有人 @ 过它，那个群就会列在这里，由你打开。`}</Text>
      </Stack>
      <Stack className="gap-1">
        <Sec name={t`不让带出去的`}><Row title={t`你的网段`} note={t`草稿里出现这些网段的地址，就不发到群里。连着的设备自己的地址，不登记也认得。`} value={networks.length ? t`${networks.length} 个` : t`没有登记`} onOpen={() => setNet((was) => ({ n: was.n + 1, open: true }))} /></Sec>
        <Fold name={t`主机器人进了群，这里却没有？`}><Stack className="gap-2 pt-1"><Text block size="xs" tone="soft" className="leading-5">{t`早先建的主机器人收不到进群、退群的消息。到飞书开放平台打开这个应用，在「事件与回调」里加上这三个事件，再发布一个版本：`}</Text><Code>{GOINGS.join("\n")}</Code></Stack></Fold>
      </Stack>
      {one && <One g={one} open={open} onOpenChange={setOpen} />}
      <Networks key={net.n} saved={networks} open={net.open} onOpenChange={(to) => setNet((was) => ({ ...was, open: to }))} />
      <CloseAll n={on} open={asking} onOpenChange={setAsking} />
    </>
  );
}

type Shown = { open: boolean; onOpenChange: (open: boolean) => void };
function One({ g, ...shown }: Shown & { g: GroupInfo }) {
  const voice = useChange((mode: string) => groupsApi.voice(g, mode)), join = useChange((on: boolean) => groupsApi.unasked(g, on)), mute = ["silent", "other"].includes(g.voice), failed = voice.error ?? join.error;
  return (
    <Dialog {...shown} title={g.name || t`没取到群名`} note={g.open ? undefined : t`这个群现在关着，打开以后下面的才起作用。`}>
      <Facts wide of={[[t`机器人`, g.by], [t`今天`, used(g.today)], [t`近 7 天`, used(g.week)], [t`群编号`, <Text key="id" mono className="[overflow-wrap:anywhere]">{g.chat_id}</Text>]]} />
      <PickField name={t`本群发言身份`} value={g.voice} disabled={voice.isPending || !g.open} onChange={(to) => voice.mutate(to)} of={[{ value: "auto", label: t`按群规则，只答一次` }, { value: "only", label: t`仅此机器人`, disabled: g.off }, ...(g.voice === "other" ? [{ value: "other", label: t`已指定其他身份`, disabled: true }] : []), { value: "silent", label: t`所有机器人静默` }]} />
      <SwitchField name={t`没有 @ 也答`} note={t`有人提问，3 分钟没人回答，又归它管，它才接话。有人答了或你在群里说了话，它就不插话。`} checked={g.unasked} disabled={join.isPending || mute || !g.open} onChange={(on) => join.mutate(on)} />
      {g.unasked && <Text block size="xs" tone="soft" className="leading-5">{t`它一直不接话，多半是应用收不到没有 @ 的消息：到飞书开放平台给这个应用开通「获取群组中所有消息」（im:message.group_msg），再发布一个版本。`}</Text>}
      {failed && <Trouble of={t`没改成：${failed.message}`} />}
    </Dialog>
  );
}
/** The owner's own ranges. An address within them in a draft would say where the devices are. */
function Networks({ saved, ...shown }: Shown & { saved: string[] }) {
  const qc = useQueryClient(), [words, setWords] = useState(saved.join("\n"));
  const save = useMutation({
    mutationFn: () => groupsApi.networks(words.split("\n")),
    onSuccess: async (networks) => { await qc.cancelQueries({ queryKey: ["groups"] }); qc.setQueryData<GroupsInfo>(["groups"], (now) => now && { ...now, networks }); shown.onOpenChange(false); },
  });
  return (
    <Dialog size="sm" {...shown} title={t`你的网段`} note={t`草稿里出现这些网段的地址，就不发到群里。`} foot={<Button variant="primary" loading={save.isPending} disabled={words === saved.join("\n")} onClick={() => save.mutate()}>{t`保存网段`}</Button>}>
      <AreaField name={t`一行一个`} rows={4} className="font-mono text-xs" value={words} onChange={setWords} placeholder="192.168.1.0/24" />
      <Trouble of={save.error} />
    </Dialog>
  );
}
function CloseAll({ n, ...shown }: Shown & { n: number }) {
  const close = useChange(groupsApi.closeAll);
  return <Confirm {...shown} title={t`关掉这 ${n} 个群？`} note={t`正在答的马上停下，之后 @ 它也不回，要一个一个再打开。以后新拉它进去的群不受影响。`} yes={t`全部关掉`} onYes={() => close.mutateAsync(undefined)} />;
}
