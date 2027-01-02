import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useRef } from "react";
import { useLocation, useParams } from "wouter";
import { api } from "@/api/client";
import { useOwnerPage } from "@/api/webAccess";
import { Look } from "@/components/look/Look";
import { BackTo } from "@/components/nodes/BackTo";
import { Deck, NewTerminal, NoTerminal } from "@/components/terminal/Deck";
import { terminalAt, useNewTerminal, useTerminals, whyNot, type At } from "@/components/terminal/terminals";

/** 各台设备上的终端。地址里写着看的是哪一个，刷新、Alex 重启以后还回到它。 */
export function TerminalPage() {
  const { nodeId, terminalId } = useParams<{ nodeId: string; terminalId?: string }>(), [, navigate] = useLocation(), owner = useOwnerPage();
  const list = useTerminals(), nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data;
  // 接管着对话的那种在对话里看，那里能交还。
  const of = list.data?.filter((it) => it.shell), here = nodes?.find((n) => n.ID === nodeId), name = here?.Name ?? "";
  const go = (to?: At, replace?: boolean) => navigate(to ? terminalAt(to.node, to.id) : terminalAt(nodeId), { replace });
  const fresh = useNewTerminal((it) => go(it)), why = !owner ? t`只有本人能打开终端` : !nodes ? "" : here ? whyNot(here.Ways, "terminal") : t`没有这台设备`;
  // 只在刚进来时挑最近开的那个。后来关完了就停在空着的样子，不换到别的上面。
  const come = useRef(!terminalId), ready = !!of;
  useEffect(() => {
    if (!of) return;
    const last = come.current && of.filter((it) => it.node === nodeId).at(-1);
    come.current = false;
    if (last) go(last, true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ready]);
  const open = (node: string) => fresh.mutate({ node });
  return (
    <Look>
      <h1 className="sr-only">{t`${name} 的终端`}</h1>
      <Deck label={t`终端`} of={of} at={terminalId ? { id: terminalId, node: nodeId } : undefined} onAt={(to) => go(to, !to)} onNew={why ? undefined : () => open(nodeId)} busy={fresh.isPending}
        others={owner ? nodes?.filter((n) => n.ID !== nodeId).map((n) => ({ label: n.Name, note: whyNot(n.Ways, "terminal") || undefined, disabled: !!whyNot(n.Ways, "terminal"), onSelect: () => open(n.ID) })) : undefined}
        lead={<BackTo node={nodeId} name={name || t`设备`} />}
        empty={<NoTerminal words={why || (name ? t`「${name}」上没有开着的终端` : "")} failed={fresh.error?.message} act={!why && nodes && <NewTerminal busy={fresh.isPending} onClick={() => open(nodeId)} />} />} />
    </Look>
  );
}
