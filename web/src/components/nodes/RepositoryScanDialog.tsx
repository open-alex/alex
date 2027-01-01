import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type NodeInfo, type RepositoryMapData } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { CheckField, SwitchField } from "@/components/kit/form";
import { Stack, Text } from "@/components/kit/layout";
import { useRefreshWork } from "@/components/MissionActions";
import { toast } from "@/components/shell/Toast";

export function RepositoryScanDialog({ nodes, state, close }: { nodes: NodeInfo[]; state: RepositoryMapData["State"]; close: (done?: boolean) => void }) {
  const qc = useQueryClient(), refresh = useRefreshWork();
  const [chosen, select] = useState(() => nodes.filter((n) => n.Status === "online").map((n) => n.ID));
  const [automatic, setAuto] = useState(state.Automatic), [sessions, setSessions] = useState(state.UseSessions), [once, setOnce] = useState(false);
  const scan = useMutation({
    mutationFn: () => api.changeRepositoryMap({ Action: "scan", Revision: state.Revision, Nodes: chosen, UseSessions: sessions, DiscoveryOnce: sessions && once && !automatic, Automatic: automatic }),
    onSuccess: async (result) => {
      qc.setQueryData(["repositoryMap"], result);
      await refresh();
      close(true);
    },
    // 回音断了，扫描不一定停：还在进行就不用他再点一次。
    onError: async () => {
      const now = await api.repositoryMap().catch(() => undefined);
      if (now) qc.setQueryData(["repositoryMap"], now);
      if (!now?.Scanning) return;
      toast(t`扫描还在进行，完成后清单自动更新。`);
      close();
    },
  });
  const busy = scan.isPending;
  return (
    <Dialog open hold onOpenChange={(to) => { if (!to && !busy) close(); }} title={t`扫描仓库`} note={t`找出授权目录里的所有仓库；放开了全部目录的设备，找整个主目录。隐藏目录、依赖和构建产物不看。`}
      foot={<><Button variant="ghost" disabled={busy} onClick={() => close()}>{t`取消`}</Button><Button variant="primary" loading={busy} disabled={!chosen.length} onClick={() => scan.mutate()}>{t`扫描并更新清单`}</Button></>}>
      <Stack className="gap-4">
        <Stack className="gap-3" role="group" aria-label={t`扫描哪些设备`}>
          {nodes.map((n) => {
            const info = state.Nodes?.find((x) => x.Node === n.ID)?.Data, away = n.Status !== "online";
            return <CheckField key={n.ID} name={<>{n.Name}{away && <Text size="xs" tone="soft">{" "}{t`离线`}</Text>}</>} disabled={busy} checked={chosen.includes(n.ID)} onChange={(on) => select(on ? [...chosen, n.ID] : chosen.filter((id) => id !== n.ID))}
              note={info && (info.Problem ? <Text size="xs" tone="warn">{info.Problem}</Text> : <>
                {[t`看 ${info.Roots} 个授权目录`, info.Unread?.length ? t`没能打开 ${info.Unread.join(t`、`)}` : info.Skipped > 0 && t`跳过 ${info.Skipped} 项`, info.Outside > 0 && t`目录外还有 ${info.Outside} 个会话`].filter(Boolean).join(" · ")}{info.Limited && <Text size="xs" tone="warn"> · {t`扫描未覆盖全部目录`}</Text>}
              </>)} />;
          })}
          {!nodes.length && <Text tone="soft">{t`没有可扫描的设备，请先连接设备。`}</Text>}
        </Stack>
        <SwitchField name={t`参考各工具会话的工作目录`} note={t`只看在哪些目录里进行，不读内容`} checked={sessions} disabled={busy} onChange={(on) => { setSessions(on); setOnce(false); }} />
        {sessions && <SwitchField name={t`这次也找授权目录外的会话仓库`} note={t`只读一次仓库信息，不因此获得执行权限；定时更新时不可用`} checked={once} disabled={automatic || busy} onChange={setOnce} />}
        <SwitchField name={t`每小时更新清单`} note={t`这次扫描成功后开始`} checked={automatic} disabled={busy} onChange={(on) => { setAuto(on); setOnce(false); }} />
        {scan.error && <Text block role="alert" tone="bad">{scan.error.message}</Text>}
      </Stack>
    </Dialog>
  );
}
