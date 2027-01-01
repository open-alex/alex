import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { CornerUpLeft } from "lucide-react";
import { api, type MessageAttachment, type MessageInfo, type Product, type SessionInfo, type SessionUsageSummary, type ThreadInfo, type TierInEffect, type ToolRunSummary, type Topic, type WorkFlow } from "@/api/client";
import { HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { Steps } from "@/components/home/Steps";
import { Button, Go, Spinner } from "@/components/kit/button";
import { Meter } from "@/components/kit/chart";
import { Chips } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Beside, Part, Shut } from "@/components/kit/aside";
import { Code, Facts, Mark, Menu, Row } from "@/components/kit/parts";
import { useThreadMission } from "@/components/MissionActions";
import { effortShort, formatTokens } from "@/components/models/modelUtils";
import { Products } from "@/components/Products";
import { nameInEffect } from "@/lib/permission";
import { estimate } from "@/lib/usageCost";
import { extractDeltaBlock, awaitsReturn, copyStatus, humanizeToolRun, onlyCommits, statusLabelZh } from "./chatUtils";
import { ChangeNotes, type Ask } from "./ChangesView";
import { flowActive, flowCalm } from "./FlowDialog";
import { FileRows, Lines } from "./FileRows";
import { MessageAttachments } from "./MediaAttachments";

const FILES = 6, ASKS = 8;
/** What was found somewhere, as against what was run. */
const FOUND = ["file", "knowledge", "history", "search", "comms"];

interface Props {
  title: string;
  thread?: ThreadInfo;
  topic?: Topic;
  session: SessionInfo | null;
  nodeName?: string;
  permissionActual?: TierInEffect | null;
  /** 没绑目录的对话，设备把它的文件放在哪。 */
  workDir?: string;
  /** Set while the turn that ran at the takeover has not stopped yet. */
  stopping?: string;
  /** 这一轮还没做完，副本先不能动。 */
  busy?: boolean;
  usage?: SessionUsageSummary | null;
  messages: MessageInfo[];
  toolRuns: ToolRunSummary[];
  products?: Product[];
  flows?: WorkFlow[];
  onChanges: (path?: string, ask?: Ask) => void;
  onFlow?: () => void;
  /** To something the owner said. */
  onGo?: (message: string) => void;
  /** What was done is what this is for, so it stands open. */
  shown?: boolean;
}

