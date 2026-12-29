import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type FeishuConfig, type NoticeHours, type NoticePreferences, type QuietHours } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Switch } from "@/components/affect/switch-clean";

const initial: QuietHours = { enabled: false, start: "23:00", end: "08:30" };
const field = "w-full min-w-0 rounded-lg border border-[var(--hairline)] bg-[var(--surface)] px-2 py-1.5 text-[13px] text-[var(--ink)]";
const note = "m-0 text-[12px] leading-relaxed text-[var(--ink-3)]";

function ClockPair({ hours, name, change }: {
  hours: NoticeHours;
  name: string;
  change: (next: NoticeHours) => void;
}) {
  const { start, end } = hours;
  return (
    <div className="grid min-w-0 grid-cols-2 gap-x-2 gap-y-1">
      <label className={note}>{t`${name}开始`}
        <input type="time" className={field} value={start} onChange={(e) => change({ start: e.target.value, end })} />
      </label>
      <label className={note}>{t`${name}结束`}
        <input type="time" className={field} value={end} onChange={(e) => change({ start, end: e.target.value })} />
      </label>
      {start && end && end < start && <p className={note + " col-span-2"}>{t`${start} 到第二天 ${end}`}</p>}
    </div>
  );
}

function QuietSettings({ current, hubZone, save, pending }: {
  current: QuietHours;
  hubZone: string;
  save: (q: QuietHours) => void;
  pending: boolean;
}) {
  const [draft, setDraft] = useState<QuietHours>();
  const q = draft ?? current;
  const spans = q.weekend ? [q, q.weekend] : [q];
  const empty = spans.some((s) => !s.start || !s.end);
  const same = spans.some((s) => s.start === s.end);
  const zones = Intl.supportedValuesOf?.("timeZone") ?? ["Asia/Shanghai", "Asia/Tokyo", "America/Los_Angeles", "Europe/London"];
  const update = (changes: Partial<QuietHours>) => setDraft({ ...q, ...changes });
  return (
    <div className="flex min-w-0 flex-col gap-2.5">
      <Switch placement="end" label={t`免打扰时段`} aria-label={t`免打扰时段`} checked={current.enabled} disabled={pending}
        description={t`结束时只提醒仍需处理的事。免打扰不会批准操作，也不会替你做选择。`}
        onChange={(e) => { setDraft(undefined); save({ ...current, enabled: e.target.checked }); }} />
      {current.enabled && (
        <div className="flex min-w-0 flex-col gap-3 rounded-lg border border-[var(--hairline)] p-3">
          <ClockPair name={q.weekend ? t`平日` : t`每天`} hours={q} change={update} />
          <Switch size="sm" placement="end" label={t`周末另设`} aria-label={t`周末另设`} checked={!!q.weekend}
            description={t`按开始日期算，周五和周六使用周末时段。`}
            onChange={(e) => update({ weekend: e.target.checked ? { start: q.start, end: q.end } : undefined })} />
          {q.weekend && <ClockPair name={t`周末`} hours={q.weekend} change={(weekend) => update({ weekend })} />}
          <label className={note}>{t`免打扰时区`}
            <select aria-label={t`免打扰时区`} className={field} value={q.zone ?? ""} onChange={(e) => update({ zone: e.target.value })}>
              <option value="">{t`跟随总台电脑（${hubZone}）`}</option>
              {[...new Set(["UTC", ...zones, ...(q.zone ? [q.zone] : [])])].map((zone) => <option key={zone}>{zone}</option>)}
            </select>
          </label>
          {same && <p role="alert" className="m-0 text-[12px] text-[var(--danger-fg)]">{t`开始和结束时间不能相同`}</p>}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className={note}>{draft ? t`时段有改动，保存后生效` : t`按所选时区生效`}</span>
            <Button size="sm" variant="primary" disabled={pending || !draft || same || empty} onClick={() => save(q)}>{t`保存时段`}</Button>
          </div>
        </div>
      )}
    </div>
  );
}

type Change = Partial<NoticePreferences> & { on?: boolean };

// Only a long connection can write to the owner first.
export function PrivateNoticesSwitch() {
  const qc = useQueryClient();
  const cfg = useQuery({ queryKey: ["feishu", "config"], queryFn: api.feishuConfig }).data;
  const save = useMutation({
    scope: { id: "feishu-config" },
    mutationFn: async ({ on, ...patch }: Change) => {
      const latest: FeishuConfig = await api.feishuConfig();
      if (on !== undefined) return api.updateFeishuConfig({ ...latest, private_notices: on });
      return api.updateFeishuConfig({ ...latest, notice_preferences: { ...latest.notice_preferences, ...patch } });
    },
    onSuccess: (saved) => {
      qc.setQueryData(["feishu", "config"], saved);
      void qc.invalidateQueries({ queryKey: ["progress"] });
    },
  });
  if (cfg?.mode !== "ws") return null;
  const on = (save.isPending ? save.variables.on : undefined) ?? cfg.private_notices ?? true;
  const muted = cfg.notice_preferences?.muted ?? [];
  const quiet = cfg.notice_preferences?.quiet ?? initial;
  const kinds = [
    ["approval", t`操作等我批准`], ["choice", t`需要我选择`], ["confirmation", t`事项等我确认完成`],
    ["failure", t`任务失败或暂停`], ["schedule", t`定时任务没能开始`], ["wait", t`等待条件未满足`], ["batch", t`一批任务的处理结果`],
    ["done", t`长任务做完了，你还没看过`],
  ];
  return (
    <section className="flex min-w-0 flex-col gap-3 border-t border-[var(--hairline)] pt-3">
      <Switch placement="end" label={t`需要我时发私聊`} checked={on} disabled={save.isPending}
        description={on ? t`给你 45 秒先在网页处理。10 分钟内的普通提醒合并到同一张卡。` : t`已关掉，不再发新的私聊。等你的事只在网页上看。`}
        onChange={(e) => save.mutate({ on: e.target.checked })} />
      {on && (
        <>
          <div className="grid grid-cols-1 gap-x-6 gap-y-2.5 sm:grid-cols-2">
            {kinds.map(([kind, label]) => (
              <Switch key={kind} size="sm" placement="end" label={label} disabled={save.isPending} checked={!muted.includes(kind)}
                onChange={(e) => save.mutate({ muted: e.target.checked ? muted.filter((k) => k !== kind) : [...muted, kind] })} />
            ))}
          </div>
          {muted.includes("approval") && <p className={note}>{t`已关闭审批提醒。到期仍未批准，操作不会执行。`}</p>}
          <Switch placement="end" label={t`到期再提醒一次`} aria-label={t`到期再提醒一次`} disabled={save.isPending}
            description={t`审批到期前 2 小时、选择或确认等了 1 天、定时任务晚了 1 小时，各提醒一次。已关闭的分类不发。`}
            checked={!!cfg.notice_preferences?.remind_again} onChange={(e) => save.mutate({ remind_again: e.target.checked })} />
          <QuietSettings key={JSON.stringify(quiet)} current={quiet} hubZone={cfg.hub_zone ?? ""} pending={save.isPending} save={(q) => save.mutate({ quiet: q })} />
          <p className={note}>{t`分类和免打扰只管主动提醒。原对话的回复、定时结果和你特意要求的提醒仍照常发送。`}</p>
        </>
      )}
      {save.error && <p role="alert" className="m-0 text-[12px] text-[var(--danger-fg)]">{t`没保存成功：${save.error.message}`}</p>}
    </section>
  );
}
