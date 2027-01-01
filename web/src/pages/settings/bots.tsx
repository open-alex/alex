import { language } from "@/i18n";
import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useQuery } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { useLocation } from "wouter";
import { profilesApi, type ProfileInfo, type ProfileItem } from "@/api/profiles";
import { Button, Jump } from "@/components/kit/button";
import { Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Row, Tag, type Tone } from "@/components/kit/parts";
import { formatRelativeTime } from "@/components/models/modelUtils";
import { Reading } from "@/components/Unread";
import { CannotAnswer, useGroups } from "./groups";

export const useProfiles = () => useQuery({ queryKey: ["profiles"], queryFn: profilesApi.list, retry: false });
export const join = (list: string[]) => list.join(language === "en" ? ", " : "、");
export const quote = (list: ProfileItem[]) => join(list.map((p) => t`「${p.name}」`));

export function State({ of: { bot, enabled } }: { of: ProfileInfo }) {
  const [tone, word]: [Tone, string] = !enabled ? ["faint", t`已停用`] : !bot ? ["faint", t`还没有机器人`] : bot.state === "connected" ? ["good", t`机器人已连上`] : bot.state === "failed" ? ["bad", t`机器人连不上`] : bot.state === "waiting" ? ["warn", t`等主机器人连上`] : ["live", t`正在连接`];
  return <Tag tone={tone} dashed={!bot && enabled}>{word}</Tag>;
}

/** The other bots: what each is for, and whether it answers. One opens at an address of its own. */
export function Bots() {
  const q = useProfiles(), groups = useGroups().data, [, go] = useLocation();
  return (
    <>
      {groups && <CannotAnswer of={groups} />}
      <Stack className="gap-2">
        <Sec name={t({ message: "机器人档案", context: "导航" })} note={t`一份写清一个机器人管什么、怎么说话、能用什么`} acts={<Button icon={<Plus />} onClick={() => go("/profiles/new")}>{t`新建`}</Button>}>
          {q.data?.map((p) => (
            <Row key={p.id} title={p.name} to={"/profiles/" + p.id} value={<State of={p} />}
              note={[p.solves || t`还没写解决什么`, p.style_with.length > 0 && t`和${quote(p.style_with)}共用说话方式`, p.sources_with.length > 0 && t`和${quote(p.sources_with)}共用工具和资料`, t`${formatRelativeTime(p.updated_at)}改过`].filter(Boolean).join(" · ")} />
          ))}
          {q.data && !q.data.length && <Row title={<Text tone="soft">{t`还没有机器人档案`}</Text>} />}
          {!q.data && <Row title={<Reading of={q} />} />}
        </Sec>
        <Text block size="xs" tone="soft" className="leading-5">{t`谁把机器人拉进群都行，@ 它才回答，只用这份机器人档案里选好的资料，只查不改。没有把握的留给你。`}<Jump to="/settings?section=groups">{t`看它在哪些群里`}</Jump></Text>
        <Text block size="xs" tone="soft" className="leading-5"><Trans>你自己的 Alex 不在这里：称呼和沟通偏好在<Jump to="/settings?section=profile">个人档案</Jump>里写，它的飞书机器人在<Jump to="/settings?section=feishu">连接</Jump>里连。</Trans></Text>
      </Stack>
    </>
  );
}
