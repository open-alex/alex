import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type NativeSource } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Link } from "wouter";
import { Switch } from "@/components/affect/switch-clean";
import { field } from "@/components/MissionActions";

const key = ["nativeProfile"];
const sourceKey = (s: NativeSource) => s.Node + "/" + s.Query.Source;
const title = (tag: string) => (tag === "cc" ? "Claude Code" : "Codex");
const status: Record<string, string> = {
  running: "各设备分析中",
  done: "已汇总",
  partial: "部分完成",
  interrupted: "中断待续",
  stopped: "已停止",
};
const hint = "text-[12px] text-[var(--ink-3)] leading-relaxed";
export function ProfileSources({ dirty }: { dirty: boolean }) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: key,
    queryFn: api.nativeProfile,
    retry: false,
    gcTime: 0,
    refetchInterval: (q) => (q.state.data?.Status === "running" ? 1500 : false),
  });
  const [regenerate, setRegenerate] = useState(false);
  const [browse, setBrowse] = useState(false);
  const [filter, setFilter] = useState("");
  const [limit, setLimit] = useState(12);
  const sessions = useQuery({
    queryKey: ["profileSessions", q.data?.Revision],
    queryFn: () => api.profileSessions(q.data!.Revision),
    enabled: browse && !!q.data?.ID && q.data.Status !== "running",
    retry: false,
    gcTime: 0,
  });
  const [expanded, setExpanded] = useState(false);
  const statements = useQuery({
    queryKey: ["sessionProfile"],
    queryFn: api.sessionProfile,
    retry: false,
    gcTime: 0,
  });
  const include = useMutation({
    mutationFn: (enabled: boolean) => api.generateProfile(enabled),
    onSuccess: async (r) => {
      qc.setQueryData(["sessionProfile"], r);
      await qc.invalidateQueries({ queryKey: ["personalSettings"] });
    },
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
  useEffect(() => {
    if (job?.Revision && !running)
      void qc.invalidateQueries({ queryKey: ["personalSettings"] });
  }, [job?.Revision, job?.ID, running, qc]);
  const count =
    job?.Sources?.reduce((total, row) => total + row.Inventory.Sessions, 0) ??
    0;
  const hasSources = !!job?.Sources?.length;

  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const online = (nodes.data || []).filter((n) => n.Status === "online");
  const names = new Map((nodes.data || []).map((n) => [n.ID, n.Name]));
  const available = (k: string) =>
    online.filter((n) =>
      n.Harnesses?.some((h) => h.Harness === k && h.Status === "ready"),
    );
  const choices = (k: string, except = "") => {
    const failed = job?.Receipts?.find(
      (r) => r.Harness === k && r.Result.Problem,
    )?.Node;
    const proven = job?.LastVerified?.find((r) => r.Harness === k)?.Node;
    const priority = (n: (typeof online)[number]) =>
      n.ID === failed ? 3 : n.ID === proven ? 0 : n.Name === "local" ? 1 : 2;
    return available(k)
      .filter((n) => n.ID !== except)
      .sort((x, y) => priority(x) - priority(y));
  };
  function selectModels() {
    const primary = choices("codex").find((n) => choices("cc", n.ID).length);
    const verifier = choices("cc", primary?.ID)[0];
    setA(primary?.ID || "");
    setB(verifier?.ID || "");
    return !!primary && !!verifier;
  }
  const validModels =
    !!a &&
    !!b &&
    a !== b &&
    available("codex").some((n) => n.ID === a) &&
    available("cc").some((n) => n.ID === b);
  const failedModel = job?.Receipts?.find((r) => r.Result.Problem);
  const preview = useMutation({
    mutationFn: api.previewNative,
    onSuccess: (r) => {
      setChoose(r.Sources || []);
      setReview(false);
      setAutomatic(false);
      selectModels();
    },
  });
  const change = useMutation({
    mutationFn: api.updateNative,
    onSuccess: (r) => {
      setChoose(null);
      setRegenerate(false);
      setBrowse(false);
      setReview(false);
      setFix(undefined);
      qc.setQueryData(key, r);
    },
  });
  const pending =
    dirty || preview.isPending || change.isPending || include.isPending;
  const rows = choose || job?.Sources || [];
  const valid = rows.filter(
    (s) => s.Query.Projects?.length && !s.Inventory.Problem,
  );
  const act = (Action: string, Key = "") =>
    change.mutate({ Action, Key, Revision: job?.Revision ?? 0 });
  const submit = () =>
    change.mutate({
      Action: regenerate ? "regenerate" : "run",
      Revision: job?.Revision ?? 0,
      Days: days,
      Automatic: automatic,
      Sources: regenerate
        ? []
        : valid.map((s) => ({ Node: s.Node, Query: s.Query })),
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
  const matches = (sessions.data ?? []).filter((r) =>
    [
      rowTitle(r.Source),
      r.ID,
      r.Project,
      ...(r.Matches ?? []).map((m) => m.Label),
    ]
      .join(" ")
      .toLowerCase()
      .includes(filter.trim().toLowerCase()),
  );
  const verdicts = job?.Receipts || [];
  const findings = job?.Findings || [];
  const active = findings.filter((x) => job?.Decisions?.[x.Key] !== "reject");
  return (
    <section className="min-w-0 space-y-2 text-[13px]">
      <div className="flex flex-wrap items-center gap-2">
        <Button
          size="sm"
          variant="primary"
          disabled={pending || running || !job}
          onClick={() => {
            if (hasSources) {
              setRegenerate(!regenerate);
              setChoose(null);
              setBrowse(false);
              setExpanded(false);
              setReview(selectModels());
            } else {
              setExpanded(true);
              preview.mutate(days);
            }
          }}
        >
          {running ? "正在生成…" : hasSources ? "重新生成画像" : "生成画像"}
        </Button>
        {job?.ThreadID && (
          <Link
            className="underline underline-offset-4"
            href={"/c/" + job.ThreadID}
          >
            查看生成会话
          </Link>
        )}
        {hasSources && !running && (
          <button
            type="button"
            className="cursor-pointer underline underline-offset-4"
            aria-expanded={browse}
            onClick={() => {
              setBrowse(!browse);
              setFilter("");
              setLimit(12);
              setExpanded(false);
              setRegenerate(false);
              setChoose(null);
            }}
          >
            {browse ? "收起会话" : "来源会话"}
          </button>
        )}
        <button
          type="button"
          className="cursor-pointer text-[13px] underline underline-offset-4"
          aria-expanded={expanded}
          onClick={() => {
            setExpanded(!expanded);
            setBrowse(false);
            setRegenerate(false);
            setChoose(null);
          }}
        >
          {expanded ? "收起来源" : "来源与更新记录"}
        </button>
      </div>
      <p className={hint}>
        {dirty
          ? "请先保存或撤销手动修改。"
          : running
            ? "正在读取会话或提炼摘要，完成后自动更新此档案。"
            : hasSources
              ? (job?.Status === "partial" ? "部分完成 · " : "") +
                count +
                " 个会话 · " +
                (job?.Reviewed
                  ? "双模型提炼 · "
                  : job?.MaterialCount
                    ? "复核未完成 · "
                    : "本地规则 · ") +
                new Date(job!.At).toLocaleString() +
                " 更新"
              : "可从已授权的 Codex 和 Claude Code 会话整理偏好、关注方向与工具。"}
      </p>
      {job?.Status === "partial" &&
        !!job.Reviewers?.length &&
        !job.Reviewed && (
          <p role="alert" className="text-[13px] text-[var(--ink-2)]">
            {failedModel
              ? (names.get(failedModel.Node) || failedModel.Node) +
                " · " +
                title(failedModel.Harness) +
                " · " +
                failedModel.Result.Problem
              : "未取得两种不同模型认可且证据充分的摘要"}
            。未写入本次推断。请检查来源或更换设备后重新生成。
          </p>
        )}
      {(change.error || q.error || preview.error || include.error) && (
        <p role="alert">
          {job?.Status === "partial" &&
            !!job.Reviewers?.length &&
            !job.Reviewed && (
              <p role="alert" className="text-[13px] text-[var(--ink-2)]">
                {failedModel
                  ? (names.get(failedModel.Node) || failedModel.Node) +
                    " · " +
                    title(failedModel.Harness) +
                    " · " +
                    failedModel.Result.Problem
                  : "未取得两种不同模型认可且证据充分的摘要"}
                。未写入本次推断。请检查来源或更换设备后重新生成。
              </p>
            )}
          {(change.error || q.error || preview.error || include.error)?.message}
        </p>
      )}
      {browse && !running && (
        <section
          aria-label="来源会话"
          className="space-y-2 rounded-lg bg-[var(--fill)] p-3"
        >
          <input
            type="search"
            aria-label="搜索来源会话"
            value={filter}
            placeholder="搜索设备、项目、主题或会话编号"
            className={field}
            onChange={(e) => {
              setFilter(e.target.value);
              setLimit(12);
            }}
          />
          {sessions.isLoading ? (
            <p>正在加载会话…</p>
          ) : sessions.isError ? (
            <p role="alert">{sessions.error.message}</p>
          ) : (
            <>
              <p className={hint}>
                列出 {matches.length} 个会话 ·{" "}
                {matches.filter((r) => r.Matches?.length).length}{" "}
                个有主题记录。只显示摘要和位置，原文留在设备上。
              </p>
              <div className="max-h-80 overflow-y-auto">
                {matches.slice(0, limit).map((r) => (
                  <details
                    key={r.Source + r.ID}
                    className="break-words border-t border-[var(--hairline)] py-2"
                  >
                    <summary className="cursor-pointer">
                      <strong>{r.Project || "未命名范围"}</strong> ·{" "}
                      {rowTitle(r.Source)} ·{" "}
                      {new Date(r.At * 1000).toLocaleDateString()}
                      <div className={hint}>
                        {[
                          ...new Set(
                            (r.Matches ?? [])
                              .filter((m) => m.Cited)
                              .map((m) => m.Label),
                          ),
                        ].join(" · ") ||
                          [
                            ...new Set((r.Matches ?? []).map((m) => m.Label)),
                          ].join(" · ") ||
                          "未采纳主题"}
                      </div>
                    </summary>
                    <p className={hint + " break-all"}>
                      会话 {r.ID} · {r.Turns} 条有效输入
                    </p>
                    {r.Matches?.map((m, i) => (
                      <p className={hint} key={i}>
                        {new Date(m.At * 1000).toLocaleString()} · 第 {m.Line}{" "}
                        行 ·{" "}
                        {m.Cited ? "摘要依据" : m.Against ? "反对" : "主题命中"}{" "}
                        · {m.Label}
                      </p>
                    ))}
                  </details>
                ))}
                {matches.length > limit && (
                  <button
                    type="button"
                    className="underline"
                    onClick={() => setLimit(limit + 25)}
                  >
                    查看更多会话
                  </button>
                )}
              </div>
            </>
          )}
        </section>
      )}
      {(expanded || regenerate) && (
        <div className="min-w-0 space-y-3 rounded-lg bg-[var(--fill)] p-3">
          {regenerate ? (
            <p className="m-0">
              重新读取已授权的 {job?.Sources?.length} 个来源，最近 {job?.Days}{" "}
              天。跳过缓存，保留手填、固定和已排除的内容。
            </p>
          ) : (
            <>
              <Link
                className="text-[13px] underline underline-offset-4"
                href="/knowledge"
              >
                管理知识库中的偏好候选
              </Link>
              <Switch
                label="同时整理 Alex 本人对话"
                checked={!!statements.data?.enabled}
                disabled={!statements.data || pending || running}
                description="开启后，你在对话里说到称呼或长期偏好，Alex 会照你的原话记进档案，并当场告诉你。关闭后移除这样记下的内容，保留手动修改。"
                onChange={(e) => include.mutate(e.target.checked)}
              />
              {statements.data?.enabled && !!statements.data.facts.length && (
                <details>
                  <summary className="cursor-pointer">本人自述来源</summary>
                  {statements.data.facts.map((f, i) => (
                    <p key={i} className="break-all">
                      {f.text} · <Link href={"/c/" + f.thread}>查看原对话</Link>
                    </p>
                  ))}
                </details>
              )}
              <div className="flex flex-wrap items-center gap-2">
                <select
                  className={field + " !w-auto"}
                  aria-label="会话时间范围"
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
                  {preview.isPending ? "正在清点…" : "选择会话来源"}
                </Button>
              </div>
              <p className={hint}>
                只读当前设备系统用户的交互记录。排除脚本、子代理、引用与敏感文本。清点仅返回目录标签与计数，选择真实模型时才会传出筛选脱敏的本人发言。
              </p>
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
                          aria-label={
                            "选择 " + s.Name + " " + title(s.Query.Source)
                          }
                          checked={!!selected.length}
                          disabled={!list.length || !!inv.Problem}
                          onChange={(e) =>
                            select(
                              s,
                              e.target.checked ? list.map((p) => p.ID) : [],
                            )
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
                          设备账号 {s.Query.Account.slice(0, 8)} · 已选{" "}
                          {selected.length}/{list.length} 个目录
                        </summary>
                        <div className="max-h-48 overflow-auto">
                          {list.map((p) => (
                            <label
                              className="flex gap-2 py-1 break-all"
                              key={p.ID}
                            >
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
                              {p.Name} · {p.ID.slice(0, 6)} · {p.Sessions}{" "}
                              个会话
                            </label>
                          ))}
                        </div>
                      </details>
                    )}
                  </div>
                );
              })}
            </>
          )}
          {(choose || regenerate) && (
            <>
              {!regenerate && (
                <Switch
                  label="每天更新个人档案"
                  checked={automatic}
                  onChange={(e) => setAutomatic(e.target.checked)}
                  description="按已选来源在本机增量整理，不自动付费。"
                />
              )}
              <Switch
                label="使用真实模型提炼和复核"
                checked={review}
                onChange={(e) => setReview(e.target.checked)}
                description="本次把筛选脱敏的本人发言发送给两台设备的模型服务商，消耗订阅额度。摘要和证据位置保存到 Alex，不保存发言原文。"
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
                        <option value="">选择可用设备</option>
                        {available(k).map((n) => (
                          <option value={n.ID} key={n.ID}>
                            {n.Name} ·{" "}
                            {n.Harnesses?.find((h) => h.Harness === k)
                              ?.Capabilities?.catalog?.default_model ||
                              "默认模型"}
                            {job?.LastVerified?.some(
                              (r) => r.Node === n.ID && r.Harness === k,
                            )
                              ? " · 上次成功"
                              : ""}
                          </option>
                        ))}
                      </select>
                    </label>
                  ))}
                  {!validModels && (
                    <p role="alert">需要两台不同且执行器可用的在线设备</p>
                  )}
                </>
              )}
              {!regenerate && (
                <p className={hint}>
                  本次范围将替换之前的来源。仅选择本人独占的系统账号和可共同分析的目录。模型费用取决于设备当前服务商，未确认复核时调用为零。
                </p>
              )}
              <div className="flex flex-wrap gap-2">
                <Button
                  size="sm"
                  disabled={
                    pending ||
                    (!regenerate && !valid.length) ||
                    (review && !validModels)
                  }
                  onClick={submit}
                >
                  {review
                    ? "确认使用模型生成"
                    : regenerate
                      ? "仅本地重算"
                      : "确认并更新档案"}
                </Button>
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => {
                    setChoose(null);
                    setRegenerate(false);
                  }}
                >
                  取消
                </Button>
              </div>
            </>
          )}
          {!regenerate && !choose && job?.ID && (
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
                    {job.Summaries?.length
                      ? "双模型摘要和已固定项优先写入档案。其余主题仅供核对。"
                      : "仅将有多次支持的长期偏好和最多四项近期关注写入档案。工具提及需本人核对。"}
                    {job.Changed?.length ?? 0} 项变化。
                  </p>
                  {!active.length && <p>暂无符合条件的会话内容。</p>}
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
                            aria-label="更正档案内容"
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
                        {job.Summaries?.some((m) => m.Key === f.Key)
                          ? "模型摘要 · "
                          : ""}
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
                        <summary className="cursor-pointer">
                          查看来源记录
                        </summary>
                        {f.Samples.map((s, i) => (
                          <p key={i} className={hint + " break-all"}>
                            {rowTitle(s.Scope)} ·{" "}
                            {new Date(s.At * 1000).toLocaleDateString()} ·{" "}
                            {s.Against ? "反对" : "支持"} · 会话 {s.Session} 第{" "}
                            {s.Line} 行
                          </p>
                        ))}
                        <button
                          type="button"
                          className="underline"
                          onClick={() => {
                            setFilter(f.Label);
                            setLimit(12);
                            setExpanded(false);
                            setBrowse(true);
                          }}
                        >
                          筛选相关会话
                        </button>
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
                            固定到档案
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
                      "清除自动汇总的原生会话内容并停止更新？原生会话和手填内容保留。",
                    )
                  )
                    act("clear");
                }}
              >
                清除会话生成内容
              </Button>
            </>
          )}
        </div>
      )}
    </section>
  );
}
