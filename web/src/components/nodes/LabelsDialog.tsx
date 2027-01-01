import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Plus, X } from "lucide-react";
import { useId, useRef, useState, type FormEvent } from "react";
import { api, type NodeInfo } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { TextField } from "@/components/affect/text-field-clean";

type Labels = Record<string, string>;
type Row = { id: number; name: string; value: string };

/** 设备每次连上都会重报这几个，改了也留不住。 */
const REPORTED = ["os", "arch", "host", "local"];
const SYSTEMS: Labels = { darwin: "macOS", linux: "Linux", windows: "Windows" };

export function labelText(key: string, value: string): string {
  if (key === "os") return SYSTEMS[value] || value;
  if (key === "arch") return value;
  return key === "alias" ? t`也叫 ${value}` : key + "=" + value;
}

/** 别名存在 alias 标签里，可以有几个。标签之间用逗号隔开，所以别名之间用顿号。 */
export function withAlias(labels: Labels | null, alias: string): Labels {
  const { alias: _, ...rest } = labels ?? {};
  const names = alias.split(/[、,，;；]/).map((name) => name.trim()).filter(Boolean);
  return names.length ? { ...rest, alias: names.join("、") } : rest;
}

const nameOf = (key: string) => (key === "alias" ? t`别名` : key);
const keyOf = (name: string) => (name.trim() === t`别名` ? "alias" : name.trim());
const own = (labels: Labels | null) => Object.entries(labels ?? {}).filter(([key]) => !REPORTED.includes(key));

/** 逐行增、改、删一台设备的标签。 */
export function LabelsDialog({ node, open, onOpenChange }: { node: NodeInfo; open: boolean; onOpenChange: (open: boolean) => void }) {
  const qc = useQueryClient();
  const form = useId();
  const ids = useRef(0);
  const add = useRef<HTMLButtonElement>(null);
  const [rows, setRows] = useState<Row[]>([]);
  const [before, setBefore] = useState<Labels>({});
  const [tried, setTried] = useState(false);
  const row = (name = "", value = ""): Row => ({ id: ++ids.current, name, value });

  const save = useMutation({
    mutationFn: (labels: Labels) => api.updateNode(node.ID, { labels }),
    onSuccess: () => {
      onOpenChange(false);
      void qc.invalidateQueries({ queryKey: ["node", node.ID] });
      void qc.invalidateQueries({ queryKey: ["nodes"] });
    },
  });

  const [was, setWas] = useState(false);
  if (open !== was) {
    setWas(open);
    if (open) {
      const now = own(node.Labels);
      setBefore(Object.fromEntries(now));
      setRows(now.length ? now.map(([key, value]) => row(nameOf(key), value)) : [row()]);
      setTried(false);
      save.reset();
    }
  }

  const filled = rows.filter((r) => r.name.trim() || r.value.trim());
  const nameError = (r: Row) => {
    const key = keyOf(r.name);
    if (!key) return tried && !!r.value.trim() && t`写上名称`;
    if (/[=,]/.test(key)) return t`名称里不能有等号和逗号`;
    if (REPORTED.includes(key)) return t`这一项由设备上报，不能改`;
    return rows.some((other) => other.id < r.id && keyOf(other.name) === key) && t`这个名称已经有了`;
  };
  const valueError = (r: Row) => tried && !!r.name.trim() && !r.value.trim() && t`写上值`;

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (save.isPending) return;
    setTried(true);
    if (filled.some((r) => !r.name.trim() || !r.value.trim() || nameError(r))) return;
    // 开着这个框的时候设备可能又报了新的，所以只把这里改过的并进现在的标签。
    const wanted = Object.fromEntries(filled.map((r) => [keyOf(r.name), r.value.trim()]));
    let next: Labels = { ...node.Labels };
    for (const key of Object.keys(before)) if (!(key in wanted)) delete next[key];
    for (const [key, value] of Object.entries(wanted)) if (before[key] !== value) next[key] = value;
    next = withAlias(next, next.alias ?? "");
    save.mutate(next);
  };
  const edit = (id: number, change: Partial<Row>) => setRows((all) => all.map((r) => (r.id === id ? { ...r, ...change } : r)));
  const reported = Object.entries(node.Labels ?? {}).filter(([key]) => REPORTED.includes(key));

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      closeOnBackdrop={false}
      closeLabel={t`关闭`}
      title={t`编辑「${node.Name}」的标签`}
      description={t`派活时会按标签挑设备，例如 net=corp。`}
      footer={
        <div className="flex items-center gap-2">
          <Button variant="secondary" size="sm" onClick={() => onOpenChange(false)}>{t`取消`}</Button>
          <Button variant="primary" size="sm" type="submit" form={form} loading={save.isPending}>{t`保存标签`}</Button>
        </div>
      }
    >
      <form id={form} className="flex flex-col gap-2 pt-1" onSubmit={submit}>
        {rows.map((r) => (
          <div key={r.id} data-label-row={keyOf(r.name)} className="grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)_28px] items-start gap-2">
            <TextField
              value={r.name}
              onChange={(e) => edit(r.id, { name: e.target.value })}
              placeholder={t`名称，如 net`}
              aria-label={t`标签名称`}
              autoCapitalize="none"
              autoComplete="off"
              spellCheck={false}
              error={nameError(r)}
            />
            <TextField
              value={r.value}
              onChange={(e) => edit(r.id, { value: e.target.value })}
              placeholder={t`值，如 corp`}
              aria-label={t`标签的值`}
              autoCapitalize="none"
              autoComplete="off"
              spellCheck={false}
              error={valueError(r)}
            />
            <IconButton
              className="mt-0.5 pointer-coarse:mt-1.5"
              label={r.name.trim() ? t`删除标签 ${r.name.trim()}` : t`删除这一行`}
              icon={<X size={14} />}
              onClick={() => {
                setRows((all) => all.filter((other) => other.id !== r.id));
                add.current?.focus();
              }}
            />
          </div>
        ))}
        <Button
          ref={add}
          variant="ghost"
          size="sm"
          className="self-start"
          icon={<Plus size={14} />}
          onClick={() => {
            const next = row();
            setRows((all) => [...all, next]);
            requestAnimationFrame(() => document.getElementById(form)?.querySelector<HTMLInputElement>("[data-label-row]:last-of-type input")?.focus());
          }}
        >{t`添加标签`}</Button>
        {reported.length > 0 && (
          <p className="text-[12px] text-[var(--ink-3)]">
            {t`设备自己上报，不能改：`}
            {reported.map(([key, value]) => labelText(key, value)).join(" · ")}
          </p>
        )}
        {save.isError && <p role="alert" className="text-[12px] text-[var(--danger-fg)]">{t`没保存成：${save.error.message}`}</p>}
      </form>
    </Dialog>
  );
}
