import { t } from "@lingui/core/macro";
import { Search, X } from "lucide-react";
import { useState, type ReactNode } from "react";
import { Button } from "@/components/affect/button-clean";
import { Checkbox } from "@/components/affect/checkbox-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { TextField } from "@/components/affect/text-field-clean";

export interface Choice<T> { key: string; label: string; note?: string; group?: string; value: T }

export interface PicksProps<T> {
  title: string;
  hint?: string;
  /** 打开挑的时候要先知道的一句。 */
  note?: string;
  picked: T[];
  /** 现在能选的。还没读到就是 undefined。 */
  choices?: Choice<T>[];
  error?: string;
  /** 一条都没有时说清去哪里添。 */
  nothing: ReactNode;
  keyOf: (one: T) => string;
  nameOf: (one: T) => string;
  onChange: (next: T[]) => void;
  readOnly?: boolean;
  /** 选过的那一行右边再放点什么，比如「只查」还是「会改」。 */
  extra?: (one: T, set: (next: T) => void, now?: T) => ReactNode;
  /** 选过的东西和现在的对不上时说一句。 */
  stale?: (one: T, now?: T) => string;
}

export function Picks<T>({ title, hint, note, picked, choices, error, nothing, keyOf, nameOf, onChange, readOnly, extra, stale }: PicksProps<T>) {
  const [open, setOpen] = useState(false);
  const [text, setText] = useState("");
  const now = new Map(choices?.map((c) => [c.key, c]));
  const chosen = new Set(picked.map(keyOf));
  const word = text.trim().toLowerCase();
  const shown = (choices ?? []).filter((c) => [c.label, c.note, c.group].join(" ").toLowerCase().includes(word));
  const groups = [...new Set(shown.map((c) => c.group ?? ""))];
  const toggle = (c: Choice<T>) => onChange(chosen.has(c.key) ? picked.filter((one) => keyOf(one) !== c.key) : [...picked, c.value]);
  return (
    <section aria-label={title} className="flex flex-col gap-1.5">
      <div className="flex items-center gap-2">
        <h3 className="m-0 text-[12.5px] font-medium text-[var(--ink)]">{title}</h3>
        {picked.length > 0 && <span className="font-mono text-[11.5px] tabular-nums text-[var(--ink-3)]">{picked.length}</span>}
        {!readOnly && <Button className="ml-auto" size="sm" variant="secondary" onClick={() => setOpen(true)}>{t`选择`}</Button>}
      </div>
      {hint && <p className="m-0 text-[12px] text-[var(--ink-3)]">{hint}</p>}
      {picked.length === 0 ? (
        <p className="m-0 rounded-lg border border-dashed border-[var(--border)] px-3 py-2 text-[12px] text-[var(--ink-3)]">{t`没有选`}</p>
      ) : (
        <ul className="m-0 list-none divide-y divide-[var(--hairline)] rounded-lg border border-[var(--border)] p-0">
          {picked.map((one) => {
            const key = keyOf(one);
            const problem = choices && (stale?.(one, now.get(key)?.value) ?? (now.has(key) ? "" : t`已经不在了`));
            return (
              <li key={key} className="flex min-h-9 flex-wrap items-center gap-x-2 gap-y-1 px-3 py-1.5 text-[12.5px]">
                <span className="min-w-0 flex-1 basis-32 break-words">{nameOf(one)}</span>
                {problem && <span className="text-[12px] text-[var(--attention-fg)]">{problem}</span>}
                {!readOnly && extra?.(one, (next) => onChange(picked.map((old) => (old === one ? next : old))), now.get(key)?.value)}
                {!readOnly && <IconButton size="sm" label={t`去掉 ${nameOf(one)}`} icon={<X className="size-3.5" strokeWidth={1.75} />} onClick={() => onChange(picked.filter((old) => old !== one))} />}
              </li>
            );
          })}
        </ul>
      )}
      <Dialog open={open} onOpenChange={setOpen} title={title} footer={<Button size="sm" variant="primary" onClick={() => setOpen(false)}>{t`选好了`}</Button>} closeLabel={t`关闭`}>
        <div className="flex flex-col gap-3">
          {error ? (
            <p role="alert" className="m-0 text-[12.5px] text-[var(--danger-fg)]">{error}</p>
          ) : !choices ? (
            <p role="status" className="m-0 text-[12.5px] text-[var(--ink-3)]">{t`正在读取…`}</p>
          ) : choices.length === 0 ? (
            <div className="text-[12.5px] leading-relaxed text-[var(--ink-2)]">{nothing}</div>
          ) : (
            <>
              {note && <p className="m-0 text-[12px] leading-relaxed text-[var(--ink-2)]">{note}</p>}
              {choices.length > 7 && <TextField size="sm" aria-label={t`搜索`} placeholder={t`搜索`} prefix={<Search className="size-3.5" strokeWidth={1.75} />} value={text} onChange={(e) => setText(e.target.value)} />}
              {shown.length === 0 && <p className="m-0 text-[12.5px] text-[var(--ink-3)]">{t`没有对得上的`}</p>}
              {groups.map((group) => (
                <div key={group} className="flex flex-col gap-1.5">
                  {group && <h4 className="m-0 text-[11.5px] font-medium text-[var(--ink-3)]">{group}</h4>}
                  {shown.filter((c) => (c.group ?? "") === group).map((c) => (
                    <Checkbox key={c.key} label={c.label} description={c.note} checked={chosen.has(c.key)} onChange={() => toggle(c)} />
                  ))}
                </div>
              ))}
            </>
          )}
        </div>
      </Dialog>
    </section>
  );
}