/** Beside a conversation: which item it is for, where it runs, what it changed and made, what it used. */
export function TalkInfo({ title, thread, topic, session, nodeName, permissionActual, workDir, stopping, busy = false, usage, messages, toolRuns, products = [], flows = [], onChanges, onFlow, onGo, shown }: Props) {
  const mission = useThreadMission(thread);
  const [given, attachments] = useMemo(() => [true, false].map((his) => messages.filter((m) => (m.SenderType === "user") === his && !m.Recalled).flatMap((m) => m.Attachments ?? [])), [messages]) as [MessageAttachment[], MessageAttachment[]];
  const asks = useMemo(() => messages.filter((m) => m.SenderType === "user" && !m.Recalled).map((m) => ({ id: m.ID, text: extractDeltaBlock(m.Content).clean.replace(/\s+/g, " ").trim() })).filter((m) => m.text).slice(-ASKS).reverse(), [messages]);
  const commands = toolRuns.filter((r) => humanizeToolRun(r).isCommand), broken = commands.filter((r) => /^(fail|failed|error)$/i.test(r.status ?? "")).length;
  const found = toolRuns.filter((r) => FOUND.includes(humanizeToolRun(r).category ?? "")).length;
  const going = flows.filter(flowActive).length, rough = flows.some((f) => !flowActive(f) && !flowCalm(f));
  const pct = usage?.context_window ? Math.round(Math.min(1, Math.max(0, usage.context_ratio)) * 100) : undefined;
  const cost = usage && estimate(usage);

  return (
    <>
      {!shown && <Part name={t`这件事`} act={thread && !mission.href && <Button variant="ghost" className="-mr-2" onClick={mission.open}>{t`关联事项`}</Button>}>
        {mission.href ? <Beside><Row title={<Text clip strong className="block">{mission.title}</Text>} note={mission.label} lead={<Mark tone={mission.tone} />} to={mission.href} opens={t`查看关联事项：${mission.title ?? ""}`} /></Beside>
          : topic ? <Text block size="xs" tone="soft">{t`和它是一件事的：《${topic.title}》，${topic.n} 条`}</Text>
          : <Text block size="xs" tone="soft">{thread ? t`还没有关联事项。要验收、要跟着进度的，关联一件。` : t`说了第一句，这里就有它的资料。`}</Text>}
        {mission.dialog}
      </Part>}

      {session && (
        <Part name={t`在哪做`}>
          <Facts col of={[
            [t`设备`, nodeName || session.NodeID || "—"],
            [t`执行器`, HARNESS_DISPLAY[session.Harness]?.label || session.Harness],
            [t`模型`, session.Model || t`默认模型`],
            [t`推理强度`, effortShort(session.Effort)],
            [t`权限`, nameInEffect(session.PermissionMode, permissionActual)],
            [t`状态`, statusLabelZh(session.Status)],
            [t`目录`, (session.CWD === "." ? workDir : session.CWD) || t`未绑定`],
            !!session.WorktreePath && [t`副本`, session.WorktreePath],
          ]} />
        </Part>
      )}

      {session && <Changed {...{ session, busy, onChanges }} />}

      {(products.length > 0 || attachments.length > 0 || commands.length > 0) && (
        <Part name={t`做出了什么`}>
          {products.length > 0 && <Products list={products} />}
          {attachments.length > 0 && <MessageAttachments attachments={attachments} align="start" />}
          {commands.length > 0 && <Text block size="xs" tone="soft">{broken ? t`跑了 ${commands.length} 条命令，${broken} 条没通过` : t`跑了 ${commands.length} 条命令，都通过了`}</Text>}
        </Part>
      )}

      {given.length > 0 && <Shut name={t`你给的文件`} sum={t`${given.length} 个`}><MessageAttachments attachments={given} align="start" /></Shut>}

      {!!usage && (pct !== undefined || usage.turns > 0) && (
        <Shut name={t`上下文`} sum={pct === undefined ? formatTokens(usage.total_tokens) : t`用了 ${pct}%`}>
          {pct !== undefined && <Flex className="justify-between"><Text size="xs" tone="soft">{t`已用 ${formatTokens(usage.latest_input_tokens)}，上限 ${formatTokens(usage.context_window)}`}</Text><Meter value={pct / 100} tone={pct >= 90 ? "bad" : pct >= 70 ? "warn" : undefined} /></Flex>}
          <Facts col of={[[t`累计 Token`, formatTokens(usage.total_tokens)], [t`缓存命中率`, `${Math.round(usage.cache_hit_rate * 100)}%`], !!cost && [t`估算消耗`, cost]]} />
          <Flex><Go to="/health?view=use" className="-ml-2">{t`查看用量`}</Go></Flex>
        </Shut>
      )}

      {flows.length > 0 && onFlow && (
        <Shut name={t`分工`} sum={going ? t`${going} 处在做` : rough ? t`有没做完的` : t`${flows.length} 处，都做完了`}>
          <Text block size="xs" tone="soft">{t`谁接手了哪一部分、做到哪了，都画在流程图里。`}</Text>
          <Flex><Button onClick={onFlow} aria-haspopup="dialog">{t`查看流程图`}</Button></Flex>
        </Shut>
      )}

      {toolRuns.length > 0 && (
        <Shut name={t`引用与执行记录`} start={shown} sum={found ? t`查了 ${found} 处，共 ${toolRuns.length} 步` : t`${toolRuns.length} 步`}>
          <Steps steps={toolRuns} active={busy} live={false} thoughts onAll={() => {}} onOpenDiff={(path) => onChanges(path)} />
        </Shut>
      )}

      {session?.CLIResumeCmd && (
        <Shut name={t`终端接管命令`} sum={stopping ? t`等它停下` : t`可以复制`}>
          {stopping ? <Text block size="xs" tone="soft">{t`${stopping}停下以后，这里给出终端命令。`}</Text> : <>
            <Code label={t`终端接管命令`}>{session.CLIResumeCmd}</Code>
            {session.CLIResumeCmd.includes(" node resume ") && <Text block size="xs" tone="soft" className="leading-5">{t`在「${nodeName || session.NodeID}」那台设备的终端里运行，会回到原来的目录接上这段对话，网页、飞书和定时任务从那时起不再往里写，直到你在这里点「交还给 Alex」。终端里不受 Alex 的目录授权限制。`}</Text>}
          </>}
        </Shut>
      )}

      {session && (
        <Shut name={t`工程标识`}>
          <Facts col of={[
            ["Session", session.ID],
            !!session.Tier && ["Tier", session.Tier],
            !!session.HandoffFromSessionID && [t`交接来源`, session.HandoffFromSessionID],
            ["PrefixHash", session.PrefixHash.slice(0, 12)],
            ["ToolsHash", session.ToolsHash.slice(0, 12)],
          ]} />
        </Shut>
      )}

      {asks.length > 1 && onGo && (
        <Part name={t`你问过的`}>
          <Beside label={t`《${title}》里你问过的`}>{asks.map((m) => <Row key={m.id} lead={<CornerUpLeft className="size-3.5 text-faint" />} title={<Text clip title={m.text} className="block text-[13px] font-normal">{m.text}</Text>} onOpen={() => onGo(m.id)} />)}</Beside>
        </Part>
      )}
    </>
  );
}

