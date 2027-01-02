import { t } from "@lingui/core/macro";
import { Maximize2, Minimize2, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import type { Ways } from "@/api/client";
import { IconButton } from "@/components/kit/button";
import { Deck, NewTerminal, NoTerminal } from "./Deck";
import { useNewTerminal, useTerminals, whyNot, type At } from "./terminals";

/** 各条对话旁边上次看的是哪一个终端。 */
const looked = new Map<string, At>();

/** 对话旁边的终端，开在它干活的目录里。对话照常进行，谁也不等谁。 */
export function BesideTerminal({ thread, ways, fresh, full, onFull, onClose }: {
  thread: string;
  ways?: Ways;
  /** 他刚点的，一个都没有就新开。换回这条对话时不自己开。 */
  fresh: { current: boolean };
  full: boolean;
  onFull?: () => void;
  onClose: () => void;
}) {
  const of = useTerminals().data?.filter((it) => it.shell && it.thread === thread);
  const [at, setAt] = useState<At | undefined>(() => looked.get(thread)), why = ways ? whyNot(ways, "takeover") : "";
  const look = (to?: At) => {
    setAt(to);
    if (to) looked.set(thread, to);
    else looked.delete(thread);
  };
  const more = useNewTerminal(look, 0.5), open = () => more.mutate({ thread }), ready = !!of, asked = useRef(false);
  useEffect(() => {
    if (!of) return;
    // 上次看的那个不在了，就看最近开的；一个都没有，他又是刚点进来的，才新开。
    if (at && !of.some((it) => it.id === at.id)) look(of.at(-1));
    else if (!at && of.length) look(of.at(-1));
    else if (!of.length && fresh.current && !why && !asked.current) {
      asked.current = true;
      open();
    }
    fresh.current = false;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ready]);
  return (
    <Deck label={t`旁边的终端`} of={of} at={at} onNew={why ? undefined : open} busy={more.isPending}
      onAt={(to) => {
        look(to);
        if (!to) onClose();
      }}
      tools={<>
        {onFull && <IconButton label={full ? t`和对话并排` : t`占满`} icon={full ? <Minimize2 /> : <Maximize2 />} onClick={onFull} />}
        <IconButton label={t`收起终端`} icon={<X />} onClick={onClose} />
      </>}
      empty={<NoTerminal words={why || t`在这条对话干活的目录里开一个终端，对话照常进行`} failed={more.error?.message} act={!why && <NewTerminal busy={more.isPending} onClick={open} />} />} />
  );
}
