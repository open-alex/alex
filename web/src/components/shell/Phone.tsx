import { Button } from "@/components/affect/button-clean";
import { t } from "@lingui/core/macro";
import { useEffect, useRef, useState, type MouseEvent, type ReactNode } from "react";
import { Link, useLocation } from "wouter";
import { Icon, type IconName } from "@/components/look/Icon";
import { LookPortal, LookRoot } from "@/components/look/Look";
import { Item, Line, Menu, Sheet } from "@/components/look/Menu";
import { openPalette } from "@/shell/CommandPalette";
import { NavSheet } from "./Nav";
import { arranged, BAR, cut, HOME, menuOf, pageAt, pageOf, threadAt } from "./pages";
import { SignOut } from "./SignOut";
import { useFilingNews } from "./filed";
import { Toasts } from "./Toast";
import { Tree } from "./Tree";
import { useLayout } from "./useLayout";
import { useTalks } from "./useTalks";

const TALKS = "/c";
type Open = "" | "talks" | "more" | "set";

/** 手机的外壳：固定底栏，和从它上面拉出来的抽屉。放哪几页和左栏的菜单是同一份名单。 */
export function Phone({ owner }: { /** 有几件在等他 */ owner: number }) {
  const [pathname, navigate] = useLocation();
  useFilingNews();
  const { layout, save } = useLayout();
  const kept = arranged(layout.menu), [order, rest] = cut(kept);
  const bar = order.slice(0, BAR), more = [...order.slice(BAR), ...rest];
  const at = pageAt(pathname), here = at.under ?? at.path;
  const [open, setOpen] = useState<Open>("");
  const from = useRef<HTMLButtonElement>(null), last = useRef<HTMLButtonElement>(null);
  const close = () => setOpen("");
  // 按返回换了下面那一页，抽屉不能还盖着。
  useEffect(() => {
    const back = () => setOpen("");
    addEventListener("popstate", back);
    return () => removeEventListener("popstate", back);
  }, []);
  const go = (path: string) => {
    if (path === TALKS) return setOpen("talks");
    close();
    navigate(path);
  };
  const put = (list?: string[]) => {
    if (!list) return;
    save({ menu: menuOf(list, !!layout.menu?.open) });
  };
  // 对话不在底栏上时，抽屉是从「更多」里打开的。
  const talks = bar.includes(TALKS) ? from : last;
  return (<>
    <LookRoot className="sh-phone" left={false} right={false}>
      <div className="mob-bnav-wrap">
        <div className="mob-bnav-dock">
          <nav className="mob-bnav" aria-label={t`页面`}>
            {bar.map((path) => {
              const { name, icon } = pageOf(path), current = path === here ? "page" : undefined;
              const face = <Face icon={icon} name={name}>{path === HOME && owner > 0 && <span className="hm-count is-tab" data-owner-count aria-hidden="true">{owner}</span>}</Face>;
              return path === TALKS ? <Button variant="ghost" key={path} ref={from} type="button" className="mob-btab" aria-current={current} aria-haspopup="dialog" aria-expanded={open === "talks"} onClick={() => setOpen("talks")}>{face}</Button>
                : <Link key={path} href={path} className="mob-btab" aria-current={current} draggable={false}>{face}</Link>;
            })}
            <Button variant="ghost" ref={last} type="button" className="mob-btab" aria-current={bar.includes(here) ? undefined : "page"} aria-haspopup="menu" aria-expanded={open === "more"} onClick={() => setOpen("more")}>
              <Face icon="more" name={t`更多`}>{owner > 0 && !bar.includes(HOME) && <span className="hm-count is-tab" data-owner-count aria-hidden="true">{owner}</span>}</Face>
            </Button>
          </nav>
        </div>
      </div>
      <Sheet open={open === "talks"} onClose={close} anchor={talks} title={t`对话`} role="dialog" bare className="hm-chats"><Talks owner={owner} onLeave={close} /></Sheet>
      <Menu open={open === "more"} onClose={close} anchor={last} title={t`更多`}>
        {more.map((path) => <Item key={path} icon={pageOf(path).icon} name={pageOf(path).name} sub={path === HOME && owner > 0 && t`等你 ${owner} 件`} aria-current={path === here ? "page" : undefined} onPick={() => go(path)} />)}
        {/* 不放最后一格：那一格拉上来正好压在「更多」上，连点两下就退出了。 */}
        <SignOut onPick={close} />
        <Line />
        <Item icon="search" name={t`搜索`} onPick={() => {
          close();
          openPalette();
        }} />
        <Item icon="sort" name={t`调整菜单`} onPick={() => setOpen("set")} />
      </Menu>
      <NavSheet open={open === "set"} onClose={close} anchor={last} list={kept} put={put} />
    </LookRoot>
    {/* 单独一层：页面自己的抽屉比底栏高，说一声的和它带的「撤销」不能被抽屉盖住。 */}
    <LookRoot className="sh-toasts" left={false} right={false}><LookPortal><Toasts /></LookPortal></LookRoot>
  </>);
}

const Face = ({ icon, name, children }: { icon: IconName; name: string; children?: ReactNode }) => <><span className="mob-btab-ic"><Icon name={icon} />{children}</span><span>{name}</span></>;

/** 抽屉里的那棵树，和左栏是同一棵。拉开了才读。 */
function Talks({ owner, onLeave }: { owner: number; onLeave: () => void }) {
  const [pathname] = useLocation();
  const list = useTalks();
  // 点开一条、去别的页、在一个项目里开头、只看一件事，都收起来。换颜色、收放、分组还留着。
  const leaves = (e: MouseEvent) => (e.target as Element).closest("a[href], [data-begin], [data-only-this]") && onLeave();
  return <div className="hm-sb-sheet" onClick={leaves}><Tree list={list} owner={owner} current={threadAt(pathname)} onNew={onLeave} first={30} /></div>;
}
