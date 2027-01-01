import { t } from "@lingui/core/macro";
import { Search, X } from "lucide-react";
import { createContext, useContext, useId, type ComponentProps, type ReactNode } from "react";
import { cn } from "cn";
import { Checkbox as Box } from "@/components/ui/checkbox";
import { Field as Base, FieldContent, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input as Line } from "@/components/ui/input";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "@/components/ui/input-group";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch as Flip } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";

/* A form is written once and laid out by where it stands: on a page the name is on the left edge and a control of one width
   on the right edge; in a dialog the name stands above a control that fills the line. */
export const InDialog = createContext(false);

type Own = { name: ReactNode; note?: ReactNode; error?: ReactNode };
/** A name, a control, and what it does. The control takes the id, so the name belongs to it. */
export function Field({ name, note, error, children, tall, id }: Own & { /** The control needs the whole width */ tall?: boolean; id?: string; children: ReactNode }) {
  const above = useContext(InDialog) || tall, pad = useContext(InDialog) ? "" : "relative px-3 py-2.5";
  const under = error ? <FieldError className="text-xs">{error}</FieldError> : note && <FieldDescription className="text-xs">{note}</FieldDescription>;
  if (above) return <Base data-invalid={!!error || undefined} className={cn("gap-1.5!", pad)}><FieldLabel htmlFor={id}>{name}</FieldLabel>{children}{under}</Base>;
  return (
    <Base orientation="horizontal" data-invalid={!!error || undefined} className={cn(under ? "items-start!" : "items-center!", "justify-between gap-4! max-md:flex-col! max-md:items-stretch! max-md:gap-1.5!", pad)}>
      <FieldLabel htmlFor={id} className="min-h-8 w-40 flex-none! items-center max-md:min-h-0">{name}</FieldLabel>
      <div className="flex w-80 flex-none flex-col gap-1.5 max-md:w-full">{children}{under}</div>
    </Base>
  );
}

type Typed<T extends "input" | "textarea"> = Own & Omit<ComponentProps<T>, "name" | "onChange" | "value" | "size"> & { value: string; onChange: (value: string) => void; tall?: boolean };
export function TextField({ name, note, error, tall, onChange, id, className, ...rest }: Typed<"input">) {
  const own = useId(), at = id ?? own;
  return <Field {...{ name, note, error, tall }} id={at}><Line id={at} aria-invalid={!!error || undefined} className={cn("h-8", className)} autoComplete="off" onChange={(e) => onChange(e.target.value)} {...rest} /></Field>;
}
export function AreaField({ name, note, error, tall = true, onChange, id, rows = 3, className, ...rest }: Typed<"textarea">) {
  const own = useId(), at = id ?? own;
  return <Field {...{ name, note, error, tall }} id={at}><Textarea id={at} rows={rows} aria-invalid={!!error || undefined} className={cn("max-h-[50vh]", className)} onChange={(e) => onChange(e.target.value)} {...rest} /></Field>;
}

export interface Option { value: string; label: string; note?: string; disabled?: boolean; icon?: ReactNode }
type Options = readonly (Option | string)[];
const option = (it: Option | string): Option => typeof it === "string" ? { value: it, label: it } : it;
// Radix keeps "" for "nothing chosen". Here it is a choice like any other, usually "no project" or "automatic".
const NONE = "\u0000", given = (value: string) => value || NONE;
/** One of several that are too many, or too long, to lie open. */
export function Pick({ label, of, value, onChange, id, wide, disabled, placeholder, hooks }: {
  label: string; of: Options; value?: string; onChange: (value: string) => void; id?: string; wide?: boolean; disabled?: boolean; placeholder?: string; hooks?: { [data: `data-${string}`]: string | undefined };
}) {
  const now = value === undefined ? undefined : of.map(option).find((it) => it.value === value);
  return (
    <Select value={value === undefined ? "" : given(value)} onValueChange={(v) => onChange(v === NONE ? "" : v)} disabled={disabled}>
      <SelectTrigger id={id} size="sm" aria-label={label} className={cn("min-w-0", wide ? "h-8! w-full" : "w-auto max-w-60")} {...hooks}><SelectValue placeholder={placeholder}>{now && <>{now.icon}{now.label}</>}</SelectValue></SelectTrigger>
      <SelectContent position="popper">
        {of.map(option).map((it) => <SelectItem key={it.value} value={given(it.value)} disabled={it.disabled} textValue={it.label}>{it.icon}{it.label}{it.note && <span className="text-xs text-faint">{it.note}</span>}</SelectItem>)}
      </SelectContent>
    </Select>
  );
}
export function PickField({ name, note, error, of, value, onChange, disabled, placeholder, tall, label, hooks }: Own & Omit<ComponentProps<typeof Pick>, "label" | "id" | "wide"> & { tall?: boolean; label?: string }) {
  const id = useId();
  return <Field {...{ name, note, error, tall }} id={id}><Pick id={id} label={label ?? (typeof name === "string" ? name : "")} {...{ of, value, onChange, disabled, placeholder, hooks }} wide /></Field>;
}

