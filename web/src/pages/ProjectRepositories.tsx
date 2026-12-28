import { t } from "@lingui/core/macro";
import { useAvailability } from "@/components/models/availability";
import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "wouter";
import { Search, Sparkles } from "lucide-react";
import {
  api,
  type Project,
  type RepoSelection,
  type ProjectDraft,
  type RepositoryMapData,
  type SendChatPayload,
} from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Issue, field, small, stack } from "@/components/MissionActions";
import { newNumber } from "@/lib/composer";

type Props = {
  project?: Project;
  name: string;
  description: string;
  selected: RepoSelection[];
  update: (value: RepoSelection[]) => void;
  proposal?: ProjectDraft;
};
export function ProjectRepositories({
  project,
  name,
  description,
  selected,
  update,
  proposal,
}: Props) {
  const client = useQueryClient();
  const inventory = useQuery({
    queryKey: ["repositoryMap"],
    queryFn: api.repositoryMap,
    retry: false,
    gcTime: 0,
  });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const [q, setQ] = useState("");
  const [auto, setAuto] = useState(true);
  const [ask, setAsk] = useState(false);
  const [harness, setHarness] = useState("codex");
  const { blocked } = useAvailability(nodes.data ?? []);
  const data = inventory.data;
  const groups = data?.Groups ?? [];
  const [selectedNodes, setSelectedNodes] = useState<string[]>();
  const chosen =
    selectedNodes ??
    (data?.State.Nodes?.length
      ? data.State.Nodes.map((n) => n.Node)
      : (nodes.data?.filter((n) => n.Status === "online").map((n) => n.ID) ??
        []));
  const [scanOpen, setScanOpen] = useState(false);
  const scan = useMutation({
    mutationFn: () =>
      api.changeRepositoryMap({
        Action: "scan",
        Revision: data?.State.Revision ?? 0,
        Nodes: chosen,
        Automatic: data?.State.Automatic ?? false,
        UseSessions: data?.State.UseSessions ?? false,
      }),
    onSuccess: (res) => {
      setScanOpen(false);
      client.setQueryData(["repositoryMap"], res);
      advice.reset();
    },
  });
  const adviceInput = {
    Action: "suggest",
    Revision: data?.State.Revision,
    Project: project?.id,
    Name: name,
    Description: description,
    Repos: selected.map((r) => r.id),
  };
  const advice = useMutation({
    mutationFn: (input: typeof adviceInput) => api.suggestRepositories(input),
  });
  const canAuto =
    !!data &&
    !proposal &&
    (!project ||
      (project.name === name.trim() &&
        project.description === description.trim()));
  const autoEnabled = canAuto && auto;
  // 没等到回音，又按了一次的还是同一句，Alex 不会做两遍。
  const asked = useRef({ words: "", number: "" });
  const agent = useMutation({
    mutationFn: () => {
      const body: SendChatPayload = {
        permission_mode: "plan",
        project_recognition: data
          ? {
              automatic: autoEnabled,
              name: name.trim(),
              description: description.trim(),
              project_id: project?.id,
              project_revision: project?.revision,
              revision: data.State.Revision,
              repository_ids: selected.map((r) => r.id),
            }
          : undefined,
        harness,
        auto_route: false,
        prompt: t`请识别项目「${name.trim()}」的相关仓库并归纳依据。`,
      };
      const words = JSON.stringify(body);
      if (asked.current.words !== words) asked.current = { words, number: newNumber() };
      return api.sendChat({ ...body, external_msg_id: asked.current.number });
    },
    onSuccess: () => {
      asked.current = { words: "", number: "" };
      setAsk(false);
    },
  });
  const current = advice.variables;
  const candidates =
    current?.Name === name &&
    current?.Description === description &&
    current?.Revision === data?.State.Revision
      ? (advice.data?.Candidates ?? [])
      : [];
  const reasons = new Map(candidates.map((c) => [c.ID, c.Reasons]));
  const offered = groups
    .filter((g) =>
      [g.Name, g.Remote, ...g.Locations.map((l) => l.Name)]
        .join(" ")
        .toLowerCase()
        .includes(q.trim().toLowerCase()),
    )
    .sort((a, b) => Number(reasons.has(b.ID)) - Number(reasons.has(a.ID)));
  const names = groups.map((g) => g.Name);
  const alias = (g: NonNullable<RepositoryMapData["Groups"]>[number]) =>
    names.filter((n) => n === g.Name).length === 1
      ? g.Name
      : g.Name + "-" + g.ID.slice(0, 6);
  function choose(id: string, checked: boolean) {
    const g = groups.find((g) => g.ID === id);
    if (!checked) update(selected.filter((r) => r.id !== id));
    else if (g)
      update([
        ...selected,
        { id, alias: alias(g), primary: selected.length === 0 },
      ]);
  }
  function addSuggestions() {
    const next = [...selected];
    for (const g of groups)
      if (reasons.has(g.ID) && !next.some((r) => r.id === g.ID))
        next.push({
          id: g.ID,
          alias: alias(g),
          primary: false,
          reason: reasons.get(g.ID)?.slice(0, 3).join(" · ").slice(0, 480),
        });
    update(next);
  }
  const missing = selected.filter((r) => !groups.some((g) => g.ID === r.id));
  const patch = (id: string, changes: Partial<RepoSelection>) =>
    update(
      selected.map((r) =>
        r.id === id
          ? { ...r, ...changes }
          : changes.primary
            ? { ...r, primary: false }
            : r,
      ),
    );
  return (
    <section className="min-w-0 space-y-3 border-y border-[var(--hairline)] py-4">
      <div className="flex items-center justify-between gap-2">
        <strong>{t`关联仓库 · ${selected.length}`}</strong>
        <Button
          variant="secondary"
          size="sm"
          disabled={!data || scan.isPending}
          onClick={() => setScanOpen(!scanOpen)}
        >
          {scanOpen ? t`收起扫描` : t`扫描设备`}
        </Button>
      </div>
      {proposal && (
        <p className="rounded-lg bg-[var(--working-soft)] p-3 text-[13px]">{t`这是助理的关联建议。请核对依据、主仓和工作目录，保存后才生效。`}</p>
      )}
      {scanOpen && (
        <div className="space-y-2 rounded-lg bg-[var(--fill)] p-3">
          <p className={small}>{t`只读扫描所选设备的已授权目录，更新共用清单。保留现有定时和会话设置，一次性发现的记录不续用。`}</p>
          {nodes.data?.map((n) => (
            <label key={n.ID} className="flex items-center gap-2">
              <input
                type="checkbox"
                checked={chosen.includes(n.ID)}
                onChange={(e) =>
                  setSelectedNodes(
                    e.target.checked
                      ? [...chosen, n.ID]
                      : chosen.filter((id) => id !== n.ID),
                  )
                }
              />
              {n.Name} · {n.Status === "online" ? t`在线` : t`离线`}
            </label>
          ))}
          <Button
            size="sm"
            disabled={!chosen.length || scan.isPending}
            onClick={() => scan.mutate()}
          >
            {scan.isPending ? t`正在扫描…` : t`扫描并更新清单`}
          </Button>
        </div>
      )}
      {data?.State.Nodes?.filter((n) => n.Data.Problem || n.Data.Limited).map(
        (n) => (
          <p key={n.Node} className={small}>
            {n.Name} · {n.Data.Problem || t`只扫描了部分目录`}
          </p>
        ),
      )}
      {groups.length > 0 && (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              size="sm"
              icon={<Search size={14} />}
              disabled={
                scan.isPending ||
                advice.isPending ||
                (!name.trim() && !selected.length && !description.trim())
              }
              onClick={() => advice.mutate(adviceInput)}
            >{t`识别相关仓库`}</Button>
            <Button
              variant="secondary"
              size="sm"
              icon={<Sparkles size={14} />}
              disabled={!name.trim() || agent.isPending}
              onClick={() => setAsk(!ask)}
            >{t`让 Agent 归纳`}</Button>
          </div>
          {ask && (
            <div className="space-y-2 rounded-lg bg-[var(--fill)] p-3">
              <p className={small}>{t`在新对话中进行只读分析。会将项目描述、仓库元数据和依赖线索交给当前模型服务，可能消耗订阅额度。`}</p>
              {canAuto ? (
                <label className="flex items-start gap-2 text-[13px]">
                  <input
                    type="checkbox"
                    className="mt-1"
                    checked={auto}
                    onChange={(e) => setAuto(e.target.checked)}
                  />{t`自动关联有明确依据的仓库，歧义项待确认`}</label>
              ) : (
                <p className={small}>{t`本次只生成建议。修改项目说明后，请先保存再自动关联。`}</p>
              )}
              {autoEnabled && (
                <p className={small}>
                  {t`${project
                    ? t`仅向现有项目追加资料关联。`
                    : t`核实后将按当前名称新建项目。`}以确认的仓库或唯一匹配为起点，核对直接依赖。不新增执行目录，不保存其他未提交的表单变更。`}</p>
              )}
              <select
                aria-label={t`归纳执行器`}
                className={field}
                value={harness}
                onChange={(e) => setHarness(e.target.value)}
              >
                {blocked({ harness }) && <option disabled value={harness}>{t`请换一个执行器`}</option>}
                {!blocked({ harness: "codex" }) && <option value="codex">Codex</option>}
                {!blocked({ harness: "cc" }) && <option value="cc">Claude Code</option>}
              </select>
              <Button
                size="sm"
                disabled={agent.isPending || blocked({ harness })}
                onClick={() => agent.mutate()}
              >{t`确认发起分析`}</Button>
            </div>
          )}
          {agent.data && (
            <Link
              className="block text-[var(--working-fg)] underline"
              href={"/c/" + agent.data.thread_id}
              target="_blank"
            >{t`查看归纳会话 ↗`}</Link>
          )}
          {advice.data &&
            current?.Name === name &&
            current?.Description === description && (
              <div
                className="flex flex-wrap items-center gap-3 text-[13px]"
                role="status"
              >
                {candidates.length
                  ? t`找到 ${candidates.length} 个候选，请核对依据`
                  : t`没有足够依据，请指定一个已知仓库再识别。`}
                {!!candidates.length && (
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={addSuggestions}
                  >{t`选中建议仓库`}</Button>
                )}
              </div>
            )}
          <input
            type="search"
            aria-label={t`搜索关联仓库`}
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder={t`按仓库、远端或设备筛选`}
            className={field}
          />
        </>
      )}
      {!groups.length && data && (
        <p className={small}>{t`还没有仓库清单。可先扫描设备，也可以只创建项目。`}</p>
      )}
      <div className="max-h-80 overflow-y-auto">
        {offered.map((g) => {
          const row = selected.find((r) => r.id === g.ID);
          const valid = g.Locations.filter((l) => !l.DiscoveryOnly);
          const reason =
            proposal?.reasons[g.ID] ??
            row?.reason ??
            reasons.get(g.ID)?.join(" · ");
          return (
            <div
              className="space-y-1.5 border-t border-[var(--hairline)] py-3 text-[13px]"
              key={g.ID}
              data-project-repository={g.ID}
            >
              <label className="flex cursor-pointer items-start gap-2">
                <input
                  type="checkbox"
                  className="mt-1"
                  checked={!!row}
                  onChange={(e) => choose(g.ID, e.target.checked)}
                />
                <span className="min-w-0 flex-1 break-all">
                  <strong>{g.Name}</strong> ·{" "}
                  {valid.length
                    ? t`${valid.length} 个可用目录`
                    : t`仅资料关联，不可执行`}
                  <span className={small + " block"}>
                    {g.Remote || t`本地仓库 · ${g.Locations[0].Name}`}
                  </span>
                </span>
              </label>
              {reason && (
                <p className="ml-5 text-[var(--working-fg)]">{reason}</p>
              )}
              {!!row && (
                <div className="ml-5 space-y-2">
                  <div className="flex items-center gap-3">
                    <input
                      className={field + " min-w-0 flex-1"}
                      aria-label={t`仓库别名 ${g.Name}`}
                      value={row.alias}
                      onChange={(e) => patch(g.ID, { alias: e.target.value })}
                    />
                    <label className="flex shrink-0 items-center gap-1">
                      <input
                        type="radio"
                        name="primary-repository"
                        checked={row.primary}
                        onChange={() => patch(g.ID, { primary: true })}
                      />{t`主仓`}</label>
                  </div>
                  {!!valid.length && row.metadata_only && (
                    <button
                      className="text-[var(--working-fg)] underline"
                      type="button"
                      onClick={() => patch(g.ID, { metadata_only: false })}
                    >{t`仅资料关联 · 添加已授权工作目录`}</button>
                  )}
                  {!!valid.length && !row.metadata_only && (
                    <details>
                      <summary className={small + " cursor-pointer"}>
                        {t`${[...new Set(valid.map((l) => l.Name))].join("、")} · 查看目录和分支`}</summary>
                      {valid.map((l) => (
                        <div
                          className={small + " break-all"}
                          key={l.Node + l.Path}
                        >
                          {l.Name} · {l.Branch} · {l.Path}
                        </div>
                      ))}
                    </details>
                  )}
                </div>
              )}
            </div>
          );
        })}
        {missing.map((r) => (
          <div
            className="flex items-center justify-between gap-2 py-2 text-[13px]"
            key={r.id}
          >
            {t`${r.alias} · 已关联，当前清单不可见`}<Button
              variant="ghost"
              size="sm"
              onClick={() => choose(r.id, false)}
            >{t`解除关联`}</Button>
          </div>
        ))}
      </div>
      <p className={small}>{t`同一远端的副本归为一个仓库。主仓用于标明项目入口，不会自动开启托管或扩大执行权限。解除关联保留本地文件。`}</p>
      <Issue
        error={inventory.error || scan.error || advice.error || agent.error}
      />
    </section>
  );
}
