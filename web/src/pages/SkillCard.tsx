import { Link } from "wouter";
import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Layers } from "lucide-react";
import { api, type ManagedSkill, type SkillSource } from "@/api/client";
import { Switch } from "@/components/affect/switch-clean";
import { Button } from "@/components/affect/button-clean";
import { FileButton } from "@/components/FileButton";
import { Card, CardHeader, CardContent } from "@/components/affect/card-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { TextArea } from "@/components/affect/text-area-clean";

const labels = {
  import: t`导入技能`,
  replace: t`替换技能`,
  enable: t`启用技能`,
  disable: t`撤销授权`,
  rollback: t`回滚技能`,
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
  const [readAsText, setReadAsText] = useState(false);
  const [version, setVersion] = useState(1);
  const [sources, setSources] = useState<SkillSource[]>([]);
  const [node, setNode] = useState("");
  const preview = useMutation({
    mutationFn: api.skillPreview,
    onSuccess: (r) => {
      if (r.sources) {
        setSources(r.sources);
        setWarning(r.sources.length ? "" : t`该设备没有可导入的技能。`);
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
    setVersion(1);
    setReadAsText(false);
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
  // Old authorizations covered files only. Text delivery is a separate opt-in.
  const cannot = Object.keys(edit?.item?.files ?? {}).length
    ? (data?.nodes ?? []).filter((n) => !n.files && !(n.text && readAsText)).map((n) => n.name).join("、")
    : "";
  const importing = edit?.action === "import" || edit?.action === "replace";
  return (
    <Card>
      <CardHeader
        icon={<Layers className="size-4" />}
        title={t`能力管理`}
        description={t`用于网页和飞书私聊。受管设备可按文件读取，也可单独允许将资源以只读文本交给模型。`}
        action={
          <Button
            size="sm"
            variant="secondary"
            disabled={!data}
            onClick={() => begin("import")}
          >{t`导入技能`}</Button>
        }
      />
      <CardContent className="flex flex-col gap-3">
        {error && <p role="alert">{error.message}</p>}
        {data && (
          <>
            {data.library.items.length === 0 && (
              <p className={muted}>{t`尚未导入技能。导入后需单独启用。`}</p>
            )}
            {data.library.items.map((item) => (
              <details
                key={item.name}
                className="border-t border-[var(--hairline)] py-2 text-[13px]"
              >
                <summary className="cursor-pointer break-all font-medium">
                  {item.name} · v{item.revision} ·{" "}
                  {item.enabled ? t`已启用` : t`未启用`}
                </summary>
                <p>{item.description}</p>
                {item.local_node && <p className={muted}>{t`引用插件目录，仅限安装设备`} · {data.nodes.find(n=>n.id===item.local_node)?.name||item.local_node}</p>}
                <p className={muted}>
                  {t`${Object.keys(item.files ?? {}).length} 个资源文件`}</p>
                {item.enabled && !!Object.keys(item.files ?? {}).length && (
                  <p className={muted}>{item.read_as_text ? t`允许随说明发送只读文本` : item.can_read_as_text ? t`只按文件读取。要允许发送只读文本，请撤销后重新启用。` : t`含脚本或超过文本长度限制，只按文件读取。`}</p>
                )}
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
                    {item.enabled ? t`撤销授权` : t`启用技能`}
                  </Button>
                  {item.plugin ? (
                    <Link className="underline" href="/settings?section=market">{t`插件市场`}</Link>
                  ) : (
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => begin("replace", item)}
                    >{t`替换版本`}</Button>
                  )}
                  {!!item.history?.length && (
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => begin("rollback", item)}
                    >{t`历史版本`}</Button>
                  )}
                </div>
              </details>
            ))}
            <details className="text-[13px]">
              <summary className="cursor-pointer">{t`设备 · ${data.nodes.filter((n) => n.files || n.text).length}/${data.nodes.length} 能用带资源文件的技能`}</summary>
              <p className={muted}>{t`技能库版本 ${data.digest.slice(0, 12)}。设备下面写的是技能放好的时间，不代表模型用过。`}</p>
              {data.nodes.map((n) => (
                <div
                  key={n.id}
                  className="flex flex-wrap justify-between gap-2 py-1"
                >
                  <span>{n.name}</span>
                  <span className={muted}>
                    {!n.online ? t`离线` : n.files && n.text ? t`可按文件或只读文本读取` : n.files ? t`可按文件读取` : n.text ? t`可按只读文本读取` : t`只能用纯文字的技能`}
                  </span>
                  {n.receipt && (
                    <p className={muted + " w-full break-words"}>
                      {new Date(n.receipt.at).toLocaleString(locale)} ·{" "}
                      {n.receipt.harness} · {n.receipt.digest.slice(0, 12)} ·{" "}
                      {n.receipt.names.join("、") || t`无自定义技能`}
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
        title={edit ? labels[edit.action] : t`管理技能`}
        closeLabel={t`关闭`}
        description={
          importing
            ? t`选择 SKILL.md、目录或固定版本的 Git ZIP。仅读取文本资源，不自动运行脚本。替换及回滚后需重新启用。`
            : t`更改将在下一轮生效，保留原始对话记录，不会修改个人 CLI 配置。`
        }
        footer={
          <div className="flex justify-end gap-2">
            <Button
              variant="secondary"
              disabled={save.isPending}
              onClick={() => setEdit(null)}
            >{t`取消`}</Button>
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
                  read_as_text: edit.action === "enable" && readAsText,
                  name: edit.item?.name,
                  revision: edit.revision,
                  markdown: importing ? md : undefined,
                  files: importing ? files : undefined,
                  version: edit.action === "rollback" ? version : undefined,
                })
              }
            >
              {importing
                ? t`保存技能草稿`
                : edit?.action === "enable"
                  ? t`确认启用`
                  : edit?.action === "rollback"
                    ? t`回滚为草稿`
                    : t`确认撤销`}
            </Button>
          </div>
        }
      >
        {importing ? (
          <div className="flex min-w-0 flex-col gap-3">
            <FileButton
              label={t`选择技能文件`}
              accept=".md,.zip,text/markdown"
              onPick={async ([f]) => {
                if (f.name.toLowerCase().endsWith(".zip")) {
                  if (f.size > 1 << 20) {
                    setWarning(t`ZIP 超过 1 MiB`);
                    return;
                  }
                  const reader = new FileReader();
                  reader.onload = () =>
                    preview.mutate({
                      zip: String(reader.result).split(",")[1],
                    });
                  reader.onerror = () => setWarning(t`读取 ZIP 失败`);
                  reader.readAsDataURL(f);
                  return;
                }
                if (f.size > 36000) {
                  setWarning(t`文件太大，请只选择技能说明。`);
                  return;
                }
                try {
                  setFiles({});
                  setMd(await f.text());
                  setWarning("");
                } catch {
                  setWarning(t`文件读取失败`);
                }
              }}
            />
            <details className="text-[13px]">
              <summary className="cursor-pointer">{t`从目录或在线设备选择`}</summary>
              <div className="my-2">
                <FileButton
                  label={t`选择技能目录`}
                  multiple
                  {...{ webkitdirectory: "" }}
                  onPick={async (items) => {
                    if (
                      items.length > 65 ||
                      items.reduce((sum, f) => sum + f.size, 0) > 290000
                    ) {
                      setWarning(t`目录超过文件或容量限制`);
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
                          throw new Error(t`出现不支持的目录`);
                        loaded[name] = new TextDecoder("utf-8", {
                          fatal: true,
                        }).decode(await f.arrayBuffer());
                      }
                      preview.mutate({ files: loaded });
                    } catch {
                      setWarning(t`请选择仅含技能说明和受支持文本资源的目录。`);
                    }
                  }}
                >{t`选择技能目录`}</FileButton>
              </div>
              <label>{t`在线设备`}<select
                  className="my-2 block max-w-full rounded border bg-transparent p-2"
                  value={node}
                  onChange={(e) => {
                    setNode(e.target.value);
                    setSources([]);
                    setWarning("");
                  }}
                >
                  <option value="">{t`选择已授权设备`}</option>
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
              >{t`扫描已授权目录`}</Button>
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
                <summary>{t`查看 ${Object.keys(files).length} 个资源文件`}</summary>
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
              label={t`技能原文`}
              value={md}
              onChange={(e) => {
                setWarning("");
                setMd(e.target.value);
              }}
              minRows={8}
              maxRows={14}
              placeholder={
                t`---\nname: daily-review\ndescription: 复盘一天的交付\n---\n先核对验收记录。`
              }
            />
          </div>
        ) : edit?.action === "rollback" ? (
          <>
            <label>{t`版本`}<select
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
            {edit?.action === "enable" && edit.item?.can_read_as_text && (
              <div className="mb-3">
                <Switch checked={readAsText} onChange={(e) => setReadAsText(e.target.checked)} label={t`允许随说明发送只读文本`}
                  description={t`受管的 Claude 和 Pi 会收到下列资源的完整文本。总计最多 128 KiB，含脚本的技能只按文件读取。`} />
                {Object.entries(files).map(([path, text]) => (
                  <details key={path} className="break-all text-[12px]">
                    <summary className="cursor-pointer">{path}</summary>
                    <pre className="max-h-40 overflow-auto whitespace-pre-wrap">{text}</pre>
                  </details>
                ))}
              </div>
            )}
            {edit?.action === "enable" && cannot && (
              <p role="note" className="mb-3 text-[13px] text-[var(--ink-2)]">
                {t`这个技能带着资源文件，${cannot} 上用不了。派到那里的对话照常进行，只是不带它。`}
              </p>
            )}
            <strong>{edit?.item?.name}</strong>
            <p>{t`主助理 · 默认人格。群聊不可用。`}</p>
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
