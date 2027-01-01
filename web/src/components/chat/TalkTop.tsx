import { t } from "@lingui/core/macro";
import { useContext, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { useLocation } from "wouter";
import { Ellipsis, PanelRight, SquareTerminal, X } from "lucide-react";
import type { ThreadInfo, Topic } from "@/api/client";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import type { TerminalView } from "@/components/chat/TakeOver";
import { Button, IconButton } from "@/components/kit/button";
import { Menu, type MenuEntry } from "@/components/kit/parts";
import { Icon } from "@/components/look/Icon";
import { Seats, usePhone } from "@/components/look/Look";
import { useThreadMission } from "@/components/MissionActions";
import { usePaneTools } from "@/components/shell/PaneTools";
import { toast } from "@/components/shell/Toast";
import { Filing, TopicMenu } from "@/components/topics/TopicMenu";
import { harnessDisplayName } from "@/components/models/modelUtils";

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
  /** 有代码改动可看。shown 是那一格开着。 */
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
  /** 手机上没有右栏，资料从下面拉出来。 */
  onInfo: () => void;
  onFlow?: () => void;
  /** 转到终端，现在不能转的没有。 */
  onTerminal?: () => void;
  /** 开一条旁支，还没有回答过的没有。 */
  onSide?: () => void;
}

