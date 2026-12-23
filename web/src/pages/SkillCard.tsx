import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Layers } from "lucide-react";
import { api, type ManagedSkill, type SkillSource } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardHeader, CardContent } from "@/components/affect/card-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { TextArea } from "@/components/affect/text-area-clean";

const labels = {
  import: "导入技能",
  replace: "替换技能",
  enable: "启用技能",
  disable: "撤销授权",
  rollback: "回滚技能",
};
const key = ["managedSkills"];
const muted = "text-[12px] text-[var(--ink-3)]";
export function SkillCard() {
  const qc = useQueryClient();
  const { data, error } = useQuery({
    queryKey: key,
    queryFn: api.managedSkills,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
  const [edit, setEdit] = useState<{
    action: keyof typeof labels;
    revision: number;
    item?: ManagedSkill;
  } | null>(null);
  const [files, setFiles] = useState<Record<string, string>>({});
  const [scope, setScope] = useState("");
  const [version, setVersion] = useState(1);
  const [sources, setSources] = useState<SkillSource[]>([]);
  const [node, setNode] = useState("");
  const preview = useMutation({
    mutationFn: api.skillPreview,
    onSuccess: (r) => {
      if (r.sources) {
        setSources(r.sources);
        setWarning(r.sources.length ? "" : "该设备没有可导入的技能。");
        return;
      }
      if (r.markdown) {
        setMd(r.markdown);
        setFiles(r.skill?.files ?? {});
        setWarning("");
      }
    },
    onError: (e) => setWarning(e.message),
  });
  const [md, setMd] = useState("");
  const [warning, setWarning] = useState("");
  const save = useMutation({
    mutationFn: api.changeSkill,
    onSuccess: (d) => {
      qc.setQueryData(key, d);
      setEdit(null);
      setMd("");
    },
  });
  function begin(action: keyof typeof labels, item?: ManagedSkill) {
    if (!data) return;
    setFiles(item?.files ?? {});
    setScope(item?.scope ?? "");
    setVersion(1);
    setSources([]);
    setNode("");
    setMd(
      item
        ? "---\nname: " +
            item.name +
            "\ndescription: " +
            JSON.stringify(item.description) +
            "\n---\n\n" +
            item.content
        : "",
    );
    setWarning("");
    save.reset();
    setEdit({ action, revision: data.library.revision, item });
  }
  const importing = edit?.action === "import" || edit?.action === "replace";
  return (
    <Card>
      <CardHeader
        icon={<Layers className="size-4" />}
        title="能力管理"
        description="主助理 · Codex 支持说明与文本资源，受管 Claude Code 和 Pi 支持纯文字规程。"
        action={
          <Button
            size="sm"
            variant="secondary"
            disabled={!data}
            onClick={() => begin("import")}
          >
            导入技能
          </Button>
        }
      />
      <CardContent className="flex flex-col gap-3">
        {error && <p role="alert">{error.message}</p>}
        {data && (
          <>
            {data.library.items.length === 0 && (
              <p className={muted}>尚未导入技能。导入后需单独启用。</p>
            )}
            {data.library.items.map((item) => (
              <details
                key={item.name}
                className="border-t border-[var(--hairline)] py-2 text-[13px]"
              >
                <summary className="cursor-pointer break-all font-medium">
                  {item.name} · v{item.revision} ·{" "}
                  {item.enabled ? "已启用" : "未启用"}
                </summary>
                <p>{item.description}</p>
                <p className={muted}>
                  {item.enabled
                    ? item.scope === "web"
                      ? "仅本人网页"
                      : item.scope === "feishu"
                        ? "仅飞书本人私聊"
                        : "本人网页与飞书本人私聊"
                    : "尚未授权"}{" "}
                  · {Object.keys(item.files ?? {}).length} 个资源文件
                </p>
                <div className="max-h-40 overflow-y-auto whitespace-pre-wrap break-words rounded-lg bg-[var(--fill)] p-2">
                  {item.content}
                </div>
                <div className="mt-3 flex flex-wrap gap-2">
                  <Button
                    size="sm"
                    onClick={() =>
                      begin(item.enabled ? "disable" : "enable", item)
                    }
                  >
                    {item.enabled ? "撤销授权" : "启用技能"}
                  </Button>
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={() => begin("replace", item)}
                  >
                    替换版本
                  </Button>
                  {!!item.history?.length && (
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => begin("rollback", item)}
                    >
                      历史版本
                    </Button>
                  )}
                </div>
              </details>
            ))}
            <details className="text-[13px]">
              <summary className="cursor-pointer">
                设备环境 · {data.nodes.filter((n) => n.managed).length}/
                {data.nodes.length} 支持隔离
              </summary>
              <p className={muted}>
                能力库摘要 {data.digest.slice(0, 12)}
                。设备回执表示已完成配置准备，不代表模型调用了技能。
              </p>
              {data.nodes.map((n) => (
                <div
                  key={n.id}
                  className="flex flex-wrap justify-between gap-2 py-1"
                >
                  <span>{n.name}</span>
                  <span className={muted}>
                    {n.managed
                      ? "支持托管 Codex"
                      : n.online
                        ? "需要升级或授权工作区"
                        : "离线"}
                  </span>
                  {n.receipt && (
                    <p className={muted + " w-full break-words"}>
                      {new Date(n.receipt.at).toLocaleString()} ·{" "}
                      {n.receipt.harness} · {n.receipt.digest.slice(0, 12)} ·{" "}
                      {n.receipt.names.join("、") || "无自定义技能"}
                    </p>
                  )}
                </div>
              ))}
            </details>
          </>
        )}
      </CardContent>
      <Dialog
        open={!!edit}
        onOpenChange={(o) => {
          if (!o && !save.isPending) setEdit(null);
        }}
        title={edit ? labels[edit.action] : "管理技能"}
        closeLabel="关闭"
        description={
          importing
            ? "选择 SKILL.md、目录或固定版本的 Git ZIP。仅读取文本资源，不自动运行脚本。替换及回滚后需重新启用。"
            : "更改将在下一轮生效，保留原始对话记录，不会修改个人 CLI 配置。"
        }
        footer={
          <div className="flex justify-end gap-2">
            <Button
              variant="secondary"
              disabled={save.isPending}
              onClick={() => setEdit(null)}
            >
              取消
            </Button>
            <Button
              disabled={
                !edit ||
                !md.trim() ||
                save.isPending ||
                preview.isPending ||
                !!warning
              }
              onClick={() =>
                edit &&
                save.mutate({
                  action: edit.action,
                  name: edit.item?.name,
                  revision: edit.revision,
                  markdown: importing ? md : undefined,
                  files: importing ? files : undefined,
                  scope: edit.action === "enable" ? scope : undefined,
                  version: edit.action === "rollback" ? version : undefined,
                })
              }
            >
              {importing
                ? "保存技能草稿"
                : edit?.action === "enable"
                  ? "确认启用"
                  : edit?.action === "rollback"
                    ? "回滚为草稿"
                    : "确认撤销"}
            </Button>
          </div>
        }
      >
        {importing ? (
          <div className="flex min-w-0 flex-col gap-3">
            <input
              type="file"
              accept=".md,.zip,text/markdown"
              aria-label="选择技能文件"
              className="max-w-full text-sm"
              onChange={async (e) => {
                const f = e.target.files?.[0];
                if (!f) return;
                if (f.name.toLowerCase().endsWith(".zip")) {
                  if (f.size > 1 << 20) {
                    setWarning("ZIP 超过 1 MiB");
                    return;
                  }
                  const reader = new FileReader();
                  reader.onload = () =>
                    preview.mutate({
                      zip: String(reader.result).split(",")[1],
                    });
                  reader.onerror = () => setWarning("读取 ZIP 失败");
                  reader.readAsDataURL(f);
                  return;
                }
                if (f.size > 36000) {
                  setWarning("文件太大，请只选择技能说明。");
                  return;
                }
                try {
                  setFiles({});
                  setMd(await f.text());
                  setWarning("");
                } catch {
                  setWarning("文件读取失败");
                }
              }}
            />
            <details className="text-[13px]">
              <summary className="cursor-pointer">从目录或在线设备选择</summary>
              <label className="my-2 block">
                技能目录
                <input
                  type="file"
                  className="block max-w-full"
                  aria-label="选择技能目录"
                  multiple
                  {...{ webkitdirectory: "" }}
                  onChange={async (e) => {
                    const items = Array.from(e.target.files ?? []);
                    if (!items.length) return;
                    if (
                      items.length > 65 ||
                      items.reduce((sum, f) => sum + f.size, 0) > 290000
                    ) {
                      setWarning("目录超过文件或容量限制");
                      return;
                    }
                    try {
                      const loaded: Record<string, string> = {};
                      for (const f of items) {
                        const name = f.webkitRelativePath
                          .split("/")
                          .slice(1)
                          .join("/");
                        if (
                          !/^(SKILL[.]md|(references|assets|templates|scripts)\/.+)$/.test(
                            name,
                          )
                        )
                          throw new Error("出现不支持的目录");
                        loaded[name] = new TextDecoder("utf-8", {
                          fatal: true,
                        }).decode(await f.arrayBuffer());
                      }
                      preview.mutate({ files: loaded });
                    } catch {
                      setWarning("请选择仅含技能说明和受支持文本资源的目录。");
                    }
                  }}
                />
              </label>
              <label>
                在线设备
                <select
                  className="my-2 block max-w-full rounded border bg-transparent p-2"
                  value={node}
                  onChange={(e) => {
                    setNode(e.target.value);
                    setSources([]);
                    setWarning("");
                  }}
                >
                  <option value="">选择已授权设备</option>
                  {data?.nodes
                    .filter((n) => n.online && n.managed)
                    .map((n) => (
                      <option key={n.id} value={n.id}>
                        {n.name}
                      </option>
                    ))}
                </select>
              </label>
              <Button
                size="sm"
                variant="secondary"
                disabled={!node || preview.isPending}
                onClick={() => preview.mutate({ node })}
              >
                扫描已授权目录
              </Button>
              {sources.map((s) => (
                <div key={s.source + s.skill}>
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => preview.mutate({ node, query: s })}
                  >
                    {s.source} / {s.skill} · {s.revision.slice(0, 8)}
                  </Button>
                </div>
              ))}
            </details>
            {Object.keys(files).length > 0 && (
              <details>
                <summary>查看 {Object.keys(files).length} 个资源文件</summary>
                {Object.entries(files).map(([path, text]) => (
                  <details key={path}>
                    <summary>{path}</summary>
                    <pre className="max-h-40 overflow-auto whitespace-pre-wrap break-all">
                      {text}
                    </pre>
                  </details>
                ))}
              </details>
            )}
            <TextArea
              label="技能原文"
              value={md}
              onChange={(e) => {
                setWarning("");
                setMd(e.target.value);
              }}
              minRows={8}
              maxRows={14}
              placeholder={
                "---\nname: daily-review\ndescription: 复盘一天的交付\n---\n先核对验收记录。"
              }
            />
          </div>
        ) : edit?.action === "rollback" ? (
          <>
            <label>
              版本
              <select
                className="mx-2 rounded border p-1"
                value={version}
                onChange={(e) => setVersion(Number(e.target.value))}
              >
                {edit.item?.history?.map((_, i) => (
                  <option key={i} value={i + 1}>
                    v{i + 1}
                  </option>
                ))}
              </select>
            </label>
            <p className="whitespace-pre-wrap">
              {edit.item?.history?.[version - 1]?.content}
            </p>
          </>
        ) : (
          <>
            {edit?.action === "enable" && (
              <label className="mb-3 block">
                授权来源
                <select
                  aria-label="授权来源"
                  className="ml-2 rounded border bg-transparent p-1"
                  value={scope}
                  onChange={(e) => setScope(e.target.value)}
                >
                  <option value="">本人网页与飞书本人私聊</option>
                  <option value="web">仅本人网页</option>
                  <option value="feishu">仅飞书本人私聊</option>
                </select>
              </label>
            )}
            <strong>{edit?.item?.name}</strong>
            <p>主助理 · 默认人格。群聊不可用。</p>
            <p className="whitespace-pre-wrap break-words">
              {edit?.item?.content}
            </p>
          </>
        )}
        {(warning || save.isError) && (
          <p role="alert" className="text-[var(--danger-fg)]">
            {warning || save.error?.message}
          </p>
        )}
      </Dialog>
    </Card>
  );
}
