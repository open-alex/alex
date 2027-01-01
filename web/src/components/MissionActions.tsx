import { t } from "@lingui/core/macro";
import { missionDisplay, useWorkStatus } from "@/lib/workStatus";
export { stateName } from "@/lib/workStatus";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useLocation } from "wouter";
import { Plus } from "lucide-react";
import { api, type ThreadInfo } from "@/api/client";
import type { Tone } from "@/components/kit/parts";
import { Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { AreaField, PickField, TextField } from "@/components/kit/form";
import { Grow, Text } from "@/components/kit/layout";

export const field =
  "block w-full min-w-0 max-w-full truncate rounded-lg border border-[var(--border-strong)] bg-[var(--surface)] px-2.5 py-2 text-[13px] text-[var(--ink)]";
export const small = "text-[12px] leading-relaxed text-[var(--ink-3)]";
export const stack = "flex min-w-0 flex-col gap-3";
export const lines = (s: string) =>
  s
    .split("\n")
    .map((t) => t.trim())
    .filter(Boolean);
export function useRefreshWork() {
  const qc = useQueryClient();
  return () =>
    Promise.all(
      ["mission", "missions", "projects", "threads", "thread", "progress"].map((key) =>
        qc.invalidateQueries({ queryKey: [key] }),
      ),
    );
}
export function Issue({ error }: { error: Error | null }) {
  return error ? (
    <div
      role="alert"
      className="break-words text-[13px] text-[var(--danger-fg)]"
    >
      {error.message}
    </div>
  ) : null;
}

export function NewMission({
  source,
  projectID = "",
  onClose,
}: {
  source?: ThreadInfo;
  projectID?: string;
  onClose: () => void;
}) {
  const [, navigate] = useLocation();
  const refresh = useRefreshWork();
  const [title, setTitle] = useState(source?.Title || "");
  const [goal, setGoal] = useState("");
  const [checks, setChecks] = useState("");
  const [project, setProject] = useState(projectID);
  const projects = useQuery({
    queryKey: ["projects"],
    queryFn: api.projects,
    retry: false,
  });
  const create = useMutation({
    mutationFn: () =>
      api.createMission(
        title.trim(),
        goal.trim(),
        lines(checks),
        project,
        source?.ID,
      ),
    onSuccess: async (r) => {
      await refresh();
      onClose();
      navigate("/missions/" + r.mission.ID);
    },
  });
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v && !create.isPending) onClose();
      }}
      title={source ? t`将对话转为事项` : t`新建事项`}
      note={source ? t`保留原对话。保存后可从事项继续执行，不会自动发送消息。` : t`适合需要多轮推进和验收的目标。保存不执行任务，修订历史将保留。`}
      foot={<>
        <Button size="md" disabled={create.isPending} onClick={onClose}>{t`取消`}</Button>
        <Button size="md" variant="primary" loading={create.isPending} disabled={!goal.trim()} onClick={() => create.mutate()}>{t`创建事项`}</Button>
      </>}
    >
      <AreaField name={t`目标`} aria-label={t`初始目标描述`} placeholder={t`希望完成什么？`} value={goal} onChange={setGoal} />
      <TextField name={t`事项标题`} placeholder={t`留空时取目标开头`} value={title} onChange={setTitle} />
      <AreaField name={t`验收条件（每行一条，可选）`} placeholder={t`例如，换设备后能接着上轮回答`} value={checks} onChange={setChecks} rows={2} />
      <PickField name={t`所属项目`} value={project} onChange={setProject} of={[{ value: "", label: t`独立事项` }, ...(projects.data ?? []).map((p) => ({ value: p.id, label: p.name }))]} />
      <Wrong error={create.error || projects.error} />
    </Dialog>
  );
}
const TONES: Record<string, Tone> = { owner: "warn", interrupted: "bad", failed: "bad", blocked: "bad", doing: "live", completed: "good", replied: "good" };
const Wrong = ({ error }: { error: Error | null }) => error && <Text size="xs" tone="bad" role="alert" block>{error.message}</Text>;
/** 一条对话归在哪件事里：归了就是去那件事的地址，没归就能打开挑一件的窗口。 */
export function useThreadMission(thread?: ThreadInfo) {
  const [mode, setMode] = useState<"link" | "new" | null>(null);
  const [id, setId] = useState("");
  const refresh = useRefreshWork();
  const [, navigate] = useLocation();
  const list = useQuery({
    queryKey: ["missions"],
    queryFn: api.missions,
    enabled: mode === "link" || !!thread?.MissionID,
  });
  const link = useMutation({
    mutationFn: () => api.linkMission(id, thread!.ID),
    onSuccess: async () => {
      await refresh();
      setMode(null);
      navigate("/missions/" + id);
    },
  });
  const current = list.data?.find((m) => m.ID === thread?.MissionID);
  const progress = useWorkStatus().data;
  const dialog = thread && !thread.MissionID && (
    <>
      {mode === "new" && (
        <NewMission source={thread} onClose={() => setMode(null)} />
      )}
      <Dialog
        open={mode === "link"}
        title={t`关联事项`}
        note={t`将这段对话归入一个已有事项，或转为新事项。关联不会启动执行。`}
        onOpenChange={(v) => {
          if (!v) setMode(null);
        }}
        foot={<><Button size="md" variant="ghost" icon={<Plus />} onClick={() => setMode("new")}>{t`转为新事项`}</Button><Grow /><Button size="md" variant="primary" disabled={!id} loading={link.isPending} onClick={() => link.mutate()}>{t`确认关联`}</Button></>}
      >
        <PickField name={t`选择已有事项`} value={id || undefined} onChange={setId} placeholder={t`选择已有事项`}
          of={(list.data ?? []).filter((m) => !["completed", "archived"].includes(m.Status)).map((m) => ({ value: m.ID, label: missionDisplay(m, progress).title }))} />
        <Wrong error={link.error || list.error} />
      </Dialog>
    </>
  );
  const shown = current && missionDisplay(current, progress);
  return {
    href: thread?.MissionID && "/missions/" + thread.MissionID,
    title: shown?.title ?? t`查看事项`,
    label: shown?.label,
    /** How it is drawn, see Mark in components/kit/parts. */
    tone: TONES[shown?.state ?? ""] ?? "calm",
    open: () => {
      link.reset();
      setMode("link");
    },
    dialog,
  };
}
