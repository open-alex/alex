import { t } from "@lingui/core/macro";
import { useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { Button } from "@/components/affect/button-clean";
import { Spinner } from "@/components/affect/spinner-clean";

type Read = Pick<UseQueryResult, "data" | "isLoading" | "isFetching">;

/** 没读到，和“没有”是两回事。读到过一次就算读到，之后断开也照旧显示旧的。 */
export const isUnread = (q: Pick<Read, "data" | "isLoading">) => q.data === undefined && !q.isLoading;

/** 放在每个空状态之前，读不到时别说成没有。一按就把这一页没读到的都再读一遍。 */
export function Unread({ of, className = "" }: { of: Read | Read[]; className?: string }) {
  const qc = useQueryClient();
  const again = () => qc.invalidateQueries({ predicate: (q) => q.state.data === undefined });
  return (
    <div role="alert" data-unread className={"flex items-center gap-2 py-1 text-[13px] text-[var(--ink-2)] " + className}>
      {t`没读到`}
      <Button variant="secondary" size="sm" loading={[of].flat().some((q) => isUnread(q) && q.isFetching)} onClick={() => void again()}>{t`重试`}</Button>
    </div>
  );
}

/** 还没有内容时占着那块地方：正在读，或者没读到。 */
export function Reading({ of }: { of: Read }) {
  if (isUnread(of)) return <Unread of={of} />;
  return (
    <div className="flex items-center gap-2 py-1 text-[13px] text-[var(--ink-3)]">
      <Spinner size={14} /> {t`加载中…`}
    </div>
  );
}
