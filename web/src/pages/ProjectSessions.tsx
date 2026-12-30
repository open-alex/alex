import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Link } from "wouter";
import { api } from "@/api/client";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { Issue } from "@/components/MissionActions";
import { formatRelativeTime } from "@/components/models/modelUtils";
import { outsideAt } from "@/components/shell/useOutside";
import { named } from "@/components/nodes/DeviceSessions";

const first = 8;

/** 归进这个项目的、在别的编程工具里聊的会话。只有目录，点开是它自己的一页。 */
export function ProjectSessions({ project }: { project: string }) {
  const [all, setAll] = useState(false);
  const list = useQuery({ queryKey: ["projectSessions", project], queryFn: () => api.projectSessions(project) });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const sessions = list.data?.sessions ?? [];
  if (!sessions.length && !list.error) return null;
  return (
    <Card as="section" aria-label={t`其他工具里的会话`}>
      <CardHeader title={t`其他工具里的会话`} description={t`正文留在原设备，不能在这里接着聊。要改归类，点开来改。`} />
      <CardContent>
        <Issue error={list.error} />
        {sessions.slice(0, all ? undefined : first).map((s) => (
          <Link key={s.node_id + s.source + s.id} className="ws-row" href={outsideAt(s)} data-project-session={s.id}>
            <ExecutorLogo executor={s.source} size="xs" variant="glyph" />
            <div className="ws-row-main"><strong title={s.title}>{s.title || t`没有标题`}</strong></div>
            <div className="ws-row-meta">
              <span>{named(s.source)} · {nodes.data?.find((n) => n.ID === s.node_id)?.Name ?? s.node_id}</span>
              <time>{formatRelativeTime(s.updated)}</time>
            </div>
          </Link>
        ))}
        {!all && sessions.length > first && <button type="button" className="mt-2 text-[12px] text-[var(--working-fg)] hover:underline" onClick={() => setAll(true)}>{t`再看 ${sessions.length - first} 条`}</button>}
      </CardContent>
    </Card>
  );
}
