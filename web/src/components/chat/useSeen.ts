import { useEffect } from "react";
import { api } from "@/api/client";

/** 本人看着这条对话，就不再算未读。at 是读到它的时刻，看着的时候又来一条也要再说一次。 */
export function useSeen(id: string | undefined, unread: boolean, at: number, reply?: string) {
  useEffect(() => {
    if (!id || !unread) return;
    const tell = () => {
      if (document.visibilityState === "visible") void api.seenThread(id).catch(() => {});
    };
    tell();
    document.addEventListener("visibilitychange", tell);
    return () => document.removeEventListener("visibilitychange", tell);
  }, [id, unread, at]);

  // 普通回复只有实际出现在前台窗口才算看过。翻着旧消息、查看差异或别的话题时不清除。
  useEffect(() => {
    if (!id || !reply) return;
    const element = document.querySelector<HTMLElement>(`[data-line="${CSS.escape(reply)}"]`);
    if (!element) return;
    let visible = false, pending = false;
    const tell = () => {
      if (!visible || pending || !element.isConnected || document.visibilityState !== "visible") return;
      pending = true;
      void api.seenThread(id, reply).catch(() => { pending = false; });
    };
    const observer = new IntersectionObserver(([item]) => {
      visible = !!item?.isIntersecting;
      tell();
    });
    observer.observe(element);
    document.addEventListener("visibilitychange", tell);
    return () => {
      observer.disconnect();
      document.removeEventListener("visibilitychange", tell);
    };
  }, [id, reply]);
}
