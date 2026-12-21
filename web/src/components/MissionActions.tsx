import { missionDisplay, useWorkStatus } from "@/lib/workStatus";
export { stateName } from "@/lib/workStatus";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Link, useLocation } from "wouter";
import { Target, Plus } from "lucide-react";
import { api, type ThreadInfo } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";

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
      title={source ? "将对话转为事项" : "新建事项"}
      description={
        source
          ? "保留原对话。保存后可从事项继续执行，不会自动发送消息。"
          : "适合需要多轮推进和验收的目标。保存不执行任务，修订历史将保留。"
      }
      footer={
        <div className="flex justify-end gap-2">
          <Button
            variant="secondary"
            disabled={create.isPending}
            onClick={onClose}
          >
            取消
          </Button>
          <Button
            loading={create.isPending}
            disabled={!title.trim() || !goal.trim()}
            onClick={() => create.mutate()}
          >
            创建事项
          </Button>
        </div>
      }
    >
      <div className={stack}>
        <TextField
          label="事项标题"
          placeholder="例如，修复跨设备续聊"
          value={title}
          onChange={(e) => setTitle(e.target.value)}
        />
        <TextArea
          label="目标"
          aria-label="初始目标描述"
          placeholder="希望完成什么？"
          value={goal}
          onChange={(e) => setGoal(e.target.value)}
          minRows={2}
        />
        <TextArea
          label="验收条件（每行一条，可选）"
          placeholder={
            project
              ? "若项目已托管，留空将采用项目的验收条件"
              : "例如，换设备后能接着上轮回答"
          }
          value={checks}
          onChange={(e) => setChecks(e.target.value)}
          minRows={2}
        />
        <label>
          所属项目
          <select
            aria-label="所属项目"
            className={field + " mt-1"}
            value={project}
            onChange={(e) => setProject(e.target.value)}
          >
            <option value="">独立事项</option>
            {projects.data?.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </select>
        </label>
        <Issue error={create.error || projects.error} />
      </div>
    </Dialog>
  );
}
export function ThreadMission({ thread }: { thread: ThreadInfo }) {
  const [mode, setMode] = useState<"link" | "new" | null>(null);
  const [id, setId] = useState("");
  const refresh = useRefreshWork();
  const [, navigate] = useLocation();
  const list = useQuery({
    queryKey: ["missions"],
    queryFn: api.missions,
    enabled: mode === "link" || !!thread.MissionID,
  });
  const link = useMutation({
    mutationFn: () => api.linkMission(id, thread.ID),
    onSuccess: async () => {
      await refresh();
      setMode(null);
      navigate("/missions/" + id);
    },
  });
  const current = list.data?.find((m) => m.ID === thread.MissionID);
  const progress = useWorkStatus().data;
  const title = current ? missionDisplay(current, progress).title : "查看事项";
  if (thread.MissionID)
    return (
      <Link
        className="flex max-w-[170px] items-center gap-1 rounded-lg bg-[var(--working-soft)] px-2 py-1 text-[12px] text-[var(--working-fg)] no-underline max-md:max-w-[85px]"
        href={"/missions/" + thread.MissionID}
        aria-label="查看关联事项"
        title={title}
      >
        <Target size={14} className="shrink-0" />
        <span className="truncate">{title}</span>
      </Link>
    );
  return (
    <>
      <Button
        variant="ghost"
        size="sm"
        icon={<Target size={14} />}
        onClick={() => {
          link.reset();
          setMode("link");
        }}
      >
        关联事项
      </Button>
      {mode === "new" && (
        <NewMission source={thread} onClose={() => setMode(null)} />
      )}
      <Dialog
        open={mode === "link"}
        title="关联事项"
        description="将这段对话归入一个已有事项，或转为新事项。关联不会启动执行。"
        onOpenChange={(v) => {
          if (!v) setMode(null);
        }}
      >
        <div className={stack}>
          <select
            aria-label="选择已有事项"
            className={field}
            value={id}
            onChange={(e) => setId(e.target.value)}
          >
            <option value="">选择已有事项</option>
            {list.data
              ?.filter((m) => !["completed", "archived"].includes(m.Status))
              .map((m) => (
                <option key={m.ID} value={m.ID}>
                  {missionDisplay(m,progress).title}
                </option>
              ))}
          </select>
          <Issue error={link.error || list.error} />
          <div className="flex flex-wrap justify-between gap-2">
            <Button
              variant="secondary"
              icon={<Plus size={14} />}
              onClick={() => setMode("new")}
            >
              转为新事项
            </Button>
            <Button
              disabled={!id}
              loading={link.isPending}
              onClick={() => link.mutate()}
            >
              确认关联
            </Button>
          </div>
        </div>
      </Dialog>
    </>
  );
}
