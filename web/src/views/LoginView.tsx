import { useEffect, useState, type FormEvent } from "react";
import { KeyRound, LogIn, Terminal } from "lucide-react";
import { api } from "../api/client";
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
      setError(err instanceof Error ? err.message : "Authentication failed");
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
                Personal Agentic Development Environment · hub:{hubId}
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
                <span>或使用 Access Token</span>
                <span className="h-px flex-1 bg-line" />
              </div>
            </div>
          )}

          <div className="space-y-1.5">
            <label htmlFor="alex-token-input" className="block text-[12.5px] font-medium text-ink-2">
              Owner Access Token
            </label>
            <div className="relative">
              <KeyRound className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-ink-3" />
              <input
                id="alex-token-input"
                type="password"
                autoFocus
                value={token}
                onChange={(e) => setToken(e.target.value)}
                placeholder="alex_tok_..."
                className="ade-input pl-9 font-mono text-[13px]"
              />
            </div>
            <label className="mt-2.5 flex cursor-pointer items-center gap-2 text-[12px] text-ink-2 select-none">
              <input
                type="checkbox"
                checked={remember}
                onChange={(e) => setRemember(e.target.checked)}
                className="accent-[var(--accent)]"
              />
              <span>保持登录状态（30 天持久化 <code className="font-mono">HttpOnly</code> Cookie）</span>
            </label>
            <p className="text-[11.5px] text-ink-3">
              {remember
                ? "关闭浏览器后自动恢复登录；在 Settings → Tokens 撤销对应令牌将立即注销此设备。"
                : "仅保留当前浏览器会话（关闭窗口后失效，服务端最长 12 小时）。"}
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
            {loading ? "Signing in…" : "Sign in to Workspace"}
          </Button>
        </form>
      </div>
    </div>
  );
}
