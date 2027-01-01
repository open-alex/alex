import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type TriggerInfo } from "@/api/client";
import { Button, Jump } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { AreaField, Field, Pick, PickField, TextField, Toggles, type Option } from "@/components/kit/form";
import { Grid, Text } from "@/components/kit/layout";
import { formatRunTime } from "@/components/models/modelUtils";
import { Input } from "@/components/ui/input";
import { dayName, newPlan, readPlan, WEEK, writePlan, type Plan } from "@/lib/schedule";

export interface TriggerEdit {
  /** 不给就是新建。 */
  trigger?: TriggerInfo;
  /** 时间不能用，没启用成或没恢复成。改好时间后接着做完。 */
  then?: "enable" | "resume";
  problem?: string;
}

export function TriggerDrawer({ trigger, then, problem, tiers, onClose, onSaved }: TriggerEdit & { tiers: Option[]; onClose: () => void; onSaved: (message: string) => void }) {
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
  const feishu = useQuery({ queryKey: ["feishu"], queryFn: api.feishuConfig }).data;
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
  const next = same ? (trigger.enabled && Date.parse(trigger.next_run_at) > Date.now() ? trigger.next_run_at : undefined) : nextQ.data;
  const unreadable = nextQ.isError && !same;
  const when = !expr && !same ? t`还没填完` : unreadable ? wrong !== nextQ.error.message && nextQ.error.message : next ? t`下次 ${formatRunTime(next, Date.now())}` : "";
  const clock = <Input type="time" className="h-8" value={plan.time} aria-label={t`几点`} onChange={(e) => change({ time: e.target.value })} />;

  return (
    <Dialog open onOpenChange={(open) => { if (!open) onClose(); }} hold title={trigger ? t`编辑定时任务` : t`新建定时任务`}
      note={reminds ? t`到点提醒你，不花额度。` : t`到点后由 Alex 自动运行。`}
      foot={<>
        <Button onClick={onClose}>{t`取消`}</Button>
        <Button variant="primary" loading={save.isPending} disabled={!prompt.trim() || !expr || removed} onClick={() => save.mutate()}>
          {!trigger ? t`创建` : then === "enable" ? t`保存并启用` : then === "resume" ? t`保存并恢复` : t`保存`}
        </Button>
      </>}>
      <TextField name={t`名称`} aria-label={t`任务名称`} value={name} onChange={setName} placeholder={t`例如：每日工程晨报`} />
      <AreaField name={reminds ? t`提醒你什么` : t`提示词`} value={prompt} onChange={setPrompt} rows={4} placeholder={t`到点后交给 Alex 做的事…`} />
      <Field name={reminds ? t`什么时候提醒` : t`什么时候跑`}>
        <Grid className="grid-cols-2 gap-2">
          <Pick wide label={t`什么时候跑`} value={plan.every} of={[
            { value: "day", label: t`每天` },
            { value: "workday", label: t`工作日`, note: t`周一到周五` },
            { value: "week", label: t`每周几` },
            { value: "span", label: t`每隔多久` },
            { value: "once", label: t`只跑一次` },
            { value: "own", label: t`自己写表达式` },
          ]} onChange={(every) => {
            // 从选好的时间改成自己写，就从它接着写。
            if (every === "own" && expr && kind !== "once") change({ every: "own", kind, expr });
            else change({ every: every as Plan["every"], ...(every === "own" ? { kind: "cron", expr: "0 9 * * *" } : {}) });
          }} />
          {(plan.every === "day" || plan.every === "workday" || plan.every === "week") && clock}
          {plan.every === "span" && (
            <Grid className="grid-cols-2 gap-2">
              <Input className="h-8" inputMode="numeric" value={plan.amount} aria-label={t`隔多久`} onChange={(e) => change({ amount: e.target.value })} />
              <Pick wide label={t`时间单位`} value={plan.unit} of={[{ value: "m", label: t`分钟` }, { value: "h", label: t`小时` }, { value: "d", label: t`天` }]} onChange={(unit) => change({ unit: unit as Plan["unit"] })} />
            </Grid>
          )}
          {plan.every === "own" && <Input className="h-8 font-mono" value={plan.expr} aria-label={t`调度表达式`} placeholder="0 9 * * 1-5" onChange={(e) => change({ expr: e.target.value })} />}
          {plan.every === "once" && <><Input type="date" className="col-start-1 h-8" value={plan.date} autoFocus={!!problem} aria-label={t`哪一天`} onChange={(e) => change({ date: e.target.value })} />{clock}</>}
        </Grid>
        {plan.every === "week" && <Toggles label={t`周几`} value={plan.days.map(String)} onChange={(days) => change({ days: days.map(Number) as Plan["days"] })} of={WEEK.map((day) => ({ value: String(day), label: dayName(day), name: t`周${dayName(day)}` }))} />}
        <Text block size="xs" tone={unreadable ? "bad" : "faint"} className="min-h-5" aria-live="polite" data-next-run>{when}</Text>
      </Field>
      {!reminds && (
        <Grid className="grid-cols-2 gap-x-3 gap-y-4 max-md:grid-cols-1">
          <PickField name={t({ message: "项目", context: "表单" })} value={project} onChange={setProject} of={[{ value: "", label: t`不指定` }, ...(projectsQ.data ?? []).map((p) => ({ value: p.id, label: p.name }))]} />
          <PickField name={t`执行档位`} value={tier} onChange={setTier} of={tiers} />
          <PickField name={t`每次运行`} value={mode} onChange={setMode} of={[{ value: "new_session", label: t`每次新开一条` }, { value: "enqueue", label: t`接着上次的对话` }]} />
          <PickField name={t`做完后`} value={goesTo} onChange={setReport} of={[
            ...(trigger?.asked_in ? [{ value: "back", label: t`告诉我`, note: t`写在你定它的那条对话里` }] : []),
            { value: "web", label: t`只在网页看` },
            { value: "feishu", label: t`发到飞书私聊` },
          ]} />
        </Grid>
      )}
      {removed && <Text block size="xs" tone="warn" role="alert">{t`此候选已移除或默认模型不可用。请换一个候选，或到「执行器与目录」恢复。`}</Text>}
      {unreachable && <Text block size="xs" tone="warn"><Trans>飞书私聊还没接通，接通前只在网页看得到。到<Jump to="/settings?section=feishu">设置的「飞书」</Jump>里接上。</Trans></Text>}
      {wrong && <Text block size="xs" tone="bad" role="alert">{wrong}</Text>}
    </Dialog>
  );
}
