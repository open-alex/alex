import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type FrontDesk } from "@/api/client";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Button } from "@/components/affect/button-clean";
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

/** 说明是模型记的，里面常带着对话编号；换成能点的链接。 */
const linked = (text: string) => text.replace(/(?<![\w/`[])thr_[0-9A-Z]{26}/g, (id) => `[${t`那条对话`}](/c/${id})`);

/** 设置里保留收件箱的清理入口。设置页在 `.look` 外面，这里只能用设置页自己的样式。 */
export function DeskInbox({ desk }: { desk?: FrontDesk }) {
  const qc = useQueryClient();
  const away = useMutation({ mutationFn: api.dismissDesk, onSettled: () => qc.invalidateQueries({ queryKey: ["desk"] }) });
  if (!desk?.on || !desk.items.length) return null;
  const count = (state: string) => desk.items.filter((it) => it.state === state).length;
  const [lying, waits, later] = [count("unhandled"), count("waiting"), count("todo")];
  const words = [lying > 0 && t`没处理 ${lying} 件`, waits > 0 && t`等你 ${waits} 件`, later > 0 && t`放着 ${later} 件`].filter(Boolean).join(t`，`);
  const names = { unhandled: t`没处理`, waiting: t`等你`, todo: t`放着` };
  return (
    <section data-desk-inbox className="flex flex-col gap-1.5">
      <h3 className="m-0 text-[13px] font-semibold">{t`总台：${words}`}</h3>
      <p className="m-0 text-[12px] text-[var(--ink-2)]">{t`「不用办了」只是把这一条从这里划掉，不会停任何任务。`}</p>
      <ul className="m-0 flex max-h-[40vh] list-none flex-col overflow-y-auto p-0">
        {desk.items.map((it) => (
          <li key={it.id} data-desk-item={it.state} className="flex min-w-0 items-start gap-3 border-0 border-t border-solid border-[var(--border)] py-2 text-[12.5px]">
            <span className="w-12 shrink-0 text-[var(--ink-2)]">{names[it.state]}</span>
            <div className="min-w-0 flex-1 [overflow-wrap:anywhere] [&_a]:underline"><MarkdownMessage content={linked(it.note ? `${it.line}　${it.note}` : it.line)} /></div>
            <Button type="button" variant="secondary" size="sm" className="shrink-0" disabled={away.isPending} onClick={() => away.mutate(it.id)}>{t`不用办了`}</Button>
          </li>
        ))}
      </ul>
      {away.isError && <p role="alert" className="m-0 text-[12px] text-[var(--danger-fg)]">{away.error.message}</p>}
    </section>
  );
}
