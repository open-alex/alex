import { Button } from "@/components/affect/button-clean";
import { Button as Act } from "@/components/kit/button";
import { estimate } from "@/lib/usageCost";
import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { Link, useLocation } from "wouter";
import { api, type FeishuRuntimeStatus, type HarnessUsage } from "@/api/client";
import { useAlex } from "@/api/meet";
import { useSignedIn } from "@/api/webAccess";
import { AlexFace } from "@/components/AlexFace";
import { Safe } from "@/components/Safe";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { Icon, type IconName } from "@/components/look/Icon";
import { LookPortal, LookRoot, Stage } from "@/components/look/Look";
import { Item, Line, Menu, Note } from "@/components/look/Menu";
import { locale } from "@/i18n";
import { setTheme, useTheme, type Theme } from "@/lib/appearance";
import { openPalette } from "@/shell/CommandPalette";
import { Nav } from "./Nav";
import { HOME, pageAt, placeOf, threadAt } from "./pages";
import { SignOut } from "./SignOut";
import { TabStrip } from "./TabStrip";
import { Mark } from "@/components/kit/parts";
import { useFilingNews } from "./filed";
import { Toasts } from "./Toast";
import { Tree } from "./Tree";
import { useTalks } from "./useTalks";

/** 桌面的外壳：左栏、顶上的标签、右上角。页面在它上面，不在它里面，所以旧页面不会沾上这里的样式。 */
export function Frame({ left, right, onLeft, owner, lost, onSlots, onNext }: {
  left: boolean;
  /** How wide, empty when it is shut */
  right: string;
  onLeft: () => void;
  /** 有几件在等他。左栏里写「等你」几件都是这个数；没看过的不另写一个数。 */
  owner: number;
  /** 和 Alex 断着：上次读到的在线数不能当成现在的 */
  lost: boolean;
  /** 去下一条等他处理的 */
  onNext: () => void;
  onSlots: { right: (el: HTMLElement | null) => void; bar: (el: HTMLElement | null) => void };
}) {
  const [pathname, navigate] = useLocation();
  useFilingNews();
  const alex = useAlex();
  const list = useTalks();
  // 对话顶上是开着的那些，总台顶上是它的名字；别的页自己有页头，从卡片的最上面开始。
  const at = placeOf(pathname);
  const top = useRef<HTMLElement>(null), frame = useRef<HTMLDivElement>(null);
  // 标签给右上角让出位置，那一块有多宽看写了什么。
  useEffect(() => {
    const room = new ResizeObserver(() => frame.current!.style.setProperty("--top-w", Math.ceil(top.current!.offsetWidth) + "px"));
    room.observe(top.current!);
    return () => room.disconnect();
  }, []);
  const turn = () => handOver(onLeft);
  const toggle = t`左侧栏 (⌘B)`;
  const opener = <Opener owner={owner} onTurn={turn} />;
  return (
    <LookRoot className="sh-frame" place={at} left={left} right={right}>
      <div className="hd-left" inert={!left}>
        <div className="hd-row">
          <Button variant="ghost" type="button" className="app-name" aria-label={t`回到总台`} onClick={() => navigate(HOME)}><AlexFace {...alex} size={20} tile /><span className="ell">{alex.name}</span></Button>
          <Button variant="ghost" type="button" className="ibtn" data-act="toggle-left" aria-pressed="true" aria-label={toggle} title={toggle} onClick={turn}><Icon name="panelL" /></Button>
        </div>
      </div>
      <header ref={top} className="topbar">
        {at === "home" && <Act variant="ghost" size="xs" onClick={onNext} disabled={!owner}>{t`下一条待处理`}</Act>}
        <div ref={onSlots.bar} style={{ display: "contents" }} />
      </header>
      <aside className="sb" id="sidebar" aria-label={t`左侧栏`} inert={!left}>
        <div className="sb-top">
          <Button variant="ghost" type="button" className="sb-filter lead hm-find" title={t`搜索 (⌘K)`} onClick={() => openPalette()}><Icon name="search" /><span>{t`搜索`}</span><span className="kbd"><span className="kbd-caps" aria-hidden="true"><kbd className="kbd-k">⌘</kbd><kbd className="kbd-k">K</kbd></span></span></Button>
        </div>
        <Nav at={pageAt(pathname)} owner={owner} />
        <Safe name={t`对话列表`}><Tree list={list} owner={owner} current={threadAt(pathname)} /></Safe>
        <Dock lost={lost} />
      </aside>
      <div ref={frame} style={{ display: "contents" }}><Stage bar={at === "home" ? <div className="tabs hm-home-head">{opener}<h1 className="hm-home-name" aria-hidden="true">{t`总台`}</h1></div> : at === "page" ? undefined : <TabStrip talks={list.talks} listed={list.ready} opener={opener} />} /></div>
      <div ref={onSlots.right} style={{ display: "contents" }} />
      <LookPortal><Toasts /></LookPortal>
    </LookRoot>
  );
}

