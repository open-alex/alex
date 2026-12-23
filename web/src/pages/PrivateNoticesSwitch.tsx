import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/api/client";
import { Switch } from "@/components/affect/switch-clean";

// Only the long connection can write to the owner first, so other modes have nothing to switch.
export function PrivateNoticesSwitch() {
  const qc = useQueryClient();
  const cfg = useQuery({ queryKey: ["feishu", "config"], queryFn: api.feishuConfig }).data;
  const save = useMutation({
    scope: { id: "feishu-config" },
    // Saving replaces the whole record, so start from the latest copy.
    mutationFn: async (on: boolean) => api.updateFeishuConfig({ ...(await api.feishuConfig()), private_notices: on }),
    onSuccess: (saved) => {
      qc.setQueryData(["feishu", "config"], saved);
      void qc.invalidateQueries({ queryKey: ["progress"] });
    },
  });
  if (cfg?.mode !== "ws") return null;
  const on = save.isPending ? save.variables : (cfg.private_notices ?? true);
  return (
    <div className="border-t border-[var(--hairline)] pt-3">
      <Switch
        placement="end"
        label={t`需要我时发私聊`}
        description={
          on
            ? t`有操作等你批准，或者交代的事中途停下，45 秒没处理就在飞书私聊你一次。其他等你的事只在网页提醒。`
            : t`已关掉，不再发新的私聊。等你的事只在网页上看。`
        }
        checked={on}
        onChange={(e) => save.mutate(e.target.checked)}
      />
      {save.error && <p className="m-0 mt-1 text-[12px] text-[var(--danger-fg)]">{t`没保存成功：${save.error.message}`}</p>}
    </div>
  );
}
