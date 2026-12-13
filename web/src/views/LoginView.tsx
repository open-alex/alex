import { useEffect, useState, type FormEvent } from "react";
import { KeyRound, LogIn, Terminal } from "lucide-react";
import { api, ApiError } from "../api/client";
import { Button } from "../components/beautifui/Button";

interface LoginViewProps {
  hubId: string;
  onAuthenticated: () => void;
}

export default function LoginView({ hubId, onAuthenticated }: LoginViewProps) {
  const [token, setToken] = useState("");
  const [remember, setRemember] = useState(true);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [feishuSSOEnabled, setFeishuSSOEnabled] = useState(false);

  useEffect(() => {
    let active = true;
    fetch("/api/v1/auth/feishu/status", { credentials: "same-origin" })
      .then((res) => (res.ok ? res.json() : null))
      .then((data: { enabled?: boolean } | null) => {
        if (active && data?.enabled) {
          setFeishuSSOEnabled(true);
        }
      })
      .catch(() => {
        // Ignore SSO probe errors; Access Token login remains available.
      });
    return () => {
      active = false;
    };
  }, []);

  const handleFeishuSSO = () => {
    const next = `${window.location.pathname}${window.location.search}` || "/";
    window.location.href = `/api/v1/auth/feishu/start?next=${encodeURIComponent(next)}`;
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!token.trim() || loading) return;
    setLoading(true);
    setError(null);
    try {
      await api.login(token.trim(), remember);
      onAuthenticated();
    } catch (err) {
      const status = err instanceof ApiError ? err.status : 0;
      switch (status) {
        case 401:
          setError("令牌无效或已过期，请核对所属 Hub 和复制的内容。");
          break;
        case 403:
          setError("这枚令牌没有网页登录权限。请使用所有者访问令牌。");
          break;
        case 429:
          setError("登录尝试过于频繁，请稍后再试。");
          break;
        default:
          setError("暂时无法登录，请检查 Hub 地址和网络连接。");
      }
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="ade-ambient-hero flex min-h-dvh items-center justify-center bg-page p-4 text-ink">
      <div className="ade-card ade-view-enter w-full max-w-md overflow-hidden">
        <div className="border-b border-line px-6 py-5">
          <div className="flex items-center gap-2.5">
            <span className="flex size-8 items-center justify-center rounded-control bg-ink text-canvas">
              <Terminal className="size-4" />
            </span>
            <div>
              <h1 className="text-[15px] font-semibold text-ink">Alex</h1>
              <p className="text-[12px] text-ink-3">
                个人工作中枢 · Hub {hubId}
              </p>
            </div>
          </div>
        </div>

        <form onSubmit={(e) => void handleSubmit(e)} className="space-y-4 p-6">
          {feishuSSOEnabled && (
            <div className="space-y-2.5">
              <Button
                type="button"
                variant="secondary"
                size="md"
                className="w-full"
                onClick={handleFeishuSSO}
              >
                <LogIn className="size-4" />
                使用飞书账号一键登录
              </Button>
              <div className="flex items-center gap-2 text-[11px] text-ink-3">
                <span className="h-px flex-1 bg-line" />
                <span>或使用访问令牌</span>
                <span className="h-px flex-1 bg-line" />
              </div>
            </div>
          )}

          <div className="space-y-1.5">
            <label htmlFor="alex-token-input" className="block text-[12.5px] font-medium text-ink-2">
              所有者访问令牌
            </label>
            <div className="relative">
              <KeyRound className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-ink-3" />
              <input
                id="alex-token-input"
                type="password"
                aria-describedby="token-hint"
                autoFocus
                value={token}
                onChange={(e) => {
                  setToken(e.target.value);
                  setError(null);
                }}
                placeholder="alex_tok_..."
                className="ade-input pl-9 font-mono text-[13px]"
              />
            </div>
            <p id="token-hint" className="text-[12px] leading-relaxed text-ink-2">
              按快速入门首次启动时，请从 Hub 终端复制
              <code className="mx-1 font-mono">ALEX_BOOTSTRAP_TOKEN=</code>
              后面的值。请勿使用节点配对令牌，也不要分享令牌或截图。
            </p>
            <label className="mt-2.5 flex cursor-pointer items-center gap-2 text-[12px] text-ink-2 select-none">
              <input
                type="checkbox"
                checked={remember}
                onChange={(e) => setRemember(e.target.checked)}
                className="accent-[var(--accent)]"
              />
              <span>在这台设备上保持登录（最长 30 天）</span>
            </label>
            <p className="text-[11.5px] text-ink-3">
              {remember
                ? "共用设备请取消勾选。登录后可在「系统设置 → 令牌与会话」管理登录设备。"
                : "仅保留当前浏览器会话，最长 12 小时。离开共用设备前请主动退出。"}
            </p>
          </div>

          {error && (
            <p role="alert" className="rounded-control bg-red-tint px-3 py-2 text-[12.5px] text-red">
              {error}
            </p>
          )}

          <Button
            type="submit"
            variant="primary"
            size="md"
            className="w-full"
            disabled={!token.trim() || loading}
          >
            {loading ? "正在登录…" : "登录工作台"}
          </Button>
        </form>
      </div>
    </div>
  );
}
