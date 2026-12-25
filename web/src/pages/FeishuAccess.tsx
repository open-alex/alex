import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle } from "lucide-react";
import { api, type FeishuConfig, type FeishuRuntimeStatus } from "@/api/client";
import { Button } from "@/components/affect/button-clean";

export function maskSecretId(id?: string): string {
  const s = (id ?? "").trim();
  if (!s) return t`未绑定`;
  if (s.length <= 12) return s;
  return `${s.slice(0, 8)}••••${s.slice(-4)}`;
}

// Saving replaces the whole record, and Feishu commands edit it too. Start from
// the latest copy, one change at a time.
function useFeishuChange(change: (cfg: FeishuConfig, open: boolean) => Partial<FeishuConfig>) {
  const qc = useQueryClient();
  return useMutation({
    scope: { id: "feishu-config" },
    mutationFn: async (open: boolean) => {
      const cfg = await api.feishuConfig();
      return api.updateFeishuConfig({ ...cfg, ...change(cfg, open) });
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ["feishu"] }),
  });
}

// Shown while no account is filled in, and when the one that is may be out of date.
export function OwnerMissing({ status, groupsOpen, onEdit }: { status: FeishuRuntimeStatus; groupsOpen: boolean; onEdit: () => void }) {
  const dm = status.refused_dm;
  const filled = !status.needs_owner;
  const claim = useFeishuChange(() => ({ owner_open_id: dm?.sender_id }));
  return (
    <div
      role="alert"
      className="flex items-start gap-3 rounded-xl border border-[var(--attention)]/40 bg-[var(--attention-soft)] px-4 py-3 text-[12.5px]"
    >
      <AlertTriangle className="mt-0.5 size-4 shrink-0 text-[var(--attention)]" strokeWidth={1.75} />
      <div className="flex min-w-0 flex-1 flex-col gap-1.5 text-[var(--ink-2)]">
        <div className="text-[13.5px] font-semibold text-[var(--attention-fg)]">
          {filled
            ? t`有人私聊机器人，它没有回答`
            : groupsOpen
              ? t`没填你的飞书账号，机器人现在不理任何私聊`
              : t`没填你的飞书账号，机器人现在谁都不理`}
        </div>
        <div>
          {filled ? (
            <><Trans>
              对方的账号和填着的 <span className="font-mono">{maskSecretId(status.owner_open_id)}</span> 对不上。换过机器人或接法以后，你的账号编号也会变。
            </Trans></>
          ) : (
            t`它认不出哪个是你，所以私聊、指令和卡片按钮都没有反应，你自己发的也一样。`
          )}
        </div>
        {dm ? (
          <div className="rounded-lg border border-[var(--border)] bg-[var(--card)] px-3 py-2">
            <div className="break-words text-[13px] text-[var(--ink)]">「{dm.text}」</div>
            <div className="mt-0.5 text-[11.5px] text-[var(--ink-3)]"><Trans>
              {new Date(dm.at).toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" })} 私聊机器人，账号{" "}
              <span className="font-mono">{maskSecretId(dm.sender_id)}</span>
            </Trans></div>
            <div className="mt-1.5">{t`这句是你说的就点「这是我」，以后只听这个账号的。不是你说的别点，自己再私聊一句，${filled ? t`它答了你，这条提示就会消失。` : t`这里会换成新的。`}`}
            </div>
          </div>
        ) : (
          <div>
            <strong>{t`怎么填：`}</strong>
            {!status.running && t`先点下面的「启动监听」。`}{t`在飞书里私聊机器人随便说一句，几秒后那句话会出现在这里，点「这是我」就填好了。`}</div>
        )}
        {claim.error && <div className="text-[var(--danger-fg)]">{t`没保存成功：${claim.error.message}`}</div>}
        <div className="mt-0.5 flex flex-wrap gap-2">
          {dm && (
            <Button size="sm" variant="primary" loading={claim.isPending} onClick={() => claim.mutate(true)}>{t`这是我`}</Button>
          )}
          <Button size="sm" variant="secondary" onClick={onEdit}>{t`手动填写`}</Button>
        </div>
      </div>
    </div>
  );
}
