import { t } from "@lingui/core/macro";
import { useQueryClient } from "@tanstack/react-query";
import { api, type NodeInfo } from "@/api/client";
import { Confirm } from "@/components/kit/dialog";
import { Stack, Text } from "@/components/kit/layout";
import { Code, Fold } from "@/components/kit/parts";
import { cleanupNodeCommand } from "./pairing";

export function DeleteNodeDialog({ node, open, onOpenChange, onDeleted }: { node: NodeInfo; open: boolean; onOpenChange: (open: boolean) => void; onDeleted: (id: string) => void }) {
  const qc = useQueryClient(), online = node.Status === "online";
  return (
    <Confirm open={open} onOpenChange={onOpenChange} danger title={t`移除「${node.Name}」？`} yes={online ? t`断开并移除` : t`移除`}
      note={online ? t`它正在线。会立刻断开、打断它手上的对话，并作废它的凭据。要再接入就重新配对。` : t`删掉它的记录并作废它的凭据。要再接入就重新配对。`}
      onYes={async () => {
        try { await api.deleteNode(node.ID, online); } catch (e) { throw new Error(t`没移除：${(e as Error).message}`); }
        for (const key of ["nodes", "status", "tiers"]) void qc.invalidateQueries({ queryKey: [key] });
        onDeleted(node.ID);
      }}>
      <Fold name={t`把它上面的 Alex 也清干净`}>
        <Stack className="gap-2 pt-1">
          <Text size="xs" tone="soft">{t`先在那台设备上停掉 Alex，再运行：`}</Text>
          <Code label={t`清理命令`}>{cleanupNodeCommand(node.ID)}</Code>
        </Stack>
      </Fold>
    </Confirm>
  );
}
