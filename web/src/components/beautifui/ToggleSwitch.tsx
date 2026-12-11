interface ToggleSwitchProps {
  checked: boolean;
  onChange: (next: boolean) => void;
  label: string;
  description?: string;
  disabled?: boolean;
  className?: string;
}

/** Custom accessible toggle switch replacing native HTML checkboxes. */
export function ToggleSwitch({
  checked,
  onChange,
  label,
  description,
  disabled = false,
  className = "",
}: ToggleSwitchProps) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={`flex w-full items-center justify-between gap-3 rounded-[9px] border border-line bg-inset px-3 py-2 text-left transition-colors hover:bg-hover disabled:opacity-50 ${className}`}
    >
      <span className="min-w-0">
        <span className="block text-[12px] font-medium text-ink">{label}</span>
        {description && (
          <span className="mt-0.5 block text-[11px] text-ink-3">{description}</span>
        )}
      </span>
      <span
        aria-hidden
        className={`inline-flex h-[19px] w-[34px] shrink-0 items-center rounded-full p-0.5 transition-colors ${
          checked ? "bg-accent" : "bg-line-strong"
        }`}
      >
        <span
          className={`size-[15px] rounded-full bg-white shadow-xs transition-transform ${
            checked ? "translate-x-[15px]" : "translate-x-0"
          }`}
        />
      </span>
    </button>
  );
}