/** The files it changed, and the two things that end a copy. Agreeing to one happens where the changes can be read. */
function Changed({ session, busy, onChanges }: { session: SessionInfo; busy: boolean; onChanges: Props["onChanges"] }) {
  const bound = !!session.CWD && session.CWD !== ".";
  const [scope, setScope] = useState<"all" | "turn">("all");
  const allQ = useQuery({ queryKey: ["worktree-diff", session.ID], queryFn: () => api.worktreeDiff(session.ID), enabled: bound, retry: false });
  const turnQ = useQuery({ queryKey: ["worktree-diff", session.ID, "turn"], queryFn: () => api.worktreeDiff(session.ID, "turn"), enabled: bound && scope === "turn", retry: false });
  if (!bound) return null;
  const diff = allQ.isError ? undefined : allQ.data, q = scope === "turn" ? turnQ : allQ, files = q.isError ? [] : q.data?.files ?? [];
  const inCopy = !!diff?.isolated, pending = awaitsReturn(diff), mine = inCopy && !diff.read_only;
  const sum = files.reduce((n, f) => ({ added: n.added + f.added, removed: n.removed + f.removed }), { added: 0, removed: 0 });
  const where = !diff ? "" : !inCopy ? t`直接改在你的目录里` : pending ? copyStatus(diff) : t`在副本里改，没有可应用的文件改动`;
  return (
    <Part name={t`改动`} act={files.length > 0 && <Button onClick={() => onChanges()}>{t`看全部`}</Button>}>
      {q.isLoading ? <Flex><Spinner /><Text size="xs" tone="soft">{t`正在加载改动…`}</Text></Flex> : q.isError ? (
        <Stack className="gap-0.5"><Text block>{t`现在看不到改动`}</Text><Text block size="xs" tone="soft">{q.error.message}</Text></Stack>
      ) : <>
        {(files.length > 0 || scope === "turn") && <Flex className="justify-between"><Chips label={t`看哪些改动`} value={scope} onChange={setScope} of={[{ value: "all", label: t`整条对话` }, { value: "turn", label: t`这一轮` }]} />{files.length > 0 && <Lines {...sum} />}</Flex>}
        {files.length > 0 ? <FileRows label={t`改了的文件`} files={files.slice(0, FILES)} onPick={(i) => onChanges(files[i]!.path)} /> : <Text block size="xs" tone="soft">{t`没有改动文件。`}</Text>}
        {files.length > FILES && <Flex><Button variant="ghost" className="-ml-2" onClick={() => onChanges()}>{t`还有 ${files.length - FILES} 个文件`}</Button></Flex>}
      </>}
      {where && <Text block size="xs" tone="faint">{where}</Text>}
      <ChangeNotes diff={diff} undoNote={!diff?.can_undo && diff?.undo_note} />
      {(mine || (diff?.can_undo && !diff.read_only)) && (
        <Flex className="gap-1.5">
          {mine && pending && !onlyCommits(diff) ? <Button disabled={busy} onClick={() => onChanges(undefined, "merge")}>{t`应用到原目录`}</Button>
            : diff?.can_undo && !diff.read_only && <Button disabled={busy} onClick={() => onChanges(undefined, "undo")}>{t`撤销上轮`}</Button>}
          <Menu label={t`改动的更多操作`} items={[
            mine && pending && !onlyCommits(diff) && !!diff.can_undo && { label: t`撤销上轮`, disabled: busy, onSelect: () => onChanges(undefined, "undo") },
            mine && { label: t`丢掉副本`, danger: true, disabled: busy, onSelect: () => onChanges(undefined, "clean") },
          ]} />
        </Flex>
      )}
    </Part>
  );
}
