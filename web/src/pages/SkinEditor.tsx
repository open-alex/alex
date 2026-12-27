import { t } from "@lingui/core/macro";
import { Check, Copy, Import, Moon, Sun } from "lucide-react";
import { useId, useState, type CSSProperties } from "react";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { Switch } from "@/components/affect/switch-clean";
import { setPointer, setSkin, useDark, usePointer, useSkin } from "@/lib/appearance";
import { fontName, hex, palette, parseSkin, presetOf, presets, serializeSkin, type Mode, type Skin } from "@/lib/skin";
import "./skin-editor.css";

const names: Record<string, string> = {
  codex: "Codex", catppuccin: "Catppuccin", absolutely: "Absolutely",
  dracula: "Dracula", everforest: "Everforest", matrix: "Matrix", alex: "Alex",
};
const colors = { accent: t`强调色`, background: t`背景色`, foreground: t`前景色` };
const fonts = { uiFont: t`界面字体`, codeFont: t`代码字体` };
const entries = <T extends Record<string, string>>(values: T) => Object.entries(values) as [keyof T, string][];

export function SkinEditor() {
  const pointer = usePointer();
  return (
    <div className="skin-editor">
      <div className="skin-pair">
        <Editor mode="light" />
        <Editor mode="dark" />
      </div>
      <Switch aria-label={t`使用手形光标`} label={t`使用手形光标`} description={t`指向可点击的按钮或链接时显示手形。`}
        placement="end" checked={pointer} onChange={(e) => setPointer(e.target.checked)} />
    </div>
  );
}

// Keep incomplete text here until the field is confirmed. Applying the first
// letter of a font or the first digits of a color would repaint the page.
function Field({ label, value, placeholder, list, onSave }: {
  label: string; value: string; placeholder?: string; list?: string; onSave: (v: string) => boolean;
}) {
  const [editing, setEditing] = useState<string>();
  return <input type="text" value={editing ?? value} spellCheck={false} maxLength={list ? 80 : 7}
    aria-label={label} placeholder={placeholder} list={list} autoComplete="off"
    onChange={(e) => setEditing(e.target.value)}
    onKeyDown={(e) => {
      if (e.nativeEvent.isComposing) return;
      if (e.key === "Enter") e.currentTarget.blur();
      if (e.key === "Escape") setEditing(undefined);
    }}
    onBlur={() => {
      if (editing === undefined) return;
      onSave(editing.trim());
      setEditing(undefined);
    }} />;
}

