import { t } from "@lingui/core/macro";
import { useContext, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { useLocation } from "wouter";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Archive, ArchiveRestore, Ellipsis, Globe, PanelRight, SquareTerminal, X } from "lucide-react";
import type { ThreadInfo, Topic } from "@/api/client";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { Button, IconButton } from "@/components/kit/button";
import { useDeskId } from "@/components/home/Desk";
import { Icon } from "@/components/look/Icon";
import { Seats, usePhone } from "@/components/look/Look";
import { Item } from "@/components/look/Menu";
import { usePaneTools } from "@/components/shell/PaneTools";
import { toast } from "@/components/shell/Toast";
import { usePin } from "@/components/shell/usePin";
import { putAway, takeOut, TopicMenu } from "@/components/topics/TopicMenu";
import { harnessDisplayName } from "@/components/models/modelUtils";

export type View = "chat" | "diff" | "term";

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
  archived?: boolean;
  pinned?: boolean;
  /** 代码改动那一格开着，怎么关。 */
  diff?: { onClose: () => void };
  view: View;
  /** 正在终端里接着做，那个终端是一个标签。 */
  term: boolean;
  /** 正在看那个终端时怎么交还。 */
  end?: { name: string; busy: boolean; onEnd: () => void };
  onView: (to: View) => void;
  /** 看着改动的时候，对话里在等他批准。 */
  waits: boolean;
  onNew?: () => void;
  /** 手机上没有右栏，资料从下面拉出来。 */
  onInfo: () => void;
  /** 现在能转到终端。 */
  canTake?: boolean;
  /** 旁边的浏览器，这台设备有才给。 */
  browser?: { on: boolean; onToggle: () => void };
  /** 旁边的终端。开不了的点开说明为什么。 */
  terminal?: { on: boolean; n: number; onToggle: () => void };
  /** 开一条旁支，还没有回答过的没有。 */
  onSide?: () => void;
}

/** 顶上只放随手要用的：归档、更多，和旁边的资料。能做的都在「更多」里，和左栏那一行点开的是同一张；是什么、在哪做、改了什么在资料里。 */
export function TalkTop(props: Props) {
  const { title, thread, topic, project, canFile, noMatter, archived = false, pinned, harness, node, diff, view, term, end, onView, waits, onNew, onInfo, canTake, browser, terminal, onSide } = props;
  const phone = usePhone(), { bar, next } = useContext(Seats), [, navigate] = useLocation();
  const pane = usePaneTools(), pin = usePin(), qc = useQueryClient(), desk = useDeskId();
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const it = thread && { id: thread.ID, title, no_matter: noMatter }, canPut = !!it && it.id !== desk;
  const put = useMutation({ mutationFn: () => (archived ? takeOut : putAway)(qc, it!), onError: (e) => toast(e.message, { bad: true }) });
  const pick = (act: () => void) => () => {
    setOpen(false);
    act();
  };
  // 手机的菜单短，新开一个已经在「终端接管」里。
  const shells = terminal && (terminal.n > 0 || !canTake) ? terminal : undefined;
  const also = (!!onSide || !!next || (phone && (!!onNew || !!browser || !!shells))) && <>
    {phone && onNew && <Item icon="plus" name={t`新建对话`} onPick={pick(onNew)} />}
    {onSide && <Item icon="branch" name={t`开一条旁支`} sub={t`带着前面的内容另外问，不打断这条`} onPick={pick(onSide)} />}
    {phone && browser && <Item icon="globe" name={t`浏览器`} sub={t`看 Alex 打开的网页，也可以自己操作`} onPick={pick(browser.onToggle)} />}
    {phone && shells && <Item icon="term" name={shells.n ? t`终端 ${shells.n}` : t`终端`} sub={t`在同一个目录里跑命令，对话照常进行`} onPick={pick(shells.onToggle)} />}
    {next && <Item icon="down" name={t`下一条待处理`} onPick={pick(next)} />}
  </>;
  const more = <IconButton ref={button} className="text-muted-foreground max-md:size-9" label={t`更多`} title={t`这条对话的更多操作`} icon={<Ellipsis />} aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(!open)} />;
  const extras = <TopicMenu open={open} onClose={() => setOpen(false)} anchor={button} thread={it} topic={topic}
    own={{ archived: canPut ? archived : undefined, beside: !phone, handover: canTake, pinned, onPin: it && canPut && !archived ? () => pin({ id: it.id, on: !pinned }) : undefined, filing: canFile ? { now: project } : undefined, split: "/c", more: also }} />;
  const views = ((diff && view === "diff") || term) && (
    <div role="tablist" aria-label={t`主区视图标签`} data-main-tabbar className="hm-tabs">
      <button type="button" role="tab" aria-selected={view === "chat"} onClick={() => onView("chat")}><span className="ell">{t`对话`}</span>{view !== "chat" && waits && <span className="hm-warn">{t`等你批准`}</span>}</button>
      {diff && <button type="button" role="tab" aria-selected={view === "diff"} data-tab-diff onClick={() => onView("diff")}><span className="ell">{t`代码改动`}</span></button>}
      {term && <button type="button" role="tab" aria-selected={view === "term"} onClick={() => onView("term")}><span className="ell">{t`接管的终端`}</span></button>}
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
  const tools = <>{canPut && <IconButton className="text-muted-foreground" label={archived ? t`取回` : t`归档`} title={archived ? t`从归档里取回` : t`归档这条对话`} icon={archived ? <ArchiveRestore /> : <Archive />} loading={put.isPending} onClick={() => put.mutate()} />}{browser && <IconButton className="text-muted-foreground" label={browser.on ? t`收起浏览器` : t`浏览器`} title={browser.on ? t`收起浏览器` : t`看 Alex 打开的网页，也可以自己操作`} icon={<Globe />} pressed={browser.on} onClick={browser.onToggle} />}{terminal && <IconButton className="text-muted-foreground" label={terminal.on ? t`收起终端` : t`终端`} title={terminal.on ? t`收起终端` : terminal.n ? t`这条对话开着 ${terminal.n} 个终端` : t`在同一个目录里跑命令，对话照常进行`} icon={<SquareTerminal />} pressed={terminal.on} onClick={terminal.onToggle} />}{more}</>;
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
