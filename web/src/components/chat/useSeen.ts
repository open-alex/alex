import { useEffect } from "react";
import { api } from "@/api/client";

/** 本人看着这条对话，就不再算未读。at 是读到它的时刻，看着的时候又来一条也要再说一次。 */
export function useSeen(id: string | undefined, unread: boolean, at: number) {
  useEffect(() => {
    if (!id || !unread) return;
    const tell = () => {
      if (document.visibilityState === "visible") void api.seenThread(id).catch(() => {});
    };
    tell();
    document.addEventListener("visibilitychange", tell);
    return () => document.removeEventListener("visibilitychange", tell);
  }, [id, unread, at]);
}
