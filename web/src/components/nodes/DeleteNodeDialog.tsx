import { useMutation, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle } from "lucide-react";
import { useState } from "react";
import { api, type NodeInfo } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { CodeBlock } from "@/components/affect/code-block-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { cleanupNodeCommand } from "./pairing";

interface Props {
  node: NodeInfo | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDeleted?: (nodeId: string) => void;
}

export function DeleteNodeDialog({ node, open, onOpenChange, onDeleted }: Props) {
  const qc = useQueryClient();
  const [errMsg, setErrMsg] = useState<string | null>(null);
  const online = node?.Status === "online";

  const deleteMut = useMutation({
    mutationFn: () => api.deleteNode(node!.ID, online),
    onSuccess: () => {
      const deletedId = node!.ID;
      setErrMsg(null);
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["status"] });
      void qc.invalidateQueries({ queryKey: ["tiers"] });
      onOpenChange(false);
      onDeleted?.(deletedId);
    },
    onError: (e: Error) => setErrMsg(e.message),
  });

  const handleOpenChange = (next: boolean) => {
    if (!next) setErrMsg(null);
    onOpenChange(next);
  };

  if (!node) return null;

  return (
    <Dialog
      open={open}
      onOpenChange={handleOpenChange}
      width={460}
      closeOnBackdrop={false}
      title={online ? `确认断开并删除在线设备「${node.Name}」？` : `确认删除设备「${node.Name}」？`}
      description={
        online
          ? "将立即断开该设备的 WSS 连接、吊销凭证并从 Hub 移除记录；如需重新接入请重新配对。"
          : "将从 Hub 移除该设备记录与熔断状态；若需重新接入需重新生成配对命令。"
      }
      footer={
        <div className="flex items-center gap-2">
          <Button variant="secondary" size="sm" onClick={() => handleOpenChange(false)}>
            取消
          </Button>
          <Button
            variant="destructive"
            size="sm"
            loading={deleteMut.isPending}
            disabled={deleteMut.isPending}
            onClick={() => deleteMut.mutate()}
          >
            {online ? "断开并删除" : "确认删除"}
          </Button>
        </div>
      }
    >
      <div className="flex flex-col gap-3 pt-1">
        {online && (
          <div className="flex items-start gap-2 rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger-fg)]">
            <AlertTriangle className="mt-0.5 size-3.5 shrink-0" strokeWidth={1.75} />
            <span>该设备当前处于在线状态，强制删除会立即切断连接并中断其上运行中的会话。</span>
          </div>
        )}

        <details className="rounded-lg border border-[var(--hairline)] bg-[var(--surface)] px-3 py-2 text-[12px]">
          <summary className="cursor-pointer font-medium text-[var(--ink-2)] select-none">
            清理该设备上的 Alex 数据（可选）
          </summary>
          <div className="mt-2 flex flex-col gap-1.5">
            <div className="text-[11.5px] text-[var(--ink-3)]">
              先在目标机器停止 Alex Node 进程，再执行以下命令清理本地目录：
            </div>
            <CodeBlock
              code={cleanupNodeCommand(node.ID)}
              language="bash"
              wrap
              labels={{ copy: "复制", copied: "已复制" }}
            />
          </div>
        </details>

        {errMsg && (
          <div className="rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger-fg)]">
            删除失败：{errMsg}
          </div>
        )}
      </div>
    </Dialog>
  );
}
