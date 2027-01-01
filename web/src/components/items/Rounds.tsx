import { t } from "@lingui/core/macro";
import { Pause, Play } from "lucide-react";
import { Fragment } from "react";
import type { GoalCheck, MissionDetail, RoundReceipt } from "@/api/client";
import { Button, Go } from "@/components/kit/button";
import { Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Mark, Menu, Row } from "@/components/kit/parts";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { locale } from "@/i18n";
import { beingChecked, ROUNDS, standing, underWay, useSteer } from "./usePursuit";

function decision(r: RoundReceipt) {
  if (r.failed_turn) return t`这一轮没做完`;
  switch (r.decision) {
    case "ask_owner": return t`停下来问你`;
    case "stuck": return t`说做不下去了`;
    case "done": return t`说做完了`;
    default: return "";
  }
}
const facts = (r: RoundReceipt) => [
  decision(r), !!r.missing?.length && t`还差第 ${r.missing.join(t`、`)} 条`, r.files_changed > 0 && t`改动 ${r.files_changed} 个文件`, r.commands_ok > 0 && t`命令成功 ${r.commands_ok} 次`, r.commands_failed > 0 && t`命令未成功 ${r.commands_failed} 次`,
  r.check === "passed" && t`独立检查通过`, r.check === "failed" && t`独立检查未通过`, r.own && !r.progress && !r.failed_turn && t`没有新进展`,
].filter(Boolean).join(" · ");

/** What another model found when it opened what was made. */
function Checked({ of: c }: { of: GoalCheck }) {
  const back = c.found?.filter((f) => f.verdict === "fail") ?? [], unseen = c.found?.filter((f) => f.verdict === "unseen") ?? [], who = harnessDisplayName(c.harness ?? "");
  const title = !c.state ? t`${who} 在逐条核对` : c.state === "refused" ? t`${who} 核对，退回 ${back.length} 条` : c.state === "passed" ? t`${who} 核对过了` : t`没能核对`;
  const lines = [...back, ...unseen].map((f) => f.verdict === "fail" ? t`第 ${f.number} 条：${f.why ?? ""}` : t`第 ${f.number} 条看不到：${f.why ?? ""}`);
  if (c.left_out?.length) lines.push(t`原话里还有没写进标准的：${c.left_out.join(t`；`)}`);
  if (c.why) lines.push(c.why);
  return (
    <Row title={title} hooks={{ "data-check": c.state ?? "going" }} lead={<Mark {...!c.state ? { tone: "live" } : c.state === "refused" ? { tone: "warn" } : c.state === "passed" ? { tone: "good", value: 1 } : { tone: "calm", dashed: true }} />}
      note={!!lines.length && <Stack className="gap-0.5">{lines.map((text) => <Text key={text} size="xs" tone="soft">{text}</Text>)}</Stack>}
      control={[c.thread_id && <Go key="o" variant="secondary" to={`/c/${c.thread_id}${c.reply_id ? "?reply=" + encodeURIComponent(c.reply_id) : ""}`}>{t`看核对过程`}</Go>]} />
  );
}

/** It goes on by itself, round after round. What came of each, as Alex has it on record. Only what he ticks off himself counts as accepted. */
export function Rounds({ data, mine }: { data: MissionDetail; mine: boolean }) {
  const p = data.pursuit, steer = useSteer(data.mission.ID, p?.thread_id ?? "");
  if (!p) return null;
  const { round, limit, until, thread_id: thread } = p, going = underWay(p), at = standing(p), rounds = p.rounds ?? [], open = going && !beingChecked(p) && rounds.at(-1)?.round !== round;
  const why = p.historical ? undefined : p.reason || (p.state === "pursuing" ? t`这一轮做完就核对还差什么，差就接着做下一轮。` : p.state === "holding" ? t`好了自动接上。` : undefined);
  return (
    <Stack data-rounds={p.state}>
      <Sec name={t`自动推进`} note={t`第 ${round} 轮`} acts={mine && !p.historical && p.state !== "reached" && <>
        <Menu label={t`多少轮问我一次`} trigger={<Button variant="ghost">{t`满 ${limit} 轮问我`}</Button>} items={ROUNDS.map((n) => ({ label: t`每 ${n} 轮问我一次`, checked: p.every === n, onSelect: () => steer.mutate({ action: "every", every: n }) }))} />
        <Button icon={going ? <Pause /> : <Play />} loading={steer.isPending} onClick={() => steer.mutate({ action: going ? "pause" : "resume" })}>{going ? t`暂停` : t`继续`}</Button>
      </>}>
        <Row title={at.word} lead={<Mark {...at} />}
          note={<Stack className="gap-0.5">{why && <Text size="xs" tone="soft" role="status" className="whitespace-pre-wrap">{why}</Text>}{going && <Text size="xs" tone="faint">{t`做到 ${new Date(until).toLocaleString(locale, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" })} 还没完，也会先问你。`}</Text>}{steer.error && <Text size="xs" tone="bad" role="alert">{steer.error.message}</Text>}</Stack>}
          control={[<Go key="o" variant="secondary" to={"/c/" + thread}>{p.state === "asking" ? t`到对话里说` : t`打开对话`}</Go>]} />
        {open && <Row title={t`第 ${round} 轮`} hooks={{ "data-round": round }} lead={<Mark tone="live" />} note={p.state === "holding" ? t`还没开始` : t`正在做`} />}
        {[...rounds].reverse().map((r, n) => {
          const line = facts(r), word = !r.own && n < rounds.length - 1; // what he said in between is no round
          const checks = n && rounds[rounds.length - n].round === r.round ? [] : p.checks?.filter((c) => c.round === r.round) ?? []; // after the last turn of that round
          return (<Fragment key={`${r.round}-${n}`}>
            {[...checks].reverse().map((c) => <Checked key={c.thread_id ?? c.round} of={c} />)}
            <Row title={word ? t`你补的一句` : t`第 ${r.round} 轮`} hooks={word ? { "data-word": r.round } : { "data-round": r.round }} lead={<Mark {...word && !r.failed_turn ? { tone: "calm", dashed: true } : r.failed_turn ? { tone: "bad" } : r.progress ? { tone: "good", value: 1 } : { tone: "calm" }} />}
              note={<Stack className="gap-0.5">{r.summary && <Text size="xs" tone="soft" className="whitespace-pre-wrap">{r.summary}</Text>}{line && <Text size="xs" tone="faint">{line}</Text>}</Stack>}
              control={[r.reply_id && <Go variant="secondary" to={`/c/${thread}?reply=${encodeURIComponent(r.reply_id)}`}>{t`看回答`}</Go>]} />
          </Fragment>);
        })}
      </Sec>
    </Stack>
  );
}
