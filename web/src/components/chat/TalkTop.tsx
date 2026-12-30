import { estimate } from "@/lib/usageCost";
import { t } from "@lingui/core/macro";
import { useRef, useState, type ReactNode, type RefObject } from "react";
import { Link, useLocation } from "wouter";
import type { SessionUsageSummary, ThreadInfo, Topic } from "@/api/client";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { ContextUsageRing } from "@/components/chat/ContextUsageRing";
import { Icon } from "@/components/look/Icon";
import type { TerminalView } from "@/components/chat/TakeOver";
import { usePhone } from "@/components/look/Look";
import { Item, Line, Menu } from "@/components/look/Menu";
import { useThreadMission } from "@/components/MissionActions";
import { usePaneTools } from "@/components/shell/PaneTools";
import { Filing, TopicMenu } from "@/components/topics/TopicMenu";
import { formatTokens, harnessDisplayName } from "@/components/models/modelUtils";

export type View = "chat" | "diff" | TerminalView;

interface Props {
  title: string;
  thread?: ThreadInfo;
  /** 和它是一件事的不止它一条 */
  topic?: Topic;
  /** 列在哪个项目下面 */
  project?: ThreadInfo["project"];
  /** 能改归在哪个项目。群里的不能。 */
  canFile: boolean;
  /** 归不到哪件事里 */
  noMatter?: boolean;
  harness?: string;
  node?: string;
  usage?: SessionUsageSummary | null;
  /** 有代码改动可看。shown 是那一格开着，关掉以后留一个能再打开的。 */
  diff?: { shown: boolean; totals: { added: number; removed: number } | null; onOpen: () => void; onClose: () => void };
  view: View;
  /** 开着的终端，各是一个标签。 */
  terms: TerminalView[];
  /** 正在看的那个终端怎么结束。 */
  end?: { name: string; busy: boolean; onEnd: () => void };
  onView: (to: View) => void;
  /** 看着改动的时候，对话里在等他批准。 */
  waits: boolean;
  onNew?: () => void;
  onSources: () => void;
  onTask?: () => void;
  onFlow?: () => void;
  /** 转到终端，现在不能转的没有。 */
  onTerminal?: () => void;
  /** 开一条旁支，还没有回答过的没有。 */
  onSide?: () => void;
}

/** 改了几行，没数出来就只写名字。 */
const Lines = ({ of }: { of: { added: number; removed: number } | null }) => of && <span className="diffn"><span className="p">+{of.added}</span><span className="m">−{of.removed}</span></span>;

