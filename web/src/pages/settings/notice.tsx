import { t } from "@lingui/core/macro";
import { useState } from "react";
import type { NoticeHours, NoticePreferences, QuietHours } from "@/api/client";
import { Button, Go } from "@/components/kit/button";
import { PickField, SwitchField, TextField } from "@/components/kit/form";
import { Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Row } from "@/components/kit/parts";
import { Reading } from "@/components/Unread";
import { Trouble } from "./capability";
import { useFeishu, useFeishuChange } from "./feishu";

const NIGHT: QuietHours = { enabled: false, start: "23:00", end: "08:30" };

/** What Alex may come to the owner with in private, and when it has to keep quiet. */
export function Notices() {
  const { config } = useFeishu(), save = useFeishuChange(), now = config.data;
  if (!now) return <Sec name={t`私聊提醒`} bare><Reading of={config} /></Sec>;
  // Only a long connection can write to the owner first.
  if (now.mode !== "ws") return <Sec name={t`私聊提醒`}><Row title={t`还不能主动找你`} note={t`用长连接接好飞书机器人以后，需要你的时候它会私聊你，在这里选提醒哪些。`} control={[<Go key="go" variant="secondary" to="/settings?section=feishu">{t`去连接`}</Go>]} /></Sec>;
  const busy = save.isPending, on = now.private_notices ?? true, muted = now.notice_preferences?.muted ?? [], quiet = now.notice_preferences?.quiet ?? NIGHT, set = (patch: Partial<NoticePreferences>) => save.mutate((was) => ({ notice_preferences: { ...was.notice_preferences, ...patch } }));
  const kinds = [["approval", t`操作等我批准`], ["choice", t`需要我选择`], ["message", t`消息里有人等我回`], ["confirmation", t`事项等我确认完成`], ["failure", t`任务失败或暂停`], ["schedule", t`定时任务没能开始`], ["wait", t`等待条件未满足`], ["batch", t`一批任务的处理结果`], ["done", t`长任务做完了，你还没看过`]] as const;
  return (
    <>
      <Stack className="gap-1">
        <Sec name={t`私聊提醒`}><SwitchField name={t`需要我时发私聊`} note={on ? t`给你 45 秒先在网页处理。10 分钟内的普通提醒合并到同一张卡。` : t`已关掉，不再发新的私聊。等你的事只在网页上看。`} checked={on} disabled={busy} onChange={(private_notices) => save.mutate({ private_notices })} /></Sec>
        {save.error && <Trouble of={t`没保存成功：${save.error.message}`} />}
      </Stack>
      {on && <>
        <Sec name={t`提醒哪些`} note={t`只管主动提醒。原对话的回复、定时结果和你特意要求的提醒照常发`}>
          {kinds.map(([kind, name]) => <SwitchField key={kind} name={name} note={kind === "approval" && muted.includes(kind) ? t`关着的时候，到期仍未批准，操作不会执行。` : undefined} checked={!muted.includes(kind)} disabled={busy} onChange={(to) => set({ muted: to ? muted.filter((it) => it !== kind) : [...muted, kind] })} />)}
          <SwitchField name={t`到期再提醒一次`} note={t`审批到期前 2 小时、选择或确认等了 1 天、定时任务晚了 1 小时，各提醒一次。上面关掉的不发。`} checked={!!now.notice_preferences?.remind_again} disabled={busy} onChange={(remind_again) => set({ remind_again })} />
        </Sec>
        <Quiet key={JSON.stringify(quiet)} now={quiet} zone={now.hub_zone ?? ""} busy={busy} onSave={(next) => set({ quiet: next })} />
      </>}
    </>
  );
}

function Quiet({ now, zone, busy, onSave }: { now: QuietHours; zone: string; busy: boolean; onSave: (next: QuietHours) => void }) {
  const [draft, setDraft] = useState<QuietHours>(), q = draft ?? now, spans = q.weekend ? [q, q.weekend] : [q], same = spans.some((s) => s.start === s.end), put = (patch: Partial<QuietHours>) => setDraft({ ...q, ...patch });
  const zones = Intl.supportedValuesOf?.("timeZone") ?? ["Asia/Shanghai", "Asia/Tokyo", "America/Los_Angeles", "Europe/London"];
  const hours = (name: string, s: NoticeHours, change: (next: NoticeHours) => void) => [
    <TextField key={name + 1} type="time" name={t`${name}开始`} value={s.start} onChange={(start) => change({ start, end: s.end })} />,
    <TextField key={name + 2} type="time" name={t`${name}结束`} value={s.end} onChange={(end) => change({ start: s.start, end })} error={same && s.start === s.end && t`开始和结束时间不能相同`} note={s.start && s.end && s.end < s.start ? t`${s.start} 到第二天 ${s.end}` : undefined} />,
  ];
  return (
    <Sec name={t`免打扰`}>
      <SwitchField name={t`免打扰时段`} note={t`结束时只提醒仍需处理的事。免打扰不会批准操作，也不会替你做选择。`} checked={now.enabled} disabled={busy} onChange={(enabled) => onSave({ ...now, enabled })} />
      {now.enabled && <>
        {hours(q.weekend ? t`平日` : t`每天`, q, put)}
        <SwitchField name={t`周末另设`} note={t`按开始日期算，周五和周六使用周末时段。`} checked={!!q.weekend} onChange={(on) => put({ weekend: on ? { start: q.start, end: q.end } : undefined })} />
        {q.weekend && hours(t`周末`, q.weekend, (weekend) => put({ weekend }))}
        <PickField name={t`免打扰时区`} value={q.zone ?? ""} onChange={(to) => put({ zone: to })} of={[{ value: "", label: t`跟随 Alex 所在的设备（${zone}）` }, ...new Set(["UTC", ...zones, ...(q.zone ? [q.zone] : [])])]} />
        {draft && <Row title={<Text tone="soft">{t`时段有改动，保存后生效`}</Text>} control={[<Button key="no" variant="ghost" onClick={() => setDraft(undefined)}>{t`放弃`}</Button>, <Button key="yes" variant="primary" loading={busy} disabled={same || spans.some((s) => !s.start || !s.end)} onClick={() => onSave(q)}>{t`保存时段`}</Button>]} />}
      </>}
    </Sec>
  );
}
