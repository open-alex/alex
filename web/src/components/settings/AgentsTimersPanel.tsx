import { useCallback, useEffect, useMemo, useState } from "react";
import { Clock, Plus, RefreshCw } from "lucide-react";
import {
  api,
  type ScheduledTimerDTO,
  type ThreadDTO,
} from "../../api/client";
import { Button } from "../beautifui/Button";
import { ValuePill } from "../beautifui/ValuePill";

interface TimersPanelProps {
  threads: ThreadDTO[];
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
  onTimersCountChange?: (count: number) => void;
}

export function TimersPanel({ threads, onNotify, onTimersCountChange }: TimersPanelProps) {
  const [timers, setTimers] = useState<ScheduledTimerDTO[]>([]);
  const [loading, setLoading] = useState(false);
  const [showCreate, setShowCreate] = useState(false);
  const [targetThreadId, setTargetThreadId] = useState("");
  const [delayMinutes, setDelayMinutes] = useState("30");
  const [cronExpr, setCronExpr] = useState("");
  const [reason, setReason] = useState("");
  const [prompt, setPrompt] = useState("");
  const [markWaiting, setMarkWaiting] = useState(false);
  const [submitting, setSubmitting] = useState(false);

  const loadTimers = useCallback(async () => {
    setLoading(true);
    try {
      const list = await api.listScheduledTimers();
      setTimers(list);
      onTimersCountChange?.(list.length);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "加载定时任务失败");
    } finally {
      setLoading(false);
    }
  }, [onNotify, onTimersCountChange]);

  useEffect(() => {
    void loadTimers();
  }, [loadTimers]);

  useEffect(() => {
    if (!targetThreadId && threads.length > 0) {
      const main = threads.find((t) => t.kind === "main") ?? threads[0];
      if (main) setTargetThreadId(main.id);
    }
  }, [threads, targetThreadId]);

  const threadLabelById = useMemo(() => {
    const map = new Map<string, string>();
    for (const t of threads) {
      map.set(t.id, t.kind === "main" ? "总台主对话" : t.title || t.id.slice(0, 8));
    }
    return map;
  }, [threads]);

  const countByThread = useMemo(() => {
    const map = new Map<string, number>();
    for (const tm of timers) {
      map.set(tm.thread_id, (map.get(tm.thread_id) ?? 0) + 1);
    }
    return Array.from(map.entries());
  }, [timers]);

  const handleSchedule = async () => {
    const trimmedCron = cronExpr.trim();
    const mins = Number.parseFloat(delayMinutes);
    if (!targetThreadId || !prompt.trim() || (!trimmedCron && (Number.isNaN(mins) || mins <= 0))) {
      onNotify("error", "请选择目标话题、填写唤醒指令，并设置延迟分钟数或 5 段 Cron 表达式");
      return;
    }
    setSubmitting(true);
    try {
      await api.scheduleWakeupTimer({
        thread_id: targetThreadId,
        prompt: prompt.trim(),
        reason: reason.trim() || undefined,
        ...(trimmedCron
          ? {
              cron_expr: trimmedCron,
              timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || undefined,
            }
          : { delay_seconds: Math.max(10, Math.round(mins * 60)) }),
        mark_waiting_external: markWaiting || undefined,
      });
      setPrompt("");
      setReason("");
      setCronExpr("");
      setShowCreate(false);
      onNotify("success", trimmedCron ? `已创建周期定时计划（${trimmedCron}）` : "已预约持久化唤醒任务");
      await loadTimers();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "预约失败");
    } finally {
      setSubmitting(false);
    }
  };

  const handleCancel = async (id: string) => {
    try {
      await api.cancelScheduledTimer(id);
      onNotify("info", "已取消定时唤醒");
      await loadTimers();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "取消失败");
    }
  };

  return (
    <div key="tab-timers" className="ade-tab-enter space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3 border-b border-line pb-3.5">
        <div className="min-w-0">
          <h2 className="text-[17px] font-semibold tracking-tight text-ink">定时唤醒</h2>
          <p className="mt-1 text-[12.5px] text-ink-3">
            由总台或 Agent 通过「预约定时唤醒」创建的持久化提醒与巡检计划，0 Token 休眠、重启不丢失（单话题上限 8 条防风暴）。
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button variant="secondary" size="xs" disabled={loading} onClick={() => void loadTimers()}>
            <RefreshCw className={`size-3.5 ${loading ? "animate-spin" : ""}`} />
            刷新
          </Button>
          <Button variant="primary" size="xs" onClick={() => setShowCreate((v) => !v)}>
            <Plus className="size-3.5" />
            新增唤醒
          </Button>
        </div>
      </div>

      {showCreate && (
        <div className="ade-card space-y-3 p-4">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <label className="flex flex-col gap-1 text-[12px] text-ink-2">
              <span>所属话题流</span>
              <select
                value={targetThreadId}
                onChange={(e) => setTargetThreadId(e.target.value)}
                className="ade-input text-[12.5px]"
              >
                {threads.map((t) => (
                  <option key={t.id} value={t.id}>
                    {t.kind === "main" ? "总台主对话" : t.title || t.id.slice(0, 8)}
                  </option>
                ))}
              </select>
            </label>
            <label className="flex flex-col gap-1 text-[12px] text-ink-2">
              <span>周期 Cron（可选，5 段）</span>
              <input
                type="text"
                value={cronExpr}
                onChange={(e) => setCronExpr(e.target.value)}
                placeholder="如：0 9 * * *（留空走单次延迟）"
                className="ade-input font-mono text-[12.5px]"
              />
            </label>
            <label className="flex flex-col gap-1 text-[12px] text-ink-2">
              <span>单次延迟（分钟）</span>
              <input
                type="number"
                min={1}
                disabled={Boolean(cronExpr.trim())}
                value={delayMinutes}
                onChange={(e) => setDelayMinutes(e.target.value)}
                className="ade-input font-mono text-[12.5px] disabled:opacity-50"
              />
            </label>
            <label className="flex flex-col gap-1 text-[12px] text-ink-2">
              <span>原因摘要（可选）</span>
              <input
                type="text"
                value={reason}
                onChange={(e) => setReason(e.target.value)}
                placeholder="如：每日早报巡检"
                className="ade-input text-[12.5px]"
              />
            </label>
          </div>
          <label className="flex flex-col gap-1 text-[12px] text-ink-2">
            <span>唤醒时自动投递的指令</span>
            <textarea
              rows={2}
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              placeholder="例如：检查最新构建与线上状态，若通过则提醒我确认发布。"
              className="ade-input text-[12.5px]"
            />
          </label>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <label className="flex cursor-pointer items-center gap-2 text-[12px] text-ink-2 select-none">
              <input
                type="checkbox"
                checked={markWaiting}
                onChange={(e) => setMarkWaiting(e.target.checked)}
                className="accent-[var(--accent)]"
              />
              <span>若为进行中事项，同步切入「等待外部」直到准点唤醒</span>
            </label>
            <div className="flex items-center gap-2">
              <Button variant="secondary" size="xs" onClick={() => setShowCreate(false)}>
                取消
              </Button>
              <Button
                variant="primary"
                size="xs"
                disabled={submitting}
                onClick={() => void handleSchedule()}
              >
                {submitting ? "提交中…" : "确认预约"}
              </Button>
            </div>
          </div>
        </div>
      )}

      {timers.length === 0 ? (
        <div className="ade-card flex flex-col items-center justify-center gap-2 px-6 py-12 text-center text-[12.5px] text-ink-3">
          <Clock className="size-5 opacity-50" />
          <p>当前 0 个待触发定时唤醒（100% 休眠 0 Token）。</p>
        </div>
      ) : (
        <div className="space-y-3">
          {timers.map((tm) => (
            <div
              key={tm.id}
              className="ade-card flex items-start justify-between gap-3 px-4 py-3.5"
            >
              <div className="min-w-0 flex-1 space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-[13.5px] font-semibold text-ink">
                    {tm.reason || "定时唤醒"}
                  </span>
                  <ValuePill tone="accent">
                    {tm.state==="paused"?"已暂停":new Date(tm.fire_at).toLocaleString([], {
                      month: "2-digit",
                      day: "2-digit",
                      hour: "2-digit",
                      minute: "2-digit",
                    })}
                  </ValuePill>
                  {tm.cron_expr && (
                    <ValuePill tone="neutral">
                      ↻ {tm.cron_expr}
                      {tm.run_count ? ` · 已执行 ${tm.run_count} 次` : ""}
                    </ValuePill>
                  )}
                </div>
                <p className="text-[12.5px] text-ink-2">{tm.prompt}</p>
                <div className="flex flex-wrap gap-x-2 text-[11.5px] text-ink-3">
                  <span>所属话题流：{threadLabelById.get(tm.thread_id) ?? tm.thread_id.slice(0, 8)}</span>
                  {tm.cancel_on_key && (
                    <>
                      <span>·</span>
                      <span className="font-mono">key: {tm.cancel_on_key}</span>
                    </>
                  )}
                </div>
              </div>
              <Button
                variant="secondary"
                size="xs"
                onClick={() => void handleCancel(tm.id)}
                className="shrink-0 text-red hover:bg-red-tint"
              >
                取消
              </Button>
            </div>
          ))}

          {countByThread.length > 0 && (
            <details className="rounded-[8px] border border-line bg-inset/50 px-3.5 py-2.5">
              <summary className="cursor-pointer text-[12px] font-medium text-ink-2 select-none">
                各话题水位统计（上限 8 条 / 话题）
              </summary>
              <div className="mt-2.5 grid grid-cols-1 gap-2 border-t border-line/70 pt-2.5 sm:grid-cols-2">
                {countByThread.map(([tid, cnt]) => {
                  const pct = Math.min(100, Math.round((cnt / 8) * 100));
                  const atCap = cnt >= 8;
                  return (
                    <div key={tid} className="rounded-[8px] bg-surface p-2.5">
                      <div className="flex items-center justify-between gap-2 text-[12px]">
                        <span className="truncate font-medium text-ink">
                          {threadLabelById.get(tid) ?? tid.slice(0, 8)}
                        </span>
                        <ValuePill tone={atCap ? "orange" : "neutral"}>{cnt} / 8</ValuePill>
                      </div>
                      <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-inset">
                        <div
                          className={`h-full rounded-full ${atCap ? "bg-orange" : "bg-accent"}`}
                          style={{ width: `${pct}%` }}
                        />
                      </div>
                    </div>
                  );
                })}
              </div>
            </details>
          )}
        </div>
      )}
    </div>
  );
}
