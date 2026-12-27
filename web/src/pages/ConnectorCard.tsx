import { t } from "@lingui/core/macro";
import { CapabilityList } from "./CapabilityList";
import { useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Card, CardHeader, CardContent } from "@/components/affect/card-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { TextArea } from "@/components/affect/text-area-clean";

const key = ["connectors"];
export function ConnectorCard() {
  const qc = useQueryClient();
  const { data, error } = useQuery({
    queryKey: key,
    queryFn: api.connectors,
    gcTime: 0,
    retry: false,
  });
  const nodes = useQuery({
    queryKey: ["managedSkills"],
    queryFn: api.managedSkills,
    gcTime: 0,
  });
  const [config, setConfig] = useState("");
  const [name, setName] = useState("");
  const [address, setAddress] = useState("");
  const [warning, setWarning] = useState("");
  const [node, setNode] = useState("");
  const [open, setOpen] = useState(false);
  const save = useMutation({
    mutationFn: api.changeConnector,
    onSuccess: (d, input) => {
      qc.setQueryData(key, d);
      if (input.Action === "import") {
        setOpen(false);
        setConfig("");
        setAddress("");
        setName("");
        setWarning("");
      }
    },
  });
  function act(Action: string, Name = "", Tool = "") {
    if (!data || save.isPending) return;
    let raw = config;
    if (Action === "import" && !raw.trim()) {
      try {
        const url = new URL(address.trim());
        if (url.username || url.password || url.search || url.hash) throw new Error();
      } catch {
        setWarning(t`请填写完整服务地址，不要带账号、密码、查询串或片段。`);
        return;
      }
      raw = JSON.stringify({ mcpServers: { [name.trim()]: { url: address.trim() } } });
    }
    save.mutate({
      Action,
      Name,
      Tool,
      Revision: data.Revision,
      ...(Action === "import" ? { Config: raw, Node: node } : {}),
    });
  }
  return (
    <Card>
      <CardHeader
        title={t`MCP 服务与知识源`}
        description={t`你自己的对话里主助理能用，网页和飞书私聊都行。导入后逐项授权，每次调用还要你在网页上批准。`}
        action={
          <Button
            size="sm"
            variant="secondary"
            disabled={!data}
            onClick={() => setOpen(!open)}
          >
            {open ? t`收起` : t`导入 MCP`}
          </Button>
        }
      />
      <CardContent className="flex flex-col gap-3 text-[13px] break-words">
        {open && (
          <>
            <p>{t`填服务名和地址，或粘贴单项 JSON、TOML 配置。密钥改用环境变量名。只保存名称、类型和配置摘要。`}</p>
            <label>{t`执行位置`}{" "}
              <select
                aria-label={t`MCP 执行位置`}
                value={node}
                onChange={(e) => setNode(e.target.value)}
              >
                <option value="">{t`Alex · 仅 HTTP`}</option>
                {nodes.data?.nodes.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name} · {n.online ? t`在线` : t`离线`}
                  </option>
                ))}
              </select>
            </label>
            <div className="grid gap-2 sm:grid-cols-2">
              <TextField label={t`MCP 服务名`} disabled={!!config.trim()} value={name} placeholder="docs" onChange={(e) => setName(e.target.value)} />
              <TextField label={t`MCP 服务地址`} type="url" disabled={!!config.trim()} value={address} placeholder="https://example.org/mcp"
                onChange={(e) => { setAddress(e.target.value); setWarning(""); }} />
            </div>
            {warning && <p role="alert" className="text-[var(--danger-fg)]">{warning}</p>}
            <TextArea
              disabled={!!name.trim() || !!address.trim()}
              label={t`MCP 配置`}
              placeholder={
                '{"mcpServers":{"docs":{"url":"https://example.org/mcp"}}}'
              }
              value={config}
              onChange={(e) => setConfig(e.target.value)}
              minRows={3}
            />
            <p className="text-[var(--ink-3)]">{t`执行端须在自己的 connectors.json 中按服务名授权相同配置。stdio 使用绝对程序路径。保存草稿不会连接或执行。`}</p>
            <Button
              size="sm"
              disabled={(!config.trim() && (!name.trim() || !address.trim())) || save.isPending}
              onClick={() => act("import")}
            >{t`保存连接草稿`}</Button>
          </>
        )}
        {data && (
          <CapabilityList
            kind="mcp"
            pending={save.isPending}
            pick={(Node, Pick) =>
              save.mutate({
                Action: "import",
                Node,
                Pick,
                Revision: data.Revision,
              })
            }
            rows={Object.values(data.Items).map((c) => {
              const n = c.Ref.Name,
                count = Object.keys(c.Allowed).length;
              const location =
                nodes.data?.nodes.find((x) => x.id === c.Node)?.name ||
                c.Node ||
                "Alex";
              return {
                name: n,
                source: c.Origin,
                id: c.ScanID,
                location,
                enabled: !c.Paused && count > 0,
                partial:
                  !c.Paused && count > 0 && count < (c.Tools?.length ?? 0),
                disabled: count
                  ? undefined
                  : c.Tools?.length
                    ? t`请先授权工具`
                    : t`待检查工具`,
                onSwitch: () => act(c.Paused ? "resume" : "pause", n),
                title: (
                  <>
                    <strong>{n}</strong>
                    <small>
                      {t`${c.Ref.Kind} · ${count} 项授权`}</small>
                  </>
                ),
                detail: (
                  <>
                    <p className="my-2 break-all">
                      {c.Node
                        ? nodes.data?.nodes.find((x) => x.id === c.Node)
                            ?.name || c.Node
                        : "Alex"}{" "}
                      · {c.Ref.Pin.slice(0, 12)}
                    </p>
                    <div className="flex gap-2 flex-wrap">
                      <Button
                        size="sm"
                        variant="secondary"
                        disabled={save.isPending}
                        onClick={() => act("inspect", n)}
                      >
                        {c.Ref.Kind === "stdio"
                          ? t`启动并检查工具`
                          : t`连接并检查工具`}
                      </Button>
                      <Button
                        size="sm"
                        variant="secondary"
                        disabled={save.isPending}
                        onClick={() => {
                          if (confirm(t`移除连接并清除该连接的知识快照？`))
                            act("remove", n);
                        }}
                      >{t`移除连接`}</Button>
                    </div>
                    {c.Tools?.map((tool) => (
                      <div key={tool.Name} className="mt-3">
                        <details>
                          <summary className="cursor-pointer break-all">
                            {tool.Name} · {tool.ReadOnly ? t`声明只读` : t`可能写入`} ·{" "}
                            {tool.Digest.slice(0, 8)}
                          </summary>
                          <pre className="whitespace-pre-wrap break-all">
                            {JSON.stringify(tool.Schema, null, 2)}
                          </pre>
                        </details>
                        <div className="flex gap-2 flex-wrap mt-1">
                          <Button
                            size="sm"
                            variant="secondary"
                            disabled={save.isPending}
                            onClick={() =>
                              act(
                                c.Allowed[tool.Name] ? "revoke" : "grant",
                                n,
                                tool.Name,
                              )
                            }
                          >
                            {c.Allowed[tool.Name]
                              ? t`撤权并清除知识`
                              : t`授权此工具`}
                          </Button>
                          {c.Allowed[tool.Name] && tool.ReadOnly && (
                            <Button
                              size="sm"
                              disabled={save.isPending || c.Paused}
                              onClick={() => act("sync", n, tool.Name)}
                            >{t`调用并同步知识`}</Button>
                          )}
                        </div>
                        {c.Sources[tool.Name] && (
                          <p>{t`已同步修订 ${c.Sources[tool.Name].Revision.slice(0, 12)}`}
                          </p>
                        )}
                      </div>
                    ))}
                  </>
                ),
              };
            })}
          />
        )}
        {(save.error || error) && (
          <p role="alert">{(save.error || error)?.message}</p>
        )}
        {data?.History && (
          <details>
            <summary className="cursor-pointer">{t`连接操作记录`}</summary>
            {data.History.map((line, i) => (
              <p key={i} className="break-all">
                {line}
              </p>
            ))}
          </details>
        )}
      </CardContent>
    </Card>
  );
}
