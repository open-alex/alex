import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { Command, defaultFilter } from "cmdk";
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { useLocation } from "wouter";
import { api, type MessageHit, type ProgressItem } from "@/api/client";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { stripTitleMarkdown } from "@/components/chat/chatUtils";
import { Icon } from "@/components/look/Icon";
import { LookRoot } from "@/components/look/Look";
import { useOwnerPage } from "@/api/webAccess";
import { arranged, cut, dailyPage, PAGES, pageOf, type Page } from "@/components/shell/pages";
import { when } from "@/components/shell/twigs";
import { useLayout } from "@/components/shell/useLayout";
import { brokeOff, forOwner, originalInstruction, useWorkStatus } from "@/lib/workStatus";

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onToggleTheme: () => void;
  onNextConversation: () => void;
  /** 手机上没有左栏 */
  onToggleSidebar?: () => void;
  dark: boolean;
}

const SENDERS: Record<string, string> = { user: t`我`, assistant: t`助手`, system: t`系统` };

// 每组可以用这几个固定的名字找到。只比对名字，不猜一句话的意思。
const LANES = [
  { key: "owner", title: t`等你`, names: [t`等你`, t`等我`, t`需要我`] },
  { key: "doing", title: t`正在做`, names: [t`正在做`, t`执行中`] },
] as const;
const FAILED = [t`没做完`, t`刚失败`, t`失败`, t`已中断`];

/** 不在菜单上，只能从这里和事项页进去。 */
const ALL_WORK: Page = { path: "/missions", name: t`全部事项`, icon: "target" };

const itemPath = (item: ProgressItem) =>
  item.mission_id && !item.approval_id ? "/missions/" + item.mission_id : item.thread_id ? "/c/" + item.thread_id : "/progress?show=owner";

