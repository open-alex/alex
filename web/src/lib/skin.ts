// Public Appearance examples are documented in docs/design/ui-ade.md.
// Alex derives secondary colors and keeps its own versioned clipboard format.
import { presets } from "./skin-presets";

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

// The house theme is drawn by hand, not derived: four neutral grounds that differ in lightness only (rail, pane,
// content, raised), ink, lines and a few small vivid marks. Any other choice of colors is worked out below.
const house: Record<Mode, Record<string, string>> = {
  light: {
    button: "#232326", "button-ink": "#fafafa", action: "#215ac0", here: "#e7e7e9", "here-ink": "#18181a",
    soft: "#fafafa", panel: "#efeff0", rail: "#f2f2f4", pane: "#fafafb", raise: "#f7f7f8", pop: "#ffffff",
    muted: "#525258", quiet: "#6a6a71", edge: "rgb(0 0 0 / 9%)", hair: "rgb(0 0 0 / 7%)", strong: "rgb(0 0 0 / 16%)",
    line: "rgb(0 0 0 / 13%)", rule: "rgb(0 0 0 / 11%)", row: "#ededf0", ctl: "#ffffff", fill: "rgb(0 0 0 / 4.5%)", "fill-2": "rgb(0 0 0 / 8%)",
    attention: "#9a5200", success: "#0f7452", danger: "#bb3232",
    "dot-warn": "#e08c00", "dot-bad": "#e5484d", "dot-live": "#2f7bf0", "dot-ok": "#17a46b",
    "heat-0": "#ececee", "heat-1": "#d3ddef", "heat-2": "#a5bbdf", "heat-3": "#6f92cb", "heat-4": "#41689f",
  },
  dark: {
    button: "#e2e2e6", "button-ink": "#111113", action: "#6ea0ff", here: "#262628", "here-ink": "#ededee",
    soft: "#222224", panel: "#2a2a2c", rail: "#111112", pane: "#151516", raise: "#222224", pop: "#262628",
    muted: "#b4b4ba", quiet: "#a2a2a8", edge: "rgb(255 255 255 / 8%)", hair: "rgb(255 255 255 / 6%)", strong: "rgb(255 255 255 / 15%)",
    line: "rgb(255 255 255 / 10%)", rule: "rgb(255 255 255 / 9.5%)", ctl: "rgb(255 255 255 / 2.5%)", fill: "rgb(255 255 255 / 5.5%)", "fill-2": "rgb(255 255 255 / 9%)",
    attention: "#e3ac4a", success: "#4cc38a", danger: "#ec7b7b",
    "dot-warn": "#e3ac4a", "dot-bad": "#ec7b7b", "dot-live": "#6ea0ff", "dot-ok": "#4cc38a",
    "heat-0": "#26272b", "heat-1": "#263750", "heat-2": "#34517f", "heat-3": "#4b72b4", "heat-4": "#7ba0dc",
  },
};
const isHouse = (mode: Mode, skin: Skin) =>
  (["background", "foreground", "accent", "contrast"] as const).every((key) => skin[key] === presets[mode].graphite[key]);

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
  // Where he is in a menu or a list: a neutral fill, as in the Codex app. Only the icon has the accent.
  // Where the text has no contrast to spare for a fill, the accent has to tell.
  const fill = quiet(dark ? .11 : .085), flat = ratio(fill, rail) < 1.04;
  const clear = (n: number) => `color-mix(in srgb, ${ink} ${n}%, transparent)`, heat = (n: number) => mix(panel, accent, n);
  // The same under the open row of a list: only as much as the words on it can take (a little over 4.5, as it is rounded when painted), and a fine ring when that is nothing.
  const pane = quiet(.01 + .0225 * c);
  let row = 9;
  while (row && ratio(ink, mix(pane, ink, row / 100)) < 4.6) row--;
  const own = isHouse(mode, skin) ? Object.fromEntries(Object.entries(house[mode]).map(([name, color]) => ["--skin-" + name, color])) : {};
  return {
    "--skin-button": button,
    "--skin-bg": bg, "--skin-fg": ink, "--skin-accent": accent,
    "--skin-button-ink": ratio(button, "#FFFFFF") > ratio(button, "#000000") ? "#FFFFFF" : "#000000",
    "--skin-action": action,
    "--skin-here": flat ? selection : fill, "--skin-here-ink": flat ? action : ink,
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
    // For the grounds and controls of components/kit.
    "--skin-pane": pane, "--skin-raise": quiet(.015 + .028 * c), "--skin-pop": bg,
    "--skin-line": mix(bg, ink, .16 + .24 * c), "--skin-rule": mix(bg, ink, .09 + .20 * c), "--skin-ctl": "transparent",
    "--skin-fill": clear(Math.min(5, row)), "--skin-fill-2": clear(row), "--skin-row": clear(row), "--skin-row-ring": row < 4 ? "inset 0 0 0 1px currentColor" : "",
    "--skin-dot-warn": label(dark ? "#EBB36A" : "#9A5514"), "--skin-dot-bad": label(dark ? "#F0898D" : "#B63B40"),
    "--skin-dot-live": action, "--skin-dot-ok": label(dark ? "#77D19B" : "#236C45"),
    "--skin-heat-0": panel, "--skin-heat-1": heat(.22), "--skin-heat-2": heat(.45), "--skin-heat-3": heat(.7), "--skin-heat-4": accent,
    ...own,
    // A quoted generic family would look for a font literally named ui-monospace.
    "--skin-ui": [skin.uiFont === "ui-monospace" ? skin.uiFont : skin.uiFont && JSON.stringify(skin.uiFont), '-apple-system, BlinkMacSystemFont, system-ui, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif'].filter(Boolean).join(", "),
    "--skin-code": [skin.codeFont && skin.codeFont !== "ui-monospace" && JSON.stringify(skin.codeFont), 'ui-monospace, "SF Mono", SFMono-Regular, Menlo, Consolas, monospace'].filter(Boolean).join(", "),
  };
}
