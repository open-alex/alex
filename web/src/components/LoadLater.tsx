import { t } from "@lingui/core/macro";
import { Component, lazy, Suspense, type ComponentType, type ReactNode } from "react";
import { Button } from "@/components/affect/button-clean";

// 用到才取的部分按内容起名，上线后旧页面再去取就没有了。哪些错误是这样来的，构建时加的那段代码会说。
const missing = new WeakSet<Error>();
window.addEventListener("vite:preloadError", (e) => missing.add(e.payload));

/** 里面画不出来，只影响这一块。没取到的给刷新：React 记得住失败，再画一次也没用；不替人刷新，手边可能有没写完的话。 */
export class Apart extends Component<{ children: ReactNode; broken?: ReactNode }, { error?: Error }> {
  state: { error?: Error } = {};
  static getDerivedStateFromError = (error: Error) => ({ error });
  render() {
    const { error } = this.state;
    if (!error) return this.props.children;
    if (missing.has(error)) return (
      <div role="alert" className="m-auto flex flex-wrap items-center justify-center gap-3 px-6 py-8 text-center text-[13px] text-[var(--ink-2)]">
        {navigator.onLine ? t`新版本已上线，刷新后可以继续用这里` : t`网络断了，连上以后刷新，就可以继续用这里`}
        <Button size="sm" variant="secondary" onClick={() => window.location.reload()}>{t`刷新`}</Button>
      </div>
    );
    if (this.props.broken) return this.props.broken;
    throw error;
  }
}

/** 用到才取的部分，取的时候先放着 waiting。 */
export function later<P extends object>(load: () => Promise<ComponentType<P>>, waiting?: ReactNode) {
  const Part = lazy(async () => ({ default: await load() }));
  return (props: P) => <Apart><Suspense fallback={waiting}><Part {...props} /></Suspense></Apart>;
}
