import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useLocation } from "wouter";
import { api, type Project, type RegisteredSession } from "@/api/client";
import { HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { Button, IconButton, Spinner } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { Chips, PickField } from "@/components/kit/form";
import { Flex, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Mark, Row } from "@/components/kit/parts";
import { formatRelativeTime } from "@/components/models/modelUtils";
import { NewMission, useRefreshWork } from "@/components/MissionActions";
import { closeFiling, filedNews, useFilingNow } from "@/components/shell/filed";
import { when } from "@/components/shell/twigs";
import { outsideAt } from "@/components/shell/useOutside";
import { useTalks } from "@/components/shell/useTalks";
import { isUnread, Unread } from "@/components/Unread";
import { clockTime, liveWord, missionDisplay, stateLine, useWorkStatus, waitTime } from "@/lib/workStatus";
import { Check } from "lucide-react";
import { stateOf } from "./states";

/** 一段里先各列这么多条，其余的点了再列。 */
const FIRST = 8;
type Lane = "all" | "owner" | "doing" | "waiting" | "done";
const named = (source: string) => HARNESS_DISPLAY[source]?.label ?? source;

/** 列出前几条，点了再列其余的。 */
function Some<T>({ of, row, rest }: { of: T[]; row: (it: T) => React.ReactNode; rest: (n: number) => string }) {
  const [all, setAll] = useState(false);
  return <>{of.slice(0, all ? undefined : FIRST).map(row)}{!all && of.length > FIRST && <Flex className="k-head px-3 pt-1"><Button variant="ghost" onClick={() => setAll(true)}>{rest(of.length)}</Button></Flex>}</>;
}
const Word = ({ children }: { children: React.ReactNode }) => <Text block size="xs" tone="faint" className="px-3 py-2">{children}</Text>;

export function Work({ project: p, projects }: { project: Project; projects: Project[] }) {
  return <><Items project={p} projects={projects} /><Recent project={p} projects={projects} /><Elsewhere project={p} projects={projects} /></>;
}

function Items({ project: p, projects }: { project: Project; projects: Project[] }) {
  const [, navigate] = useLocation(), progress = useWorkStatus().data;
  const missions = useQuery({ queryKey: ["missions"], queryFn: api.missions });
  const [lane, setLane] = useState<Lane>("all"), [dialog, setDialog] = useState<"new" | "link">();
  const now = new Map([progress?.replied, progress?.done, progress?.idle, progress?.waiting, progress?.doing, progress?.interrupted, progress?.owner].flatMap((list) => list ?? []).map((it) => [it.mission_id, it]));
  const mine = (missions.data ?? []).filter((m) => p.mission_ids.includes(m.ID)).map((m) => ({ m, ...missionDisplay(m, progress), item: now.get(m.ID) })).map((it) => ({ ...it, is: stateOf(it.state) }));
  // 没了结的排前面，做完的跟在后面。
  const over = ({ is }: (typeof mine)[number]) => Number(is.group === "done" || is.group === "");
  const shown = mine.filter(({ is }) => lane === "all" || is.group === lane).sort((a, b) => over(a) - over(b));
  return (
    <Sec name={t`事项`} acts={<><Button onClick={() => setDialog("link")}>{t`关联已有事项`}</Button><Button onClick={() => setDialog("new")}>{t`新建事项`}</Button></>}>
      {mine.length > 0 && (
        <Flex className="k-slide overflow-x-auto px-3 pt-1 pb-2 no-scrollbar">
          <Chips<Lane> label={t`筛选项目事项`} value={lane} onChange={setLane} of={[
            { value: "all", label: t`全部` }, { value: "owner", label: t`等你` }, { value: "doing", label: t`在做` }, { value: "waiting", label: t`等条件` }, { value: "done", label: t({ message: "完成", context: "事项状态" }) },
          ]} />
        </Flex>
      )}
      {shown.length > 0 && (
        <Some key={lane} of={shown} rest={(n) => t`查看全部 · ${n}`} row={({ m, title, is, item, wait }) => (
          <Row key={m.ID} hooks={{ "data-mission": m.ID, "data-state": is.name }} lead={<Mark tone={is.tone} dashed={is.dashed} value={is.value} />} title={title}
            note={[item && stateLine(item, wait), item && liveWord(item)].filter(Boolean).join(" · ")} time={clockTime(m.UpdatedAt)} end={is.name} onOpen={() => navigate("/missions/" + m.ID)} />
        )} />
      )}
      {!!mine.length && !shown.length && <Word>{t`没有这样的事项`}</Word>}
      {!mine.length && (isUnread(missions) ? <Unread of={missions} className="px-3" /> : <Word>{missions.data ? t`还没有事项。关联已有的事项时，原对话会一起显示。` : t`加载中…`}</Word>)}
      {dialog === "new" && <NewMission projectID={p.id} onClose={() => setDialog(undefined)} />}
      {dialog === "link" && <LinkItem project={p} projects={projects} onClose={() => setDialog(undefined)} />}
    </Sec>
  );
}

function LinkItem({ project, projects, onClose }: { project: Project; projects: Project[]; onClose: () => void }) {
  const missions = useQuery({ queryKey: ["missions"], queryFn: api.missions }).data ?? [], progress = useWorkStatus().data, refresh = useRefreshWork();
  const [id, setId] = useState<string>();
  const free = missions.filter((m) => m.Status !== "archived" && !projects.some((p) => p.mission_ids.includes(m.ID))), picked = free.find((m) => m.ID === id);
  const link = useMutation({
    mutationFn: () => api.changeMission(picked!.ID, picked!.CurrentRevisionNo, { project_id: project.id }),
    onSuccess: async () => {
      await refresh();
      onClose();
    },
  });
  return (
    <Dialog open onOpenChange={(open) => { if (!open) onClose(); }} title={t`关联已有事项`} note={t`只列没归类的事项，关联时不会自动执行。`}
      foot={<><Button onClick={onClose}>{t`取消`}</Button><Button variant="primary" disabled={!picked} loading={link.isPending} onClick={() => link.mutate()}>{t`确认关联`}</Button></>}>
      <PickField name={t`独立事项`} value={id} onChange={setId} disabled={!free.length} placeholder={free.length ? t`选一件` : t`没有可关联的独立事项`} of={free.map((m) => ({ value: m.ID, label: missionDisplay(m, progress).title }))} />
      {link.error && <Text block role="alert" size="xs" tone="bad">{link.error.message}</Text>}
    </Dialog>
  );
}

/** 归进来的对话。建了项目以后最近的对话归到哪一步了，也写在这里，归完能撤回。 */
function Recent({ project: p, projects }: { project: Project; projects: Project[] }) {
  const [, navigate] = useLocation(), qc = useQueryClient(), f = useFilingNow(), talks = useTalks();
  // 对话自己归了哪个项目就按那个；还没带上的（刚转成事项，列表还是旧的）看事项归属。
  const chats = talks.talks.filter((talk) => talk.project ? talk.project.id === p.id : p.mission_ids.includes(talk.mission));
  const filing = f?.for.includes(p.id) ? f : undefined, news = filing && !filing.running ? filedNews(filing, projects, p.id) : undefined;
  const here = filing?.moved.filter((one) => one.to === p.id).length ?? 0;
  return (
    <Sec name={t`最近的对话`}
      note={filing?.running ? (
        <Flex as="span" data-filing="running" role="progressbar" aria-label={t`看过的对话`} aria-valuemin={0} aria-valuemax={filing.of} aria-valuenow={filing.seen} className="gap-1.5">
          <Spinner />{here > 0 ? t`正在归最近的对话，看过 ${filing.seen}/${filing.of} 条，归进来 ${here} 条` : t`正在归最近的对话，看过 ${filing.seen}/${filing.of} 条`}
        </Flex>
      ) : news && <Text size="xs" tone="soft" role="status" data-filing="done">{news.text}</Text>}
      acts={news && <>
        {news.ids.length > 0 && <Button onClick={() => void closeFiling(qc, p.id, news.ids)}>{t`撤回归类`}</Button>}
        <IconButton label={t`知道了`} icon={<Check />} onClick={() => void closeFiling(qc, p.id)} />
      </>}>
      {chats.length > 0 ? (
        <Some of={chats} rest={(n) => t`查看全部 · ${n}`} row={(talk) => (
          <Row key={talk.id} hooks={{ "data-talk-row": talk.id }} title={talk.title} note={[talk.harness && named(talk.harness), talk.device].filter(Boolean).join(" · ")} time={when(talk.at)}
            end={<Text size="xs" tone={talk.mark === "wait" ? "warn" : talk.mark === "failed" ? "bad" : "faint"} title={talk.note}>{talk.status}</Text>} onOpen={() => navigate("/c/" + talk.id)} />
        )} />
      ) : talks.failed ? <Word>{t`没读到`} <Button size="xs" onClick={talks.onRetry}>{t`再读一次`}</Button></Word>
        : <Word>{talks.ready ? t`还没有对话。没有目录也能直接开始。` : t`加载中…`}</Word>}
    </Sec>
  );
}

/** 归进这个项目的、在别的编程工具里聊的会话。点开是它自己的一页。 */
function Elsewhere({ project: p, projects }: { project: Project; projects: Project[] }) {
  const [, navigate] = useLocation(), [moving, move] = useState<RegisteredSession>();
  const list = useQuery({ queryKey: ["projectSessions", p.id], queryFn: () => api.projectSessions(p.id) });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data;
  const sessions = list.data?.sessions ?? [];
  if (!sessions.length && !list.error) return null;
  return (
    <Sec name={t`其他工具里的会话`} note={t`从设备上导入的，只能看`}>
      {list.error && !sessions.length && <Unread of={list} className="px-3" />}
      <Some of={sessions} rest={(n) => t`查看全部 · ${n}`} row={(s) => (
        <Row key={s.node_id + s.source + s.id} hooks={{ "data-project-session": s.id }} title={s.title || t`没有标题`} note={`${named(s.source)} · ${nodes?.find((n) => n.ID === s.node_id)?.Name ?? s.node_id}`}
          time={<Text size="xs" tone="faint" title={waitTime(s.updated)}>{formatRelativeTime(s.updated)}</Text>} menu={[{ label: t`改归类`, onSelect: () => move(s) }]} onOpen={() => navigate(outsideAt(s))} />
      )} />
      {moving && <Belong session={moving} projects={projects} onClose={() => move(undefined)} />}
    </Sec>
  );
}

function Belong({ session: s, projects, onClose }: { session: RegisteredSession; projects: Project[]; onClose: () => void }) {
  const qc = useQueryClient(), [to, setTo] = useState(s.project_id ?? "");
  const save = useMutation({
    mutationFn: () => api.fileDeviceSessions(s.node_id, [{ source: s.source, id: s.id, project_id: to }]),
    onSuccess: async () => {
      await Promise.all(["projectSessions", "outside", "deviceSessions"].map((key) => qc.invalidateQueries({ queryKey: [key] })));
      onClose();
    },
  });
  return (
    <Dialog open size="sm" onOpenChange={(open) => { if (!open) onClose(); }} title={t`换归属`} note={t`只改归类，不启动任务，也不改工作目录。`}
      foot={<><Button onClick={onClose}>{t`取消`}</Button><Button variant="primary" disabled={to === s.project_id} loading={save.isPending} onClick={() => save.mutate()}>{t`保存归属`}</Button></>}>
      <PickField name={t`所属项目`} value={to} onChange={setTo} of={[{ value: "", label: t`没归项目` }, ...projects.map((p) => ({ value: p.id, label: p.name }))]} />
      {save.error && <Text block role="alert" size="xs" tone="bad">{save.error.message}</Text>}
    </Dialog>
  );
}
