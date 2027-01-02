import { t } from "@lingui/core/macro";
import { useQueryClient } from "@tanstack/react-query";
import { useCallback } from "react";
import { api } from "@/api/client";
import { contents, giveUp, noDevice, send, sentence } from "./composer";

/**
 * 断了的那件接着做：在它那条对话里说一声「继续」，或者说清哪里要改，人留在这一页。对话页的右栏和事项页都用它。
 * 总台上说的要当场排进那条线里，另走它自己的。没送到就抛出原因，写在按下的那一行上。
 */
export function useGoOn() {
  const qc = useQueryClient();
  return useCallback(async (thread_id: string, words = t`继续`, /** 引的是 Alex 记的那件事，不是他写的 */ note?: boolean) => {
    const it = { ...sentence(words), picked: {} };
    await send("home", it, {
      arrived: () => ["thread", "threads", "timeline", "progress", "status"].forEach((key) => void qc.invalidateQueries({ queryKey: [key] })),
      away: () => noDevice(qc),
      post: async (_, it) => (external_msg_id) => api.sendChat({ ...contents(it), thread_id, external_msg_id, goes_on: note }),
    });
    const why = giveUp(it.number);
    if (why) throw new Error(t`没送到：${why}`);
  }, [qc]);
}
