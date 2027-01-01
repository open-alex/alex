import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { api, type DirectoryWaitInfo } from "@/api/client";
import { elapsed } from "@/lib/workStatus";
import { Button, Jump } from "@/components/kit/button";
import { Stack, Text } from "@/components/kit/layout";
import { Panel } from "@/components/kit/parts";

export function DirectoryWait({ thread, wait }: { thread: string; wait: DirectoryWaitInfo }) {
  const query = useQueryClient();
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const tick = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(tick);
  }, []);
  const move = useMutation({
    mutationFn: (command: string) => api.useCopy(thread, command),
    onSettled: () => query.invalidateQueries({ queryKey: ["thread", thread] }),
  });
  const seconds = Math.max(0, Math.floor((now - Date.parse(wait.since)) / 1000));
  const duration = seconds < 60 ? t`${seconds} 秒` : elapsed(wait.since, now);
  const { command, title } = wait;
  return (
    <Stack className="kit pb-2">
      <Panel tone="calm" hooks={{ "data-directory-wait": "" }}
        title={<>{t`正在等`}{wait.thread_id ? <Jump to={`/c/${wait.thread_id}`}>{t`「${title}」`}</Jump> : title}{t`用完目录，已等 ${duration}`}</>}
        note={command && <>{t`副本从最近一次提交开始，原目录未提交的改动不会带过去。`}{wait.fresh && t`将新开执行器会话，带上任务要求和近期对话，无法保留完整上下文。`}</>}
        foot={command && <Button disabled={move.isPending} onClick={() => move.mutate(command)}>{move.isPending ? t`正在转到副本…` : t`不等了，去副本做`}</Button>}>
        {move.error && <Text size="xs" tone="bad" role="alert" block>{move.error.message}</Text>}
      </Panel>
    </Stack>
  );
}