/** 这条对话在哪儿、归哪件事、改了什么，和对它能做的。桌面是对话上面的一条，手机在正文上方。 */
export function TalkTop(props: Props) {
  const phone = usePhone();
  const mission = useThreadMission(props.thread);
  const { title, thread, topic, project, canFile, noMatter, node, usage, diff, view, terms, end, onView, waits, onNew, onSources, onTerminal } = props;
  const views = (diff?.shown || terms.length > 0) && (
    <div role="tablist" aria-label={t`主区视图标签`} data-main-tabbar className="hm-tabs">
      <button type="button" role="tab" aria-selected={view === "chat"} onClick={() => onView("chat")}><span className="ell">{t`对话`}</span>{view !== "chat" && waits && <span className="hm-warn">{t`等你批准`}</span>}</button>
      {diff?.shown && <button type="button" role="tab" aria-selected={view === "diff"} data-tab-diff onClick={() => onView("diff")}><span className="ell">{t`代码改动`}</span><Lines of={diff.totals} /></button>}
      {terms.map((kind) => <button key={kind} type="button" role="tab" aria-selected={view === kind} onClick={() => onView(kind)}><span className="ell">{kind === "term" ? t`终端` : t`命令行`}</span></button>)}
    </div>
  );
  const pane = usePaneTools(props.onSide);
  const ends = end && <button type="button" className="btn xs" disabled={end.busy} onClick={end.onEnd}>{end.name}</button>;
  const [asking, setAsking] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const [filing, setFiling] = useState(false);
  const folder = useRef<HTMLButtonElement>(null);
  const files = thread && canFile && <Filing open={filing} onClose={() => setFiling(false)} anchor={phone ? button : folder} thread={{ id: thread.ID, title }} now={project} />;
  const menu = thread && <TopicMenu open={asking} onClose={() => setAsking(false)} anchor={button} thread={{ id: thread.ID, title, no_matter: noMatter }} topic={topic} own={{}} />;
  const about = topic ? t`和它是一件事的：《${topic.title}》，${topic.n} 条` : noMatter ? t`改名、复制 ID` : t`这条对话归到哪件事`;
  /** 事项、归在一起的那件事和这条对话同名的，左边已经写着了，只留图标。 */
  const named = mission.title?.trim() === title.trim(), place = topic?.title.trim() === title.trim() ? "" : topic?.title;
  if (phone) return <PhoneTop {...props} mission={mission} views={views && <>{views}<span className="hm-sp" />{ends}</>} button={button} about={about} onAbout={() => setAsking(true)} onFile={() => setFiling(true)}>{menu}{files}</PhoneTop>;
  return (
    <div className="hm-bar" onContextMenu={(e) => (e.target as Element).closest(".hm-menu, dialog, [role=dialog]") || pane.onContextMenu(e)}>
      <h1 className="hm-name ell" title={title}>{title}</h1>
      {pane.side && <span className="hm-aside" title={t`从另一条对话分出来问的，关掉就收起来`}>{t`旁支`}</span>}
      {node && <span className="hm-on" title={node}><Icon name="monitor" className="xs" /><span className="ell">{node}</span></span>}
      {thread && (mission.href
        ? <Link href={mission.href} className={named ? "ibtn sm" : "btn xs ghost hm-mission"} aria-label={t`查看关联事项`} title={mission.title}><Icon name="target" className="xs" />{!named && <span className="ell">{mission.title}</span>}</Link>
        : <button type="button" className="btn xs ghost" aria-label={t`关联事项`} title={t`关联事项`} onClick={mission.open}><Icon name="target" className="xs" /><span className="hm-lbl">{t`关联事项`}</span></button>)}
      {files && <button ref={folder} type="button" className="btn xs ghost hm-mission hm-filed" data-filed={!!project || undefined} aria-haspopup="menu" aria-expanded={filing} aria-label={project ? t`在项目「${project.name}」里，改归别的` : t`归到项目`} title={project ? project.by === "alex" ? t`${project.name}，Alex 归的` : project.name : t`归到项目`} onClick={() => setFiling(!filing)}><Icon name="folder" className="xs" /><span className="ell">{project?.name ?? t`归到项目`}</span></button>}
      {props.onFlow && <button type="button" className="btn xs ghost" aria-label={t`查看流程图`} aria-haspopup="dialog" onClick={props.onFlow}><Icon name="branch" className="xs" /><span className="hm-lbl">{t`流程图`}</span></button>}
      {props.onTask && <button type="button" className="ibtn sm" aria-label={t`任务详情`} title={t`任务详情`} onClick={props.onTask}><Icon name="list" /></button>}
      {thread && <button ref={button} type="button" className={place ? "btn xs ghost hm-mission" : "ibtn sm"} aria-haspopup="menu" aria-expanded={asking} aria-label={about} title={about} onClick={() => setAsking(!asking)}><Icon name={noMatter ? "edit" : "suites"} className="xs" />{place && <span className="ell">{place}</span>}</button>}
      <span className="hm-sp" />
      {views}
      {ends}
      {diff && (diff.shown
        ? <button type="button" className="ibtn sm" aria-label={t`关闭代码改动标签`} title={t`关闭代码改动标签`} onClick={diff.onClose}><Icon name="x" className="xs" /></button>
        : <button type="button" className="btn xs ghost" aria-label={t`打开代码改动标签`} title={t`打开代码改动标签页`} onClick={diff.onOpen}>{t`代码改动`}<Lines of={diff.totals} /></button>)}
      <span className="hm-sp" />
      <ContextUsageRing usage={usage} />
      {onTerminal && <button type="button" className="btn xs ghost" aria-haspopup="dialog" aria-label={t`终端接管`} title={t`终端接管`} onClick={onTerminal}><Icon name="term" className="xs" /><span className="hm-lbl">{t`终端接管`}</span></button>}
      {onNew && <button type="button" className="ibtn sm" aria-label={t`新建对话`} title={t`新建对话`} onClick={onNew}><Icon name="plus" /></button>}
      <button type="button" className="ibtn sm" aria-label={t`辅助信息与工程详情`} title={t`辅助信息与工程详情`} onClick={onSources}><Icon name="spec" /></button>
      {pane.tools}
      {mission.dialog}
      {menu}
      {files}
    </div>
  );
}

