// The themes offered by the Codex app, in both modes where it has both.
// Colors of open source themes come from their own published palettes, see
// NOTICE. docs/design/ui-ade.md lists the basis for each one, and which could
// only be compared with the installed app.
import type { Mode, Skin } from "./skin";

type Options = Partial<Pick<Skin, "contrast" | "uiFont" | "codeFont" | "translucent">>;
const theme = (contrast: number) => (accent: string, background: string, foreground: string, options: Options = {}): Skin =>
  ({ accent, background, foreground, contrast, uiFont: "", codeFont: "", translucent: true, ...options });
const light = theme(45), dark = theme(60);
const solid = { translucent: false };

export const presetNames: Record<string, string> = {
  graphite: "Graphite", codex: "Codex", alex: "Alex",
  absolutely: "Absolutely", ayu: "Ayu", catppuccin: "Catppuccin", dracula: "Dracula", everforest: "Everforest",
  github: "GitHub", gruvbox: "Gruvbox", linear: "Linear", lobster: "Lobster", material: "Material", matrix: "Matrix",
  monokai: "Monokai", "night-owl": "Night Owl", nord: "Nord", notion: "Notion", og: "OG", one: "One",
  oscurange: "Oscurange", proof: "Proof", raycast: "Raycast", "rose-pine": "Rosé Pine", sentry: "Sentry",
  solarized: "Solarized", temple: "Temple", "tokyo-night": "Tokyo Night", vercel: "Vercel",
  "vscode-plus": "VS Code Plus", xcode: "Xcode",
};

export const presets: Record<Mode, Record<string, Skin>> = {
  light: {
    graphite: light("#2F6FE0", "#FFFFFF", "#18181A", solid),
    codex: light("#0285FF", "#FFFFFF", "#0D0D0D"),
    alex: light("#2E5F94", "#FFFFFF", "#18191D", solid),
    absolutely: light("#CC7D5E", "#F9F9F7", "#2D2D2B", { contrast: 28, uiFont: "Styrene A", ...solid }),
    catppuccin: light("#8839EF", "#EFF1F5", "#4C4F69"),
    everforest: light("#93B259", "#FDF6E3", "#5C6A72"),
    github: light("#0969DA", "#FFFFFF", "#1F2328"),
    gruvbox: light("#458588", "#FBF1C7", "#3C3836"),
    linear: light("#5E6AD2", "#FCFCFD", "#1B1B1B", { uiFont: "Inter", ...solid }),
    notion: light("#3183D8", "#FFFFFF", "#37352F", solid),
    one: light("#526FFF", "#FAFAFA", "#383A42"),
    proof: light("#3D755D", "#F5F3ED", "#2F312D"),
    raycast: light("#FF6363", "#FFFFFF", "#030303", { uiFont: "Inter", codeFont: "JetBrains Mono" }),
    "rose-pine": light("#D7827E", "#FAF4ED", "#575279"),
    // base01 instead of the usual base00, which reaches only 4.13:1 on this background.
    solarized: light("#B58900", "#FDF6E3", "#586E75"),
    vercel: light("#006AFF", "#FFFFFF", "#171717", { contrast: 40, uiFont: "Geist", codeFont: "Geist Mono", ...solid }),
    "vscode-plus": light("#007ACC", "#FFFFFF", "#000000"),
    xcode: light("#0E0EFF", "#FFFFFF", "#000000", { codeFont: "SF Mono" }),
  },
  dark: {
    graphite: dark("#6EA0FF", "#1A1A1B", "#EDEDEE", solid),
    codex: dark("#339CFF", "#181818", "#FFFFFF"),
    alex: dark("#82B7F2", "#18191E", "#EDEFF4", solid),
    absolutely: dark("#CC7D5E", "#2D2D2B", "#F9F9F7"),
    ayu: dark("#E6B450", "#10141C", "#BFBDB6"),
    catppuccin: dark("#CBA6F7", "#1E1E2E", "#CDD6F4"),
    dracula: dark("#FF79C6", "#282A36", "#F8F8F2", { uiFont: "Inter", ...solid }),
    everforest: dark("#A7C080", "#2D353B", "#D3C6AA", { contrast: 15, uiFont: "Avenir", codeFont: "Menlo", ...solid }),
    github: dark("#1F6FEB", "#0D1117", "#E6EDF3"),
    gruvbox: dark("#458588", "#282828", "#EBDBB2"),
    linear: dark("#606ACC", "#0F0F11", "#E3E4E6", { uiFont: "Inter", ...solid }),
    lobster: dark("#FF5C5C", "#111827", "#E4E4E7", { uiFont: "Satoshi" }),
    material: dark("#80CBC4", "#212121", "#EEFFFF"),
    matrix: dark("#1EFF5A", "#0C170E", "#B8FFCA", { contrast: 27, uiFont: "ui-monospace", codeFont: "ui-monospace", ...solid }),
    monokai: dark("#99947C", "#272822", "#F8F8F2"),
    "night-owl": dark("#44596B", "#011627", "#D6DEEB"),
    nord: dark("#88C0D0", "#2E3440", "#D8DEE9"),
    notion: dark("#3183D8", "#191919", "#D9D9D8", solid),
    og: dark("#10A37F", "#343541", "#D1D5DB", { uiFont: "Arial", ...solid }),
    one: dark("#4D78CC", "#282C34", "#ABB2BF"),
    oscurange: dark("#F9B98C", "#0B0B0F", "#E6E6E6"),
    raycast: dark("#FF6363", "#101010", "#FEFEFE", { uiFont: "Inter", codeFont: "JetBrains Mono" }),
    "rose-pine": dark("#EA9A97", "#232136", "#E0DEF4"),
    sentry: dark("#7055F6", "#2D2935", "#E6DFF9"),
    solarized: dark("#D30102", "#002B36", "#839496"),
    temple: dark("#E4F222", "#02120C", "#C7E6DA"),
    "tokyo-night": dark("#3D59A1", "#1A1B26", "#A9B1D6"),
    vercel: dark("#006EFE", "#000000", "#EDEDED", { contrast: 50, uiFont: "Geist", codeFont: "Geist Mono", ...solid }),
    "vscode-plus": dark("#007ACC", "#1E1E1E", "#D4D4D4"),
    xcode: dark("#5482FF", "#1F1F24", "#FFFFFF", { codeFont: "SF Mono" }),
  },
};
