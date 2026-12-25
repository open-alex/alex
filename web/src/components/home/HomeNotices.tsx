import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { AlertTriangle, ChevronRight, ServerOff } from "lucide-react";
import { Link } from "wouter";
import { api, type NodeHarness } from "@/api/client";
import { BudgetNotice } from "@/components/BudgetNotice";
import { HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { harnessDisplayName, harnessUsable } from "@/components/models/modelUtils";

/** 哪台设备上的哪个执行器怎么了，写成一句话。 */
function wrong(name: string, node: string, h: NodeHarness) {
  const at = [h.Status, h.Health?.state];
  if (at.includes("stuck")) return t`${node} 上的 ${name} 启动后没有反应`;
  if (at.includes("needs_auth")) return t`${node} 上的 ${name} 还没有登录`;
  if (at.includes("rate_limited")) return t`${node} 上的 ${name} 被限流了，过一会儿再用`;
  return t`${node} 上的 ${name} 现在用不了`;
}

/** 顶上的几行，没有事就什么都没有：没有设备、自动任务停着、设备或渠道出了问题。 */
export function HomeNotices() {
  const st = useQuery({ queryKey: ["status"], queryFn: api.status }).data;
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data ?? [];
  const feishu = useQuery({ queryKey: ["feishuStatus"], queryFn: api.feishuStatus }).data;
  const triggers = useQuery({ queryKey: ["triggers"], queryFn: api.triggers }).data ?? [];

  const paused = triggers.filter((it) => it.kind !== "condition" && it.paused_by_restore).length;
  const troubles = [
    ...(feishu?.configured && !feishu.running && feishu.last_error ? [{ text: t`飞书没连上：${feishu.last_error}`, href: "/channels" }] : []),
    ...nodes.filter((n) => n.Status === "online").flatMap((n) => (n.Harnesses ?? []).filter((h) => !harnessUsable(h) && h.Status !== "missing").map((h) => ({
      text: wrong(HARNESS_DISPLAY[h.Harness]?.label ?? harnessDisplayName(h.Harness), n.Name, h),
      href: `/nodes/${encodeURIComponent(n.ID)}`,
    }))),
    ...(paused ? [{ text: t`有 ${paused} 个定时任务等你恢复`, href: "/automations" }] : []),
  ];
  const [trouble] = troubles;
  const none = st?.nodes_online === 0;
  return (
    <div className="flex shrink-0 flex-col px-5 empty:hidden max-md:px-3.5">
      <div className="mx-auto flex w-full max-w-[740px] flex-col gap-2 pt-2.5 empty:hidden">
        {none && (
          <div data-no-device className="alex-fade-in flex flex-wrap items-start gap-3 rounded-xl border border-[var(--border-strong)] bg-[var(--card)] px-4 py-3 text-[13px]">
            <ServerOff className="mt-0.5 size-4 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
            <div className="min-w-0 flex-1">
              <div className="font-semibold">
                {!st.nodes_total ? t`还没有接入设备` : st.nodes_total === 1 ? t`设备 ${nodes[0]?.Name ?? ""} 断开了，正在等它回来` : t`设备都断开了，正在等它们回来`}
              </div>
              <div className="mt-0.5 text-[12.5px] text-[var(--ink-2)]">
                {st.nodes_total ? t`话照样可以写。现在发的先留在这一页，有设备连上就交给它。` : t`活是在设备上做的，先到设备页接入一台。`}
              </div>
            </div>
            <Link href="/nodes" className="shrink-0 text-[12px] font-medium text-[var(--working-fg)] no-underline hover:underline">{t`查看设备`}</Link>
          </div>
        )}
        <BudgetNotice />
        {trouble && (
          <Link href={trouble.href} data-trouble className="alex-fade-in flex min-w-0 items-center gap-2 rounded-[8px] px-2 py-1 text-[12.5px] text-[var(--ink-2)] no-underline transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink)] pointer-coarse:py-2.5">
            <AlertTriangle className="size-3.5 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
            <span className="min-w-0 truncate">{trouble.text}</span>
            {troubles.length > 1 && <span className="shrink-0 text-[var(--ink-3)]">{t`还有 ${troubles.length - 1} 处`}</span>}
            <ChevronRight className="ml-auto size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
          </Link>
        )}
      </div>
    </div>
  );
}
