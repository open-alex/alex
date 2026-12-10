import { CheckCircle2, AlertCircle, Info, X } from "lucide-react";

export interface ToastItem {
  id: string;
  tone: "success" | "error" | "info";
  message: string;
}

export function ToastStack({
  toasts,
  onDismiss,
}: {
  toasts: ToastItem[];
  onDismiss: (id: string) => void;
}) {
  if (toasts.length === 0) return null;
  return (
    <div
      aria-live="polite"
      className="pointer-events-none fixed right-4 bottom-4 z-50 flex w-full max-w-sm flex-col gap-2"
    >
      {toasts.map((t) => {
        const icon =
          t.tone === "success" ? (
            <CheckCircle2 className="size-4 shrink-0 text-green" />
          ) : t.tone === "error" ? (
            <AlertCircle className="size-4 shrink-0 text-red" />
          ) : (
            <Info className="size-4 shrink-0 text-accent" />
          );
        return (
          <div
            key={t.id}
            className="pointer-events-auto flex items-start gap-2.5 rounded-card bg-surface px-3.5 py-2.5 text-[13px] text-ink shadow-raised"
            style={{ animation: "fade-up 200ms cubic-bezier(0.23,1,0.32,1) both" }}
          >
            <span className="mt-0.5">{icon}</span>
            <p className="min-w-0 flex-1 leading-snug text-ink">{t.message}</p>
            <button
              type="button"
              aria-label="Dismiss notification"
              onClick={() => onDismiss(t.id)}
              className="rounded-control p-0.5 text-ink-3 transition-colors hover:bg-hover hover:text-ink"
            >
              <X className="size-3.5" />
            </button>
          </div>
        );
      })}
    </div>
  );
}
