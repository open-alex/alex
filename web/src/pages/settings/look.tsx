import { t } from "@lingui/core/macro";
import { useMutation } from "@tanstack/react-query";
import { ChevronDown, ChevronUp } from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import { api } from "@/api/client";
import { Button, IconButton } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { AreaField, Chips, ChipsField, ColorField, PickField, SettledField, SliderField, Switch, SwitchField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Row, Rows } from "@/components/kit/parts";
import { Icon } from "@/components/look/Icon";
import { arranged, BAR, CUT, cut, HOME, menuOf, pageOf, same, usual } from "@/components/shell/pages";
import { toast } from "@/components/shell/Toast";
import { useLayout } from "@/components/shell/useLayout";
import { flipped, moved } from "@/components/shell/useSorting";
import { followLanguage, language, type Language } from "@/i18n";
import { largest, setPointer, setSize, setSkin, setTheme, smallest, step, useDark, usePointer, useSize, useSkin, useTheme, type Theme } from "@/lib/appearance";
import { fontName, hex, parseSkin, presetOf, serializeSkin, type Mode, type Skin } from "@/lib/skin";
import { presetNames, presets } from "@/lib/skin-presets";
import { LookSample } from "./LookSample";

export function Appearance() {
  const theme = useTheme(), text = useSize("text"), code = useSize("code"), pointer = usePointer(), dark = useDark();
  const [chosen, setMode] = useState<Mode>(), mode = chosen ?? (dark ? "dark" : "light");
  return (
    <>
      <Sec name={t`主题和字号`} note={t`只影响这个浏览器`}>
        <ChipsField name={t`主题`} value={theme} onChange={(v: Theme) => setTheme(v)} of={[{ value: "system", label: t`跟随系统` }, { value: "light", label: t`浅色` }, { value: "dark", label: t`深色` }]} />
        <Preset mode="light" />
        <Preset mode="dark" />
        <SliderField name={t`对话正文`} unit="%" min={smallest} max={largest} step={step} value={text} onChange={(v) => setSize("text", v)} />
        <SliderField name={t`代码和命令输出`} unit="%" min={smallest} max={largest} step={step} value={code} onChange={(v) => setSize("code", v)} note={t`菜单和按钮的字用浏览器的缩放来调。`} />
        <SwitchField name={t`使用手形光标`} note={t`指向可点击的按钮或链接时显示手形`} checked={pointer} onChange={setPointer} />
      </Sec>
      <Sec name={t`示例`} bare acts={<Button variant="ghost" disabled={text === 100 && code === 100} onClick={() => { setSize("text", 100); setSize("code", 100); }}>{t`恢复默认字号`}</Button>}><LookSample /></Sec>
      <Fine key={mode} mode={mode} turn={setMode} />
    </>
  );
}

const wrong = (mode: Mode) => mode === "dark" ? t`请选择浅字深底，文字对比度至少为 4.5∶1。` : t`请选择深字浅底，文字对比度至少为 4.5∶1。`;
/** Says what is wrong when a skin cannot be used, and nothing when it was taken. */
function wear(mode: Mode, skin: Skin) {
  try { return setSkin(mode, skin) ? "" : wrong(mode); } catch { return t`浏览器未能保存外观设置。`; }
}
function Preset({ mode }: { mode: Mode }) {
  const skin = useSkin(mode), id = presetOf(mode, skin);
  return (
    <PickField name={mode === "dark" ? t`深色主题` : t`浅色主题`} value={id} hooks={{ "data-skin-preset": mode }} onChange={(to) => { const no = wear(mode, { ...skin, ...presets[mode][to] }); if (no) toast(no, { bad: true }); }}
      of={[...(id === "custom" ? [{ value: "custom", label: t`自定义`, disabled: true }] : []), ...Object.keys(presets[mode]).map((value) => ({ value, label: presetNames[value]! }))]} />
  );
}

