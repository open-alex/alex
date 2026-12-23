import { useState } from "react";
import { useQueryClient, useMutation } from "@tanstack/react-query";
import { api, type NodeInfo, type RepositoryMapData } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { Switch } from "@/components/affect/switch-clean";
import { Issue, small, useRefreshWork } from "@/components/MissionActions";

export function RepositoryScanDialog({
  nodes,
  state,
  close,
}: {
  nodes: NodeInfo[];
  state: RepositoryMapData["State"];
  close: (notice?: string) => void;
}) {
  const qc = useQueryClient();
  const refresh = useRefreshWork();
  const [chosen, select] = useState(() =>
    state.Nodes?.length
      ? state.Nodes.map((n) => n.Node).filter((id) =>
          nodes.some((n) => n.ID === id),
        )
      : nodes.filter((n) => n.Status === "online").map((n) => n.ID),
  );
  const [automatic, setAuto] = useState(state.Automatic);
  const [sessions, setSessions] = useState(state.UseSessions);
  const [once, setOnce] = useState(false);
  const change = useMutation({
    mutationFn: (action: "scan" | "clear") =>
      api.changeRepositoryMap({
        Action: action,
        Revision: state.Revision,
        Nodes: chosen,
        UseSessions: sessions,
        DiscoveryOnce: action === "scan" && sessions && once && !automatic,
        Automatic: automatic,
      }),
    onSuccess: async (result, action) => {
      qc.setQueryData(["repositoryMap"], result);
      await refresh();
      close(
        action === "clear"
          ? "已清除清单，现有项目保持不变。"
          : "清单已更新，项目关联保持不变。",
      );
    },
  });
  const busy = change.isPending;
  return (
    <Dialog
      open
      title="扫描设备"
      description="更新所选设备的仓库清单，不会创建项目或修改权限。"
      onOpenChange={(v) => {
        if (!v && !busy) close();
      }}
      footer={
        <div className="flex flex-wrap gap-2 items-center">
          {!!state.Nodes?.length && (
            <Button
              size="sm"
              variant="ghost"
              disabled={busy}
              onClick={() => {
                if (
                  window.confirm(
                    "清除仓库清单并停止定时更新？现有项目和本地仓库不受影响。",
                  )
                )
                  change.mutate("clear");
              }}
            >
              清除清单
            </Button>
          )}
          <div className="flex-1" />
          <Button disabled={busy} variant="secondary" onClick={() => close()}>
            取消
          </Button>
          <Button
            disabled={!chosen.length || busy}
            onClick={() => change.mutate("scan")}
          >
            {busy ? "正在核对…" : "扫描并更新清单"}
          </Button>
        </div>
      }
    >
      <fieldset disabled={busy} className="space-y-4 text-[13px]">
        <div className="divide-y divide-[var(--hairline)]">
          {nodes.map((n) => {
            const info = state.Nodes?.find((x) => x.Node === n.ID)?.Data;
            return (
              <label
                key={n.ID}
                className="flex cursor-pointer items-center gap-3 py-3"
              >
                <input
                  type="checkbox"
                  checked={chosen.includes(n.ID)}
                  onChange={(e) =>
                    select(
                      e.target.checked
                        ? [...chosen, n.ID]
                        : chosen.filter((x) => x !== n.ID),
                    )
                  }
                />
                <span className="flex-1 min-w-0 break-all">
                  {n.Name}
                  {info && (
                    <span className={small + " block"}>
                      {info.Problem ||
                        info.Roots +
                          " 个授权根目录 · 跳过 " +
                          info.Skipped +
                          " 项 · 范围外会话 " +
                          info.Outside +
                          (info.Limited ? " · 扫描未覆盖全部目录" : "")}
                    </span>
                  )}
                </span>
                <span className={small}>
                  {n.Status === "online" ? "在线" : "离线"}
                </span>
              </label>
            );
          })}
          {!nodes.length && <p>没有可扫描的设备，请先连接设备。</p>}
        </div>
        <Switch
          label="参考原生会话工作目录"
          checked={sessions}
          onChange={(e) => {
            setSessions(e.target.checked);
            setOnce(false);
          }}
          description="统计已选会话使用的目录，默认仅检查已授权范围。"
        />
        {sessions && (
          <Switch
            label="本次只读识别其他会话仓库"
            checked={once}
            disabled={automatic || busy}
            onChange={(e) => setOnce(e.target.checked)}
            description="仅查看本人主目录内会话仓库的元数据，不读取正文或授权执行。定时更新时不可用。"
          />
        )}
        <Switch
          label="每小时更新清单"
          checked={automatic}
          onChange={(e) => {
            setAuto(e.target.checked);
            setOnce(false);
          }}
          description="扫描成功后生效，仅更新仓库信息。"
        />
        <Issue error={change.error} />
      </fieldset>
    </Dialog>
  );
}
