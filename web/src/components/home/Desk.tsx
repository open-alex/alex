import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type FrontDesk } from "@/api/client";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Fold } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { useOwnerPage } from "@/api/webAccess";

/** 总台主会话开着没有，是哪条，收件箱里还剩什么。 */
export function useDesk() {
  const owner = useOwnerPage();
  return useQuery({ queryKey: ["desk"], queryFn: api.desk, enabled: owner }).data;
}

export function useDeskId() {
  const desk = useDesk();
  return desk?.on ? desk.thread_id : undefined;
}

/** 总台没处理、在等他、放着的几件，点开是清单。都了结了就什么都不显示。 */
export function DeskLine({ desk }: { desk?: FrontDesk }) {
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const away = useMutation({ mutationFn: api.dismissDesk, onSettled: () => qc.invalidateQueries({ queryKey: ["desk"] }) });
  if (!desk?.on || !desk.items.length) return null;
  const count = (state: string) => desk.items.filter((it) => it.state === state).length;
  const [lying, waits, later] = [count("unhandled"), count("waiting"), count("todo")];
  const words = [lying > 0 && t`没处理 ${lying} 件`, waits > 0 && t`等你 ${waits} 件`, later > 0 && t`放着 ${later} 件`].filter(Boolean).join(t`，`);
  const names = { unhandled: t`没处理`, waiting: t`等你`, todo: t`放着` };
  return (
    <div data-desk-line>
      <button type="button" className="hm-note inline-flex items-center gap-1" aria-expanded={open} onClick={() => setOpen(!open)}>{t`总台：${words}`}<Icon name="down" className="xs" /></button>
      <Fold open={open} part="list">
        <ul className="companion-panel-card m-0 flex max-h-[40vh] list-none flex-col gap-1 overflow-y-auto p-2">
          {desk.items.map((it) => (
            <li key={it.id} data-desk-item={it.state} className="flex min-w-0 items-start gap-2 text-[12.5px]">
              <span className="hm-sub shrink-0">{names[it.state]}</span>
              <div className="md min-w-0 flex-1"><MarkdownMessage content={it.note ? `${it.line}　${it.note}` : it.line} /></div>
              <button type="button" className="btn xs shrink-0" disabled={away.isPending} onClick={() => away.mutate(it.id)}>{t`不用办了`}</button>
            </li>
          ))}
        </ul>
        {away.isError && <p role="alert" className="hm-bad">{away.error.message}</p>}
      </Fold>
    </div>
  );
}
