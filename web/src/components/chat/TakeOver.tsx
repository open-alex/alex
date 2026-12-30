import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useLocation } from "wouter";
import { api } from "@/api/client";
import { AlertDialog } from "@/components/affect/dialog-clean";
import { Issue } from "@/components/MissionActions";
import { toast } from "@/components/shell/Toast";

/** 复制好了说一声。浏览器不让复制就照实说，命令就写在旁边，能自己选中。 */
export const copyCommand = (command: string) =>
  navigator.clipboard.writeText(command).then(() => toast(t`命令复制好了`), () => {
    throw new Error(t`浏览器不让复制，请选中命令自己复制`);
  });

/** 转到终端之前先问一声，选定之前什么都不停。命令自己会告诉 Hub 的，空闲时只给命令，跑了才算转过去。 */
export function TakeOver({ thread, open, onClose }: { thread: { id: string }; open: boolean; onClose: () => void }) {
  const qc = useQueryClient();
  const [pathname, navigate] = useLocation();
  const [error, setError] = useState<Error>();
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, enabled: open });
  const detail = useQuery({ queryKey: ["thread", thread.id, ""], queryFn: ({ signal }) => api.threadDetail(thread.id, "", signal), enabled: open, refetchInterval: open && 3000 });
  const sess = detail.data?.session, command = sess?.CLIResumeCmd ?? "";
  const node = nodes.data?.find((n) => n.ID === sess?.NodeID)?.Name ?? sess?.NodeID ?? "";
  const busy = detail.data?.handover?.state === "going" || ["starting", "queued", "running", "waiting_approval"].includes(detail.data?.thread.Status ?? "");
  const tells = command.includes(" node resume "), waiting = detail.data?.followups?.length ?? 0;
  const only = !busy && tells;
  const close = () => {
    setError(undefined);
    onClose();
  };
  const move = async () => {
    await api.detachThread(thread.id, "owner took over CLI from Web ADE");
    for (const key of ["threads", "thread", "status"]) void qc.invalidateQueries({ queryKey: [key] });
    if (pathname !== "/c/" + thread.id) navigate("/c/" + thread.id);
  };
  const problem = error ?? detail.error;
  return (
    <AlertDialog
      open={open}
      onOpenChange={(next) => !next && close()}
      size="md"
      title={busy ? t`停下这一轮，转到终端？` : only ? t`在终端里继续` : t`转到终端？`}
      description={!detail.data ? t`正在看这条对话现在怎么样。` : busy ? t`这一轮还在跑。转过去要先停下它，没做完的不会自动接着做。` : only ? t`在「${node}」的终端里运行这条命令，会回到原来的目录接上这段对话。运行之前，这里照常能用。` : t`转过去以后，Alex 不再往这条对话里写。`}
      confirmLabel={busy ? t`停下并转到终端` : only ? t`复制命令` : t`转到终端`}
      cancelLabel={t`取消`}
      onConfirm={() => {
        setError(undefined);
        const act = !detail.data ? Promise.reject(new Error(t`还没看到这条对话现在怎么样，稍等再试`)) : only ? copyCommand(command) : move();
        return act.catch((e: Error) => {
          setError(e);
          throw e;
        });
      }}
    >
      {only && <pre className="companion-failure-raw select-all">{command}</pre>}
      {detail.data && (
        <ul className="m-0 mt-3 flex list-disc flex-col gap-1.5 pl-5 text-[13px] leading-relaxed text-[var(--ink-2)]">
          {waiting > 0 && <li>{t`排着的 ${waiting} 句话先留着，交还给 Alex 后再发。`}</li>}
          <li>{only ? t`运行之后，Alex 不再往里写，直到你在这里点「交还给 Alex」。` : t`要回来说，点「交还给 Alex」。`}</li>
        </ul>
      )}
      {problem && <div className="mt-3"><Issue error={problem} /></div>}
    </AlertDialog>
  );
}
