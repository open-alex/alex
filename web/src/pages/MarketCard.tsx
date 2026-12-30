import { t } from "@lingui/core/macro";
import { useState } from "react";
import { Link } from "wouter";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, reqJSON, webHeaders } from "@/api/client";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Button } from "@/components/affect/button-clean";
import { TextField } from "@/components/affect/text-field-clean";

type Service = {
  Name: string;
  Remote: boolean;
  Unpinned: boolean;
  Unsupported: boolean;
  Endpoint: { command: string; args: string[] | null; url: string };
  RootEnv: Record<string, string> | null;
  Sensitive: Record<string, boolean> | null;
  Variables: Record<string, string> | null;
};
type Installation = {
  URL: string;
  Node: string;
  Entry: string;
  Skills: string[] | null;
  LocalSkills: string[] | null;
  SkillIssues: Record<string, string> | null;
  Package: {
    Key: string;
    SHA: string;
    MarketSHA: string;
    Review: string;
    Name: string;
    Version: string;
    Files: Record<string, string>;
    Services: Service[] | null;
    Skipped: string[] | null;
  };
};
type Market = {
  Revision: number;
  Sites: { URL: string; Disabled: boolean; Access: Record<string, string> }[];
  Retired?: Record<string, { Node: string; Name: string }>;
  Installed: Record<string, Installation>;
  Connected: Record<string, string>;
  Entries:
    | {
        ID: string;
        Name: string;
        Description: string;
        Kind: string;
        Reason: string;
        Version: string;
        Source: string;
      }[]
    | null;
  MarketSHA: string;
  Preview: Installation | null;
};
const path = "/api/v1/settings/market";
const key = ["pluginMarket"];
const row = "grid min-w-0 gap-2 border-t border-[var(--hairline)] py-3";
const buttons = "flex flex-wrap items-center gap-2";

function accessMessage(code: string) {
  switch (code) {
    case "":
      return t`可访问`;
    case "missing":
      return t`可访问，没有清单`;
    case "fetch":
      return t`拉取失败，请检查地址、网络和设备的 Git 凭据`;
    case "storage":
      return t`设备无法写入插件目录`;
    case "invalid":
      return t`市场清单无效`;
    default:
      return t`设备离线、版本不兼容或连接超时`;
  }
}

function ServiceDetails({ service: s }: { service: Service }) {
  const ep = s.Endpoint;
  return (
    <>
      <strong>{s.Name} · MCP</strong>
      {s.Remote && <p>{t`远程服务，会向该地址发送请求`}</p>}
      {s.Unpinned && <p>{t`未固定版本，启动时可能下载并运行新代码`}</p>}
      {s.Unsupported ? (
        <p>{t`不支持此启动配置，请检查地址、参数和环境变量引用`}</p>
      ) : (
        <>
          <pre className="whitespace-pre-wrap break-all rounded bg-[var(--fill)] p-2 text-xs">
            {ep.url ||
              [ep.command, ...(ep.args ?? [])]
                .map((arg) => JSON.stringify(arg))
                .join(" ")}
          </pre>
          {Object.entries({ ...s.Variables, ...s.RootEnv }).map(
            ([env, input]) => (
              <code key={env}>
                {env} ← {input}
              </code>
            ),
          )}
        </>
      )}
    </>
  );
}

function Summary({ item }: { item: Installation }) {
  const p = item.Package;
  return (
    <>
      <strong>
        {p.Name} {p.Version}
      </strong>
      <small className="break-all">
        {t`市场提交`} {p.MarketSHA}
        <br />
        {t`插件提交`} {p.SHA}
      </small>
      {!!item.Skills?.length && (
        <Link className="underline" href="/settings?section=skills">
          {t`技能`} · {item.Skills.join(", ")}
        </Link>
      )}
      {!!item.LocalSkills?.length && (
        <p>
          {t`以下技能引用插件目录，只能在安装设备上使用`} ·{" "}
          {item.LocalSkills.join(", ")}
        </p>
      )}
      {Object.entries(item.SkillIssues ?? {}).map(([name, reason]) => (
        <p key={name}>
          {t`已跳过技能`} · {name} ·{" "}
          {reason === "files"
            ? t`文件无法读取、编码无效或超出大小限制`
            : reason === "conflict"
              ? t`技能重名或技能库已满`
              : t`技能格式不支持、资源无效或包含敏感信息`}
        </p>
      ))}
      {!!p.Skipped?.length && (
        <p>
          {t`未加载`} · {p.Skipped.join(", ")}
        </p>
      )}
    </>
  );
}