/** 对这条对话能做的：终端、更多，和旁边的资料。只开着一格的时候在卡片顶上，和标签同一行；分着看的时候在各自那一格的顶上。 */
export function TalkTop(props: Props) {
  const { title, thread, topic, project, canFile, noMatter, harness, node, diff, view, terms, end, onView, waits, onNew, onInfo, onFlow, onTerminal, onSide } = props;
  const phone = usePhone(), { bar, next } = useContext(Seats), [, navigate] = useLocation();
  const mission = useThreadMission(thread), pane = usePaneTools(onSide);
  const [open, setOpen] = useState(false);
  const [asking, ask] = useState<"" | "title" | "all" | "file">("");
  const button = useRef<HTMLButtonElement>(null);
  // 选单收好了才开下一张，不然它收起来时把焦点拿走，下一张跟着就关了。
  const then = (to: typeof asking) => () => window.setTimeout(() => ask(to));
  const items: (MenuEntry | false | undefined)[] = [
    phone && !!onNew && { label: t`新建对话`, onSelect: onNew },
    !!next && { label: t`下一条待处理`, onSelect: next },
    !!thread && { label: t`改名…`, onSelect: then("title") },
    !!thread && canFile && { label: t`归到项目…`, note: project && (project.by === "alex" ? t`${project.name}，Alex 归的` : project.name), onSelect: then("file") },
    !!thread && { label: topic ? t`整理这件事…` : noMatter ? t`这条对话…` : t`归到哪件事…`, note: topic && t`《${topic.title}》，${topic.n} 条`, onSelect: then("all") },
    !!thread && { label: mission.href ? t`查看关联事项` : t`关联事项`, note: mission.href && mission.title, onSelect: () => (mission.href ? navigate(mission.href) : mission.open()) },
    !!onFlow && { label: t`流程图`, divider: true, onSelect: onFlow },
    !!diff && { label: diff.shown ? t`关闭代码改动` : t`代码改动`, divider: !onFlow, note: diff.totals ? `+${diff.totals.added} −${diff.totals.removed}` : undefined, onSelect: diff.shown ? diff.onClose : diff.onOpen },
    phone && !!onTerminal && { label: t`终端接管`, onSelect: onTerminal },
    ...pane.items,
    !!thread && { label: t`复制对话 ID`, divider: true, onSelect: () => void navigator.clipboard.writeText(thread.ID).then(() => toast(t`已复制 ID`)) },
  ];
  const more = items.some(Boolean) && <Menu label={t`更多`} open={open} onOpenChange={setOpen} items={items} trigger={<Button ref={button} variant="ghost" size="sm" className="w-7 px-0 text-muted-foreground max-md:size-9" aria-label={t`更多`} title={t`这条对话的更多操作`}><Ellipsis /></Button>} />;
  const extras = (
    <>
      {mission.dialog}
      {thread && canFile && <Filing open={asking === "file"} onClose={() => ask("")} anchor={button} thread={{ id: thread.ID, title }} now={project} />}
      {thread && <TopicMenu open={asking === "title" || asking === "all"} start={asking === "title" ? "title" : ""} onClose={() => ask("")} anchor={button} thread={{ id: thread.ID, title, no_matter: noMatter }} topic={topic} own={{}} />}
    </>
  );
  const views = ((diff?.shown && view === "diff") || terms.length > 0) && (
    <div role="tablist" aria-label={t`主区视图标签`} data-main-tabbar className="hm-tabs">
      <button type="button" role="tab" aria-selected={view === "chat"} onClick={() => onView("chat")}><span className="ell">{t`对话`}</span>{view !== "chat" && waits && <span className="hm-warn">{t`等你批准`}</span>}</button>
      {diff?.shown && <button type="button" role="tab" aria-selected={view === "diff"} data-tab-diff onClick={() => onView("diff")}><span className="ell">{t`代码改动`}</span></button>}
      {terms.map((kind) => <button key={kind} type="button" role="tab" aria-selected={view === kind} onClick={() => onView(kind)}><span className="ell">{kind === "term" ? t`终端` : t`命令行`}</span></button>)}
    </div>
  );
  const ends: ReactNode = end && <Button disabled={end.busy} onClick={end.onEnd}>{end.name}</Button>;
  const shuts = view === "diff" && diff && <IconButton label={t`关闭代码改动`} icon={<X />} onClick={diff.onClose} />;
  if (phone)
    return (
      <>
        <header className="mob-top hm-mtop" data-floating="true" data-mode="hub">
          <div className="mob-gcluster mob-conv-nav"><button type="button" className="mob-ibtn mob-back" aria-label={t`回到总台`} title={t`回到总台`} onClick={() => navigate("/")}><Icon name="back" /></button></div>
          <h1 className="mob-title-btn">
            {harness && <span className="logo"><ExecutorLogo executor={harness} size="xs" variant="glyph" /></span>}
            <span className="mob-title-copy"><b className="ell">{title}</b><span className="mob-title-subrow"><small className="ell">{harness ? [harnessDisplayName(harness), node].filter(Boolean).join(" · ") : t`在这里说的都归这件`}</small></span></span>
          </h1>
          <span className="mob-top-sp" />
          {thread && <IconButton className="size-9 text-muted-foreground" label={t`资料`} icon={<PanelRight />} onClick={onInfo} />}
          {more}
          {extras}
        </header>
        {views && <div className="hm-bar is-phone">{views}<span className="hm-sp" />{ends}{shuts}</div>}
      </>
    );
  const tools = <>{onTerminal && <Button variant="ghost" icon={<SquareTerminal />} className="text-muted-foreground" aria-haspopup="dialog" aria-label={t`终端接管`} title={t`转到终端，或者只开命令行`} onClick={onTerminal}>{t`终端`}</Button>}{more}</>;
  const own = pane.many || !bar;
  return (
    <>
      {!own && createPortal(<div className="hm-talk-tools">{tools}</div>, bar)}
      {own || views ? (
        <div className="hm-bar" data-own={own || undefined} onContextMenu={(e) => {
          if (!own || (e.target as Element).closest("[role=dialog], [role=menu]")) return;
          e.preventDefault();
          setOpen(true);
        }}>
          <h1 className={own ? "hm-name ell" : "sr-only"} title={title}>{title}</h1>
          {pane.side && <span className="hm-aside" title={t`从另一条对话分出来问的，关掉就收起来`}>{t`旁支`}</span>}
          {own && node && <span className="hm-on ell" title={node}>{node}</span>}
          {views}
          <span className="hm-sp" />
          {ends}
          {shuts}
          {own && tools}
          {pane.close}
        </div>
      ) : <h1 className="sr-only">{title}</h1>}
      {extras}
    </>
  );
}
