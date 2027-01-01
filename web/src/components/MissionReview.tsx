import { MilestoneEvidence, ReportLine } from "@/components/MilestoneEvidence";
import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { CheckCircle2, Undo2 } from "lucide-react";
import { Link } from "wouter";
import { api, type MissionDetail } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { Issue, small, stack } from "@/components/MissionActions";
import { Reading } from "@/components/Unread";
import { useReview } from "@/components/items/useReview";

type Props = {
  missionID: string;
  threadID?: string;
  disabled?: boolean;
  onDone?: (text: string) => void;
};

export function MissionReview({ missionID, ...props }: Props) {
  const detail = useQuery({
    queryKey: ["mission", missionID],
    queryFn: () => api.missionDetail(missionID),
  });
  const data = detail.data;
  if (!data) return <Reading of={detail} />;
  if (data.mission.ID !== missionID || (props.threadID && (
    !data.threads.some((thread) => thread.ID === props.threadID && thread.MissionID === missionID) ||
    (data.review && data.review.thread_id !== props.threadID)
  ))) {
    return <Link href={"/missions/" + missionID} className="text-[13px] underline">{t`请到事项页核对当前结果`}</Link>;
  }
  return <Checklist key={missionID + ":" + (props.threadID ?? "")} data={data} {...props} />;
}

function Checklist({ data, ...props }: Omit<Props, "missionID"> & { data: MissionDetail }) {
  const { mission } = data, id = mission.ID;
  const { criteria, checked, failed, closed, locked, blocked, canReturn, receipt, draft, retry, leaving, sending, error, holds, ready, pass, select, send, complete, setNote } = useReview(data, props);
  return (
    <Card data-mission-review={id} className="min-w-0">
      <CardHeader title={t`验收条件`} action={criteria.length ? <Badge>{checked.length} / {criteria.length}</Badge> : undefined} />
      <CardContent>
        <div className={stack}>
          {criteria.length ? (
            <>
              <MilestoneEvidence view={data.standards} checklist />
              <progress
                className="h-1 w-full overflow-hidden rounded-full accent-[var(--success)] [&::-webkit-progress-bar]:bg-[var(--fill)] [&::-webkit-progress-value]:bg-[var(--success)]"
                max={criteria.length}
                value={checked.length}
              />
              <div className="divide-y divide-[var(--hairline)]">
                {criteria.map((label, i) => (
                  <div key={i} className="flex min-w-0 items-start gap-2 py-1.5">
                    <label className="flex min-w-0 flex-1 cursor-pointer items-start gap-2 py-1 text-[13px] leading-5 [overflow-wrap:anywhere]">
                      <input
                        type="checkbox"
                        aria-label={label}
                        className="mt-0.5 size-4 shrink-0 accent-[var(--success)]"
                        checked={checked.includes(i)}
                        disabled={closed || locked}
                        onChange={(e) => pass(i, e.target.checked)}
                      />
                      <span>{label}<ReportLine item={data.standards?.items?.[i]} /></span>
                    </label>
                    {canReturn && !checked.includes(i) && (
                      <button
                        type="button"
                        aria-label={failed.includes(i) ? t`取消标记：${label}` : t`标为需修改：${label}`}
                        aria-pressed={failed.includes(i)}
                        className="shrink-0 rounded-md border border-[var(--hairline)] px-2 py-1 text-xs text-[var(--ink-2)] hover:bg-[var(--fill)] disabled:opacity-50 aria-pressed:border-[var(--danger-fg)] aria-pressed:bg-[var(--danger-soft)] aria-pressed:text-[var(--danger-fg)]"
                        disabled={blocked}
                        onClick={() => select(i)}
                      >{failed.includes(i) ? t`取消标记` : t`标为需修改`}</button>
                    )}
                  </div>
                ))}
              </div>
            </>
          ) : (
            <p className={small}>{t`未单列验收条件，请根据目标核对结果。可在「调整目标」中补充。`}</p>
          )}
          {canReturn && draft && failed.length > 0 && (
            <div className={stack}>
              <TextArea
                label={t`补充说明`}
                placeholder={t`说明哪里不符合要求（可选）`}
                value={draft.note}
                disabled={locked}
                minRows={2}
                maxRows={5}
                onChange={(event) => setNote(event.target.value)}
              />
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className={small}>{t`退回 ${failed.length} 项，保留已通过项`}</span>
                <Button icon={<Undo2 size={14} />} size="sm" disabled={blocked} loading={sending} onClick={send}>
                  {retry ? t`重试` : t`退回修改`}
                </Button>
              </div>
            </div>
          )}
          {receipt && <p role="status" className={small}>{receipt}</p>}
          <Issue error={error} />
          {mission.Status === "active" && (
            <div className="flex flex-wrap items-center justify-end gap-2">
              {holds && <p className={small + " min-w-0 flex-1"}>{holds}</p>}
              <Button
                size="sm"
                variant="secondary"
                icon={<CheckCircle2 size={15} />}
                disabled={!ready}
                onClick={complete}
              >
                {leaving ? t`留下这些文件，算做完` : t`验收并完成`}
              </Button>
            </div>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
