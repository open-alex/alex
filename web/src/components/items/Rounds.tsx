import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, type MissionDetail, type RoundReceipt } from "@/api/client";
import { Button, Go } from "@/components/kit/button";
import { Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Mark, Row } from "@/components/kit/parts";
import { locale } from "@/i18n";

function decision(value: string) {
  switch (value) {
    case "done": return t`已给出结果`;
    case "go_on": return t`还有内容要核对，继续下一轮`;
    case "ask_owner": return t`需要你答复`;
    case "stuck": return t`暂时无法继续`;
    default: return t`未能确认进展`;
  }
}
const roundFacts = (r: RoundReceipt) => [
  r.failed_turn && t`本轮未成功`, r.files_changed > 0 && t`改动 ${r.files_changed} 个文件`, r.commands_ok > 0 && t`命令成功 ${r.commands_ok} 次`, r.commands_failed > 0 && t`命令未成功 ${r.commands_failed} 次`,
  r.check === "passed" && t`独立检查通过`, r.check === "failed" && t`独立检查未通过`, !r.progress && t`没有新增执行证据`,
].filter(Boolean).join(" · ");

/** It goes on by itself for a few rounds. What each of them decided, and on what grounds. Only what he ticks off himself counts as accepted. */
export function Rounds({ data }: { data: MissionDetail }) {
  const qc = useQueryClient(), { mission, continuation: record } = data;
  const stop = useMutation({
    mutationFn: ({ thread_id, id }: NonNullable<MissionDetail["continuation"]>) => api.stopContinuation(thread_id, id),
    onSettled: () => Promise.all([["mission", mission.ID], ["progress"]].map((queryKey) => qc.invalidateQueries({ queryKey }))),
  });
  if (!record) return null;
  const { round, limit, until, evidence, thread_id: thread, reason, state } = record, historical = record.historical || record.revision !== mission.CurrentRevisionNo || mission.Status !== "active";
  const active = state === "working" || state === "ready", waiting = !historical && !active && state === "done", outstanding = evidence.at(-1)?.round !== round;
  const pending = data.revisions?.find((r) => r.RevisionNo === record.revision)?.Milestones?.filter((_, i) => !data.workspace.checked?.includes(i)) ?? [];
  const status = historical ? t`历史记录` : waiting ? t`待你验收` : state === "ready" ? t`等待下一轮` : active ? t`正在推进` : state === "stopped" ? t`已停止续轮` : decision(state);
  const context = historical ? t`这是第 ${record.revision} 版目标的记录，不代表当前进展。` : reason || (state === "ready" ? t`上轮还有内容要核对，正在等执行位置。` : t`本轮结束后会核对结果，再决定是否继续。`);
  return (
    <Stack as="section" aria-label={t`自动推进`} data-rounds>
      <Sec name={t`自动推进`} note={t`第 ${round} 轮，最多 ${limit} 轮`} acts={record.can_stop && active && !historical && <Button disabled={stop.isPending} loading={stop.isPending} onClick={() => stop.mutate(record)}>{t`停止自动推进`}</Button>}>
        <Row title={status} lead={<Mark {...active && !historical ? { tone: "live" as const } : waiting || state === "ask_owner" && !historical ? { tone: "warn" as const } : { tone: "calm" as const, dashed: true }} />}
          note={<Stack className="gap-0.5"><Text size="xs" tone="soft" role="status">{context}</Text>{active && !historical && <Text size="xs" tone="faint">{t`只在 ${new Date(until).toLocaleString(locale)} 前安排下一轮。停止后，已写入的文件会保留。`}</Text>}{stop.error && <Text size="xs" tone="bad" role="alert">{stop.error.message}</Text>}</Stack>}
          control={[<Go key="o" variant="secondary" to={"/c/" + thread}>{state === "ask_owner" && !historical ? t`到原对话答复` : t`打开原对话`}</Go>]} />
        {evidence.map((r) => {
          const facts = roundFacts(r);
          return (
            <Row key={r.round} title={t`第 ${r.round} 轮`} hooks={{ "data-round": r.round }} lead={<Mark tone="calm" />}
              note={<Stack className="gap-0.5"><Text size="xs" tone="soft">{r.decision === "go_on" && r.round === round && !active ? t`仍有内容待核对` : decision(r.decision)}</Text>{r.summary && <Text size="xs" tone="soft" className="whitespace-pre-wrap">{r.summary}</Text>}{facts && <Text size="xs" tone="faint">{facts}</Text>}</Stack>}
              control={[r.reply_id && <Go variant="secondary" to={`/c/${thread}?reply=${encodeURIComponent(r.reply_id)}`}>{t`查看本轮答复`}</Go>]} />
          );
        })}
        {outstanding && <Row title={t`第 ${round} 轮`} hooks={{ "data-round": round }} lead={<Mark {...active && !historical ? { tone: "live" as const } : { tone: "calm" as const, dashed: true }} />} note={active && !historical ? t`等本轮执行结果` : t`本轮没有核验记录`} />}
        {!historical && pending.length > 0 && <Row title={t`待本人核对的验收条件`} note={<Text size="xs" tone="soft" className="whitespace-pre-wrap">{pending.join("\n")}</Text>} lead={<Mark tone="warn" />} />}
      </Sec>
    </Stack>
  );
}
