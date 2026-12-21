import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { FileText, FileUp, History } from "lucide-react";
import {
  api,
  type InstructionHistory,
  type InstructionVersion,
} from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { Switch } from "@/components/affect/switch-clean";
import { TextArea } from "@/components/affect/text-area-clean";

const key = ["ownerInstructions"];
const hint = "text-[12px] leading-relaxed text-[var(--ink-3)]";
const prose =
  "my-1 whitespace-pre-wrap break-words rounded-lg bg-[var(--fill)] p-3 text-[13px]";
const empty: InstructionVersion = {
  revision: 0,
  markdown: "",
  web: true,
  feishu: false,
};
function scope(v: InstructionVersion) {
  return (
    [v.web && "本人网页", v.feishu && "飞书本人私聊"]
      .filter(Boolean)
      .join("、") || "已停用"
  );
}

export function InstructionCard() {
  const data = useQuery({
    queryKey: key,
    queryFn: api.instructions,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
  if (data.data) return <Editor history={data.data} />;
  return (
    <Card>
      <CardHeader title="全局指令" />
      <CardContent>
        {data.isError ? (
          <Button variant="secondary" onClick={() => void data.refetch()}>
            重新加载指令
          </Button>
        ) : (
          "正在加载指令…"
        )}
      </CardContent>
    </Card>
  );
}

function Editor({ history }: { history: InstructionHistory }) {
  const current = history.versions[0] ?? empty;
  const [draft, setDraft] = useState(current);
  const [review, setReview] = useState<InstructionVersion | null>(null);
  const [incoming, setIncoming] = useState<string | null>(null);
  const [warning, setWarning] = useState("");
  const client = useQueryClient();
  const publish = useMutation({
    mutationFn: api.publishInstructions,
    onSuccess: (result) => {
      client.setQueryData(key, result);
      setDraft(result.versions[0]);
      setReview(null);
    },
  });
  function preview(v: InstructionVersion) {
    publish.reset();
    setReview({
      revision: draft.revision,
      markdown: v.markdown.trim(),
      web: v.web,
      feishu: v.feishu,
    });
  }
  const changed =
    draft.markdown.trim() !== current.markdown ||
    draft.web !== current.web ||
    draft.feishu !== current.feishu;
  const invalid = (draft.web || draft.feishu) && !draft.markdown.trim();
  return (
    <Card>
      <CardHeader
        title="全局指令"
        icon={<FileText className="size-4" />}
        description="给主助理的协作规则。适用于本机直连和已登录的正式站。群聊与未验证来源不继承。"
        action={
          <Button
            variant="secondary"
            size="sm"
            icon={<FileUp className="size-3.5" />}
            onClick={() => {
              setWarning("");
              setIncoming("");
            }}
          >
            导入
          </Button>
        }
      />
      <CardContent className="flex min-w-0 flex-col gap-4">
        <TextArea
          label="Markdown 指令"
          minRows={4}
          maxRows={12}
          maxLength={16000}
          placeholder="例如，使用中文。交付时列出验证证据和未完成项。"
          value={draft.markdown}
          onChange={(e) => {
            publish.reset();
            setDraft({ ...draft, markdown: e.target.value });
          }}
        />
        <Switch
          label="应用于本人网页"
          placement="end"
          checked={draft.web}
          onChange={(e) => setDraft({ ...draft, web: e.target.checked })}
        />
        <Switch
          label="应用于飞书本人私聊"
          placement="end"
          disabled={!history.feishu_available}
          checked={draft.feishu}
          description={
            !history.feishu_available
              ? "需先配置飞书本人身份。"
              : "与个人档案的绑定独立。"
          }
          onChange={(e) => setDraft({ ...draft, feishu: e.target.checked })}
        />
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className={hint}>
            {changed
              ? "有未发布的更改"
              : current.revision
                ? "当前版本 " + current.revision + " · " + scope(current)
                : "尚未发布"}
          </span>
          <div className="flex gap-2">
            {changed && (
              <Button
                size="sm"
                variant="ghost"
                onClick={() => setDraft(current)}
              >
                放弃修改
              </Button>
            )}
            <Button
              size="sm"
              disabled={!changed || invalid}
              onClick={() => preview(draft)}
            >
              预览变更
            </Button>
          </div>
        </div>
        {history.versions.length > 0 && (
          <details>
            <summary className="cursor-pointer text-[13px]">
              <History className="mr-1 inline size-4" />
              版本历史 · {history.versions.length}
            </summary>
            {history.versions.map((v, i) => (
              <div
                key={v.revision}
                className="my-3 border-t border-[var(--hairline)] pt-3"
              >
                <span className={hint}>
                  版本 {v.revision} ·{" "}
                  {v.published_at && new Date(v.published_at).toLocaleString()}{" "}
                  · {scope(v)}
                </span>
                <p className={prose}>{v.markdown || "空指令"}</p>
                {i > 0 && (
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={() => preview(v)}
                  >
                    回滚到版本 {v.revision}
                  </Button>
                )}
              </div>
            ))}
          </details>
        )}
      </CardContent>
      <Dialog
        open={incoming !== null}
        onOpenChange={(open) => {
          if (!open) setIncoming(null);
        }}
        closeLabel="关闭"
        title="导入 Markdown"
        description="可选 AGENTS.md、CLAUDE.md 或粘贴选段。文件只在浏览器读取，请移除凭据。"
        footer={
          <div className="flex justify-end gap-2">
            <Button variant="secondary" onClick={() => setIncoming(null)}>
              取消
            </Button>
            <Button
              disabled={!incoming?.trim() || !!warning}
              onClick={() => {
                setDraft({
                  ...draft,
                  markdown: [draft.markdown.trim(), incoming?.trim()]
                    .filter(Boolean)
                    .join("\n\n"),
                });
                setIncoming(null);
              }}
            >
              加入编辑区
            </Button>
          </div>
        }
      >
        <div className="flex min-w-0 flex-col gap-3">
          <input
            className="max-w-full text-[13px]"
            aria-label="选择 Markdown 文件"
            type="file"
            accept=".md,.markdown,text/markdown"
            onChange={async (e) => {
              const file = e.target.files?.[0];
              if (!file) return;
              if (file.size > 16384 || !/[.](md|markdown)$/i.test(file.name)) {
                setWarning("请选择 16 KiB 以内的 Markdown 文件。");
                return;
              }
              try {
                const text = await file.text();
                setWarning("");
                setIncoming((v) => (v === null ? null : text));
              } catch {
                setWarning("文件读取失败，请重试。");
              }
            }}
          />
          <TextArea
            label="保留的段落"
            minRows={6}
            value={incoming ?? ""}
            onChange={(e) => {
              setWarning("");
              setIncoming(e.target.value);
            }}
          />
          {warning && <p role="alert">{warning}</p>}
        </div>
      </Dialog>
      <Dialog
        open={review !== null}
        onOpenChange={(open) => {
          if (!open && !publish.isPending) setReview(null);
        }}
        closeLabel="关闭"
        title="预览全局指令变更"
        description="发布后从下一轮生效。指令变化时将使用新的执行器上下文，保留对话记录。"
        footer={
          <div className="flex justify-end gap-2">
            <Button
              variant="secondary"
              disabled={publish.isPending}
              onClick={() => setReview(null)}
            >
              取消
            </Button>
            <Button
              disabled={publish.isPending}
              onClick={() => review && publish.mutate(review)}
            >
              发布新版本
            </Button>
          </div>
        }
      >
        {review && (
          <>
            <div className={hint}>
              原版本 · {current.revision ? scope(current) : "尚未发布"}
            </div>
            <p className={prose}>{current.markdown || "无"}</p>
            <div className={hint}>新版本 · {scope(review)}</div>
            <p className={prose}>{review.markdown || "无"}</p>
            {publish.isError && (
              <p className="text-[var(--danger-fg)]" role="alert">
                {publish.error.message}
              </p>
            )}
          </>
        )}
      </Dialog>
    </Card>
  );
}