/** One of two or three, all in view. It changes a value or how a list is shown, never the page. */
export function Chips<T extends string>({ label, of, value, onChange, wide, disabled }: { label: string; of: readonly { value: T; label: ReactNode; icon?: ReactNode; disabled?: boolean; title?: string }[]; value: T; onChange: (value: T) => void; wide?: boolean; disabled?: boolean }) {
  return (
    <ToggleGroup type="single" size="sm" spacing={0} aria-label={label} value={value} disabled={disabled} onValueChange={(v) => v && onChange(v as T)} className={cn("w-fit gap-0.5 rounded-[7px] bg-fill p-0.5 *:h-6! max-md:*:h-9!", wide && "w-full *:flex-1")}>
      {of.map((it) => <ToggleGroupItem key={it.value} value={it.value} disabled={it.disabled} title={it.title}>{it.icon}{it.label}</ToggleGroupItem>)}
    </ToggleGroup>
  );
}
export function ChipsField<T extends string>({ name, note, error, tall, label, ...rest }: Own & Omit<ComponentProps<typeof Chips<T>>, "label" | "wide"> & { tall?: boolean; label?: string }) {
  return <Field {...{ name, note, error, tall }}><Chips label={label ?? (typeof name === "string" ? name : "")} {...rest} wide /></Field>;
}

/** Any number out of a few, all in view: days of the week, kinds of messages. */
export const Toggles = <T extends string>({ label, of, value, onChange, disabled }: { label: string; of: readonly { value: T; label: ReactNode; name?: string }[]; value: readonly T[]; onChange: (value: T[]) => void; disabled?: boolean }) => (
  <ToggleGroup type="multiple" size="sm" spacing={0} aria-label={label} value={[...value]} disabled={disabled} onValueChange={(v) => onChange(v as T[])} className="w-full gap-0.5 rounded-[7px] bg-fill p-0.5 *:h-7! *:flex-1 max-md:*:h-9!">
    {of.map((it) => <ToggleGroupItem key={it.value} value={it.value} aria-label={it.name}>{it.label}</ToggleGroupItem>)}
  </ToggleGroup>
);

/** On or off, at once. */
export const Switch = ({ label, checked, onChange, disabled, id, hooks }: { label: string; checked: boolean; onChange: (on: boolean) => void; disabled?: boolean; id?: string; hooks?: { [data: `data-${string}`]: string | undefined } }) =>
  <Flip id={id} size="sm" aria-label={label} checked={checked} disabled={disabled} onCheckedChange={onChange} {...hooks} />;
/** On a line of its own, with what it does. The words press it as well. */
export function SwitchField({ name, note, error, checked, onChange, disabled, label }: Own & { checked: boolean; onChange: (on: boolean) => void; disabled?: boolean; label?: string }) {
  const id = useId(), inDialog = useContext(InDialog);
  return (
    <Base orientation="horizontal" className={cn("items-center! justify-between", !inDialog && "relative px-3 py-2.5")}>
      <FieldContent><FieldLabel htmlFor={id}>{name}</FieldLabel>{error ? <FieldError className="text-xs">{error}</FieldError> : note && <FieldDescription className="text-xs">{note}</FieldDescription>}</FieldContent>
      <Switch id={id} label={label ?? (typeof name === "string" ? name : "")} {...{ checked, onChange, disabled }} />
    </Base>
  );
}
export const Checkbox = ({ label, checked, onChange, disabled, id, some }: { label?: string; checked: boolean; onChange: (on: boolean) => void; disabled?: boolean; id?: string; /** Some of them, not all */ some?: boolean }) =>
  <Box id={id} aria-label={label} checked={some && !checked ? "indeterminate" : checked} disabled={disabled} onCheckedChange={(v) => onChange(v === true)} />;
export function CheckField({ name, note, checked, onChange, disabled, some }: Own & { checked: boolean; onChange: (on: boolean) => void; disabled?: boolean; some?: boolean }) {
  const id = useId(), inDialog = useContext(InDialog);
  return (
    <Base orientation="horizontal" className={inDialog ? "" : "relative px-3 py-2.5"}>
      <Checkbox id={id} {...{ checked, onChange, disabled, some }} />
      <FieldContent><FieldLabel htmlFor={id} className="font-normal">{name}</FieldLabel>{note && <FieldDescription className="text-xs">{note}</FieldDescription>}</FieldContent>
    </Base>
  );
}

/** Finds in what is listed here. Everything else is found with ⌘K. */
export function Find({ hint, value, onChange, grow, ...rest }: { hint: string; value: string; onChange: (value: string) => void; grow?: boolean } & Omit<ComponentProps<"input">, "value" | "onChange" | "size">) {
  return (
    <InputGroup className={cn("h-7", grow ? "min-w-0 flex-1" : "w-64 max-md:w-52")}>
      <InputGroupAddon><Search /></InputGroupAddon>
      <InputGroupInput type="text" role="searchbox" aria-label={hint} placeholder={hint} autoComplete="off" value={value} onChange={(e) => onChange(e.target.value)} {...rest} />
      {value && <InputGroupAddon align="inline-end"><InputGroupButton size="icon-xs" aria-label={t`清空`} onClick={() => onChange("")}><X /></InputGroupButton></InputGroupAddon>}
    </InputGroup>
  );
}
