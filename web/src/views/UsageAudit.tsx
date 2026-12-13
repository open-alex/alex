import { useState } from "react";
import type { UsageSummaryResponse } from "../api/client";
import { cacheSummary } from "../lib/cacheUsage";

type Row = UsageSummaryResponse["audit"][number];
const dimensions = [
  ["source", "工作来源"], ["project", "项目"], ["matter", "事项"],
  ["thread", "对话"], ["model", "工具与模型"], ["node", "设备"], ["error", "失败原因"],
];
const sourceNames: Record<string,string> = {
  "system:repo_profiler": "仓库自动分析", web: "网页", frontdesk: "总台",
};
const amount = (n: number) => n.toLocaleString("zh-CN");
const money = (n: number) => "$" + n.toFixed(4);
const duration = (n: number) => n < 1000 ? n+" 毫秒" : n<60000 ? (n/1000).toFixed(1)+" 秒" : (n/60000).toFixed(1)+" 分钟";
const label = (r: Row) => r.dimension==="source" ? sourceNames[r.label] ?? r.label : r.label;
function auditCost(r: Row) {
  return r.cost_missing === r.runs ? "待核实" : money(r.estimated_usd)+(r.cost_missing?" 起":"");
}

function Detail({row:r}:{row:Row}) {
  return <div className="space-y-1 rounded-lg bg-inset p-3 text-xs leading-5 text-ink-2">
    <p>运行 {r.runs} 次 · 成功 {r.succeeded} · 失败 {r.failed}（其中额度不足 {r.quota_failures}）· 已取消 {r.canceled} · 在途 {r.pending} · 结果未知 {r.unknown}</p>
    <p>输入 {amount(r.tokens_in)} · 输出 {amount(r.tokens_out)} · {cacheSummary(r,r.runs)}</p>
    <p>启动新会话 {r.cold} · 请求续接 {r.resume_requests} · 失效后重试 {r.cold_retries} · 未报告启动方式 {r.runs-r.cold-r.resume_requests} · 工具活动记录 {amount(r.tools)} 条</p>
    <p>运行时长 {r.measured_runs ? "合计 "+duration(r.run_ms)+"，中位数 "+duration(r.p50_ms)+"，85% 在 "+duration(r.p85_ms)+" 内结束，计入 "+r.measured_runs+" 次" : "暂无完整记录"}</p>
    <p>口径明确的估算 {auditCost(r)} · 上报合计 {r.cost_missing===r.runs&&!r.cost_usd?"未上报":money(r.cost_usd)}{r.uncertain_runs ? "（含可能重复的历史记录）" : ""}</p>
  </div>;
}

export function UsageAudit({rows}:{rows: Row[]}) {
  const [dimension, setDimension]=useState("source");
  const [query, search]=useState("");
  const [sort, order]=useState<"cost_usd"|"tokens_in"|"failed"|"run_ms"|"tools">("cost_usd");
  const [limit, expand]=useState(12);
  const total=rows.find(r=>r.dimension==="total");
  if (!total) return null;
  const items=rows.filter(r=>r.dimension===dimension && label(r).toLowerCase().includes(query.toLowerCase().trim())).sort((a,b)=>b[sort]-a[sort]);
  return <section className="ade-card space-y-3 p-4" aria-label="用量明细">
    <header className="flex flex-wrap items-center justify-between gap-2">
      <h2 className="text-sm font-semibold">算力用在哪里</h2>
      <span className="text-xs text-ink-2">同一运行只在每种分组中计一次 · 时间按运行开始统计</span>
    </header>
    <Detail row={total} />
    <div className="flex flex-wrap gap-2 text-xs">
      <select className="rounded-md border border-line bg-surface p-2" aria-label="用量分组" value={dimension} onChange={e=>{setDimension(e.target.value);expand(12);search("")}}>
        {dimensions.map(([key,title])=><option key={key} value={key}>{title}</option>)}
      </select>
      <input type="search" className="min-w-0 flex-1 rounded-md border border-line bg-surface p-2" aria-label="搜索用量" placeholder="查找名称" value={query} onChange={e=>{search(e.target.value);expand(12)}} />
      <select className="rounded-md border border-line bg-surface p-2" aria-label="用量排序" value={sort} onChange={e=>order(e.target.value as typeof sort)}>
        <option value="cost_usd">上报费用最高</option><option value="tokens_in">输入最多</option><option value="failed">失败最多</option><option value="run_ms">用时最长</option><option value="tools">工具活动最多</option>
      </select>
    </div>
    {!items.length&&<p className="text-sm text-ink-2">这个范围内没有匹配记录</p>}
    {items.slice(0,limit).map(r=><details key={r.dimension+r.id} className="border-t border-line pt-2 text-sm">
      <summary className="cursor-pointer break-words">{label(r)}　<small>{r.runs} 次 · 输入 {amount(r.tokens_in)} · 失败 {r.failed} · 估算 {auditCost(r)}</small></summary>
      <Detail row={r}/>
    </details>)}
    {items.length>limit&&<button className="text-xs text-accent" onClick={()=>expand(limit+24)}>显示更多（还剩 {items.length-limit} 项）</button>}
    <small className="block text-ink-3">上报合计不等于订阅账单。未上报的缓存读写不按零计算，工具活动条数不等于调用次数。并行运行的时长分别累计。</small>
  </section>;
}