const colors = { accent: [t`强调色`, t`选择强调色`], background: [t`背景色`, t`选择背景色`], foreground: [t`前景色`, t`选择前景色`] } as const;
function Fine({ mode, turn }: { mode: Mode; turn: (mode: Mode) => void }) {
  const skin = useSkin(mode), [problem, setProblem] = useState(""), [open, setOpen] = useState<"import" | "copy">(), [raw, setRaw] = useState("");
  const save = (next: Partial<Skin>) => { const no = wear(mode, { ...skin, ...next }); setProblem(no); return !no; };
  const refuse = (words: string) => { setProblem(words); return false; };
  const copy = async () => {
    const json = serializeSkin(mode, skin);
    try { await navigator.clipboard.writeText(json); toast(t`已复制`); } catch { setOpen("copy"); setRaw(json); }
  };
  const apply = () => {
    const next = parseSkin(mode, raw);
    if (!next) return setProblem(t`主题无效。请检查模式、颜色和字体。原主题没有改动。`);
    if (save(next)) setOpen(undefined);
  };
  const font = (name: "uiFont" | "codeFont") => (value: string) => fontName(value) ? save({ [name]: value }) : refuse(t`请填写一个本机字体名称，留空恢复默认。`);
  return (
    <Sec name={t`细调`} acts={<><Chips label={t`细调哪个主题`} value={mode} onChange={turn} of={[{ value: "light", label: t`浅色` }, { value: "dark", label: t`深色` }]} /><Button variant="ghost" onClick={copy}>{t`复制主题`}</Button><Button variant="ghost" onClick={() => { setProblem(""); setRaw(""); setOpen("import"); }}>{t`导入`}</Button></>}>
      {(Object.keys(colors) as (keyof typeof colors)[]).map((name) => (
        <ColorField key={name} name={colors[name][0]} pick={colors[name][1]} value={skin[name]} onDone={(v) => hex(v) ? save({ [name]: v.toUpperCase() }) : refuse(t`颜色请填六位十六进制值，例如 #0285FF。`)} />
      ))}
      {problem && !open && <Text size="xs" tone="bad" role="alert" className="px-3 py-1">{problem}</Text>}
      <SliderField name={t`对比度`} min={0} max={100} value={skin.contrast} onChange={(contrast) => save({ contrast })} />
      <SettledField name={t`界面字体`} maxLength={80} value={skin.uiFont} placeholder={t`系统默认`} suggest={["Inter", "Arial", "Georgia", "Helvetica Neue", "PingFang SC"]} onDone={font("uiFont")} />
      <SettledField name={t`代码字体`} maxLength={80} value={skin.codeFont} placeholder={t`默认等宽字体`} suggest={["SF Mono", "Menlo", "Monaco", "Consolas", "Courier New"]} onDone={font("codeFont")} />
      <SwitchField name={t`半透明侧栏`} checked={skin.translucent} onChange={(translucent) => save({ translucent })} />
      <Dialog open={!!open} onOpenChange={() => setOpen(undefined)} title={open === "copy" ? t`请手动复制主题` : mode === "dark" ? t`导入深色主题` : t`导入浅色主题`} note={t`仅使用 Alex 导出的同模式主题 JSON。字体需在本机安装，导入不改变字号。`}
        foot={open === "import" && <Button variant="primary" onClick={apply}>{t`应用主题`}</Button>}>
        <AreaField name={t`主题 JSON`} rows={8} spellCheck={false} className="font-mono text-xs!" readOnly={open === "copy"} value={raw} onFocus={(e) => { if (open === "copy") e.target.select(); }} onChange={(v) => { setRaw(v); setProblem(""); }} error={open === "import" ? problem : undefined} />
      </Dialog>
    </Sec>
  );
}

/** Each language is named in itself, so it can be found by someone who cannot read the other. */
export function LanguageTab() {
  const save = useMutation({
    mutationFn: async (next: Language) => {
      const { default_permission: _permission, ...config } = await api.config();
      await api.updateConfig({ ...config, language: next === "en" ? "en" : undefined });
      return next;
    },
    onSuccess: followLanguage,
  });
  return (
    <Rows label="语言 / Language">
      <ChipsField name="语言 / Language" value={save.variables ?? language} onChange={(v: Language) => save.mutate(v)} of={[{ value: "zh", label: "中文" }, { value: "en", label: "English" }]}
        error={save.error?.message} note={t`网页、提示和飞书卡片用这种语言。你和 Alex 说什么语言不受影响。`} />
    </Rows>
  );
}

/** The order of the menu, the same one the rail and the phone use. */
export function MenuOrder() {
  const { layout, save } = useLayout(), list = arranged(layout.menu), at = list.indexOf(CUT), [order, more] = cut(list);
  const put = (next?: string[]) => next && save({ menu: menuOf(next, !!layout.menu?.open) });
  // The row moves away under the finger that presses it: the cursor stays on its button.
  const box = useRef<HTMLElement>(null), follow = useRef("");
  useLayoutEffect(() => {
    if (!follow.current) return;
    box.current?.querySelector<HTMLElement>(`button[aria-label="${CSS.escape(follow.current)}"]:not(:disabled)`)?.focus({ preventScroll: true });
    follow.current = "";
  });
  const row = (path: string) => {
    const { name, icon } = pageOf(path), up = moved(list, path, -1), down = moved(list, path, 1), ups = t`${name} 上移`, downs = t`${name} 下移`;
    const press = (next: string[] | undefined, label: string) => { follow.current = label; put(next); };
    return (
      <Row key={path} hooks={{ "data-menu-row": path }} title={name} lead={<Icon name={icon} className="size-4 fill-none stroke-current stroke-[1.65] text-muted-foreground [&_.ic-wash]:hidden" />} control={[
          <Flex key="move" className="gap-0"><IconButton label={ups} icon={<ChevronUp />} disabled={!up} onClick={() => press(up, ups)} /><IconButton label={downs} icon={<ChevronDown />} disabled={!down} onClick={() => press(down, downs)} /><Flex className="ml-2" title={path === HOME ? t`总台一直留在菜单里` : undefined}><Switch label={t`${name} 留在菜单里`} checked={list.indexOf(path) < at} disabled={path === HOME} onChange={() => put(flipped(list, path))} /></Flex></Flex>,
        ]} />
    );
  };
  return (
    <Stack ref={box} className="gap-8">
      <Sec name={t`菜单里`} note={t`手机底栏放前 ${BAR} 个`} acts={<Button variant="ghost" disabled={same(list, usual)} onClick={() => { put(usual); toast(t`菜单恢复成默认的样子`, { act: { name: t`撤销`, run: () => put(list) } }); }}>{t`恢复默认`}</Button>}>{order.map(row)}</Sec>
      <Sec name={t`收进更多`} bare>{more.length ? <Rows>{more.map(row)}</Rows> : <Text size="xs" tone="faint" className="py-2">{t`没有收起来的`}</Text>}</Sec>
      <Text size="xs" tone="soft">{t`在左栏里直接拖，或选中一项按 Alt+上下方向键，也能排。`}</Text>
    </Stack>
  );
}
