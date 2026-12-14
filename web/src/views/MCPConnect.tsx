import { useState } from "react";
import { api, ApiError, type ExternalMCPServerDTO } from "../api/client";

export function MCPConnect({
  servers,
  refresh,
  unavailable,
}: {
  servers: ExternalMCPServerDTO[];
  refresh: () => void;
  unavailable: boolean;
}) {
  const [name, setName] = useState("");
  const [http, setHTTP] = useState(true);
  const [address, setAddress] = useState("");
  const [token, setToken] = useState("");
  const [args, setArgs] = useState("");
  const [allow, setAllow] = useState(false);
  const [pending, setPending] = useState(false);
  const [confirmReplace, setConfirmReplace] = useState(false);
  const [result, setResult] = useState("");
  const [error, setError] = useState("");
  const replacing = servers.some((s) => s.name === name.trim());
  async function connect(confirmedReplace = false) {
    if (pending || unavailable || !address.trim() || !name.trim()) return;
    setResult("");
    setError("");
    if (http) {
      const endpoint = URL.parse(address.trim());
      if (
        !endpoint ||
        !["http:", "https:"].includes(endpoint.protocol) ||
        endpoint.username ||
        endpoint.password ||
        endpoint.hash
      ) {
        setError("请填写 HTTP 或 HTTPS 地址，去掉地址中的账号、密码和 # 片段。令牌请单独填写。");
        return;
      }
    }
    if (replacing && !confirmedReplace) {
      setConfirmReplace(true);
      return;
    }
    setConfirmReplace(false);
    setPending(true);
    try {
      const server = await api.registerExternalMCP({
        name: name.trim(),
        external_safe: allow,
        ...(http
          ? { url: address.trim(), bearer_token: token.trim() || undefined }
          : { command: address.trim(), args: args.trim() ? args.trim().split(/\s+/) : [] }),
      });
      setResult(
        "已接入 " +
          server.name +
          "，发现 " +
          (server.tools?.length ?? 0) +
          " 个工具。请在服务卡片里设置启用范围。",
      );
      setName("");
      setAddress("");
      setArgs("");
      setAllow(false);
      refresh();
    } catch (err) {
      if (!http && err instanceof ApiError && err.status === 403) {
        setError("Hub 未允许本地命令。请改用 HTTP，或联系管理员核对 --allow-stdio-mcp。");
        return;
      }
      setError(
        http
          ? "连接失败。请核对服务地址、授权和 Streamable HTTP 支持。"
          : "启动失败。请检查 Hub 的本地命令权限、程序和参数。",
      );
    } finally {
      setToken("");
      setPending(false);
    }
  }
  return (
    <section className="ade-card mb-4 p-4">
      <h3 className="text-sm font-semibold">接入 MCP 服务</h3>
      <p className="my-2 text-xs text-ink-2">
        连接由整个 Hub 共用。Alex 任务默认不能调用，请在服务卡片中按空间启用。Hub
        重启后需重新连接并再次启用。已有直接访问 Hub 网关权限的客户端按原权限访问，不受任务范围限制。
      </p>
      <form
        onChange={() => {
          setError("");
          setResult("");
        }}
        onSubmit={(e) => {
          e.preventDefault();
          void connect();
        }}
      >
        <fieldset disabled={pending || unavailable} className="space-y-3">
          <div className="grid items-end gap-3 text-xs sm:grid-cols-2">
            <label>
              服务名称
              <input
                required
                className="ade-input"
                placeholder="例如 project"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </label>
            <label>
              连接方式
              <select
                className="ade-input"
                value={http ? "http" : "stdio"}
                onChange={(e) => {
                  setHTTP(e.target.value === "http");
                  setToken("");
                  setAddress("");
                  setArgs("");
                  setAllow(false);
                  setError("");
                  setResult("");
                }}
              >
                <option value="http">远端服务 · HTTP</option>
                <option value="stdio">Hub 本地命令 · STDIO</option>
              </select>
            </label>
            {http ? (
              <>
                <label>
                  服务地址
                  <input
                    type="url"
                    required
                    value={address}
                    placeholder="https://mcp.example.com/mcp"
                    className="ade-input"
                    onChange={(e) => setAddress(e.target.value)}
                  />
                </label>
                <label>
                  访问令牌（可选）
                  <input
                    type="password"
                    autoComplete="off"
                    className="ade-input"
                    placeholder="请勿把凭据写入地址"
                    value={token}
                    onChange={(e) => setToken(e.target.value)}
                  />
                </label>
              </>
            ) : (
              <>
                <label>
                  可执行程序
                  <input
                    required
                    className="ade-input"
                    value={address}
                    onChange={(e) => setAddress(e.target.value)}
                  />
                </label>
                <label>
                  参数（以空格分隔）
                  <input className="ade-input" value={args} onChange={(e) => setArgs(e.target.value)} />
                </label>
              </>
            )}
          </div>
          {!http && (
            <p className="text-xs text-orange">
              命令在 Hub 主机运行。默认禁用，需要管理员开启
              --allow-stdio-mcp。仅使用可信程序，参数中不要包含凭据。
            </p>
          )}
          <div className="library-between">
            <label className="text-xs">
              <input type="checkbox" checked={allow} onChange={(e) => setAllow(e.target.checked)} />{" "}
              也允许在外部接待中使用此服务的工具
            </label>
            <button className="library-cta" disabled={!name.trim() || !address.trim()} type="submit">
              {pending ? "正在连接…" : replacing ? "替换同名服务" : "连接服务"}
            </button>
          </div>
        </fieldset>
      </form>
      {unavailable && <p role="alert">无法核对同名服务，请先重新加载。</p>}
      {result && <p role="status">{result}</p>}
      {error && <p role="alert">{error}</p>}
      {confirmReplace && (
        <dialog
          className="lw-modal"
          ref={(el) => {
            if (el && !el.open) el.showModal();
          }}
          onCancel={(e) => {
            if (pending) e.preventDefault();
            else setConfirmReplace(false);
          }}
        >
          <h2>确认替换同名 MCP 服务「{name.trim()}」？</h2>
          <p>
            同名服务已存在。替换会影响整个 Hub，各空间的 Alex 执行需要重新启用此连接。请核对地址或命令后再确认。
          </p>
          <div className="lw-row lw-modal-actions">
            <button
              type="button"
              className="lw-sub"
              disabled={pending}
              onClick={() => setConfirmReplace(false)}
            >
              返回修改
            </button>
            <button
              type="button"
              className="lw-cta"
              disabled={pending}
              onClick={() => void connect(true)}
            >
              {pending ? "正在替换…" : "确认替换连接"}
            </button>
          </div>
        </dialog>
      )}
    </section>
  );
}
