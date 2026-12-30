import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { useLocation, useParams } from "wouter";
import { api } from "@/api/client";
import { Breadcrumb } from "@/components/affect/breadcrumb-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Select } from "@/components/affect/select-clean";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { Issue } from "@/components/MissionActions";
import { named } from "@/components/nodes/DeviceSessions";
import { useOutsideSessions } from "@/components/shell/useOutside";
import { Unread } from "@/components/Unread";
import { locale } from "@/i18n";

const clock = (at?: string) => (at ? new Date(at).toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" }) : t`没有记录`);

/** 本人在别的编程工具里聊的一条会话。这里只有登记的那几样，正文在原设备上。 */
export function OutsidePage() {
  const { nodeId, source, sessionId } = useParams<{ nodeId: string; source: string; sessionId: string }>();
  const [, navigate] = useLocation();
  const qc = useQueryClient();
  const list = useOutsideSessions();
  const node = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data?.find((n) => n.ID === nodeId);
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects });
  const file = useMutation({
    mutationFn: (project_id: string) => api.fileDeviceSessions(nodeId, [{ source, id: sessionId, project_id }]),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["projectSessions"] });
      void qc.invalidateQueries({ queryKey: ["deviceSessions", nodeId] });
      return qc.invalidateQueries({ queryKey: ["outside"] });
    },
  });
  const s = list.data?.sessions.find((one) => one.node_id === nodeId && one.source === source && one.id === sessionId);
  const device = node?.Name || nodeId, known = projects.data ?? [];
  const suggested = s?.project_by === "suggested" && known.find((p) => p.id === s.project_id);
  const title = s?.title || t`没有标题`;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="page-head">
        <Breadcrumb separator="chevron" items={[
          { label: t({ message: "设备", context: "导航" }), onClick: () => navigate("/nodes") },
          { label: device, onClick: () => navigate("/nodes/" + encodeURIComponent(nodeId)) },
          { label: named(source) },
        ]} />
      </header>
      <div className="page-body">
        <div className="mx-auto max-w-[720px]">
          {!s ? (list.isLoading ? <p>{t`加载中…`}</p> : list.error ? <Unread of={list} /> : <p>{t`没有登记这条会话，可能已经在原设备上删掉了。`}</p>) : (
            <Card as="section" aria-label={title}>
              <CardHeader titleAs="h2" icon={<ExecutorLogo executor={source} size="md" variant="glyph" />} title={title} description={t`这条是在 ${device} 上的 ${named(source)} 里聊的。正文留在那台设备上，不能在这里看，也不能接着聊。`} />
              <CardContent>
                <dl className="grid grid-cols-[72px_minmax(0,1fr)] items-center gap-x-4 gap-y-3 text-[13px]">
                  <Row name={t({ message: "项目", context: "会话归在哪里" })}>
                    <Select size="sm" className="max-w-[260px]" aria-label={t`归到哪个项目`} disabled={!projects.data || file.isPending}
                      options={[{ value: "", label: t`没归项目` }, ...known.map((p) => ({ value: p.id, label: p.name }))]}
                      value={!suggested && known.some((p) => p.id === s.project_id) ? s.project_id! : ""} onChange={(id) => file.mutate(id)} />
                    {suggested && <button type="button" className="mt-1 text-[12px] text-[var(--working-fg)] hover:underline" disabled={file.isPending} onClick={() => file.mutate(suggested.id)}>{t`建议归到「${suggested.name}」，点这里确认`}</button>}
                    <Issue error={file.error || projects.error} />
                  </Row>
                  <Row name={t`开始`}>{clock(s.started)}</Row>
                  <Row name={t`最近`}>{clock(s.updated)}</Row>
                  {s.repo && <Row name={t`仓库`}><span className="break-all">{s.repo}</span></Row>}
                  <Row name={t`会话 ID`}><span className="select-all break-all font-mono text-[12px]">{s.id}</span></Row>
                </dl>
              </CardContent>
            </Card>
          )}
        </div>
      </div>
    </div>
  );
}

const Row = ({ name, children }: { name: string; children: ReactNode }) => <><dt className="self-start pt-1 text-[var(--ink-3)]">{name}</dt><dd className="min-w-0">{children}</dd></>;
