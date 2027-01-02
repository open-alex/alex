import { t } from "@lingui/core/macro";
import type { Entry } from "@/api/personal";
import { Badge } from "@/components/ui/badge";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Flex, Stack, Text } from "@/components/kit/layout";

/** What Feishu puts beside a name: the one behind it is no person, or let an app speak for him. */
const marksOf = (r: Entry) => [r.SenderIs === "agent" ? t`数字员工` : r.SenderIs === "bot" && t`机器人`, r.App && (r.AppName ? t`发自 ${r.AppName}` : t`由应用代发`)].filter((it): it is string => !!it);
/** Who said it, and whether that is a person. */
export const Who = ({ r, name, end }: { r: Entry; name?: string; end?: string }) => (
  <Flex wrap className="gap-x-2 gap-y-1"><Text strong className="[overflow-wrap:anywhere]">{name ?? (r.SenderName || t`未知发送人`)}</Text>{r.SenderMail && <Text size="xs" tone="soft" className="[overflow-wrap:anywhere]">{r.SenderMail}</Text>}{marksOf(r).map((it) => <Badge key={it} variant="secondary">{it}</Badge>)}{end && <Text size="xs" tone="faint" className="tabular-nums">{end}</Text>}</Flex>
);

const looks = (): Record<string, string> => ({ card: t`卡片`, image: t`图片`, file: t`文件`, video: t`视频`, audio: t`语音`, sticker: t`表情包`, forward: t`合并转发`, place: t`位置`, system: t`系统消息`, person: t`名片`, group: t`群分享`, event: t`日程`, gift: t`红包`, meeting: t`视频会议`, mail: t`邮件` });

/** What was said, as Feishu would show it. Others wrote it, so it loads no pictures. */
export function Said({ r }: { r: Entry }) {
  const look = r.Look ? looks()[r.Look] : "", body = r.Shown ?? r.Text;
  return (
    <Stack className="gap-1">
      {look && <Text size="xs" tone="faint">{look}</Text>}
      {!!body && (r.Look ? <Stack className="md max-h-80 overflow-auto [overflow-wrap:anywhere]"><MarkdownMessage evidence content={body} /></Stack>
        : <Text block className="max-h-48 overflow-auto leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]">{body}</Text>)}
      {r.Cut ? <Text size="xs" tone="soft">{t`只存下了前面一部分，全文请在飞书里看。`}</Text> : r.Look === "card" && !body && <Text size="xs" tone="soft">{t`这张卡片读不出内容，请在飞书里看。`}</Text>}
    </Stack>
  );
}