/** 开关左栏的按钮有两个，一个在左栏上，一个在卡片里。按了一个它就不见了，焦点交给另一个。 */
export const handOver = (turn: () => void) => {
  turn();
  requestAnimationFrame(() => [...document.querySelectorAll<HTMLElement>("[data-act=toggle-left]")].find((el) => !el.closest("[inert]") && el.checkVisibility())?.focus());
};
/** 左栏收着的时候打开它的按钮，上面写着有几件等他。总台和对话在顶上；别的页自己有页头，它在左下角。 */
export const Opener = ({ owner, onTurn }: { owner: number; onTurn: () => void }) =>
  <button type="button" className="ibtn hm-lt" data-act="toggle-left" aria-pressed="false" aria-label={owner > 0 ? t`打开左侧栏，等你 ${owner} 件` : t`打开左侧栏`} title={t`打开左侧栏 (⌘B)`} onClick={onTurn}><Icon name="panelL" />{owner > 0 && <span className="hm-count" data-owner-count aria-hidden="true">{owner}</span>}</button>;

/** 左栏最下面：设备掉线了、飞书不通，才写出来。都好好的，或者还没读到，就什么都没有。 */
function Now({ lost }: { lost: boolean }) {
  const [, navigate] = useLocation();
  const st = useQuery({ queryKey: ["status"], queryFn: api.status }).data;
  const feishu = feishuTrouble(useQuery({ queryKey: ["feishu", "status"], queryFn: api.feishuStatus, refetchInterval: 10_000 }).data);
  const devices = !st ? "" : lost ? t`连不上` : st.nodes_online < st.nodes_total ? t`${st.nodes_online}/${st.nodes_total} 台设备在线` : "";
  if (!devices && !feishu) return null;
  const line = (name: string, to: string, title: string) => <button type="button" className="hm-now" title={title} onClick={() => navigate(to)}><Mark tone="warn" /><span className="ell">{name}</span><Icon name="chev" className="xs" /></button>;
  return <div className="hm-nows">{devices && line(devices, "/nodes", t`查看设备`)}{feishu && line(feishu, "/settings?section=feishu", t`查看飞书连接`)}</div>;
}
function feishuTrouble(at?: FeishuRuntimeStatus) {
  if (!at?.configured) return "";
  // 在跑的时候也可能记着一条错，那是旁边的小毛病，不影响收发。
  if (at.running) return at.needs_owner ? t`飞书没填账号` : "";
  return at.last_error ? t`飞书异常` : t`飞书已停止`;
}

