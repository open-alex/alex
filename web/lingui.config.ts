import { defineConfig } from "@lingui/cli";
import { formatter } from "@lingui/format-po";

// 代码里写中文原文，英文在 src/locales/en.po。改完文字跑 npm run words。
export default defineConfig({
  sourceLocale: "zh",
  locales: ["zh", "en"],
  catalogs: [{ path: "<rootDir>/src/locales/{locale}", include: ["src"] }],
  format: formatter({ lineNumbers: false }),
});
