// Public Appearance examples are documented in docs/design/ui-ade.md.
// Alex derives secondary colors and keeps its own versioned clipboard format.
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

const sample = (accent: string, background: string, foreground: string, contrast: number,
  options: Partial<Pick<Skin, "uiFont" | "codeFont" | "translucent">> = {}): Skin =>
  ({ accent, background, foreground, contrast, uiFont: "", codeFont: "", translucent: false, ...options });

export const presets: Record<Mode, Record<string, Skin>> = {
  light: {
    codex: sample("#0285FF", "#FFFFFF", "#0D0D0D", 45, { translucent: true }),
    catppuccin: sample("#8839EF", "#EFF1F5", "#4C4F69", 45, { translucent: true }),
    absolutely: sample("#CC7D5E", "#F9F9F7", "#2D2D2B", 28, { uiFont: "Styrene A" }),
    alex: sample("#2E5F94", "#FFFFFF", "#18191D", 45),
  },
  dark: {
    codex: sample("#339CFF", "#181818", "#FFFFFF", 60, { translucent: true }),
    dracula: sample("#FF79C6", "#282A36", "#F8F8F2", 60, { uiFont: "Inter" }),
    everforest: sample("#A7C080", "#2D353B", "#D3C6AA", 15, { uiFont: "Avenir", codeFont: "Menlo" }),
    matrix: sample("#1EFF5A", "#0C170E", "#B8FFCA", 27, { uiFont: "ui-monospace", codeFont: "ui-monospace" }),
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
  // On a mid-tone background even pure black or white may stop working
  // after the tint is applied. In that case keep less of the tint.
  let tint = 11;
  while (tint && ratio(high, mix(bg, accent, tint / 100)) < 4.5) tint--;
  const selection = mix(bg, accent, tint / 100);
  const label = (color: string, selected = false) => {
    for (let n = 0; n < 30; n++) {
      const adjusted = n === 0 ? color : mix(color, high, n / 30);
      if (ratio(adjusted, panel) >= 4.5 && ratio(adjusted, bg) >= 4.5 &&
          (!selected || ratio(adjusted, selection) >= 4.5)) return adjusted;
    }
    return high;
  };
  const button = ratio(accent, bg) >= 3 ? accent : label(accent);
  const rail = quiet(.02 + .045 * c), action = label(accent, true);
  const muted = label(mix(ink, bg, .43 - .19 * c));
  // Near the text contrast limit, tint can fall all the way to zero.
  // If neither fill nor label distinguishes the current page, give it
  // a shape in the same readable color without darkening its background.
  const faint = (surface: string, text: string) =>
    ratio(selection, surface) < 1.15 && ratio(action, text) < 1.15;
  const mark = faint(rail, ink) || faint(bg, muted);
  return {
    "--skin-button": button,
    "--skin-bg": bg, "--skin-fg": ink, "--skin-accent": accent,
    "--skin-button-ink": ratio(button, "#FFFFFF") > ratio(button, "#000000") ? "#FFFFFF" : "#000000",
    "--skin-action": action,
    "--skin-nav-line": mark ? "inset 3px 0 0 currentColor" : "",
    "--skin-tab-ring": mark ? "inset 0 0 0 2px currentColor" : "",
    "--skin-selection": selection, "--skin-selection-ink": label(ink, true),
    "--skin-highlight-weight": Math.min(9, tint) + "%",
    "--skin-soft": quiet(.015 + .028 * c), "--skin-panel": panel,
    "--skin-rail": rail,
    "--skin-muted": muted,
    "--skin-quiet": label(mix(ink, bg, .52 - .16 * c)),
    "--skin-edge": mix(bg, ink, .09 + .20 * c),
    "--skin-hair": mix(bg, ink, .055 + .105 * c),
    "--skin-strong": mix(bg, ink, .16 + .24 * c),
    "--skin-attention": label(dark ? "#EBB36A" : "#9A5514"),
    "--skin-success": label(dark ? "#77D19B" : "#236C45"),
    "--skin-danger": label(dark ? "#F0898D" : "#B63B40"),
    "--skin-str": label(dark ? "#63D5BB" : "#127866"),
    "--skin-keyword": label(dark ? "#CEAAFA" : "#8437CA"),
    // A quoted generic family would look for a font literally named ui-monospace.
    "--skin-ui": [skin.uiFont === "ui-monospace" ? skin.uiFont : skin.uiFont && JSON.stringify(skin.uiFont), '-apple-system, BlinkMacSystemFont, system-ui, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif'].filter(Boolean).join(", "),
    "--skin-code": [skin.codeFont && skin.codeFont !== "ui-monospace" && JSON.stringify(skin.codeFont), 'ui-monospace, "SF Mono", SFMono-Regular, Menlo, Consolas, monospace'].filter(Boolean).join(", "),
  };
}
