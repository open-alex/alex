import { t } from "@lingui/core/macro";
import { Component, type ErrorInfo, type ReactNode } from "react";
import { Button } from "@/components/kit/button";
import { cn } from "cn";
import { Code, Empty } from "@/components/kit/parts";

interface Props {
  children: ReactNode;
  /** Where it is. Going somewhere else tries again. */
  at?: string;
  /** What did not come out, when it is less than the page */
  name?: string;
  /** Where the message stands, when that is not the middle of the page */
  className?: string;
}
/** One part that cannot be drawn must not take the rest of the window with it. What went wrong stays readable, or nobody can say what it was. */
export class Safe extends Component<Props, { error?: Error; where?: string; told?: boolean }> {
  state: { error?: Error; where?: string; told?: boolean } = {};
  static getDerivedStateFromError = (error: Error) => ({ error });
  componentDidCatch(error: Error, { componentStack }: ErrorInfo) {
    this.setState({ where: componentStack ?? "" });
    window.reportError(error);
  }
  componentDidUpdate(was: Props) {
    if (this.state.error && was.at !== this.props.at) this.setState({ error: undefined, where: undefined, told: false });
  }
  render() {
    const { error, where, told } = this.state, { name, className = "m-auto w-full max-w-160" } = this.props;
    if (!error) return this.props.children;
    const said = [error.stack ?? String(error), where?.trim()].filter(Boolean).join("\n\n");
    return (
      <div role="alert" className={cn("overflow-y-auto px-4", className)}>
        <Empty title={name ? t`${name}出错了，没显示出来` : t`这一页出错了，没显示出来`} note={t`内容没有丢，其他地方照常能用。刷新以后还是这样，把出错详情发给 Alex。`}
          action={<><Button aria-expanded={!!told} onClick={() => this.setState({ told: !told })}>{t`出错详情`}</Button><Button variant="primary" onClick={() => window.location.reload()}>{t`刷新`}</Button></>} />
        {told && <Code label={t`出错详情`}>{said}</Code>}
      </div>
    );
  }
}