function Changes({
  before,
  after,
}: {
  before: Installation;
  after: Installation;
}) {
  const a = before.Package.Files,
    b = after.Package.Files;
  const names = [...new Set([...Object.keys(a), ...Object.keys(b)])].filter(
    (n) => a[n] !== b[n],
  );
  return (
    <>
      <p>{t`更新后须重新启用技能、同意启动并授权工具。`}</p>
      <ul className="max-h-48 overflow-y-auto">
        {names.map((n) => (
          <li key={n}>
            {!(n in a) ? t`新增` : !(n in b) ? t`删除` : t`修改`} · {n}
          </li>
        ))}
        {!names.length && <li>{t`插件文件没有变化`}</li>}
      </ul>
    </>
  );
}

export function MarketCard() {
  const qc = useQueryClient();
  const { data, error } = useQuery({
    queryKey: key,
    queryFn: () =>
      reqJSON<Market>(path, { headers: webHeaders, cache: "no-store" }),
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  });
  const devices = useQuery({
    queryKey: ["managedSkills"],
    queryFn: api.managedSkills,
    gcTime: 0,
  });
  const nodes = devices.data?.nodes ?? [];
  const [choice, choose] = useState("");
  const [address, setAddress] = useState("");
  const [catalog, setCatalog] = useState("");
  const [busy, setBusy] = useState(false);
  const [warning, warn] = useState("");
  // 默认用 Hub 所在的设备：它和页面是同一版本，一定支持市场。
  const node =
    choice ||
    nodes.find((n) => n.name === "local" && n.online)?.id ||
    nodes.find((n) => n.online)?.id ||
    nodes[0]?.id ||
    "";
  const label = (id: string) => nodes.find((n) => n.id === id)?.name || id;
  const installed = Object.values(data?.Installed ?? {});
  const preview = data?.Preview;
  const previous = installed.find(
    (i) =>
      i.Node === preview?.Node &&
      i.URL === preview.URL &&
      i.Entry === preview.Entry,
  );
  async function act(
    Action: string,
    URL: string,
    extra: Record<string, unknown> = {},
  ) {
    if (busy || !data) return;
    setBusy(true);
    warn("");
    try {
      const next = await reqJSON<Market>(path, {
        method: "POST",
        headers: webHeaders,
        body: JSON.stringify({
          Revision: data.Revision,
          Action,
          URL,
          Node: node,
          ...extra,
        }),
      });
      qc.setQueryData(key, next);
      setCatalog(Action === "browse" ? URL : "");
      if (Action === "add") setAddress("");
      if (["install", "uninstall", "consent"].includes(Action)) {
        void qc.invalidateQueries({ queryKey: ["managedSkills"] });
        void qc.invalidateQueries({ queryKey: ["connectors"] });
      }
    } catch (e) {
      warn((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <Card>
      <CardHeader
        title={t`插件市场`}
        description={t`使用所选设备的 Git 凭据读取市场。安装只保存文件，技能默认关闭。`}
      />
      <CardContent className="grid min-w-0 gap-3 text-[13px] [overflow-wrap:anywhere]">
        <label>
          {t`安装设备`}{" "}
          <select
            className="ws-input max-w-full"
            value={node}
            disabled={busy}
            onChange={(e) => {
              choose(e.target.value);
              setCatalog("");
              if (data)
                qc.setQueryData(key, { ...data, Preview: null, Entries: null });
            }}
          >
            {nodes.map((n) => (
              <option key={n.id} value={n.id}>
                {n.name} · {n.online ? t`在线` : t`离线`}
              </option>
            ))}
          </select>
        </label>
        <form
          className="flex flex-wrap items-end gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            void act("add", address.trim());
          }}
        >
          <TextField
            className="min-w-0 flex-1 basis-52"
            label={t`市场 Git 地址`}
            placeholder="https://github.com/…"
            value={address}
            onChange={(e) => setAddress(e.target.value)}
          />
          <Button
            size="sm"
            type="submit"
            disabled={!address.trim() || busy || !data}
          >{t`添加市场`}</Button>
        </form>
        {(warning || error || devices.error) && (
          <p
            role="alert"
            ref={(el) => {
              el?.scrollIntoView({ block: "nearest" });
            }}
            className="text-[var(--danger-fg)]"
          >
            {warning || error?.message || devices.error?.message}
          </p>
        )}
        {busy && <p role="status">{t`正在处理…`}</p>}
        {Object.entries(data?.Retired ?? {}).map(([id, item]) => (
          <div className={row} key={id}>
            <p role="alert">
              {label(item.Node)} · {item.Name} ·{" "}
              {t`设备未能删除插件文件，请检查设备后重试`}
            </p>
            <div>
              <Button
                size="sm"
                disabled={busy}
                onClick={() => act("cleanup", "", { Entry: id })}
              >{t`重试`}</Button>
              {devices.data && !nodes.some((n) => n.id === item.Node) && (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={busy}
                  onClick={() => {
                    if (
                      confirm(
                        t`设备已解绑。清除提示后，设备上的文件仍需手动删除。继续吗？`,
                      )
                    )
                      void act("dismiss", "", { Entry: id });
                  }}
                >{t`清除提示`}</Button>
              )}
            </div>
          </div>
        ))}
        {data?.Sites.map((site, index) => (
          <section className={row} key={site.URL}>
            <strong>
              {index === 0 && t`官方市场` + " · "}
              {site.URL}
            </strong>
            {!Object.keys(site.Access).length && <p>{t`还没有浏览过`}</p>}
            {Object.entries(site.Access).map(([id, code]) => (
              <p key={id}>
                {label(id)} · {accessMessage(code)}
              </p>
            ))}
            <div className={buttons}>
              {!site.Disabled && (
                <Button
                  size="sm"
                  disabled={!node || busy}
                  onClick={() => act("browse", site.URL)}
                >{t`浏览市场`}</Button>
              )}
              <Button
                size="sm"
                variant="secondary"
                disabled={busy}
                onClick={() => act("toggle", site.URL)}
              >
                {site.Disabled ? t`启用市场` : t`停用市场`}
              </Button>
              {index !== 0 && (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={busy}
                  onClick={() => act("delete", site.URL)}
                >{t`删除市场`}</Button>
              )}
            </div>
            {catalog === site.URL && data.MarketSHA && (
              <>
                {!data.Entries?.length && <p>{t`清单中没有插件`}</p>}
                {data.Entries?.map((entry, i) => (
                  <div className={row} key={i}>
                    <strong>
                      {entry.Name} {entry.Version}
                    </strong>
                    <p>{entry.Description}</p>
                    <small>
                      {entry.Kind} {entry.Source}
                    </small>
                    {entry.Reason ? (
                      <p>
                        {entry.Reason === "kind"
                          ? t`暂不支持此来源类型`
                          : t`来源地址或路径无效，或包含凭据`}
                      </p>
                    ) : (
                      <div>
                        <Button
                          size="sm"
                          variant="secondary"
                          disabled={busy}
                          onClick={() =>
                            act("preview", site.URL, {
                              Entry: entry.ID,
                              MarketSHA: data.MarketSHA,
                            })
                          }
                        >{t`查看插件`}</Button>
                      </div>
                    )}
                  </div>
                ))}
              </>
            )}
          </section>
        ))}
        {preview && (
          <section
            ref={(el) => {
              el?.scrollIntoView({ block: "nearest" });
            }}
            className={row}
          >
            <strong>
              {label(preview.Node)} · {previous ? t`更新预览` : t`安装预览`}
            </strong>
            <Summary item={preview} />
            {previous && previous.Package.Key === preview.Package.Key ? (
              <p>{t`已是最新版本`}</p>
            ) : (
              <>
                {previous && <Changes before={previous} after={preview} />}
                {preview.Package.Services?.map((s, i) => (
                  <ServiceDetails key={i} service={s} />
                ))}
                <div>
                  <Button
                    size="sm"
                    disabled={busy}
                    onClick={() =>
                      act("install", preview.URL, {
                        Entry: preview.Entry,
                        Node: preview.Node,
                        Review: preview.Package.Review,
                        MarketSHA: preview.Package.MarketSHA,
                        SHA: preview.Package.SHA,
                      })
                    }
                  >
                    {previous ? t`确认更新` : t`安装插件`}
                  </Button>
                </div>
              </>
            )}
          </section>
        )}
        {!!installed.length && <strong>{t`已安装的插件`}</strong>}
        {installed.map((item) => {
          const p = item.Package;
          const target = { Node: item.Node, Entry: item.Entry };
          const disabled = data?.Sites.find(
            (s) => s.URL === item.URL,
          )?.Disabled;
          return (
            <section key={p.Key} className={row}>
              <p>
                {label(item.Node)} · {item.URL}
              </p>
              <Summary item={item} />
              <div className={buttons}>
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={busy || disabled}
                  onClick={() => act("preview", item.URL, target)}
                >{t`检查更新`}</Button>
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={busy}
                  onClick={() => {
                    if (confirm(t`卸载并删除插件文件、技能、连接和凭据？`))
                      void act("uninstall", item.URL, target);
                  }}
                >{t`卸载插件`}</Button>
              </div>
              {p.Services?.map((s, i) => (
                <div className={row} key={i}>
                  <ServiceDetails service={s} />
                  {!s.Unsupported &&
                    (data?.Connected[s.Name] === p.Key ? (
                      <Link
                        className="underline"
                        href="/settings?section=mcp"
                      >{t`前往 MCP 服务检查并授权工具`}</Link>
                    ) : (
                      <form
                        className="grid min-w-0 gap-2"
                        onSubmit={(e) => {
                          e.preventDefault();
                          const Values = Object.fromEntries(
                            new FormData(e.currentTarget),
                          );
                          HTMLFormElement.prototype.reset.call(e.currentTarget);
                          void act("consent", item.URL, {
                            ...target,
                            Review: p.Review,
                            Service: s.Name,
                            Values,
                          });
                        }}
                      >
                        {!!s.Endpoint.command && (
                          <p>{t`检查时会以设备用户身份运行此命令。敏感配置由 Hub 加密保存，仅传给该进程。`}</p>
                        )}
                        {[...new Set(Object.values(s.Variables ?? {}))].map(
                          (k) => (
                            <label key={k}>
                              {k}
                              <input
                                className="ws-input w-full"
                                name={k}
                                type={
                                  !s.Sensitive ||
                                  Object.entries(s.Variables ?? {}).some(
                                    ([env, input]) =>
                                      input === k && s.Sensitive?.[env],
                                  )
                                    ? "password"
                                    : "text"
                                }
                                autoComplete="new-password"
                                required
                              />
                            </label>
                          ),
                        )}
                        <div>
                          <Button
                            type="submit"
                            size="sm"
                            disabled={busy || disabled}
                          >
                            {s.Remote ? t`同意连接` : t`同意启动`}
                          </Button>
                        </div>
                      </form>
                    ))}
                </div>
              ))}
            </section>
          );
        })}
      </CardContent>
    </Card>
  );
}
