import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type RouteRecord } from "@/api/client";
import { useThreadList } from "./useThreadPages";

/** 一句话放错了地方：能挪去哪几条，后面说的哪几句一起走。 */
export function useMove(route: RouteRecord, threadId: string, onMoved: (to: string) => void) {
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const after = useQuery({ queryKey: ["saidAfter", route.id], queryFn: () => api.saidAfter(route.id), enabled: open, staleTime: 0 }).data ?? [];
  const [along, setAlong] = useState<string[]>([]);
  const list = useThreadList(open ? query : "", {}, open);
  const move = useMutation({
    mutationFn: (to: string) => api.moveRoute(route.id, to, along),
    onSuccess: (res) => {
      setOpen(false);
      for (const key of ["timeline", "threads", "thread"]) void qc.invalidateQueries({ queryKey: [key] });
      onMoved(res.thread_id);
    },
  });
  return {
    open, after, along, list, move, query, setQuery,
    others: list.rows.filter((th) => th.ID !== threadId).slice(0, list.words ? undefined : 8),
    take: (id: string) => setAlong((was) => (was.includes(id) ? was.filter((one) => one !== id) : [...was, id])),
    start: () => (setQuery(""), setOpen(true)),
    close: () => setOpen(false),
  };
}
