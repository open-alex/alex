import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { X } from "lucide-react";
import { useEffect, useState, type ReactNode } from "react";
import { Link } from "wouter";
import { api, type TriggerInfo } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { Select } from "@/components/affect/select-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { formatRunTime } from "@/components/models/modelUtils";
import { dayName, newPlan, readPlan, WEEK, writePlan, type Plan } from "@/lib/schedule";

const LABEL = "text-[12px] font-medium text-[var(--ink-2)]";

export interface TriggerEdit {
  /** 不给就是新建。 */
  trigger?: TriggerInfo;
  /** 时间不能用，没启用成或没恢复成。改好时间后接着做完。 */
  then?: "enable" | "resume";
  problem?: string;
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <span className={LABEL}>{label}</span>
      {children}
    </div>
  );
}

export function TriggerDrawer({ trigger, then, problem, tiers, onClose, onSaved }: TriggerEdit & {
  tiers: { value: string; label: string; description?: string; disabled?: boolean }[];
  onClose: () => void;
  onSaved: (message: string) => void;
}) {
  const qc = useQueryClient();
  const [first] = useState(() => (trigger ? readPlan(trigger) : newPlan()));
  const [name, setName] = useState(trigger?.name ?? "");
  const [plan, setPlan] = useState<Plan>(first);
  const [project, setProject] = useState(trigger?.project_id ?? "");
  const [tier, setTier] = useState(trigger?.tier || "fast");
  const [mode, setMode] = useState(trigger?.mode ?? "new_session");
  const [prompt, setPrompt] = useState(trigger?.prompt ?? "");
  // 没选过就跟着时间走：只跑一次的多半是提醒，要发到手机上。
  const [report, setReport] = useState(trigger ? trigger.report || "web" : "");
  const reminds = trigger?.action === "remind"; // 只说一句话，没有执行器，也就没有档位和项目可选
  const removed = !reminds && tiers.some((item) => item.value === tier && item.disabled);
  const goesTo = report || (plan.every === "once" ? "feishu" : "web");
  const change = (p: Partial<Plan>) => setPlan((was) => ({ ...was, ...p }));

  const projectsQ = useQuery({ queryKey: ["projects"], queryFn: api.projects });
  const feishuQ = useQuery({ queryKey: ["feishu"], queryFn: api.feishuConfig });
  const feishu = feishuQ.data;
  const unreachable = goesTo === "feishu" && feishu && !(feishu.enabled && feishu.mode === "ws" && feishu.owner_open_id && feishu.private_notices !== false);

  const { kind, expr } = writePlan(plan);
  // 没动过时间就不重存，它还在等的那一次也就不变。
  const same = !!trigger && !then && JSON.stringify(plan) === JSON.stringify(first);
  const nextQ = useQuery({
    queryKey: ["next-run", kind, expr],
    queryFn: () => api.nextRun(kind, expr),
    enabled: !!expr && !same,
    placeholderData: keepPreviousData,
    retry: false,
  });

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
        name: name.trim() || prompt.trim().split("\n")[0].slice(0, 24),
        ...(same ? {} : { kind, schedule_expr: expr }),
        project_id: project,
        report: goesTo,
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
      onSaved(!trigger ? t`已创建定时任务` : saved.enabled ? t`已保存` : t`已保存，启用后才会运行`);
    },
    onSettled: () => qc.invalidateQueries({ queryKey: ["triggers"] }),
  });
  const wrong = save.error?.message ?? (save.isPending ? undefined : problem);
  const title = trigger ? t`编辑定时任务` : t`新建定时任务`;
  const next = same ? (trigger.enabled && Date.parse(trigger.next_run_at) > Date.now() ? trigger.next_run_at : undefined) : nextQ.data;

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
            <div className="text-[11.5px] text-[var(--ink-3)]">{reminds ? t`到点提醒你，不花额度。` : t`到点后由 Alex 自动运行。`}</div>
          </div>
          <IconButton label={t`关闭抽屉`} size="sm" onClick={onClose} icon={<X className="size-4" strokeWidth={1.75} />} />
        </div>

        <div className="flex flex-1 flex-col gap-3.5 overflow-y-auto px-5 py-4">
          <Field label={t`名称`}>
            <TextField value={name} onChange={(e) => setName(e.target.value)} placeholder={t`例如：每日工程晨报`} aria-label={t`任务名称`} />
          </Field>

          <Field label={reminds ? t`提醒你什么` : t`提示词`}>
            <TextArea
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              minRows={4}
              maxRows={8}
              aria-label={reminds ? t`提醒你什么` : t`提示词`}
              placeholder={t`到点后交给 Alex 做的事…`}
            />
          </Field>

          <Field label={reminds ? t`什么时候提醒` : t`什么时候跑`}>
            <div className="grid grid-cols-2 gap-3">
              <Select
                size="sm"
                value={plan.every}
                aria-label={t`什么时候跑`}
                options={[
                  { value: "day", label: t`每天` },
                  { value: "workday", label: t`工作日`, description: t`周一到周五` },
                  { value: "week", label: t`每周几` },
                  { value: "span", label: t`每隔多久` },
                  { value: "once", label: t`只跑一次` },
                  { value: "own", label: t`自己写表达式` },
                ]}
                onChange={(every) => {
                  // 从选好的时间改成自己写，就从它接着写。
                  if (every === "own" && expr && kind !== "once") change({ every: "own", kind, expr });
                  else change({ every: every as Plan["every"], ...(every === "own" ? { kind: "cron", expr: "0 9 * * *" } : {}) });
                }}
              />
              {(plan.every === "day" || plan.every === "workday" || plan.every === "week") && (
                <TextField size="sm" type="time" value={plan.time} aria-label={t`几点`} onChange={(e) => change({ time: e.target.value })} />
              )}
              {plan.every === "span" && (
                <div className="grid grid-cols-2 gap-2">
                  <TextField size="sm" inputMode="numeric" value={plan.amount} aria-label={t`隔多久`} onChange={(e) => change({ amount: e.target.value })} />
                  <Select
                    size="sm"
                    align="end"
                    value={plan.unit}
                    aria-label={t`时间单位`}
                    options={[
                      { value: "m", label: t`分钟` },
                      { value: "h", label: t`小时` },
                      { value: "d", label: t`天` },
                    ]}
                    onChange={(unit) => change({ unit: unit as Plan["unit"] })}
                  />
                </div>
              )}
              {plan.every === "own" && (
                <TextField size="sm" value={plan.expr} aria-label={t`调度表达式`} placeholder="0 9 * * 1-5" inputClassName="font-mono" onChange={(e) => change({ expr: e.target.value })} />
              )}
            </div>
            {plan.every === "once" && (
              <div className="mt-2 grid grid-cols-2 gap-3">
                <TextField size="sm" type="date" value={plan.date} autoFocus={!!problem} aria-label={t`哪一天`} onChange={(e) => change({ date: e.target.value })} />
                <TextField size="sm" type="time" value={plan.time} aria-label={t`几点`} onChange={(e) => change({ time: e.target.value })} />
              </div>
            )}
            {plan.every === "week" && (
              <div role="group" aria-label={t`周几`} className="mt-2 grid grid-cols-7 gap-1.5">
                {WEEK.map((day) => {
                  const on = plan.days.includes(day);
                  return (
                    <button
                      key={day}
                      type="button"
                      aria-label={t`周${dayName(day)}`}
                      aria-pressed={on}
                      onClick={() => change({ days: on ? plan.days.filter((d) => d !== day) : [...plan.days, day] })}
                      className={`h-7 cursor-pointer rounded-lg border text-[12px] transition-colors ${on ? "border-[var(--ink)] bg-[var(--ink)] text-[var(--card)]" : "border-[var(--border)] bg-transparent text-[var(--ink-2)] hover:bg-[var(--sunken)]"}`}
                    >
                      {dayName(day)}
                    </button>
                  );
                })}
              </div>
            )}
            <p aria-live="polite" data-next-run className={`m-0 mt-1 min-h-4 text-[11.5px] ${nextQ.isError && !same ? "text-[var(--danger-fg)]" : "text-[var(--ink-3)]"}`}>
              {!expr && !same
                ? t`还没填完`
                : nextQ.isError && !same
                  ? wrong !== nextQ.error.message && nextQ.error.message
                  : next
                    ? t`下次 ${formatRunTime(next, Date.now())}`
                    : ""}
            </p>
          </Field>

          {!reminds && (
            <div className="grid grid-cols-2 gap-3">
              <Field label={t({ message: "项目", context: "表单" })}>
                <Select
                  size="sm"
                  value={project}
                  aria-label={t({ message: "项目", context: "表单" })}
                  options={[
                    { value: "", label: t`不指定` },
                    ...(projectsQ.data ?? []).map((p) => ({ value: p.id, label: p.name })),
                  ]}
                  onChange={setProject}
                />
              </Field>
              <Field label={t`执行档位`}>
                <Select size="sm" align="end" value={tier} aria-label={t`执行档位`} options={tiers} onChange={setTier} />
              </Field>
              <Field label={t`每次运行`}>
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
              </Field>
              <Field label={t`做完后`}>
                <Select
                  size="sm"
                  align="end"
                  value={goesTo}
                  aria-label={t`做完后`}
                  options={[
                    ...(trigger?.asked_in ? [{ value: "back", label: t`告诉我`, description: t`写在你定它的那条对话里` }] : []),
                    { value: "web", label: t`只在网页看` },
                    { value: "feishu", label: t`发到飞书私聊` },
                  ]}
                  onChange={setReport}
                />
              </Field>
            </div>
          )}
          {removed && <p role="alert" className="m-0 text-[12px] text-[var(--attention-fg)]">{t`此候选已移除或默认模型不可用。请换一个候选，或到模型页恢复。`}</p>}
          {unreachable && (
            <p className="m-0 text-[11.5px] text-[var(--attention-fg)]">
              <Trans>飞书私聊还没接通，接通前只在网页看得到。到<Link href="/channels" className="text-inherit underline underline-offset-2">「渠道」页</Link>接上。</Trans>
            </p>
          )}

          {wrong && (
            <div role="alert" className="rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger-fg)]">
              {wrong}
            </div>
          )}
        </div>

        <div className="flex shrink-0 items-center justify-end gap-2 border-t border-[var(--hairline)] px-5 py-3">
          <Button variant="secondary" size="sm" onClick={onClose}>{t`取消`}</Button>
          <Button variant="primary" size="sm" disabled={!prompt.trim() || !expr || removed || save.isPending} onClick={() => save.mutate()}>
            {!trigger ? (save.isPending ? t`创建中…` : t`创建`) : then === "enable" ? t`保存并启用` : then === "resume" ? t`保存并恢复` : t`保存`}
          </Button>
        </div>
      </aside>
    </div>
  );
}