function Editor({ mode }: { mode: Mode }) {
  const skin = useSkin(mode);
  const id = presetOf(mode, skin);
  const dark = mode === "dark";
  const active = useDark() === dark;
  const title = dark ? t`深色主题` : t`浅色主题`;
  const [problem, setProblem] = useState("");
  const [dialog, setDialog] = useState<"import" | "copy">();
  const [raw, setRaw] = useState("");
  const [invalid, setInvalid] = useState(false);
  const [copied, setCopied] = useState(false);
  const fontsId = useId();
  const save = (next: Partial<Skin>) => {
    try {
      const valid = setSkin(mode, { ...skin, ...next });
      setProblem(valid ? "" : dark ? t`请选择浅字深底，文字对比度至少为 4.5∶1。` : t`请选择深字浅底，文字对比度至少为 4.5∶1。`);
      return valid;
    } catch {
      setProblem(t`浏览器未能保存外观设置。`);
      return false;
    }
  };
  const copy = async () => {
    const json = serializeSkin(mode, skin);
    try {
      await navigator.clipboard.writeText(json);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      setDialog("copy");
      setRaw(json);
    }
  };
  const apply = () => {
    const next = parseSkin(mode, raw);
    if (!next) return setInvalid(true);
    if (save(next)) setDialog(undefined);
  };
  const preview = palette(mode, skin) as CSSProperties;
  return (
    <section className="skin-box" aria-label={title} data-skin-editor={mode}>
      <header>
        <h3>{dark ? <Moon size={15} /> : <Sun size={15} />}{title}</h3>
        {active && <span>{t`使用中`}</span>}
      </header>
      <div className="skin-sample" style={preview} aria-hidden>
        <span>Aa</span>
        <code><b>const</b> alex = {"{"}<br />{"  "}accent: <i>"{skin.accent}"</i>,<br />{"  "}contrast: <em>{skin.contrast}</em><br />{"};"}</code>
      </div>
      <select aria-label={t`配色预设`} value={id} onChange={(e) => save(presets[mode][e.target.value])}>
        {id === "custom" && <option value="custom" disabled>{t`自定义`}</option>}
        {Object.keys(presets[mode]).map((value) => <option key={value} value={value}>{names[value]}</option>)}
      </select>
      {entries(colors).map(([name, label]) => (
        <div className="skin-row" key={name}>
          <span>{label}</span>
          <div className="skin-color">
            <Field key={skin[name]} label={label} value={skin[name]} onSave={(value) => {
              if (hex(value)) return save({ [name]: value.toUpperCase() });
              setProblem(t`颜色请填六位十六进制值，例如 #0285FF。`);
              return false;
            }} />
            <input type="color" aria-label={t`选择${label}`} value={skin[name]}
              onChange={(e) => save({ [name]: e.target.value.toUpperCase() })} />
          </div>
        </div>
      ))}
      {entries(fonts).map(([name, label]) => (
        <div className="skin-row" key={name}>
          <span>{label}</span>
          <Field key={skin[name]} list={fontsId + name} label={label} value={skin[name]} placeholder={name === "uiFont" ? t`系统默认` : t`默认等宽字体`}
            onSave={(value) => {
              if (fontName(value)) return save({ [name]: value });
              setProblem(t`请填写一个本机字体名称，留空恢复默认。`);
              return false;
            }} />
          <datalist id={fontsId + name}>
            {(name === "uiFont" ? ["Inter", "Arial", "Georgia", "Helvetica Neue", "PingFang SC"] : ["SF Mono", "Menlo", "Monaco", "Consolas", "Courier New"]).map((name) => <option key={name} value={name} />)}
          </datalist>
        </div>
      ))}
      {problem && !dialog && <p role="alert">{problem}</p>}
      <Switch placement="end" label={t`半透明侧栏`} checked={skin.translucent} onChange={(e) => save({ translucent: e.target.checked })} />
      <label className="skin-contrast">
        <span>{t`对比度`}</span><span>{skin.contrast}</span>
        <input className="alex-slider" type="range" min={0} max={100} value={skin.contrast} aria-label={t`对比度`}
          onChange={(e) => save({ contrast: e.target.valueAsNumber })} />
      </label>
      <footer>
        <button type="button" onClick={() => { setDialog("import"); setProblem(""); setInvalid(false); setRaw(""); }}><Import size={14} />{t`导入`}</button>
        <button type="button" onClick={copy}>{copied ? <Check size={14} /> : <Copy size={14} />}{copied ? t`已复制` : t`复制主题`}</button>
      </footer>
      <Dialog open={!!dialog} onOpenChange={(open) => { if (!open) setDialog(undefined); }}
        title={dialog === "copy" ? t`请手动复制主题` : t`导入${title}`} closeLabel={t`关闭`}
        description={t`仅使用 Alex 导出的同模式主题 JSON。字体需在本机安装，导入不改变字号。`}
        footer={dialog === "import" && <Button size="sm" onClick={apply}>{t`应用主题`}</Button>}>
        <textarea className="skin-json" aria-label={t`主题 JSON`} readOnly={dialog === "copy"}
          onFocus={(e) => { if (dialog === "copy") e.target.select(); }} value={raw}
          onChange={(e) => { setRaw(e.target.value); setProblem(""); setInvalid(false); }} />
        {dialog === "import" && (invalid || problem) && (
          <p className="skin-error" role="alert">{invalid ? t`主题无效。请检查模式、颜色和字体。原主题没有改动。` : problem}</p>
        )}
      </Dialog>
    </section>
  );
}
