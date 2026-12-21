import { useState } from "react";
import { Link } from "wouter";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type PersonalSettings } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Switch } from "@/components/affect/switch-clean";

const key = ["sessionProfile"];
const label = { name: "称呼", preferences: "背景与偏好", style: "回答风格" };
export function SessionProfile({
  draft,
  edit,
}: {
  draft: PersonalSettings;
  edit: (changes: Partial<PersonalSettings>) => void;
}) {
  const qc = useQueryClient();
  const { data, error } = useQuery({
    queryKey: key,
    queryFn: api.sessionProfile,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
  const [picked, setPicked] = useState<Record<string, boolean>>({});
  const [note, setNote] = useState("");
  const change = useMutation({
    mutationFn: api.generateProfile,
    onSuccess: (result, enabled) => {
      qc.setQueryData(key, result);
      setPicked({});
      setNote(
        enabled === null && !result.facts.length
          ? "没有找到明确的自我介绍或长期偏好。"
          : "",
      );
    },
  });
  const facts = data?.facts || [];
  const names = facts.filter((x) => x.field === "name");
  const id = (item: (typeof facts)[number]) => item.field + "-" + item.text;
  const selected = (item: (typeof facts)[number]) =>
    picked[id(item)] ??
    (item.field !== "name" || (!draft.name && names.length === 1));
  function apply() {
    const changes: Partial<PersonalSettings> = {};
    for (const field of ["name", "preferences", "style"] as const) {
      const values = facts
        .filter((x) => x.field === field && selected(x))
        .map((x) => x.text);
      if (!values.length) continue;
      if (field === "name") {
        if (values.length !== 1 || (draft.name && draft.name !== values[0])) {
          setNote("请仅选择一个称呼。如需替换，请先清空手填称呼。");
          return;
        }
        changes.name = values[0];
      } else {
        const lines = draft[field].split("\n").filter(Boolean);
        const next = Array.from(new Set([...lines, ...values])).join("\n");
        if (next.length > (field === "style" ? 1000 : 2000)) {
          setNote("内容过长，请减少勾选条目。");
          return;
        }
        changes[field] = next;
      }
    }
    edit(changes);
    setNote("已填入下方表单，请核对后保存设置。");
  }
  return (
    <section className="min-w-0 space-y-2 border-b border-[var(--hairline)] pb-4 text-[13px]">
      <Switch
        label="自动生成画像草稿"
        description="从开启后本人网页和已验证飞书私聊的自述提取。仅用本机规则，最多列 40 条。核对并保存后生效。"
        checked={!!data?.enabled}
        disabled={!data || change.isPending}
        onChange={(e) => change.mutate(e.target.checked)}
      />
      <div className="flex flex-wrap gap-2 items-center">
        <Button
          size="sm"
          variant="secondary"
          disabled={change.isPending}
          onClick={() => change.mutate(null)}
        >
          从会话生成
        </Button>
        <span className="text-[12px] text-[var(--ink-3)]">
          检查最近 500 条符合条件的消息，含已有网页对话
        </span>
      </div>
      {(error || change.error) && (
        <p role="alert">{(error || change.error)?.message}</p>
      )}
      {facts.length > 0 && (
        <>
          <p>
            已检查 {data?.scanned} 条消息，生成 {facts.length}{" "}
            条建议。请核对自述及来源，手填称呼优先。
          </p>
          <div className="max-h-64 overflow-y-auto">
            {facts.map((item) => (
              <div
                key={id(item)}
                className="border-t border-[var(--hairline)] py-2"
              >
                <label className="flex gap-2 items-start">
                  <input
                    type="checkbox"
                    checked={selected(item)}
                    onChange={(e) =>
                      setPicked({ ...picked, [id(item)]: e.target.checked })
                    }
                  />
                  <span className="shrink-0 text-[var(--ink-3)]">
                    {label[item.field]}
                  </span>
                  <span className="min-w-0 break-all">{item.text}</span>
                </label>
                <p className="ml-5 text-[12px] text-[var(--ink-3)]">
                  {new Date(item.at).toLocaleDateString()} · 提到 {item.count}{" "}
                  次 ·{" "}
                  <Link className="underline" href={"/c/" + item.thread}>
                    查看原对话
                  </Link>
                </p>
              </div>
            ))}
          </div>
          <Button
            size="sm"
            variant="secondary"
            disabled={!facts.some(selected) || change.isPending}
            onClick={apply}
          >
            采用所选内容
          </Button>
        </>
      )}
      {note && <p>{note}</p>}
    </section>
  );
}
