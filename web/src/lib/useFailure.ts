import { useQuery } from "@tanstack/react-query";
import { useCallback, useState } from "react";
import { api } from "@/api/client";
import { unreached } from "@/api/webAccess";

/** 一件事没办成时写的那句话。断开的时候没办成的，重新连上就收起，不让人以为现在还不行。 */
export function useFailure() {
  const { dataUpdatedAt: readAt, errorUpdatedAt: lostAt } = useQuery({ queryKey: ["status"], queryFn: api.status });
  const [failure, setFailure] = useState<{ text: string; cutAt: number } | null>(null);
  const fail = useCallback(
    (e: Error | null) => setFailure(e && { text: e.message, cutAt: unreached(e) ? Date.now() : Infinity }),
    [],
  );
  // 断开要过几秒才看得出来，所以前后差几秒的都算。只有这一次没送到，没有断开过，就一直写着。
  const over = !!failure && readAt > lostAt && lostAt > failure.cutAt - 5000;
  return [failure && !over ? failure.text : null, fail] as const;
}
