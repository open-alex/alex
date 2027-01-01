import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { Link, useLocation } from "wouter";
import { api, type NodeHarness, type TimelineRow } from "@/api/client";
import { reconnectIfCut } from "@/api/useEvents";
import { useBudget } from "@/components/BudgetNotice";
import { HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { Spin, useStays } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { harnessDisplayName, harnessUsable } from "@/components/models/modelUtils";
import { clockTime } from "@/lib/workStatus";
import { cutWords } from "@/shell/RemoteAccess";
import { Button, Go } from "@/components/kit/button";

const needsAuth = (h: NodeHarness) => h.Status === "needs_auth" || h.Health?.state === "needs_auth";

/** 哪台设备上的哪个执行器怎么了，写成一句话。 */
function wrong(name: string, node: string, h: NodeHarness) {
  const at = [h.Status, h.Health?.state];
  if (at.includes("stuck")) return t`${node} 上的 ${name} 启动后没有反应`;
  if (needsAuth(h)) return t`${node} 上的 ${name} 还没有登录`;
  // 自己报了几点恢复的才会停用这么久，没报的一分钟。
  const back = h.Health?.cooldown_at;
  if (at.includes("rate_limited") && back && Date.parse(back) - Date.now() > 90_000) return t`${node} 上的 ${name} 额度用完了，约 ${clockTime(back)} 恢复`;
  if (at.includes("rate_limited")) return t`${node} 上的 ${name} 被限流了，过一会儿再用`;
  return t`${node} 上的 ${name} 现在用不了`;
}

const BACK_MS = 1500;
/** 断过又接上，写一会儿「连上了」。 */
function useBack(lost: boolean) {
  const was = useRef(lost);
  const [back, setBack] = useState(false);
  useEffect(() => {
    if (lost === was.current) return;
    was.current = lost;
    setBack(!lost);
    const id = window.setTimeout(() => setBack(false), BACK_MS);
    return () => window.clearTimeout(id);
  }, [lost]);
  return back && !lost;
}

export function Banner({ icon, title, sub, acts, ...rest }: { icon: ReactNode; title: ReactNode; sub?: ReactNode; acts?: ReactNode; role?: string }) {
  return (
    <div className="companion-reconnect-banner" {...rest}>
      <span className="companion-reconnect-banner-left">{icon}<span>{title}{sub && <span className="hm-sub">{sub}</span>}</span></span>
      {acts && <span className="hm-acts">{acts}</span>}
    </div>
  );
}

/** 线上面的几条，没有事就什么都没有：连不上、没有设备、自动任务停着、设备或飞书出了问题。下面的失败卡已经在请他去登录的，这里不再说一遍。 */
export function useHomeNotices(rows: TimelineRow[]) {
  const [, navigate] = useLocation();
  const status = useQuery({ queryKey: ["status"], queryFn: api.status });
  const st = status.data;
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data ?? [];
  const feishu = useQuery({ queryKey: ["feishuStatus"], queryFn: api.feishuStatus }).data;
  const triggers = useQuery({ queryKey: ["triggers"], queryFn: api.triggers }).data ?? [];
  const allPaused = useQuery({ queryKey: ["triggers", "paused"], queryFn: api.triggersPaused }).data;
  const { b, resume } = useBudget();
  const lost = status.errorUpdatedAt > status.dataUpdatedAt;
  const back = useBack(lost);
  const backStays = useStays(back, 220);

  const asked = new Set(rows.flatMap((row) => (row.open && row.stop?.sign_in_at) || []));
  const paused = triggers.filter((it) => it.kind !== "condition" && it.paused_by_restore).length;
  const troubles = [
    ...(feishu?.configured && !feishu.running && feishu.last_error ? [{ text: t`飞书没连上：${feishu.last_error}`, href: "/settings?section=feishu" }] : []),
    ...nodes.filter((n) => n.Status === "online").flatMap((n) => (n.Harnesses ?? []).filter((h) => !harnessUsable(h) && h.Status !== "missing" && !(needsAuth(h) && asked.has(`${n.ID} ${h.Harness}`))).map((h) => ({
      text: wrong(HARNESS_DISPLAY[h.Harness]?.label ?? harnessDisplayName(h.Harness), n.Name, h),
      href: `/nodes/${encodeURIComponent(n.ID)}`,
    }))),
    ...(allPaused ? [{ text: t`定时任务全部暂停着`, href: "/automations" }] : []),
    ...(paused ? [{ text: t`有 ${paused} 个定时任务等你恢复`, href: "/automations" }] : []),
  ];
  const [trouble] = troubles;
  const alarm = <Icon name="shield" />;

  const all = [
    lost && (
      <Banner key="lost" icon={<Spin />} title={<b data-connection-lost role="status">{cutWords(status.dataUpdatedAt)}</b>} sub={t`正在做的不会停。话可以先写，连上再发。`}
        acts={<Button size="xs" onClick={() => {
          reconnectIfCut();
          void status.refetch();
        }}>{t`现在重连`}</Button>} />
    ),
    backStays && !lost && <div key="back" className="hm-gone" data-over={!back}><div className="companion-reconnect-banner" data-ok role="status"><span className="companion-reconnect-banner-left"><Icon name="check" /><b>{t`连上了`}</b></span></div></div>,
    st?.nodes_online === 0 && !lost && (
      <div key="none" data-no-device>
        <Banner icon={<Icon name="monitor" />}
          title={<b>{!st.nodes_total ? t`还没有接入设备` : st.nodes_total === 1 ? t`设备 ${nodes[0]?.Name ?? ""} 断开了，正在等它回来` : t`设备都断开了，正在等它们回来`}</b>}
          sub={st.nodes_total ? t`话照样可以写。现在发的先留在这一页，有设备连上就交给它。` : t`活是在设备上做的，先到设备页接入一台。`}
          acts={<Go variant="secondary" to="/nodes" size="xs">{t`查看设备`}</Go>} />
      </div>
    ),
    b?.paused && (
      <div key="budget" data-budget-paused>
        <Banner role="alert" icon={alarm} title={<b>{t`自动任务停着：${b.pause_reason ?? ""}`}</b>}
          sub={resume.isError ? resume.error.message : t`定时任务和事项的自动推进都在等，你自己发的照常处理。明天自动恢复；现在恢复的话，再花满一个上限会再停。`}
          acts={<>
            <Button variant="primary" size="xs" disabled={resume.isPending} onClick={() => resume.mutate()}>{resume.isPending && <Spin />}{t`恢复自动任务`}</Button>
            <Button variant="ghost" size="xs" onClick={() => navigate("/telemetry")}>{t`调整上限`}</Button>
          </>} />
      </div>
    ),
    trouble && (
      <button key="trouble" type="button" data-trouble className="hm-trouble" onClick={() => navigate(trouble.href)}>
        {alarm}<span className="ell">{trouble.text}</span>
        {troubles.length > 1 && <span className="hm-sub">{t`还有 ${troubles.length - 1} 处`}</span>}
        <Icon name="chev" className="xs" />
      </button>
    ),
  ].filter(Boolean);
  return all.length ? <div className="hm-banner">{all}</div> : null;
}
