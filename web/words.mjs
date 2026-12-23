// 界面上的中文都要包在 t`…` 或 <Trans> 里，否则换成英文后会漏出来。构建前先查一遍。
import ts from "typescript";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

const Chinese = /[\u4e00-\u9fff]/;
const files = readdirSync("src", { recursive: true }).filter((f) => /\.tsx?$/.test(f)).map((f) => join("src", f));
const found = [];

/** 拿去和服务端返回的文字比较的，不是给人看的。 */
function compared(node) {
  const up = node.parent;
  if (ts.isBinaryExpression(up)) return /^[!=]==?$/.test(up.operatorToken.getText());
  return ts.isCallExpression(up) && ts.isPropertyAccessExpression(up.expression) && ["includes", "startsWith", "endsWith"].includes(up.expression.name.text);
}

for (const file of files) {
  const source = ts.createSourceFile(file, readFileSync(file, "utf8"), ts.ScriptTarget.Latest, true);
  const report = (node) => found.push(`${file}:${source.getLineAndCharacterOfPosition(node.getStart()).line + 1}: ${node.getText().trim().slice(0, 60)}`);
  const visit = (node, trans) => {
    if (ts.isTaggedTemplateExpression(node) && node.tag.getText() === "t") {
      if (ts.isTemplateExpression(node.template)) for (const span of node.template.templateSpans) visit(span.expression, false);
      return;
    }
    // t({ message, context }) 用在同一个中文词有两种意思的地方。
    if (ts.isCallExpression(node) && node.expression.getText() === "t") return;
    if (ts.isJsxElement(node) && node.openingElement.tagName.getText() === "Trans") trans = true;
    if (ts.isJsxExpression(node) || ts.isJsxAttribute(node)) trans = false;
    if (ts.isJsxText(node)) {
      if (!trans && Chinese.test(node.text)) report(node);
    } else if (ts.isStringLiteralLike(node)) {
      if (Chinese.test(node.text) && !compared(node) && !(node.text === "中文" || node.text === "语言 / Language")) report(node);
    } else if (ts.isTemplateHead(node) || ts.isTemplateMiddleOrTemplateTail(node)) {
      if (Chinese.test(node.text)) report(node);
    }
    ts.forEachChild(node, (child) => visit(child, trans));
  };
  visit(source, false);
}
if (found.length) {
  console.error("这些中文没有包进 t`…` 或 <Trans>：\n" + found.join("\n"));
  process.exit(1);
}
