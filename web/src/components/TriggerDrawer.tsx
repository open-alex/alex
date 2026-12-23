import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { X } from "lucide-react";
import { useEffect, useState } from "react";
import { api, type TriggerInfo } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { Select } from "@/components/affect/select-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";

/** 每种类型打开时先填好一个能用的时间。 */
const EXAMPLE: Record<string, string> = { cron: "0 9 * * *", once: "+10m", interval: "15m" };

const LABEL = "text-[12px] font-medium text-[var(--ink-2)]";

export interface TriggerEdit {
  /** 不给就是新建。 */
  trigger?: TriggerInfo;
  /** 时间不能用，没启用成或没恢复成。改好时间后接着做完。 */
  then?: "enable" | "resume";
  problem?: string;
}

export function TriggerDrawer({ trigger, then, problem, tiers, onClose, onSaved }: TriggerEdit & {
  tiers: { value: string; label: string; description?: string }[];
  onClose: () => void;
  onSaved: (message: string) => void;
}) {
  const qc = useQueryClient();
  const [name, setName] = useState(trigger?.name ?? "");
  const [kind, setKind] = useState(trigger?.kind ?? "cron");
  const [expr, setExpr] = useState(trigger?.schedule_expr ?? EXAMPLE.cron);
  const [coalesce, setCoalesce] = useState(trigger?.coalesce_key ?? "");
  const [tier, setTier] = useState(trigger?.tier || "fast");
  const [mode, setMode] = useState(trigger?.mode ?? "new_session");
  const [prompt, setPrompt] = useState(trigger?.prompt ?? "");

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const save = useMutation({
    mutationFn: async () => {
      const body = {
        name: name.trim() || `${kind}:${expr.trim()}`,
        kind,
        schedule_expr: expr.trim(),
        coalesce_key: coalesce.trim(),
        tier,
        mode,
        prompt: prompt.trim(),
      };
      if (!trigger) return api.createTrigger({ ...body, enabled: true });
      const saved = await api.updateTrigger(trigger.id, then === "enable" ? { ...body, enabled: true } : body);
      return then === "resume" ? api.resumeTrigger(trigger.id) : saved;
    },
    onSuccess: (saved) => {
      onClose();
      onSaved(!trigger ? t`已创建触发器` : saved.enabled ? t`已保存` : t`已保存，启用后才会运行`);
    },
    onSettled: () => qc.invalidateQueries({ queryKey: ["triggers"] }),
  });
  const wrong = save.error?.message ?? (save.isPending ? undefined : problem);
  const title = trigger ? t`编辑触发器` : t`新建触发器`;

  return (
    <div
      className="fixed inset-0 z-40 flex justify-end bg-black/30"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <aside role="dialog" aria-modal="true" aria-label={title} className="alex-sheet-panel flex h-full w-full max-w-[460px] flex-col border-l border-[var(--border)] bg-[var(--card)] shadow-[var(--elev-popover)]">
        <div className="flex shrink-0 items-center justify-between border-b border-[var(--hairline)] px-5 py-3.5">
          <div>
            <h2 className="m-0 text-[14.5px] font-semibold">{title}</h2>
            <div className="text-[11.5px] text-[var(--ink-3)]">{t`到点后由 Alex 自动运行。`}</div>
          </div>
          <IconButton label={t`关闭抽屉`} size="sm" onClick={onClose} icon={<X className="size-4" strokeWidth={1.75} />} />
        </div>

        <div className="flex flex-1 flex-col gap-3.5 overflow-y-auto px-5 py-4">
          <div className="flex flex-col gap-1">
            <label className={LABEL}>{t`名称`}</label>
            <TextField value={name} onChange={(e) => setName(e.target.value)} placeholder={t`例如：每日工程晨报`} aria-label={t`触发器名称`} />
          </div>
          <div className="grid grid-cols-2 gap-3">
            <div className="flex flex-col gap-1">
              <label className={LABEL}>{t`类型`}</label>
              <Select
                size="sm"
                value={kind}
                aria-label={t`触发器类型`}
                options={[
                  { value: "cron", label: t`cron（定时）` },
                  { value: "once", label: t`once（单次）` },
                  { value: "interval", label: t`interval（间隔）` },
                ]}
                onChange={(next) => {
                  setKind(next);
                  setExpr(next === trigger?.kind ? trigger.schedule_expr : EXAMPLE[next]);
                }}
              />
            </div>
            <div className="flex flex-col gap-1">
              <label className={LABEL}>{t`执行档位`}</label>
              <Select size="sm" value={tier} aria-label={t`触发器档位`} options={tiers} onChange={setTier} />
            </div>
          </div>

          <div className="flex flex-col gap-1">
            <label className={LABEL}>{t`调度表达式`}</label>
            <TextField
              value={expr}
              autoFocus={!!problem}
              onChange={(e) => setExpr(e.target.value)}
              placeholder={kind === "once" ? "2026-12-23 20:00 / +10m" : "0 9 * * * / @every 5m"}
              aria-label={t`调度表达式`}
            />
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div className="flex flex-col gap-1">
              <label className={LABEL}>{t`coalesce_key（可选）`}</label>
              <TextField value={coalesce} onChange={(e) => setCoalesce(e.target.value)} placeholder={t`例如：ci-main`} aria-label={t`合并键`} />
            </div>
            <div className="flex flex-col gap-1">
              <label className={LABEL}>{t`每次运行`}</label>
              <Select
                size="sm"
                value={mode}
                aria-label={t`每次运行`}
                options={[
                  { value: "new_session", label: t`每次新开一条` },
                  { value: "enqueue", label: t`接着上次的对话` },
                ]}
                onChange={setMode}
              />
            </div>
          </div>

          <div className="flex flex-col gap-1">
            <label className={LABEL}>{t`提示词`}</label>
            <TextArea
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              minRows={4}
              maxRows={8}
              placeholder={t`触发后自动派发给 Alex 的指令…`}
            />
          </div>

          {wrong && (
            <div role="alert" className="rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger-fg)]">
              {wrong}
            </div>
          )}
        </div>

        <div className="flex shrink-0 items-center justify-end gap-2 border-t border-[var(--hairline)] px-5 py-3">
          <Button variant="secondary" size="sm" onClick={onClose}>{t`取消`}</Button>
          <Button variant="primary" size="sm" disabled={!prompt.trim() || save.isPending} onClick={() => save.mutate()}>
            {!trigger ? (save.isPending ? t`创建中…` : t`创建触发器`) : then === "enable" ? t`保存并启用` : then === "resume" ? t`保存并恢复` : t`保存`}
          </Button>
        </div>
      </aside>
    </div>
  );
}
