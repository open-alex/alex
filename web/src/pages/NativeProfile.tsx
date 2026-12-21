import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type NativeSource } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardHeader, CardContent } from "@/components/affect/card-clean";
import { Switch } from "@/components/affect/switch-clean";
import { field } from "@/components/MissionActions";
import { Network } from "lucide-react";
const key = ["nativeProfile"];
const sourceKey = (s: NativeSource) => s.Node + "/" + s.Query.Source;
const title = (tag: string) => (tag === "cc" ? "Claude Code" : "Codex");
const status: Record<string, string> = {
  running: "各节点分析中",
  done: "已汇总",
  partial: "部分完成",
  interrupted: "中断待续",
  stopped: "已停止",
};
const hint = "text-[12px] text-[var(--ink-3)] leading-relaxed";
export function NativeProfile() {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: key,
    queryFn: api.nativeProfile,
    retry: false,
    gcTime: 0,
    refetchInterval: (q) => (q.state.data?.Status === "running" ? 1500 : false),
  });
  const [days, setDays] = useState(90);
  const [choose, setChoose] = useState<NativeSource[] | null>(null);
  const [automatic, setAutomatic] = useState(false);
  const [review, setReview] = useState(false);
  const [a, setA] = useState("");
  const [b, setB] = useState("");
  const [fix, setFix] = useState<{ key: string; text: string }>();
  const [more, setMore] = useState(false);
  const job = q.data;
  const running = job?.Status === "running";
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const online = (nodes.data || []).filter((n) => n.Status === "online");
  const names = new Map((nodes.data || []).map((n) => [n.ID, n.Name]));
  const preview = useMutation({
    mutationFn: api.previewNative,
    onSuccess: (r) => {
      setChoose(r.Sources || []);
      setReview(false);
      setAutomatic(false);
      setA(online[0]?.ID || "");
      setB(online[1]?.ID || "");
    },
  });
  const change = useMutation({
    mutationFn: api.updateNative,
    onSuccess: (r) => {
      setChoose(null);
      setFix(undefined);
      qc.setQueryData(key, r);
    },
  });
  const pending = preview.isPending || change.isPending;
  const rows = choose || job?.Sources || [];
  const valid = rows.filter(
    (s) => s.Query.Projects?.length && !s.Inventory.Problem,
  );
  const act = (Action: string, Key = "") =>
    change.mutate({ Action, Key, Revision: job?.Revision ?? 0 });
  const submit = () =>
    change.mutate({
      Action: "run",
      Revision: job?.Revision ?? 0,
      Days: days,
      Automatic: automatic,
      Sources: valid.map((s) => ({ Node: s.Node, Query: s.Query })),
      Reviewers: review
        ? [
            { Node: a, Harness: "codex" },
            { Node: b, Harness: "cc" },
          ]
        : [],
    });
  const rowTitle = (x: string) => {
    const [n, k] = x.split("/");
    return (names.get(n) || n) + " · " + title(k);
  };
  function select(s: NativeSource, Projects: string[]) {
    setChoose(
      rows.map((row) =>
        row === s ? { ...row, Query: { ...row.Query, Projects } } : row,
      ),
    );
  }
  const verdicts = job?.Receipts || [];
  const findings = job?.Findings || [];
  const active = findings.filter((x) => job?.Decisions?.[x.Key] !== "reject");
  return (
    <Card>
      <CardHeader
        title="跨节点画像"
        icon={<Network className="size-4" />}
        description="从各设备的 Codex 和 Claude Code 原生会话中归纳长期偏好、工具与近期关注。"
      />
      <CardContent className="min-w-0 space-y-3 text-[13px]">
        <div className="flex flex-wrap items-center gap-2">
          <select
            className={field + " !w-auto"}
            aria-label="画像时间范围"
            value={days}
            disabled={running || pending}
            onChange={(e) => {
              setDays(+e.target.value);
              setChoose(null);
            }}
          >
            {[7, 30, 90, 180, 365].map((n) => (
              <option key={n} value={n}>
                最近 {n} 天
              </option>
            ))}
          </select>
          <Button
            size="sm"
            disabled={!job || pending || running}
            onClick={() => preview.mutate(days)}
          >
            {preview.isPending ? "正在清点…" : "清点各节点"}
          </Button>
          {!!job?.Sources?.length && !choose && !running && (
            <Button
              size="sm"
              variant="secondary"
              disabled={pending}
              onClick={() => act("refresh")}
            >
              增量更新
            </Button>
          )}
        </div>
        <p className={hint}>
          只读当前节点系统用户的交互记录。排除脚本、子代理、引用与敏感文本。清点仅返回目录标签与计数，原文保留在来源机器。
        </p>
        {(change.error || q.error || preview.error) && (
          <p role="alert">
            {(change.error || q.error || preview.error)?.message}
          </p>
        )}
        {job?.ID && !choose && (
          <div className="flex flex-wrap items-center gap-2">
            <strong>{status[job.Status] || job.Status}</strong>
            <span className={hint}>
              {job.Days} 天 · {job.Automatic ? "每日增量" : "单次任务"} ·{" "}
              {new Date(job.At).toLocaleString()}
            </span>
            {["partial", "interrupted"].includes(job.Status) && (
              <Button
                size="sm"
                variant="secondary"
                disabled={pending}
                onClick={() => act("retry")}
              >
                补读缺失来源
              </Button>
            )}
          </div>
        )}
        {rows.map((s) => {
          const inv = s.Inventory;
          const list = inv.Projects || [];
          const selected = s.Query.Projects || [];
          return (
            <div
              key={sourceKey(s)}
              className="border-t border-[var(--hairline)] pt-2"
            >
              <div className="flex items-center gap-2 flex-wrap">
                {choose && (
                  <input
                    type="checkbox"
                    aria-label={"选择 " + s.Name + " " + title(s.Query.Source)}
                    checked={!!selected.length}
                    disabled={!list.length || !!inv.Problem}
                    onChange={(e) =>
                      select(s, e.target.checked ? list.map((p) => p.ID) : [])
                    }
                  />
                )}
                <strong className="break-all">
                  {s.Name} · {title(s.Query.Source)}
                </strong>
                {!choose && (
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={pending}
                    onClick={() => act("revoke", sourceKey(s))}
                  >
                    撤销来源
                  </Button>
                )}
              </div>
              <p className={hint}>
                {inv.Problem ||
                  (inv.Files === 0
                    ? "暂无会话文件"
                    : inv.Files +
                      " 个文件 · " +
                      inv.Sessions +
                      " 个会话 · 已跳过 " +
                      inv.Skipped +
                      " 个" +
                      (choose ? "" : " · 复用 " + inv.Reused + " 个"))}
              </p>
              {list.length > 0 && choose && (
                <details>
                  <summary className="cursor-pointer">
                    本机用户 {s.Query.Account.slice(0, 8)} · 已选{" "}
                    {selected.length}/{list.length} 个目录
                  </summary>
                  <div className="max-h-48 overflow-auto">
                    {list.map((p) => (
                      <label className="flex gap-2 py-1 break-all" key={p.ID}>
                        <input
                          type="checkbox"
                          checked={selected.includes(p.ID)}
                          onChange={(e) =>
                            select(
                              s,
                              e.target.checked
                                ? [...selected, p.ID]
                                : selected.filter((k) => k !== p.ID),
                            )
                          }
                        />
                        {p.Name} · {p.ID.slice(0, 6)} · {p.Sessions} 个会话
                      </label>
                    ))}
                  </div>
                </details>
              )}
            </div>
          );
        })}
        {choose && (
          <>
            <Switch
              label="每日增量分析"
              checked={automatic}
              onChange={(e) => setAutomatic(e.target.checked)}
              description="仅更新所选范围，不自动付费。经双模型一致确认的近期关注，会在档案已共用时作为补充。"
            />
            <Switch
              label="双模型独立复核"
              checked={review}
              onChange={(e) => setReview(e.target.checked)}
              description="两台设备分别调用一次默认模型，最多两次，可能消耗订阅额度。仅提供固定话题编号、次数和时间跨度，不发送对话或路径。"
            />
            {review && (
              <>
                {(["codex", "cc"] as const).map((k, i) => (
                  <label className="block" key={k}>
                    {title(k)} · {i ? "复核" : "初判"}
                    <select
                      className={field}
                      value={i ? b : a}
                      onChange={(e) =>
                        i ? setB(e.target.value) : setA(e.target.value)
                      }
                    >
                      {online.map((n) => (
                        <option value={n.ID} key={n.ID}>
                          {n.Name}
                        </option>
                      ))}
                    </select>
                  </label>
                ))}
                {(!a || !b || a === b) && (
                  <p role="alert">需要两台不同的在线节点</p>
                )}
              </>
            )}
            <p className={hint}>
              本次范围将替换之前的来源。仅选择本人独占的系统账号和可共同分析的目录。模型费用取决于节点当前服务商，未确认复核时调用为零。
            </p>
            <div className="flex flex-wrap gap-2">
              <Button
                size="sm"
                disabled={
                  pending || !valid.length || (review && (!a || !b || a === b))
                }
                onClick={submit}
              >
                {review ? "授权分析及双模型复核" : "授权本机分析"}
              </Button>
              <Button
                size="sm"
                variant="secondary"
                onClick={() => setChoose(null)}
              >
                取消
              </Button>
            </div>
          </>
        )}
        {!choose && job?.ID && (
          <>
            {verdicts.length > 0 && (
              <div className="space-y-2">
                <strong>
                  {job.Reviewed
                    ? "已核实两个不同模型"
                    : "未取得两种独立模型的有效回执"}
                </strong>
                {verdicts.map((v) => (
                  <p className={hint + " break-all"} key={v.Harness}>
                    {names.get(v.Node) || v.Node} · {title(v.Harness)} ·{" "}
                    {v.Result.Problem || v.Result.Model} ·{" "}
                    {v.Reused
                      ? "复用原回执"
                      : v.Result.Input +
                        " 输入 / " +
                        v.Result.Output +
                        " 输出 token"}
                  </p>
                ))}
              </div>
            )}
            {!running && (
              <>
                <p className={hint}>
                  推断仅供核对。固定后按个人档案共用范围引用，手填内容优先。撤权或遗忘后停止引用。
                  {job.Changed?.length ?? 0} 项变化。
                </p>
                {!active.length && <p>暂无符合条件的画像建议。</p>}
                {active.slice(0, more ? active.length : 6).map((f) => (
                  <article
                    className="space-y-1 border-t border-[var(--hairline)] pt-2"
                    key={f.Key}
                  >
                    <strong>{job.Corrections?.[f.Key] || f.Label}</strong>
                    {job.Corrections?.[f.Key] && (
                      <p className={hint}>本人更正 · 原建议为{f.Label}</p>
                    )}
                    {fix?.key === f.Key && (
                      <div className="space-y-2">
                        <input
                          className={field}
                          aria-label="更正画像内容"
                          value={fix.text}
                          maxLength={200}
                          onChange={(e) =>
                            setFix({ ...fix, text: e.target.value })
                          }
                        />
                        <Button
                          size="sm"
                          disabled={pending || !fix.text.trim()}
                          onClick={() =>
                            change.mutate({
                              Action: "correct",
                              Key: f.Key,
                              Text: fix.text,
                              Revision: job.Revision,
                            })
                          }
                        >
                          确认更正并固定
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          onClick={() => setFix(undefined)}
                        >
                          取消更正
                        </Button>
                      </div>
                    )}
                    <p className={hint}>
                      {f.Kind} · {f.Grade} · {f.Sessions} 个独立会话 · 支持{" "}
                      {f.Support} / 反对 {f.Against}
                      {job.Reviewed
                        ? verdicts.every((v) =>
                            v.Result.Accepted?.includes(f.Key),
                          )
                          ? " · 双方认可"
                          : " · 未一致认可"
                        : ""}
                      {job.Changed?.includes(f.Key) ? " · 有变化" : ""}
                    </p>
                    <details>
                      <summary className="cursor-pointer">查看来源记录</summary>
                      {f.Samples.map((s, i) => (
                        <p key={i} className={hint + " break-all"}>
                          {rowTitle(s.Scope)} ·{" "}
                          {new Date(s.At * 1000).toLocaleDateString()} ·{" "}
                          {s.Against ? "反对" : "支持"} · 会话 {s.Session} 第{" "}
                          {s.Line} 行
                        </p>
                      ))}
                    </details>
                    <div className="flex flex-wrap gap-1">
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={pending}
                        onClick={() =>
                          setFix({
                            key: f.Key,
                            text: job.Corrections?.[f.Key] || f.Label,
                          })
                        }
                      >
                        更正
                      </Button>
                      {job.Decisions?.[f.Key] === "pin" ? (
                        <Button
                          variant="secondary"
                          size="sm"
                          disabled={pending}
                          onClick={() => act("undo", f.Key)}
                        >
                          取消固定
                        </Button>
                      ) : (
                        <Button
                          variant="secondary"
                          size="sm"
                          disabled={pending || f.Conflict}
                          onClick={() => act("pin", f.Key)}
                        >
                          固定到画像
                        </Button>
                      )}
                      <Button
                        variant="ghost"
                        size="sm"
                        disabled={pending}
                        onClick={() => act("reject", f.Key)}
                      >
                        拒绝
                      </Button>
                      <Button
                        variant="ghost"
                        size="sm"
                        disabled={pending}
                        onClick={() => act("forget", f.Key)}
                      >
                        遗忘此项
                      </Button>
                    </div>
                  </article>
                ))}
                {active.length > 6 && (
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={() => setMore(!more)}
                  >
                    {more ? "收起" : "显示全部 " + active.length + " 项"}
                  </Button>
                )}
                {findings
                  .filter((f) => job.Decisions?.[f.Key] === "reject")
                  .map((f) => (
                    <div key={f.Key}>
                      {f.Label} · 已拒绝{" "}
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => act("undo", f.Key)}
                      >
                        撤销拒绝
                      </Button>
                    </div>
                  ))}
              </>
            )}
            <Button
              size="sm"
              variant="secondary"
              disabled={pending}
              onClick={() => {
                if (
                  confirm(
                    "停止分析并清除汇总及选择记录？原生会话和手填档案保留。",
                  )
                )
                  act("clear");
              }}
            >
              停止并清除画像分析
            </Button>
          </>
        )}
      </CardContent>
    </Card>
  );
}
