interface DiffLine {
  kind: "hunk" | "add" | "del" | "ctx";
  oldNo: string;
  newNo: string;
  sign: string;
  text: string;
}

interface ParsedFileDiff {
  path: string;
  lines: DiffLine[];
}

export function parseUnifiedDiff(raw: string): ParsedFileDiff[] {
  if (!raw.trim()) return [];
  const files: ParsedFileDiff[] = [];
  let current: ParsedFileDiff | null = null;
  let oldLn = 0;
  let newLn = 0;

  for (const line of raw.split(/\r?\n/)) {
    if (line.startsWith("diff --git ")) {
      const match = line.match(/ b\/(.+)$/);
      current = { path: match ? match[1] : line.slice(11), lines: [] };
      files.push(current);
      continue;
    }
    if (line.startsWith("+++ b/") && current) {
      current.path = line.slice(6);
      continue;
    }
    if (
      line.startsWith("--- ") ||
      line.startsWith("+++ ") ||
      line.startsWith("index ") ||
      line.startsWith("new file mode") ||
      line.startsWith("deleted file mode")
    ) {
      continue;
    }
    if (line.startsWith("@@")) {
      if (!current) {
        current = { path: "diff", lines: [] };
        files.push(current);
      }
      const m = line.match(/@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/);
      if (m) {
        oldLn = Number(m[1]);
        newLn = Number(m[2]);
      }
      current.lines.push({ kind: "hunk", oldNo: "", newNo: "", sign: "", text: line });
      continue;
    }
    if (!current) {
      current = { path: "diff", lines: [] };
      files.push(current);
    }
    if (line.startsWith("+")) {
      current.lines.push({
        kind: "add",
        oldNo: "",
        newNo: String(newLn++),
        sign: "+",
        text: line.slice(1),
      });
    } else if (line.startsWith("-")) {
      current.lines.push({
        kind: "del",
        oldNo: String(oldLn++),
        newNo: "",
        sign: "-",
        text: line.slice(1),
      });
    } else if (line.startsWith(" ")) {
      current.lines.push({
        kind: "ctx",
        oldNo: String(oldLn++),
        newNo: String(newLn++),
        sign: " ",
        text: line.slice(1),
      });
    }
  }
  return files;
}

export function DiffTable({ of }: { of: ParsedFileDiff }) {
  return (
    <section className="hm-diff-file" aria-label={of.path}>
      <h3 className="ell" title={of.path}>{of.path}</h3>
      <div className="alex-diff-scroll">
        <table className="alex-diff-table">
          <tbody>
            {of.lines.map((ln, i) => ln.kind === "hunk" ? <tr key={i} className="alex-diff-line is-hunk"><td colSpan={4}>{ln.text}</td></tr> : (
              <tr key={i} className={"alex-diff-line " + (ln.kind === "add" ? "is-add" : ln.kind === "del" ? "is-del" : "")}>
                <td className="alex-diff-ln">{ln.oldNo}</td>
                <td className="alex-diff-ln">{ln.newNo}</td>
                <td className="alex-diff-sign">{ln.sign}</td>
                <td className="alex-diff-code">{ln.text}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

/** 一段 git diff 原文，按文件排开。 */
export const DiffLines = ({ diff }: { diff: string }) => <>{parseUnifiedDiff(diff).map((f) => <DiffTable key={f.path} of={f} />)}</>;
