import { Component, type ErrorInfo, type ReactNode } from "react";
import { AlertTriangle, RefreshCw } from "lucide-react";
import { Button } from "../beautifui/Button";

interface Props {
  children: ReactNode;
}

interface State {
  error: Error | null;
}

export class ErrorBoundary extends Component<Props, State> {
  state: State = { error: null };

  static getDerivedStateFromError(error: Error): State {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error("Alex Web UI caught rendering error:", error, info.componentStack);
  }

  render() {
    if (this.state.error) {
      return (
        <div className="flex min-h-dvh items-center justify-center bg-page p-6 text-ink">
          <div className="ade-card w-full max-w-md p-6">
            <div className="flex items-center gap-2.5 text-red">
              <AlertTriangle className="size-5 shrink-0" />
              <h1 className="text-[15px] font-semibold text-ink">Something went wrong</h1>
            </div>
            <p className="mt-2 text-[13px] leading-relaxed text-ink-2">
              {this.state.error.message || "An unexpected UI error occurred."}
            </p>
            <div className="mt-5 flex items-center gap-2">
              <Button
                variant="primary"
                size="sm"
                onClick={() => {
                  this.setState({ error: null });
                  window.location.reload();
                }}
              >
                <RefreshCw className="size-3.5" />
                Reload workspace
              </Button>
            </div>
          </div>
        </div>
      );
    }
    return this.props.children;
  }
}
