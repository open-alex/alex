// The four public examples specify these three colors and contrast. Alex derives
// its own secondary colors and keeps its own portable, versioned file format.
export type Mode = "light" | "dark";
export type Skin = {
  accent: string;
  background: string;
  foreground: string;
  contrast: number;
  uiFont: string;
  codeFont: string;
  translucent: boolean;
};

const sample = (accent: string, background: string, foreground: string, contrast: number, uiFont = ""): Skin =>
  ({ accent, background, foreground, contrast, uiFont, codeFont: "", translucent: false });

export const presets: Record<Mode, Record<string, Skin>> = {
  light: {
    codex: sample("#0285FF", "#FFFFFF", "#0D0D0D", 45),
    catppuccin: sample("#8839EF", "#EFF1F5", "#4C4F69", 45),
    alex: sample("#2E5F94", "#FFFFFF", "#18191D", 45),
  },
  dark: {
    codex: sample("#339CFF", "#181818", "#FFFFFF", 60),
    dracula: sample("#FF79C6", "#282A36", "#F8F8F2", 60, "Inter"),
    alex: sample("#82B7F2", "#18191E", "#EDEFF4", 60),
  },
};
const fields = Object.keys(presets.light.codex) as (keyof Skin)[];
export const presetOf = (mode: Mode, skin: Skin) => Object.keys(presets[mode]).find((id) =>
  fields.every((key) => presets[mode][id][key] === skin[key])) ?? "custom";

const rgb = (s: string) => [1, 3, 5].map((i) => parseInt(s.slice(i, i + 2), 16));
function mix(a: string, b: string, weight: number) {
  const end = rgb(b);
  return "#" + rgb(a).map((v, i) => Math.round(v + (end[i] - v) * weight).toString(16).padStart(2, "0")).join("");
}
function lightness(color: string) {
  const [r, g, b] = rgb(color).map((v) => v / 255).map((v) => v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4);
  return .2126 * r + .7152 * g + .0722 * b;
}
function ratio(a: string, b: string) {
  const x = lightness(a), y = lightness(b);
  return (Math.max(x, y) + .05) / (Math.min(x, y) + .05);
}

export const hex = (color: string) => /^#[a-f\d]{6}$/i.test(color);
// Family names only. Font declarations, URLs and other CSS must never be imported.
export const fontName = (font: string) => font === "" ||
  (font.length <= 80 && /^[\p{L}\p{N}][\p{L}\p{N} ._-]*$/u.test(font) && font.trim() === font);

export function validSkin(mode: Mode, s: Skin) {
  return s && typeof s === "object" && Object.keys(s).length === fields.length &&
    [s.background, s.foreground, s.accent].every((c) => typeof c === "string" && hex(c)) &&
    typeof s.translucent === "boolean" && [s.uiFont, s.codeFont].every((f) => typeof f === "string" && fontName(f)) &&
    Number.isInteger(s.contrast) && s.contrast >= 0 && s.contrast <= 100 &&
    (lightness(s.background) > lightness(s.foreground)) === (mode === "light") &&
    ratio(s.background, s.foreground) >= 4.5;
}

export const serializeSkin = (mode: Mode, skin: Skin) => JSON.stringify({ format: "alex-theme", version: 1, mode, skin }, null, 2);

export function parseSkin(mode: Mode, json: string | null): Skin | undefined {
  if (!json || json.length > 4096) return;
  try {
    const data = JSON.parse(json);
    if (data?.format === "alex-theme" && data.version === 1 && data.mode === mode &&
        Object.keys(data).length === 4 && validSkin(mode, data.skin)) return data.skin;
  } catch { /* A malformed import or saved value cannot replace the active theme. */ }
}

// Keep secondary text and colored labels readable against both the canvas
// and slightly tinted surfaces. The chosen accent itself stays unchanged.
export function palette(mode: Mode, skin: Skin) {
  const { background: bg, foreground: ink, contrast, accent } = skin;
  const dark = mode === "dark";
  const high = dark ? "#FFFFFF" : "#000000";
  const quiet = (weight: number) => {
    // Keep the text contrast even if he chose the minimum allowed for the canvas.
    while (weight > 0 && ratio(ink, mix(bg, ink, weight)) < 4.5) weight -= .01;
    return mix(bg, ink, Math.max(weight, 0));
  };
  const c = contrast / 100;
  const panel = quiet(.035 + .045 * c);
  const label = (color: string) => {
    for (let n = 0; n < 30; n++) {
      const adjusted = n === 0 ? color : mix(color, high, n / 30);
      if (ratio(adjusted, panel) >= 4.5 && ratio(adjusted, bg) >= 4.5) return adjusted;
    }
    return high;
  };
  const button = ratio(accent, bg) >= 3 ? accent : label(accent);
  return {
    "--skin-button": button,
    "--skin-bg": bg, "--skin-fg": ink, "--skin-accent": accent,
    "--skin-button-ink": ratio(button, "#FFFFFF") > ratio(button, "#000000") ? "#FFFFFF" : "#000000",
    "--skin-action": label(accent),
    "--skin-soft": quiet(.015 + .028 * c), "--skin-panel": panel,
    "--skin-rail": quiet(.02 + .045 * c),
    "--skin-muted": label(mix(ink, bg, .43 - .19 * c)),
    "--skin-quiet": label(mix(ink, bg, .52 - .16 * c)),
    "--skin-edge": mix(bg, ink, .09 + .20 * c),
    "--skin-hair": mix(bg, ink, .055 + .105 * c),
    "--skin-strong": mix(bg, ink, .16 + .24 * c),
    "--skin-attention": label(dark ? "#EBB36A" : "#9A5514"),
    "--skin-success": label(dark ? "#77D19B" : "#236C45"),
    "--skin-danger": label(dark ? "#F0898D" : "#B63B40"),
    "--skin-str": label(dark ? "#63D5BB" : "#127866"),
    "--skin-keyword": label(dark ? "#CEAAFA" : "#8437CA"),
    "--skin-ui": [skin.uiFont && JSON.stringify(skin.uiFont), '-apple-system, BlinkMacSystemFont, system-ui, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif'].filter(Boolean).join(", "),
    "--skin-code": [skin.codeFont && JSON.stringify(skin.codeFont), 'ui-monospace, "SF Mono", SFMono-Regular, Menlo, Consolas, monospace'].filter(Boolean).join(", "),
  };
}
