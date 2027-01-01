import { useQuery } from "@tanstack/react-query";
import { api } from "@/api/client";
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
