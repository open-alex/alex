/** 几样里选一样，和左栏那一排是同一个样子。 */
export function Seg<T extends string>({ label, value, options, onPick, tabs }: { label: string; value: T; options: [T, string, number?][]; onPick: (v: T) => void; tabs?: boolean }) {
  return (
    <div role={tabs ? "tablist" : "radiogroup"} aria-label={label} className="hm-tabs">
      {options.map(([v, name, count]) => (
        <button key={v} type="button" role={tabs ? "tab" : "radio"} {...{ [tabs ? "aria-selected" : "aria-checked"]: v === value }} onClick={() => onPick(v)}>
          <span className="ell">{name}</span>{!!count && <span className="num">{count}</span>}
        </button>
      ))}
    </div>
  );
}