/** 左栏最下面：头像里是外观和退出登录，旁边是这一天用了多少。 */
function Dock({ lost }: { lost: boolean }) {
  const [pathname, navigate] = useLocation();
  const theme = useTheme();
  const look = useSignedIn() ? t`外观和退出登录` : t`外观`;
  const me = useRef<HTMLButtonElement>(null), use = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState<"look" | "usage">();
  // 每一页都一直挂着，所以只问总数，每 30 秒一次，不跟着每条用量重读。
  const used = useQuery({ queryKey: ["usageOfDay"], queryFn: api.usageOfDay, refetchInterval: 30_000 }).data?.by_harness;
  const sum = (key: "runs" | "input_tokens" | "cached_tokens" | "output_tokens" | "cost_usd" | "cost_reports") => used?.reduce((n, row) => n + (row[key] ?? 0), 0) ?? 0;
  const input = sum("input_tokens"), kept = input ? Math.round(Math.min(1, Math.max(0, sum("cached_tokens") / input)) * 100) : undefined;
  const total = (row: HarnessUsage) => row.input_tokens + row.output_tokens;
  const cost = estimate({ cost_usd: sum("cost_usd"), cost_reports: sum("cost_reports"), runs: sum("runs") });
  const compact = new Intl.NumberFormat(locale, { notation: "compact", maximumFractionDigits: 1 });
  // 中文的“万”和后面的字之间一样要空一格，不然和数字粘在一起。
  const many = (n: number) => compact.formatToParts(n).map((part) => part.type === "compact" && locale === "zh-CN" ? " " + part.value.trim() : part.value).join("");
  const themes: [Theme, string, IconName][] = [["light", t`浅色`, "sun"], ["dark", t`深色`, "moon"], ["system", t`跟随系统`, "monitor"]];
  const close = () => setOpen(undefined);
  return (
    <>
    <Now lost={lost} />
    <div className="sb-dock">
      <button ref={use} type="button" className="hm-usage" data-now aria-haspopup="dialog" aria-expanded={open === "usage"} aria-label={t`近 24 小时用量`} onClick={() => setOpen(open === "usage" ? undefined : "usage")}>
        <Mark tone={lost ? "warn" : "good"} /><span className="ell">{used ? t`24 小时 ${many(input + sum("output_tokens"))}` : t`24 小时 —`}{kept !== undefined && t` · 缓存 ${kept}%`}</span>
      </button>
      <button ref={me} type="button" className="ibtn" aria-haspopup="menu" aria-expanded={open === "look"} aria-label={look} title={look} onClick={() => setOpen(open === "look" ? undefined : "look")}><Icon name="user" /></button>
      <Link href="/settings" className="ibtn" aria-label={t`设置`} title={t`设置`} aria-current={pageAt(pathname).path === "/settings" ? "page" : undefined}><Icon name="gear" /></Link>
      <Menu open={open === "look"} onClose={close} anchor={me} title={look}>
        {themes.map(([to, name, icon]) => <Item key={to} icon={icon} name={name} on={theme === to} onPick={() => {
          setTheme(to);
          close();
        }} />)}
        <SignOut onPick={close} />
      </Menu>
      <Menu open={open === "usage"} onClose={close} anchor={use} title={t`近 24 小时用量`} role="dialog">
        {!used?.length && <Note>{t`最近 24 小时暂无用量记录。`}</Note>}
        {[...used ?? []].sort((a, b) => total(b) - total(a)).map((row) => (
          <div key={row.harness} className="hm-used">
            <span className="logo"><ExecutorLogo executor={row.harness || "unknown"} size="xs" variant="glyph" /></span><span className="ell">{HARNESS_DISPLAY[row.harness]?.label ?? (row.harness || "unknown")}</span>
            <span className="num">{t`${many(total(row))} · ${row.runs} 条记录`}</span>
          </div>
        ))}
        <Line />
        <div className="hm-used"><span>{t`输入缓存命中率`}</span><span className="num">{kept === undefined ? "—" : kept + "%"}</span></div>
        {used && <Note>{cost ? t`${cost} · 订阅制仅作参考口径` : t`当前区间未上报费用`}</Note>}
        <Item icon="target" name={t`查看用量`} onPick={() => {
          close();
          navigate("/health?view=use");
        }} />
      </Menu>
    </div>
    </>
  );
}
