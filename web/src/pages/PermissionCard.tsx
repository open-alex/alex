import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Hand, ShieldOff, Sparkles } from "lucide-react";
import { useState } from "react";
import { api } from "@/api/client";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { AlertDialog } from "@/components/affect/dialog-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { initialPermission, permissionTiers, tierNote, type Tier } from "@/lib/permission";

const icons = { default: Hand, auto: Sparkles, bypass: ShieldOff };

/** How far new conversations go by themselves. Takes effect as soon as it is chosen. */
export function PermissionCard() {
  const qc = useQueryClient();
  const config = useQuery({ queryKey: ["config"], queryFn: api.config });
  const programs = useQuery({ queryKey: ["capabilities"], queryFn: api.capabilities, staleTime: 60_000 });
  const [confirming, setConfirming] = useState(false);
  const save = useMutation({
    mutationFn: async (tier: Tier) =>
      api.updateConfig({ ...(await api.config()), default_permission: tier, confirmed: tier === "bypass" || undefined }),
    onSuccess: (saved) => {
      qc.setQueryData(["config"], saved);
      void qc.invalidateQueries({ queryKey: ["status"] });
    },
  });
  const chosen = config.data && (config.data.default_permission ?? initialPermission);
  const shown = save.isPending ? save.variables : chosen;
  const pick = (tier: Tier) => {
    if (tier === chosen) return;
    if (tier === "bypass") setConfirming(true);
    else save.mutate(tier);
  };
  const error = save.error ?? config.error;

  return (
    <Card>
      <CardHeader
        title={t`权限`}
        description={t`用于你在网页、已绑定的飞书私聊中新开的对话，以及你新建的任务。已有对话保留原权限。`}
      />
      <CardContent className="flex flex-col gap-4">
        <fieldset className="m-0 grid min-w-0 gap-2 border-0 p-0 md:grid-cols-3" disabled={!chosen || save.isPending} data-permission={chosen}>
          <legend className="sr-only">{t`权限`}</legend>
          {permissionTiers.map(({ id, name, text }) => {
            const Icon = icons[id];
            return (
              <label
                key={id}
                data-tier={id}
                className="flex min-w-0 cursor-pointer items-start gap-2.5 rounded-lg border border-[var(--border)] px-3 py-2.5 transition-colors hover:bg-[var(--fill)] has-checked:border-[var(--ink-2)] has-checked:bg-[var(--fill)] has-focus-visible:outline-2 has-focus-visible:outline-offset-2 has-focus-visible:outline-[var(--focus)]"
              >
                <input type="radio" name="permission" className="sr-only" checked={shown === id} onChange={() => pick(id)} />
                <Icon
                  aria-hidden
                  className={"mt-0.5 size-4 shrink-0 " + (id === "bypass" ? "text-[var(--danger-fg)]" : shown === id ? "text-[var(--ink)]" : "text-[var(--ink-3)]")}
                  strokeWidth={1.75}
                />
                <span className="min-w-0">
                  <span className="flex items-center gap-2 text-[13px] font-medium text-[var(--ink)]">
                    {name}{shown === id && <Check aria-hidden className="size-4 text-[var(--working-fg)]" />}
                  </span>
                  <span className="mt-0.5 block text-[12px] leading-snug text-[var(--ink-3)]">{text}</span>
                </span>
              </label>
            );
          })}
        </fieldset>
        {error && <p role="alert" className="m-0 text-[12px] text-[var(--danger-fg)]">{error.message}</p>}

        <ul className="m-0 flex list-disc flex-col gap-1 pl-4 text-[12.5px] leading-relaxed text-[var(--ink-2)]">
          <li>{t`新安装时默认「完全放开」。想让 Alex 先检查风险，选「自动」。想在动手前批准，选「询问」。`}</li>
          <li>{t`完全放开时，执行器可直接运行命令、读写账号能访问的文件。可在模型页移除不信任的执行器或模型。`}</li>
          <li>{t`「自动」可能不问你就推送到当前仓库。`}</li>
          <li>{t`选「完全放开」后，托管项目不会自动检查和交付，可以在对话里让它检查并提交。`}</li>
          <li>{t`群聊和外人始终只读。限定了目录的设备需要单独许可「完全放开」。其他档位下，Codex 要出目录时，「询问」来问你，「自动」由它自己审。`}</li>
        </ul>

        {!!programs.data?.length && (
          <section className="flex flex-col gap-3 border-t border-[var(--hairline)] pt-4" aria-label={t`各执行器会怎么做`}>
            <h3 className="m-0 text-[13px] font-semibold">{t`各执行器会怎么做`}</h3>
            {programs.data.map((program) => (
              <div key={program.harness} data-tier-notes={program.harness} className="flex flex-col gap-1.5">
                <div className="flex items-center gap-1.5 text-[12.5px] font-medium">
                  <ExecutorLogo executor={program.harness} size="xs" variant="glyph" />
                  {HARNESS_DISPLAY[program.harness]?.label ?? program.label}
                </div>
                <dl className="m-0 grid gap-x-4 gap-y-1.5 md:grid-cols-3">
                  {permissionTiers.map(({ id, name }) => {
                    const does = tierNote(program, id);
                    return (
                      <div key={id} className="flex min-w-0 gap-2 text-[12px] leading-snug md:block">
                        <dt className="w-[68px] shrink-0 text-[var(--ink-3)] md:w-auto">{name}</dt>
                        <dd className={"m-0 min-w-0 " + (does?.degraded ? "text-[var(--attention-fg)]" : "text-[var(--ink-2)]")}>{does?.note}</dd>
                      </div>
                    );
                  })}
                </dl>
              </div>
            ))}
          </section>
        )}
      </CardContent>

      <AlertDialog
        open={confirming}
        onOpenChange={setConfirming}
        danger
        size="md"
        title={t`换到「完全放开」？`}
        description={t`之后的新对话都这样做，直到你换回来。`}
        cancelLabel={t`取消`}
        confirmLabel={t`换到「完全放开」`}
        onConfirm={() => save.mutate("bypass")}
        data-full-access-confirm
      >
        <ul className="m-0 flex list-disc flex-col gap-1.5 pl-4 text-[13px] leading-relaxed">
          <li>{t`改文件、删文件、跑命令、联网、推送代码，都不再问你，也不再检查。`}</li>
          <li>{t`它能动那台设备上你自己能动的所有东西，不只是当前目录。`}</li>
          <li>{t`托管项目不会自动检查和交付，可以在对话里让它检查并提交。`}</li>
        </ul>
      </AlertDialog>
    </Card>
  );
}
