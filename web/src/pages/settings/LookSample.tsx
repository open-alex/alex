import { t } from "@lingui/core/macro";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Flex, Stack } from "@/components/kit/layout";

/** A piece of a conversation, drawn with the parts the conversation itself uses. */
export const LookSample = () => (
  <Stack as="section" aria-label={t`示例`} className="gap-3 rounded-[10px] bg-raise p-4">
    <Flex data-user-message className="justify-end"><Stack className="rounded-[16px] bg-[var(--fill-strong)] px-3.5 py-2.5 leading-[1.6]">{t`登录页改好了吗？`}</Stack></Flex>
    <MarkdownMessage content={t`改好了，验证码能收到，输错五次会锁住。先看 \`登录\` 这一组检查的结果。` + "\n\n```bash\nmake regression\n```"} />
    <Stack className="alex-shell-card"><Stack className="alex-shell-body">{"$ make regression\n" + t`25 项通过，没有失败`}</Stack></Stack>
  </Stack>
);
