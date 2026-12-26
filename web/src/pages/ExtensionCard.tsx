import { t } from "@lingui/core/macro";
import { CapabilityList } from "./CapabilityList";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { FileButton } from "@/components/FileButton";
import { Card, CardHeader, CardContent } from "@/components/affect/card-clean";
import { TextArea } from "@/components/affect/text-area-clean";

const key = ["extensions"];
const events: Record<string, string> = {
  Plugin: t`设备插件 · 文本处理`,
  PreToolUse: t`MCP 调用前 · 可拦截`,
  PostToolUse: t`MCP 调用后 · 记录`,
  SessionStart: t`会话启动 · 可拦截`,
  Stop: t`任务结束 · 记录`,
};
const blank = { Name: "", Event: "Plugin", Script: "text.strip().upper()" };
export function ExtensionCard() {
  const qc = useQueryClient();
  const { data, error } = useQuery({
    queryKey: key,
    queryFn: api.extensions,
    gcTime: 0,
    retry: false,
  });
  const nodes = useQuery({
    queryKey: ["managedSkills"],
    queryFn: api.managedSkills,
    gcTime: 0,
  });
  const [spec, setSpec] = useState(blank);
  const [node, setNode] = useState("");
  const [open, setOpen] = useState(false);
  const [input, setInput] = useState("alex_ping");
  const [file, setFile] = useState<{ Zip?: string; Config?: string }>({});
  const [tooBig, setTooBig] = useState(false);
  const save = useMutation({
    mutationFn: api.changeExtension,
    onSuccess: (d, q) => {
      qc.setQueryData(key, d);
      if (q.Action === "import") {
        setOpen(false);
        setFile({});
        setSpec(blank);
      }
    },
  });
  function act(Action: string, Name = "", Version = 0) {
    if (!data || save.isPending) return;
    save.mutate({
      Revision: data.Library.Revision,
      Action,
      Name,
      Version,
      ...(Action === "import" ? { Spec: spec, Node: node, ...file } : {}),
      ...(Action === "verify" ? { Input: input } : {}),
    });
  }
  return (
    <Card>
      <CardHeader
        title={t`Hooks 与插件`}
        description={t`你自己的对话里生效，网页和飞书私聊都算。独立进程限时 2 秒。仅处理指定文本，不能联网、读写文件或代替审批。`}
        action={
          <Button
            size="sm"
            variant="secondary"
            disabled={!data}
            onClick={() => {
              setOpen(!open);
              setFile({});
              setTooBig(false);
              setSpec(blank);
              setNode("");
            }}
          >
            {open ? t`取消导入` : t`导入扩展`}
          </Button>
        }
      />
      <CardContent className="flex flex-col gap-3 text-[13px] break-words">
        {open && (
          <>
            <label>{t`扩展名`}{" "}
              <input
                className="border rounded p-1"
                placeholder="review"
                value={spec.Name}
                onChange={(e) => setSpec({ ...spec, Name: e.target.value })}
              />
            </label>
            <label>{t`事件映射`}{" "}
              <select
                value={spec.Event}
                onChange={(e) =>
                  setSpec({
                    ...spec,
                    Event: e.target.value,
                    Script:
                      e.target.value === "Plugin"
                        ? blank.Script
                        : '"deny" if text == "alex_secret_use" else "pass"',
                  })
                }
              >
                {Object.entries(events).map(([v, l]) => (
                  <option key={v} value={v}>
                    {l}
                  </option>
                ))}
              </select>
            </label>
            <label>{t`安装位置`}{" "}
              <select value={node} onChange={(e) => setNode(e.target.value)}>
                <option value="">{t`Alex · 仅 Hook`}</option>
                {nodes.data?.nodes.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name}
                  </option>
                ))}
              </select>
            </label>
            <TextArea
              label={t`Starlark 表达式`}
              minRows={2}
              value={spec.Script}
              onChange={(e) => setSpec({ ...spec, Script: e.target.value })}
            />
            <p>{t`text 为工具名、执行器名、结束状态或插件输入。Hook 只能返回 pass 或 deny。插件返回文本。每次变更后需重新试运行和授权。`}</p>
            <div className="flex flex-col gap-1.5">
              <span>{t`也可选择清单替代以上表达式`}</span>
              <FileButton
                label={t`选择扩展清单`}
                accept=".json,.zip,.star"
                onPick={async ([f]) => {
                  setFile({});
                  setTooBig(f.size > 512 * 1024);
                  if (f.size > 512 * 1024) return;
                  if (f.name.endsWith(".star")) {
                    setSpec({ ...spec, Script: await f.text() });
                  } else if (f.name.endsWith(".zip")) {
                    let raw = "";
                    for (const n of new Uint8Array(await f.arrayBuffer()))
                      raw += String.fromCharCode(n);
                    setFile({ Zip: btoa(raw) });
                  } else setFile({ Config: await f.text() });
                }}
              />
              {tooBig && <p role="alert" className="m-0">{t`文件超过 512 KB，没有用上`}</p>}
            </div>
            <p className="text-[var(--ink-3)]">{t`支持单一 Alex JSON 清单、只含 alex-extension.json 的 ZIP、受限 .star 和 Claude 的 starlark 事件。原生命令不会执行。`}</p>
            <Button
              size="sm"
              disabled={save.isPending}
              onClick={() => act("import")}
            >{t`保存扩展草稿`}</Button>
          </>
        )}
        {data && (
          <CapabilityList
            kind="hooks"
            pending={save.isPending}
            pick={(Node, Pick) =>
              save.mutate({
                Action: "import",
                Node,
                Pick,
                Revision: data.Library.Revision,
              })
            }
            rows={Object.values(data.Library.Items).map((x) => {
              const s = x.Spec;
              const location =
                nodes.data?.nodes.find((n) => n.id === x.Node)?.name ||
                x.Node ||
                "Alex";
              return {
                name: s.Name,
                source: x.Origin,
                id: x.ScanID,
                location,
                enabled: x.Enabled,
                disabled: x.Verified ? undefined : t`请先试运行`,
                onSwitch: () => act(x.Enabled ? "disable" : "enable", s.Name),
                title: (
                  <>
                    <strong>
                      {s.Name} · v{(x.History?.length || 0) + 1}
                    </strong>
                    <small>
                      {events[s.Event]} · {s.Event}
                    </small>
                  </>
                ),
                detail: (
                  <>
                    <p>
                      {events[s.Event]} ·{" "}
                      {s.Event === "Plugin"
                        ? nodes.data?.nodes.find((n) => n.id === x.Node)
                            ?.name || x.Node
                        : "Alex"}
                    </p>
                    <pre className="whitespace-pre-wrap break-all my-2">
                      {s.Script}
                    </pre>
                    <TextArea
                      label={t`测试输入`}
                      value={input}
                      onChange={(e) => setInput(e.target.value)}
                      minRows={1}
                    />
                    <div className="flex flex-wrap gap-2 mt-2">
                      <Button
                        size="sm"
                        variant="secondary"
                        disabled={save.isPending}
                        onClick={() => act("verify", s.Name)}
                      >
                        {s.Event === "Plugin" ? t`安装并试运行` : t`试运行 Hook`}
                      </Button>
                      <Button
                        size="sm"
                        disabled={save.isPending || !x.Verified}
                        onClick={() =>
                          act(x.Enabled ? "disable" : "enable", s.Name)
                        }
                      >
                        {x.Enabled ? t`停用扩展` : t`启用扩展`}
                      </Button>
                      {!x.Enabled && (
                        <Button
                          size="sm"
                          variant="secondary"
                          onClick={() => {
                            setOpen(true);
                            setNode(x.Node);
                            setSpec(s);
                            setFile({});
                          }}
                        >{t`更新扩展`}</Button>
                      )}
                      {x.History?.map((_, i) => (
                        <Button
                          key={i}
                          size="sm"
                          variant="secondary"
                          disabled={save.isPending}
                          onClick={() => act("rollback", s.Name, i + 1)}
                        >{t`回滚至 v${i + 1} 草稿`}</Button>
                      ))}
                    </div>
                    {save.variables?.Name === s.Name && save.data?.Result && (
                      <p role="status" className="break-all">{t`进程返回 · ${save.data.Result}`}
                      </p>
                    )}
                  </>
                ),
              };
            })}
          />
        )}
        {(error || save.error) && (
          <p role="alert">{(error || save.error)?.message}</p>
        )}
        {data?.Log && (
          <details>
            <summary className="cursor-pointer">{t`扩展执行记录`}</summary>
            {data.Log.map((l, i) => (
              <p key={i} className="break-all">
                {l}
              </p>
            ))}
          </details>
        )}
      </CardContent>
    </Card>
  );
}
