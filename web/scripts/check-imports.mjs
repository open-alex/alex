import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";

const root = new URL("../src", import.meta.url).pathname;
const forbidden = /(?:from\s+["']|import\s*\(\s*["']|@import\s+["'])(?:[^"']*\/)?(?:preview|devdoc)(?:\/|["'])/g;

function walk(dir, out = []) {
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    const st = statSync(full);
    if (st.isDirectory()) walk(full, out);
    else if (/\.(ts|tsx|js|jsx|mjs|css)$/.test(name)) out.push(full);
  }
  return out;
}

const violations = [];
for (const file of walk(root)) {
  const text = readFileSync(file, "utf8");
  const matches = text.match(forbidden);
  if (matches) {
    violations.push(`${relative(root, file)}: ${matches.join(", ")}`);
  }
}

if (violations.length > 0) {
  console.error("Forbidden preview/ or devdoc/ imports found in web/src:");
  for (const v of violations) console.error("  -", v);
  process.exit(1);
}
console.log("Production import boundary guard passed (0 preview/devdoc imports).");
