import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronDown, Plus, SquareTerminal, X } from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { api, type TerminalThere } from "@/api/client";
import { Button, IconButton } from "@/components/kit/button";
import { Menu, type MenuEntry } from "@/components/kit/parts";
import { Spin } from "@/components/look/Fold";
import { later } from "@/components/LoadLater";
import { toast } from "@/components/shell/Toast";
import { TerminalAsk, type Asks } from "./TerminalAsk";
import { homely, namesOf, type At } from "./terminals";
import "./terminal.css";

const Screen = later(() => import("./Screen").then((m) => m.Screen), <div className="hm-term" />);

/** 一排终端，一个一个标签。打开过的都还连着，切过去就是原来的画面。关掉这一页，它们在设备上接着跑。 */
export function Deck({ of, at, onAt, onNew, busy, others, lead, tools, empty, label }: {
  /** 空的是还没有读到 */
  of?: TerminalThere[];
  at?: At;
  /** 看哪一个，都没有了就是空的 */
  onAt: (to?: At) => void;
  onNew?: () => void;
  /** 正在新开 */
  busy?: boolean;
  /** 在别处新开 */
  others?: MenuEntry[];
  lead?: ReactNode;
  tools?: ReactNode;
  /** 一个都没有的时候 */
  empty: ReactNode;
  label: string;
}) {
  const qc = useQueryClient(), nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data;
  const [seen, setSeen] = useState<At[]>(at ? [at] : []), [asks, setAsks] = useState<Asks>();
  const last = useRef(new Map<string, TerminalThere>()), reads = useRef(new Map<string, { current?: () => string }>()), on = useRef<HTMLDivElement>(null);
  for (const it of of ?? []) last.current.set(it.id, it);
  const id = at?.id, node = at?.node;
  useEffect(() => {
    if (id && node) setSeen((was) => was.some((it) => it.id === id) ? was : [...was, { id, node }]);
    on.current?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [id, node]);
  // 出错退出的不在清单里了，画面还留着，标签也留着。
  const tabs = [...(of ?? []), ...seen.filter((it) => !of?.some((one) => one.id === it.id)).map((it): Partial<TerminalThere> & At => last.current.get(it.id) ?? it)]
    .sort((a, b) => (a.started_at ?? "~").localeCompare(b.started_at ?? "~"));
  const names = namesOf(tabs), many = new Set(tabs.map((it) => it.node)).size > 1, now = tabs.findIndex((it) => it.id === id);
  const leave = (gone: string) => {
    qc.setQueryData<TerminalThere[]>(["terminals"], (was) => was?.filter((it) => it.id !== gone));
    setSeen((was) => was.filter((it) => it.id !== gone));
    if (gone !== id) return;
    const from = tabs.findIndex((it) => it.id === gone), rest = tabs.filter((it) => it.id !== gone);
    onAt(rest[Math.min(from, rest.length - 1)]);
  };
  const end = (it: At) => {
    const live = of?.find((one) => one.id === it.id);
    if (!live) return leave(it.id);
    if (live.running) return setAsks({ what: "end", it: live });
    api.endTerminal(it.id).then(() => {
      leave(it.id);
      void qc.invalidateQueries({ queryKey: ["terminals"] });
    }, (e: Error) => toast(e.message, { bad: true }));
  };
  const live = of?.find((one) => one.id === id);
  const copy = () => {
    const text = reads.current.get(id!)?.current?.() ?? "";
    navigator.clipboard.writeText(text).then(() => toast(t`复制好了`), () => toast(t`这个浏览器不让写剪贴板`, { bad: true }));
  };
  return (
    <section className="tm" aria-label={label}>
      <div className="tm-top">
        {lead}
        {tabs.length > 0 && (
          <div className="tm-tabs" role="tablist" aria-label={t`开着的终端`}>
            {tabs.map((it, n) => {
              const name = names[n]!, device = nodes?.find((n) => n.ID === it.node)?.Name ?? "", gone = !!of && !of.some((one) => one.id === it.id);
              return (
                <div key={it.id} ref={it.id === id ? on : undefined} className="tm-tab" data-on={it.id === id || undefined}>
                  <button type="button" role="tab" aria-selected={it.id === id} title={[name, homely(it.dir), device].filter(Boolean).join(" · ")} onClick={() => onAt(it)} onDoubleClick={() => live && setAsks({ what: "name", it: live })}>
                    {it.running && !gone && <span className="tm-dot" data-off={it.away || undefined} aria-hidden="true" />}<span className="ell">{name}</span>{many && <small>{device}</small>}
                  </button>
                  {it.id === id && <IconButton size="xs" label={gone ? t`关掉「${name}」` : t`结束「${name}」`} icon={<X />} onClick={() => end(it)} />}
                </div>
              );
            })}
          </div>
        )}
        {tabs.length > 0 && onNew && <IconButton className="shrink-0 text-muted-foreground" label={t`新开终端`} icon={<Plus />} loading={busy} onClick={onNew} />}
        {tabs.length > 0 && others && others.length > 0 && <Menu label={t`在别的设备上新开`} items={others} trigger={<IconButton className="w-5 shrink-0 text-muted-foreground" label={t`在别的设备上新开`} icon={<ChevronDown />} />} />}
        <span className="flex-1" />
        {now >= 0 && <Menu label={t`「${names[now]!}」，更多操作`} items={[
          live && { label: t`改名`, disabled: live.away, onSelect: () => setAsks({ what: "name", it: live }) },
          { label: t`复制画面里的字`, note: t`选中了就只复制选中的`, onSelect: copy },
          live && { label: t`结束终端`, danger: true, divider: true, disabled: live.away, onSelect: () => setAsks({ what: "end", it: live }) },
        ]} />}
        {tools}
      </div>
      {seen.map((it) => {
        if (!reads.current.has(it.id)) reads.current.set(it.id, {});
        return <Screen key={it.id} id={it.id} node={it.node} shown={it.id === id} off={of?.find((one) => one.id === it.id)?.away} reads={reads.current.get(it.id) as { current: (() => string) | undefined }}
          leave={{ name: t`关掉`, go: () => leave(it.id) }} onEnded={(clean) => {
            void qc.invalidateQueries({ queryKey: ["terminals"] });
            if (clean) leave(it.id);
          }} />;
      })}
      {!id && (busy ? <div className="tm-empty"><p className="flex items-center gap-2" role="status"><Spin />{t`正在打开终端`}</p></div> : empty)}
      {asks && <TerminalAsk asks={asks} close={() => setAsks(undefined)} onEnded={leave} />}
    </section>
  );
}

/** 一个都没开着，或者现在开不了：说明白，能做什么就给什么。 */
export const NoTerminal = ({ words, failed, act }: { words: string; failed?: string; act?: ReactNode }) => (
  <div className="tm-empty"><SquareTerminal aria-hidden="true" /><p>{words}</p>{failed && <p role="alert" className="text-bad">{failed}</p>}{act}</div>
);
export const NewTerminal = ({ onClick, busy }: { onClick: () => void; busy?: boolean }) => <Button variant="primary" loading={busy} onClick={onClick}>{t`新开终端`}</Button>;