function hitDate(iso: string): string {
  const at = new Date(iso);
  return at.toLocaleString(locale, {
    year: at.getFullYear() === new Date().getFullYear() ? undefined : "numeric",
    month: "long",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

/** 没写字时，等你的和在做的各列几件，再列这么多条别的对话。写了字就列标题对得上的。 */
const FEW = 5, RECENT = 7;

/** 别处的搜索按钮打开的也是这一个，由 Shell 接上。 */
export let openPalette = () => {};
export const paletteOpens = (open: () => void) => {
  openPalette = open;
  return () => { openPalette = () => {}; };
};

export function CommandPalette({ open, onOpenChange, onToggleTheme, onNextConversation, onToggleSidebar, dark }: Props) {
  const ownerPage = useOwnerPage();
  const [query, setQuery] = useState("");
  const [, navigate] = useLocation();
  const inMore = cut(arranged(useLayout().layout.menu))[1];
  const recent = useQuery({ queryKey: ["threads"], queryFn: api.threads, enabled: open }).data ?? [];
  const progress = useWorkStatus().data;
  const [row, setRow] = useState("");
  // cmdk keeps the row it picked first. Once the work is known, Enter takes the first of the tasks.
  const [known, setKnown] = useState(!!progress);
  if (known !== !!progress) {
    setKnown(!!progress);
    setRow("");
  }
  // cmdk picks a row again only when one is added, and the work may have none to add.
  const list = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (!row) setRow(list.current?.querySelector("[cmdk-item]:not([aria-disabled=true])")?.getAttribute("data-value") ?? "");
  });

  const words = query.trim();
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects, enabled: open && !!words, retry: false });
  const searchQ = useQuery({
    queryKey: ["search", words],
    queryFn: ({ signal }) => api.search(words, signal),
    enabled: open && words.length >= 2,
  });

  // 关上以后焦点回到原来的地方，除非已经去了别的页。
  const from = useRef<Element>(null);
  useLayoutEffect(() => {
    if (!open) return;
    from.current = document.activeElement;
    return () => {
      const back = from.current;
      if (back instanceof HTMLElement && back.isConnected && document.activeElement === document.body) back.focus({ preventScroll: true });
    };
  }, [open]);
  // 手机的键盘浮在页面上，不会让页面变矮。面板要待在它上面看得见的那一块里。
  const veil = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const view = window.visualViewport, look = veil.current?.closest<HTMLElement>(".look");
    if (!view || !look) return;
    const fit = () => {
      const under = innerHeight - view.height - view.offsetTop, up = innerHeight - view.height > 120;
      look.dataset.kbOpen = String(up);
      look.style.setProperty("--kb-inset", up ? under + "px" : "0px");
      look.style.setProperty("--vv-offset-top", up ? view.offsetTop + "px" : "0px");
    };
    fit();
    view.addEventListener("resize", fit);
    view.addEventListener("scroll", fit);
    return () => {
      view.removeEventListener("resize", fit);
      view.removeEventListener("scroll", fit);
    };
  }, [open]);
  useEffect(() => {
    if (open) return;
    setQuery("");
    setRow("");
  }, [open]);

  if (!open) return null;

  const go = (path: string) => {
    onOpenChange(false);
    navigate(path);
  };

  const openHit = (hit: MessageHit) => {
    onOpenChange(false);
    // A new state object each time, so choosing the message already open goes back to it.
    navigate(`/c/${hit.ThreadID}?reply=${encodeURIComponent(hit.ID)}`, { state: { words: words.split(/\s+/) } });
  };

  const pages = PAGES.flatMap((p) => p.path === "/repositories" ? [p, ALL_WORK] : ownerPage && p.path === "/telemetry" ? [p, dailyPage] : [p]);
  const asked = words.toLowerCase();
  const parts = asked.split(/\s+/);
  // cmdk keeps the order of groups, and Enter takes the first row. So a task named by what it is doing
  // comes before the pages, and one that only has the words in its title comes after them.
  const foundProjects = words ? (projects.data ?? []).filter((project) =>
    parts.every((part) => project.name.toLowerCase().includes(part))).slice(0, RECENT) : [];
  const tasks = (first: boolean) => LANES.map(({ key, title, names }) => {
    const found = (key === "owner" ? forOwner(progress) : progress?.[key] ?? [])
      .map((item) => ({
        item,
        name: stripTitleMarkdown(originalInstruction(item.title)),
        states: (brokeOff(item) ? [...names, ...FAILED] : names).map((n) => n.toLowerCase()),
      }))
      .filter(({ name, states }) =>
        states.some((state) => state.startsWith(asked)) === first &&
        parts.every((part) => [...states, name.toLowerCase()].some((text) => text.includes(part))));
    return found.length > 0 && (
      <Command.Group key={key} heading={<Heading>{`${title} · ${found.length}`}</Heading>}>
        {found.slice(0, words ? 20 : FEW).map(({ item, name }) => (
          <Command.Item key={itemPath(item) + (item.approval_id ?? "")} className="mi" value={`task-${key}-${item.approval_id ?? item.mission_id ?? item.thread_id}`} onSelect={() => go(itemPath(item))}>
            <Slot><Icon name={key === "doing" ? "clock" : brokeOff(item) ? "x" : "shield"} /></Slot><span className="grow ell">{name}</span><span className="r ell">{item.detail}</span>
          </Command.Item>
        ))}
      </Command.Group>
    );
  });

  // One block per conversation, in the order the Hub ranked them.
  const talks = new Map<string, MessageHit[]>();
  for (const hit of searchQ.data ?? []) talks.set(hit.ThreadID, [...(talks.get(hit.ThreadID) ?? []), hit]);

  // 找到的话已经带着标题，这里只补标题对得上、话里没有的。
  const settled = words.length < 2 || !searchQ.isFetching;
  const listed = new Set((words ? [] : [...forOwner(progress).slice(0, FEW), ...(progress?.doing ?? []).slice(0, FEW)]).map(itemPath));
  const chats = recent.map((th) => ({ th, name: stripTitleMarkdown(th.Title) || t`未命名对话` }))
    .filter(({ th, name }) => words ? settled && !talks.has(th.ID) && parts.every((part) => name.toLowerCase().includes(part)) : !listed.has("/c/" + th.ID)).slice(0, RECENT);
  const conversations = chats.length > 0 && (
    <Command.Group heading={<Heading>{t`对话`}</Heading>}>
      {chats.map(({ th, name }) => (
        <Command.Item key={th.ID} className="mi" value={`talk-${th.ID}`} onSelect={() => go("/c/" + th.ID)}>
          <Slot><span className="logo"><ExecutorLogo executor={th.latest_session?.harness ?? ""} size="xs" variant="glyph" /></span></Slot><span className="grow ell">{name}</span><span className="r">{when(Date.parse(th.UpdatedAt))}</span>
        </Command.Item>
      ))}
    </Command.Group>
  );

  return (
    <LookRoot className="sh-pal" left={false} right={false}>
      <div ref={veil} className="veil pal centered" onClick={(e) => e.target === e.currentTarget && onOpenChange(false)}>
        <Command role="dialog" aria-modal="true" aria-label={t`搜索`} label={t`搜索`} className="dlg" value={row} onValueChange={setRow}
          filter={(value, search, keywords) => /^(msg|task|talk|project)-/.test(value) ? 1 : defaultFilter(value, search.trim(), keywords)}>
          <div className="input-wrap pal-search-wrap">
            <Icon name="search" />
            <Command.Input autoFocus value={query} onValueChange={setQuery} placeholder={t`搜一件事、一页，或者你说过的话`} />
            <span className="kbd"><span className="kbd-caps" aria-hidden="true"><kbd className="kbd-k" data-wide="">Esc</kbd></span></span>
          </div>
          <Command.List ref={list} className="pal-list" label={t`结果`}>
            <Command.Empty className="hm-note">
              {searchQ.isFetching ? t`搜索中…` : searchQ.isError || searchQ.isPaused ? t`消息搜索失败，请稍后重试` : t`没有找到。换个词试试。`}
            </Command.Empty>

            {tasks(true)}
            {!words && conversations}

            {words && <Command.Group heading={<Heading>{t`页面`}</Heading>}>
              {pages.map(({ path, name, full, icon, words, under }) => (
                <Command.Item key={path} className="mi" value={(full ?? name) + " " + path} keywords={words} onSelect={() => go(path)}>
                  <Slot><Icon name={icon} /></Slot><span className="grow ell">{full ?? name}</span>{(under || inMore.includes(path)) && <span className="r">{under ? t`在${pageOf(under).name}里` : t`在更多里`}</span>}
                </Command.Item>
              ))}
            </Command.Group>}

            <Command.Group heading={<Heading>{t`操作`}</Heading>}>
              <Command.Item className="mi" value={t`下一个等你处理的对话`} aria-label={t`下一个等你处理的对话`}
                aria-keyshortcuts="Meta+Alt+A Control+Alt+A" onSelect={() => {
                  onOpenChange(false);
                  onNextConversation();
                }}>
                <Slot><Icon name="chat" /></Slot>
                <span className="grow ell">{t`下一个等你处理的对话`}</span>
                <span aria-hidden className="r hidden sm:inline">{/Mac|iPhone|iPad/.test(navigator.platform) ? "⌘⌥A" : "Ctrl+Alt+A"}</span>
              </Command.Item>
              <Command.Item className="mi" onSelect={() => go("/models")}><Slot><Icon name="sparkles" /></Slot><span className="grow ell">{t`配置多层模型与执行器`}</span></Command.Item>
              <Command.Item className="mi" onSelect={() => {
                onToggleTheme();
                onOpenChange(false);
              }}><Slot><Icon name={dark ? "sun" : "moon"} /></Slot><span className="grow ell">{t`切换${dark ? t`浅色` : t`深色`}主题`}</span></Command.Item>
              {onToggleSidebar && <Command.Item className="mi" onSelect={() => {
                onToggleSidebar();
                onOpenChange(false);
              }}><Slot><Icon name="panelL" /></Slot><span className="grow ell">{t`折叠/展开侧栏`}</span><span className="r">⌘B</span></Command.Item>}
            </Command.Group>

            {tasks(false)}
            {!!foundProjects.length && (
              <Command.Group heading={<Heading>{t`项目`}</Heading>}>
                {foundProjects.map((project) => (
                  <Command.Item key={project.id} className="mi" value={`project-${project.id}`} aria-label={t`打开项目：${project.name}`} onSelect={() => go("/projects/" + project.id)}>
                    <Slot><Icon name="folder" /></Slot><span className="grow ell" title={project.name}>{project.name}</span>
                    <span className="r">{t`${project.mission_ids.length} 个事项`}</span>
                  </Command.Item>
                ))}
              </Command.Group>
            )}
            {words && conversations}

            {words.length >= 2 && [...talks].map(([thread, hits]) => (
              <Command.Group key={thread} heading={<Heading>{stripTitleMarkdown(hits[0]!.ThreadTitle)}</Heading>} data-search-chat>
                {hits.map((hit) => (
                  <Command.Item key={hit.ID} className="mi hm-hit" value={`msg-${hit.ID}`} onSelect={() => openHit(hit)}>
                    <Slot><Icon name={hit.SenderType === "user" ? "user" : "reply"} /></Slot>
                    <span className="grow">
                      <small>{hit.External && hit.SenderType === "user" ? t`外部群` : (SENDERS[hit.SenderType] ?? hit.SenderType)} · <span className="num">{hitDate(hit.CreatedAt)}</span></small>
                      <span className="hm-hit-words">{hit.Content}</span>
                    </span>
                  </Command.Item>
                ))}
              </Command.Group>
            ))}
            {words && projects.isError && (
              <Command.Item className="mi" value="project-retry" onSelect={() => void projects.refetch()}>
                <Slot><Icon name="folder" /></Slot><span>{t`项目列表没读到，重新读取`}</span>
              </Command.Item>
            )}
          </Command.List>
        </Command>
      </div>
    </LookRoot>
  );
}

const Heading = ({ children }: { children: ReactNode }) => <div className="mgroup ell">{children}</div>;
const Slot = ({ children }: { children: ReactNode }) => <span className="mi-icon-slot" aria-hidden="true">{children}</span>;
