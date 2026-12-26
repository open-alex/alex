import { t } from "@lingui/core/macro";
import { useRef, useState, type ReactNode } from "react";
import { Link, useLocation } from "wouter";
import type { SessionUsageSummary, ThreadInfo } from "@/api/client";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { ContextUsageRing } from "@/components/chat/ContextUsageRing";
import { Icon } from "@/components/look/Icon";
import { usePhone } from "@/components/look/Look";
import { Item, Line, Menu } from "@/components/look/Menu";
import { useThreadMission } from "@/components/MissionActions";
import { formatTokens, harnessDisplayName } from "@/components/models/modelUtils";

type View = "chat" | "diff";

interface Props {
  title: string;
  thread?: ThreadInfo;
  harness?: string;
  node?: string;
  usage?: SessionUsageSummary | null;
  /** 有代码改动可看。shown 是那一格开着，关掉以后留一个能再打开的。 */
  diff?: { shown: boolean; totals: { added: number; removed: number } | null; onOpen: () => void; onClose: () => void };
  view: View;
  onView: (to: View) => void;
  /** 看着改动的时候，对话里在等他批准。 */
  waits: boolean;
  /** 打开对话清单。宽窗口里它一直在左边，就没有。 */
  onList?: () => void;
  onNew?: () => void;
  onSources: () => void;
  /** 转到终端，现在不能转的没有。 */
  onTerminal?: () => void;
  moving: boolean;
}

/** 改了几行，没数出来就只写名字。 */
const Lines = ({ of }: { of: { added: number; removed: number } | null }) => of && <span className="diffn"><span className="p">+{of.added}</span><span className="m">−{of.removed}</span></span>;

/** 这条对话在哪儿、归哪件事、改了什么，和对它能做的。桌面是对话上面的一条，手机是浮着的顶栏。 */
export function TalkTop(props: Props) {
  const phone = usePhone();
  const mission = useThreadMission(props.thread);
  const { title, thread, harness, node, usage, diff, view, onView, waits, onList, onNew, onSources, onTerminal, moving } = props;
  const views = diff?.shown && (
    <div role="tablist" aria-label={t`主区视图标签`} data-main-tabbar className="hm-tabs">
      <button type="button" role="tab" aria-selected={view === "chat"} onClick={() => onView("chat")}><span className="ell">{t`对话`}</span>{view === "diff" && waits && <span className="hm-warn">{t`等你批准`}</span>}</button>
      <button type="button" role="tab" aria-selected={view === "diff"} data-tab-diff onClick={() => onView("diff")}><span className="ell">{t`代码改动`}</span><Lines of={diff.totals} /></button>
    </div>
  );
  if (phone) return <PhoneTop {...props} mission={mission} views={views} />;
  return (
    <div className="hm-bar">
      {onList && <button type="button" className="ibtn sm" aria-label={t`打开对话列表`} title={t`打开对话列表`} onClick={onList}><Icon name="list" /></button>}
      {node && <span className="hm-on" title={title}><Icon name="monitor" className="xs" /><span className="ell">{node}</span></span>}
      {thread && (mission.href
        ? <Link href={mission.href} className="btn xs ghost hm-mission" aria-label={t`查看关联事项`} title={mission.title}><Icon name="target" className="xs" /><span className="ell">{mission.title}</span></Link>
        : <button type="button" className="btn xs ghost" onClick={mission.open}><Icon name="target" className="xs" />{t`关联事项`}</button>)}
      <span className="hm-sp" />
      {views}
      {diff && (diff.shown
        ? <button type="button" className="ibtn sm" aria-label={t`关闭代码改动标签`} title={t`关闭代码改动标签`} onClick={diff.onClose}><Icon name="x" className="xs" /></button>
        : <button type="button" className="btn xs ghost" aria-label={t`打开代码改动标签`} title={t`打开代码改动标签页`} onClick={diff.onOpen}>{t`代码改动`}<Lines of={diff.totals} /></button>)}
      <span className="hm-sp" />
      <ContextUsageRing usage={usage} />
      {onTerminal && <button type="button" className="btn xs ghost" disabled={moving} onClick={onTerminal}><Icon name="term" className="xs" />{t`终端接管`}</button>}
      {onNew && <button type="button" className="ibtn sm" aria-label={t`新建对话`} title={t`新建对话`} onClick={onNew}><Icon name="plus" /></button>}
      <button type="button" className="ibtn sm" aria-label={t`辅助信息与工程详情`} title={t`辅助信息与工程详情`} onClick={onSources}><Icon name="spec" /></button>
      {mission.dialog}
    </div>
  );
}

/** 手机的顶栏。左边回总台，右边找别的对话、新开一条，其余在「更多」里。 */
function PhoneTop({ title, thread, harness, node, usage, diff, onList, onNew, onSources, onTerminal, mission, views }: Props & { mission: ReturnType<typeof useThreadMission>; views: ReactNode }) {
  const [, navigate] = useLocation();
  const button = useRef<HTMLButtonElement>(null);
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
          {onList && <button type="button" className="mob-ibtn" aria-label={t`打开对话列表`} onClick={onList}><Icon name="list" /></button>}
          {onNew && <button type="button" className="mob-ibtn" aria-label={t`新建对话`} onClick={onNew}><Icon name="plus" /></button>}
          {thread && <button ref={button} type="button" className="mob-ibtn" aria-label={t`更多`} aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(!open)}><Icon name="more" /></button>}
        </div>
        <Menu open={open} onClose={() => setOpen(false)} anchor={button} title={t`更多`} bare>
          {diff && <Item icon="branch" name={diff.shown ? t`关闭代码改动标签` : t`代码改动`} onPick={then(diff.shown ? diff.onClose : diff.onOpen)} />}
          <Item icon="target" name={mission.href ? t`查看关联事项` : t`关联事项`} sub={mission.href && mission.title} onPick={then(() => (mission.href ? navigate(mission.href) : mission.open()))} />
          <Item icon="spec" name={t`辅助信息与工程详情`} onPick={then(onSources)} />
          {onTerminal && <Item icon="term" name={t`终端接管`} onPick={then(onTerminal)} />}
          {!!usage?.turns && (
            <>
              <Line />
              <Item icon="clock" name={t`查看可观测`} sub={[usage.context_window && t`上下文 ${Math.round(usage.context_ratio * 100)}%`, `${formatTokens(usage.total_tokens)} tok`, t`缓存 ${Math.round(usage.cache_hit_rate * 100)}%`, usage.cost_usd > 0 && t`估 $${usage.cost_usd.toFixed(2)}`].filter(Boolean).join(" · ")} onPick={then(() => navigate("/telemetry"))} />
            </>
          )}
        </Menu>
        {mission.dialog}
      </header>
      {views && <div className="hm-bar is-phone">{views}</div>}
    </>
  );
}