/** 手机的顶栏。左边回总台，右边新开一条，其余在「更多」里。别的对话在底栏的「对话」里。 */
function PhoneTop({ title, thread, topic, project, canFile, noMatter, harness, node, usage, diff, onNew, onSources, onTerminal, onTask, onFlow, onSide, mission, views, button, about, onAbout, onFile, children }: Props & { mission: ReturnType<typeof useThreadMission>; views: ReactNode; button: RefObject<HTMLButtonElement | null>; about: string; onAbout: () => void; onFile: () => void; children: ReactNode }) {
  const [, navigate] = useLocation();
  const [open, setOpen] = useState(false);
  const then = (go: () => void) => () => {
    setOpen(false);
    go();
  };
  return (
    <>
      <header className="mob-top hm-mtop" data-floating="true" data-mode="hub">
        <div className="mob-gcluster mob-conv-nav"><button type="button" className="mob-ibtn mob-back" aria-label={t`回到总台`} onClick={() => navigate("/")}><Icon name="back" /></button></div>
        <h1 className="mob-title-btn">
          {harness && <span className="logo"><ExecutorLogo executor={harness} size="xs" variant="glyph" /></span>}
          <span className="mob-title-copy"><b className="ell">{title}</b><span className="mob-title-subrow"><small className="ell">{harness ? [harnessDisplayName(harness), node].filter(Boolean).join(" · ") : t`在这里说的都归这件`}</small></span></span>
        </h1>
        <span className="mob-top-sp" />
        <div className="mob-gcluster">
          {onNew && <button type="button" className="mob-ibtn" aria-label={t`新建对话`} onClick={onNew}><Icon name="plus" /></button>}
          {thread && <button ref={button} type="button" className="mob-ibtn" aria-label={t`更多`} aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(!open)}><Icon name="more" /></button>}
        </div>
        <Menu open={open} onClose={() => setOpen(false)} anchor={button} title={t`更多`} bare>
          {diff && <Item icon="branch" name={diff.shown ? t`关闭代码改动标签` : t`代码改动`} onPick={then(diff.shown ? diff.onClose : diff.onOpen)} />}
          {onFlow && <Item icon="branch" name={t`流程图`} aria-haspopup="dialog" onPick={then(onFlow)} />}
          {onTask && <Item icon="list" name={t`任务详情`} onPick={then(onTask)} />}
          <Item icon="target" name={mission.href ? t`查看关联事项` : t`关联事项`} sub={mission.href && mission.title} onPick={then(() => (mission.href ? navigate(mission.href) : mission.open()))} />
          {thread && canFile && <Item icon="folder" name={t`归到项目…`} sub={project && (project.by === "alex" ? t`${project.name}，Alex 归的` : project.name)} onPick={then(onFile)} />}
          <Item icon={noMatter ? "edit" : "suites"} name={topic ? topic.title : noMatter ? about : t`归到哪件事…`} sub={topic && t`${topic.n} 条对话`} aria-label={about} onPick={then(onAbout)} />
          <Item icon="spec" name={t`辅助信息与工程详情`} onPick={then(onSources)} />
          {onSide && <Item icon="branch" name={t`开一条旁支`} sub={t`带着前面的内容另外问，不打断这条`} onPick={then(onSide)} />}
          {onTerminal && <Item icon="term" name={t`终端接管`} aria-haspopup="dialog" onPick={then(onTerminal)} />}
          {!!usage?.turns && (
            <>
              <Line />
              <Item icon="clock" name={t`查看可观测`} sub={[usage.context_window && t`上下文 ${Math.round(usage.context_ratio * 100)}%`, `${formatTokens(usage.total_tokens)} tok`, t`缓存 ${Math.round(usage.cache_hit_rate * 100)}%`, estimate(usage)].filter(Boolean).join(" · ")} onPick={then(() => navigate("/telemetry"))} />
            </>
          )}
        </Menu>
        {mission.dialog}
        {children}
      </header>
      {views && <div className="hm-bar is-phone">{views}</div>}
    </>
  );
}
