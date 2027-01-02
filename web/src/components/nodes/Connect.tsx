import { t } from "@lingui/core/macro";
import { Globe, SquareTerminal } from "lucide-react";
import { useState } from "react";
import { useLocation } from "wouter";
import type { NodeInfo } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Glyph, Row } from "@/components/kit/parts";
import { formatRelativeTime } from "@/components/models/modelUtils";
import { TerminalAsk, type Asks } from "@/components/terminal/TerminalAsk";
import { homely, namesOf, terminalAt, useNewTerminal, useTerminals, whyNot } from "@/components/terminal/terminals";
import { DesktopRow } from "./DesktopRow";
import { nodeAt } from "./NodeVersion";

/** 不在设备旁边时怎么连上它：每种方式一行，开着的终端列在终端下面。现在连不上的写明为什么。新加一种方式就加一行。 */
export function Connect({ of: n }: { of: NodeInfo }) {
  const [, navigate] = useLocation(), [asks, setAsks] = useState<Asks>();
  const open = useTerminals().data?.filter((it) => it.node === n.ID) ?? [], fresh = useNewTerminal((it) => navigate(terminalAt(it.node, it.id)));
  const names = namesOf(open), noTerminal = whyNot(n.Ways, "terminal"), noBrowser = whyNot(n.Ways, "browser");
  return (
    <>
      <Sec name={t`连接`} note={n.Status === "online" ? t`在这里直接操作这台设备` : undefined}>
        <Row hooks={{ "data-connect": "terminal" }} lead={<Glyph><SquareTerminal /></Glyph>} title={t`终端`}
          note={fresh.error ? <Text size="xs" tone="bad" role="alert">{fresh.error.message}</Text> : noTerminal || t`离开以后，里面的程序接着跑`}
          control={[!noTerminal && <Button key="new" loading={fresh.isPending} onClick={() => fresh.mutate({ node: n.ID })}>{t`新开终端`}</Button>]} />
        {open.map((it, i) => {
          const from = it.title ? (it.shell ? t`从「${it.title}」开的` : t`「${it.title}」在这里继续`) : "";
          return <Row key={it.id} hooks={{ "data-terminal": it.id }} lead={<Glyph>{null}</Glyph>} title={names[i]!} opens={t`打开终端「${names[i]!}」`} note={[homely(it.dir), from, t`${formatRelativeTime(it.started_at)}开的`].filter(Boolean).join(" · ")}
            onOpen={() => navigate(it.shell ? terminalAt(it.node, it.id) : "/c/" + encodeURIComponent(it.thread ?? ""))} leaves={!it.shell}
            menu={it.shell && !it.away ? [
              { label: t`改名`, onSelect: () => setAsks({ what: "name", it }) },
              { label: t`结束终端`, danger: true, divider: true, onSelect: () => setAsks({ what: "end", it }) },
            ] : undefined} />;
        })}
        <Row hooks={{ "data-connect": "browser" }} lead={<Glyph><Globe /></Glyph>} title={t`浏览器`} note={noBrowser || t`用这台设备的网络上网，登录过的各条对话也用得上`}
          control={[!noBrowser && <Button key="open" onClick={() => navigate(nodeAt(n.ID) + "/browser")}>{t`打开浏览器`}</Button>]} />
        <DesktopRow of={n} />
      </Sec>
      {asks && <TerminalAsk asks={asks} close={() => setAsks(undefined)} />}
    </>
  );
}
