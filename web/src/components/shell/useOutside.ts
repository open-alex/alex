import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { api, type RegisteredSession } from "@/api/client";
import { STATES, type Talk } from "./twigs";
import type { Narrow } from "./useTalks";

/** 登记的一条会话自己那一页。 */
export const outsideAt = ({ node_id, source, id }: Pick<RegisteredSession, "node_id" | "source" | "id">) => `/nodes/${[node_id, "sessions", source, id].map(encodeURIComponent).join("/")}`;

export const useOutsideSessions = () => useQuery({ queryKey: ["outside"], queryFn: api.outsideSessions, staleTime: 60_000 });

/** 本人在别的编程工具里聊的那些，和 Alex 的对话排在一起。都是聊过的，算已完成；只建议了、还没确认的项目不算归了。 */
export function useOutside({ words, node, place }: Narrow): Talk[] {
  const sessions = useOutsideSessions().data?.sessions;
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data;
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects }).data;
  const find = words.trim().toLowerCase();
  return useMemo(() => (place ? [] : sessions ?? []).filter((s) => (!node || s.node_id === node) && (!find || s.title.toLowerCase().includes(find) || s.id.toLowerCase() === find)).map((s) => {
    const project = s.project_by === "suggested" ? undefined : projects?.find((p) => p.id === s.project_id);
    return {
      id: outsideAt(s), outside: outsideAt(s), title: s.title || t`没有标题`, mark: "", note: t`在别的工具里聊的，正文留在原设备`, waits: 0, status: STATES.done, unread: false, failed: false,
      at: Date.parse(s.updated ?? s.started ?? "") || 0, harness: s.source, project: project && { id: project.id, name: project.name }, mission: "",
      device: nodes?.find((n) => n.ID === s.node_id)?.Name || s.node_id, folder: "", handover: false, pinned: 0, filed: project && (Date.parse(s.filed_at ?? "") || undefined),
    };
  }), [sessions, nodes, projects, find, node, place]);
}
