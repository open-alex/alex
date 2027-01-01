import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Redirect, useSearch } from "wouter";
import { reqJSON, webHeaders } from "@/api/client";
import { HubError, useOwnerPage } from "@/api/webAccess";
import { Button } from "@/components/kit/button";
import { Column, Notice, Page, useView } from "@/components/kit/page";
import { Board } from "./Board";
import { Daily } from "./Daily";
import { checks, stamp, type Report } from "./model";
import { Use } from "./Use";

const VIEWS = ["ok", "use", "day"] as const;
/** 每日反馈只给本人看：别人打开它的地址，看到的是状况。 */
export function RunPage() {
  const owner = useOwnerPage(), [asked, turn] = useView("view", VIEWS), view = asked === "day" && !owner ? "ok" : asked;
  const health = useHealth(view === "ok"), summary = health.report && checks(health.report);
  return (
    <Page wide name={t({ message: "运行", context: "导航" })} view={view} onView={(v) => turn(v as typeof view)}
      views={[{ id: "ok", name: t`状况`, n: summary?.alerts.length }, { id: "use", name: t`用量与额度` }, ...(owner ? [{ id: "day", name: t`每日反馈` }] : [])]}>
      {view === "use" ? <Use /> : view === "day" ? <Daily /> : health.report && summary ? <Board {...health} report={health.report} summary={summary} />
        : <Column wide>{health.failed
          ? <Notice tone="bad" title={t`没读到运行状况`} act={<Button loading={health.reading} onClick={health.again}>{t`重试`}</Button>}>{t`可能是和 Alex 断开了，或者这里没有以本人身份打开。`}</Notice>
          : <Notice tone="calm">{t`正在读取运行状况`}</Notice>}</Column>}
    </Page>
  );
}

/** 每 10 秒一份，看别的视图时一分钟一份，只为了页签上那个数。读到的旧了也照样说明白。 */
function useHealth(shown: boolean) {
  const q = useQuery({
    queryKey: ["health"],
    queryFn: () => reqJSON<Report>("/api/v1/health", { headers: webHeaders, cache: "no-store", signal: AbortSignal.timeout(8000) }),
    networkMode: "always",
    refetchInterval: shown ? 10_000 : 60_000,
    retry: false,
  });
  const report = q.error instanceof HubError && [401, 403].includes(q.error.status) ? undefined : q.data;
  const [clock, setClock] = useState(Date.now), [changed, setChanged] = useState(Date.now);
  useEffect(() => {
    const id = setInterval(() => setClock(Date.now()), 5000);
    return () => clearInterval(id);
  }, []);
  useEffect(() => setChanged(Date.now()), [report?.At]);
  const stale = q.isError || (!!report && shown && (clock - q.dataUpdatedAt > 30_000 || clock - changed > 45_000));
  const age = report && Math.max(0, Math.round(Math.max(clock, q.dataUpdatedAt) / 1000 - report.At));
  return { report, stale, failed: q.isError, reading: q.isFetching, again: () => void q.refetch(), sampled: age === undefined ? "" : age < 60 ? t`${age} 秒前采样` : t`${stamp(report!.At)} 采样` };
}

/** 用量和每日反馈原来各有地址，飞书卡片和收藏里还有。时段和筛选原样带过去。 */
export function OldTelemetry() {
  const q = new URLSearchParams(useSearch()), daily = q.get("section") === "daily";
  q.delete("section");
  q.set("view", daily ? "day" : "use");
  return <Redirect to={"/health?" + q} replace />;
}
