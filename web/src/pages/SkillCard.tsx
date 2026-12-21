import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Layers } from "lucide-react";
import { api, type ManagedSkill } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardHeader, CardContent } from "@/components/affect/card-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { TextArea } from "@/components/affect/text-area-clean";

const labels = {
  import: "导入技能",
  replace: "替换技能",
  enable: "启用技能",
  disable: "撤销授权",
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
        description="管理 Codex 的 SKILL.md。仅主助理的本人网页和已验证飞书私聊可用。"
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
                </div>
              </details>
            ))}
            <details className="text-[13px]">
              <summary className="cursor-pointer">
                节点环境 · {data.nodes.filter((n) => n.managed).length}/
                {data.nodes.length} 支持隔离
              </summary>
              <p className={muted}>
                本轮启用清单 {data.digest.slice(0, 12)}
                。这里只显示节点支持情况，技能在下一轮按需下发。
              </p>
              {data.nodes.map((n) => (
                <div key={n.name} className="flex justify-between gap-2 py-1">
                  <span>{n.name}</span>
                  <span className={muted}>
                    {n.managed
                      ? "支持托管 Codex"
                      : n.online
                        ? "需要升级或授权工作区"
                        : "离线"}
                  </span>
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
            ? "仅接受带 name 与 description 的 SKILL.md。只导入正文，不执行脚本。替换后需重新启用。"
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
              disabled={!edit || !md.trim() || save.isPending || !!warning}
              onClick={() =>
                edit &&
                save.mutate({
                  action: edit.action,
                  name: edit.item?.name,
                  revision: edit.revision,
                  markdown: importing ? md : undefined,
                })
              }
            >
              {importing
                ? "保存技能草稿"
                : edit?.action === "enable"
                  ? "确认启用"
                  : "确认撤销"}
            </Button>
          </div>
        }
      >
        {importing ? (
          <div className="flex min-w-0 flex-col gap-3">
            <input
              type="file"
              accept=".md,text/markdown"
              aria-label="选择技能文件"
              className="max-w-full text-sm"
              onChange={async (e) => {
                const f = e.target.files?.[0];
                if (!f) return;
                if (f.size > 36000) {
                  setWarning("文件太大，请只选择技能说明。");
                  return;
                }
                try {
                  setMd(await f.text());
                  setWarning("");
                } catch {
                  setWarning("文件读取失败");
                }
              }}
            />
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
        ) : (
          <>
            <strong>{edit?.item?.name}</strong>
            <p>
              适用范围 · 主助理，默认人格，本人网页和飞书本人私聊。群聊不可用。
            </p>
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
