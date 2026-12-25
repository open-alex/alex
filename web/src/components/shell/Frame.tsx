import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { useLocation } from "wouter";
import { api, type FeishuRuntimeStatus } from "@/api/client";
import { useAlex } from "@/api/meet";
import { AlexFace } from "@/components/AlexFace";
import { ChannelLogo, ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { useThreadList } from "@/components/chat/useThreadPages";
import { Icon, type IconName } from "@/components/look/Icon";
import { LookPortal, LookRoot, Stage } from "@/components/look/Look";
import { Item, Line, Menu, Note } from "@/components/look/Menu";
import { isUnread } from "@/components/Unread";
import { locale } from "@/i18n";
import { setTheme, useTheme, type Theme } from "@/lib/appearance";
import { useWorkStatus } from "@/lib/workStatus";
import { openPalette } from "@/shell/CommandPalette";
import { Nav } from "./Nav";
import { HOME, pageAt, threadAt } from "./pages";
import { TabStrip } from "./TabStrip";
import { Toasts } from "./Toast";
import { Tree } from "./Tree";
import { talkOf } from "./twigs";

/** 树一次取这么多条，接口一次最多也只给这么多。 */
const PAGE = 200;

/** 桌面的外壳：左栏、顶上的标签、右上角。页面在它上面，不在它里面，所以旧页面不会沾上这里的样式。 */
export function Frame({ left, right, onLeft, owner, unread, lost, onSlots }: {
  left: boolean;
  right: boolean;
  onLeft: () => void;
  /** 有几件在等他，几条对话有没看过的 */
  owner: number;
  unread: number;
  /** 和 Alex 断着：上次读到的在线数不能当成现在的 */
  lost: boolean;
  onSlots: { right: (el: HTMLElement | null) => void; bar: (el: HTMLElement | null) => void };
}) {
  const [pathname, navigate] = useLocation();
  const alex = useAlex();
  const list = useThreadList("", { size: PAGE });
  const { rows, activities } = list;
  const work = useWorkStatus().data;
  const talks = useMemo(() => {
    const broken = work && new Set([...work.owner.filter((item) => item.phase === "failed"), ...(work.interrupted ?? [])].map((item) => item.thread_id));
    return rows.map((th) => talkOf(th, activities.get(th.ID)!, broken));
  }, [rows, activities, work]);
  const top = useRef<HTMLElement>(null), frame = useRef<HTMLDivElement>(null);
  const [inner, outer] = [useRef<HTMLButtonElement>(null), useRef<HTMLButtonElement>(null)];
  // 标签给右上角让出位置，那一块有多宽看写了什么。
  useEffect(() => {
    const room = new ResizeObserver(() => frame.current!.style.setProperty("--top-w", Math.ceil(top.current!.offsetWidth) + "px"));
    room.observe(top.current!);
    return () => room.disconnect();
  }, []);
  // 开关左栏的按钮有两个，一个在左栏上，一个在标签前面。按了一个它就不见了，焦点交给另一个。
  const turn = () => {
    onLeft();
    requestAnimationFrame(() => (left ? outer : inner).current?.focus());
  };
  const toggle = t`左侧栏 (⌘B)`;
  return (
    <LookRoot className="sh-frame" left={left} right={right}>
      <div className="hd-left" inert={!left}>
        <div className="hd-row">
          <button type="button" className="app-name" aria-label={t`回到总台`} onClick={() => navigate(HOME)}><AlexFace {...alex} size={17} tile /><span className="ell">{alex.name}</span></button>
          <button ref={inner} type="button" className="ibtn" data-act="toggle-left" aria-pressed="true" aria-label={toggle} title={toggle} onClick={turn}><Icon name="panelL" /></button>
          <div className="navgrp hd-end tb-cluster"><button type="button" className="ibtn" aria-label={t`搜索 (⌘K)`} title={t`搜索 (⌘K)`} onClick={() => openPalette()}><Icon name="search" /></button></div>
        </div>
      </div>
      <header ref={top} className="topbar">
        <Now lost={lost} />
        <div ref={onSlots.bar} style={{ display: "contents" }} />
      </header>
      <aside className="sb" id="sidebar" aria-label={t`左侧栏`} inert={!left}>
        <div className="sb-top">
          <button type="button" className="sb-filter lead hm-find" onClick={() => openPalette()}><Icon name="search" /><span>{t`搜一件事，或者说过的话`}</span><span className="kbd"><span className="kbd-caps" aria-hidden="true"><kbd className="kbd-k">⌘</kbd><kbd className="kbd-k">K</kbd></span></span></button>
        </div>
        <Nav at={pageAt(pathname)} owner={owner} unread={unread} />
        <div className="sbb" data-tree="rails">
          <Tree talks={talks} current={threadAt(pathname)} rest={list.more ? Math.max(0, (list.total ?? 0) - rows.length) : 0} busy={list.busy} failed={list.failed} ready={list.current} onMore={() => void list.next()} onRetry={() => void list.retry()} />
        </div>
        <Dock />
      </aside>
      <div ref={frame} style={{ display: "contents" }}><Stage bar={<TabStrip talks={talks} listed={list.current} left={outer} onLeft={turn} />} /></div>
      <div ref={onSlots.right} style={{ display: "contents" }} />
      <LookPortal><Toasts /></LookPortal>
    </LookRoot>
  );
}

/** 右上角：几台设备连着，飞书通不通。每一页都看得到。 */
function Now({ lost }: { lost: boolean }) {
  const [, navigate] = useLocation();
  const statusQ = useQuery({ queryKey: ["status"], queryFn: api.status });
  const feishu = useQuery({ queryKey: ["feishu", "status"], queryFn: api.feishuStatus, refetchInterval: 10_000 }).data;
  const st = statusQ.data, cut = !!st && lost, conn = st?.nodes_online && !cut ? "live" : "offline";
  const online = cut ? t`连不上` : !st ? (isUnread(statusQ) ? t`没读到` : t`加载中…`)
    : st.nodes_online === st.nodes_total ? t`${st.nodes_online} 台设备在线` : t`${st.nodes_online}/${st.nodes_total} 台设备在线`;
  return (
    <>
      <button type="button" data-now={cut ? undefined : ""} className="host-chip conn-tag is-interactive" data-conn={conn} data-phase={conn} data-local="true" title={t`查看设备`} onClick={() => navigate("/nodes")}>
        <span className="host-chip-dot" data-conn={conn} data-phase={conn} /><span className="host-chip-name ell">{online}</span>
      </button>
      <div className="top-actions"><div className="companion-top-acts">
        <button type="button" className="btn xs ghost companion-top-pill" title={t`查看飞书`} onClick={() => navigate("/channels")}><span className="hm-fs"><ChannelLogo channel="feishu" size="xs" variant="glyph" /></span><span className="companion-top-pill-lbl">{feishuWords(feishu)}</span></button>
      </div></div>
    </>
  );
}
function feishuWords(at?: FeishuRuntimeStatus) {
  if (!at) return t`飞书 —`;
  if (!at.configured) return t`飞书未接入`;
  // 在跑的时候也可能记着一条错，那是旁边的小毛病，不影响收发。
  if (at.running) return at.needs_owner ? t`飞书没填账号` : t`飞书正常`;
  return at.last_error ? t`飞书异常` : t`飞书已停止`;
}

/** 左栏最下面：外观，和这一天用了多少。 */
function Dock() {
  const [, navigate] = useLocation();
  const theme = useTheme();
  const me = useRef<HTMLButtonElement>(null), use = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState<"look" | "usage">();
  const usage = useQuery({ queryKey: ["telemetry", "usage", "24h"], queryFn: () => api.telemetryUsage("24h"), refetchInterval: 30_000 }).data;
  const all = usage?.totals, tokens = (all?.input_tokens ?? 0) + (all?.output_tokens ?? 0);
  const compact = new Intl.NumberFormat(locale, { notation: "compact", maximumFractionDigits: 1 });
  // 中文的“万”和后面的字之间一样要空一格，不然和数字粘在一起。
  const many = (n: number) => compact.formatToParts(n).map((part) => part.type === "compact" && locale === "zh-CN" ? " " + part.value.trim() : part.value).join("");
  const saved = all?.input_tokens ? t`缓存 ${Math.round((all.cache_hit_rate ?? 0) * 100)}%` : "";
  const themes: [Theme, string, IconName][] = [["light", t`浅色`, "sun"], ["dark", t`深色`, "moon"], ["system", t`跟随系统`, "monitor"]];
  const close = () => setOpen(undefined);
  return (
    <div className="sb-dock">
      <button ref={me} type="button" className="avatar is-dock" aria-haspopup="menu" aria-expanded={open === "look"} aria-label={t`外观`} title={t`外观`} onClick={() => setOpen(open === "look" ? undefined : "look")}><Icon name="user" /></button>
      <button ref={use} type="button" className="hm-usage" data-now aria-haspopup="dialog" aria-expanded={open === "usage"} aria-label={t`今日用量`} onClick={() => setOpen(open === "usage" ? undefined : "usage")}>
        <span className="ell">{usage ? t`今天 ${many(tokens)} token` : t`今天 —`}</span>{saved && <span className="hm-sub">{saved}</span>}
      </button>
      <Menu open={open === "look"} onClose={close} anchor={me} title={t`外观`}>
        {themes.map(([to, name, icon]) => <Item key={to} icon={icon} name={name} on={theme === to} onPick={() => {
          setTheme(to);
          close();
        }} />)}
      </Menu>
      <Menu open={open === "usage"} onClose={close} anchor={use} title={t`今日用量`} role="dialog">
        {!usage?.by_harness?.length && <Note>{t`最近 24 小时暂无用量记录。`}</Note>}
        {usage?.by_harness?.map((row) => (
          <div key={row.key} className="hm-used">
            <span className="logo"><ExecutorLogo executor={row.key} size="xs" variant="glyph" /></span><span className="ell">{HARNESS_DISPLAY[row.key]?.label ?? row.label}</span>
            <span className="num">{t`${many(row.total_tokens)} · ${row.runs} 次`}</span>
          </div>
        ))}
        <Line />
        <div className="hm-used"><span>{t`输入缓存命中率`}</span><span className="num">{all?.input_tokens ? Math.round((all.cache_hit_rate ?? 0) * 100) + "%" : "—"}</span></div>
        <Note>{t`估 $${(all?.total_cost_usd ?? 0).toFixed(2)} · 订阅制仅作参考口径`}</Note>
        <Item icon="target" name={t`查看可观测`} onPick={() => {
          close();
          navigate("/telemetry");
        }} />
      </Menu>
    </div>
  );
}
