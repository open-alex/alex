#!/usr/bin/env node
/**
 * Static React Rules-of-Hooks Guard (prevents React error #310):
 * Parses every .ts/.tsx file under web/src/ with the TypeScript compiler API and fails if:
 *  1. Any React hook call (useXxx) appears AFTER an early `return` in a component/hook body, OR
 *  2. Any React hook call appears inside an `if`, `switch`, `for`, `while`, `do`, or ternary branch.
 */
import fs from "node:fs";
import path from "node:path";
import ts from "typescript";

const srcRoot = path.resolve(import.meta.dirname, "..", "src");
const violations = [];

function isHookName(name) {
  return /^use[A-Z0-9]/.test(name);
}

function getCalleeName(expr) {
  if (ts.isIdentifier(expr)) return expr.text;
  if (ts.isPropertyAccessExpression(expr) && ts.isIdentifier(expr.expression) && expr.expression.text === "React") {
    return expr.name.text;
  }
  return null;
}

function isComponentOrHookFunc(node) {
  let name = "";
  if (ts.isFunctionDeclaration(node) && node.name) {
    name = node.name.text;
  } else if ((ts.isArrowFunction(node) || ts.isFunctionExpression(node)) && node.parent && ts.isVariableDeclaration(node.parent) && ts.isIdentifier(node.parent.name)) {
    name = node.parent.name.text;
  }
  return /^[A-Z]/.test(name) || isHookName(name);
}

function scanFunctionBody(sf, body, funcLabel) {
  if (!ts.isBlock(body)) return;
  let sawReturn = false;

  function checkSubtree(node, inConditional, afterReturn) {
    // Do not cross into nested function declarations/expressions/arrows.
    if (
      node !== body &&
      (ts.isFunctionDeclaration(node) ||
        ts.isArrowFunction(node) ||
        ts.isFunctionExpression(node) ||
        ts.isMethodDeclaration(node))
    ) {
      return;
    }
    if (ts.isCallExpression(node)) {
      const callee = getCalleeName(node.expression);
      if (callee && isHookName(callee)) {
        const { line, character } = sf.getLineAndCharacterOfPosition(node.getStart(sf));
        if (afterReturn) {
          violations.push(
            `${path.relative(srcRoot, sf.fileName)}:${line + 1}:${character + 1} [${funcLabel}] Hook "${callee}" called after an early return (triggers React error #310)`,
          );
        } else if (inConditional) {
          violations.push(
            `${path.relative(srcRoot, sf.fileName)}:${line + 1}:${character + 1} [${funcLabel}] Hook "${callee}" called conditionally inside branch/loop`,
          );
        }
      }
    }
    const nextCond =
      inConditional ||
      ts.isIfStatement(node) ||
      ts.isSwitchStatement(node) ||
      ts.isForStatement(node) ||
      ts.isForInStatement(node) ||
      ts.isForOfStatement(node) ||
      ts.isWhileStatement(node) ||
      ts.isDoStatement(node) ||
      ts.isConditionalExpression(node);

    ts.forEachChild(node, (child) => checkSubtree(child, nextCond, afterReturn));
  }

  for (const stmt of body.statements) {
    checkSubtree(stmt, false, sawReturn);
    if (containsDirectReturn(stmt)) {
      sawReturn = true;
    }
  }
}

function containsDirectReturn(node) {
  if (
    ts.isFunctionDeclaration(node) ||
    ts.isArrowFunction(node) ||
    ts.isFunctionExpression(node) ||
    ts.isMethodDeclaration(node)
  ) {
    return false;
  }
  if (ts.isReturnStatement(node)) return true;
  let found = false;
  ts.forEachChild(node, (child) => {
    if (!found && containsDirectReturn(child)) {
      found = true;
    }
  });
  return found;
}

function walkDir(dir) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      walkDir(full);
    } else if (entry.name.endsWith(".tsx") || entry.name.endsWith(".ts")) {
      if (entry.name.endsWith(".gen.ts")) continue;
      const content = fs.readFileSync(full, "utf8");
      const sf = ts.createSourceFile(full, content, ts.ScriptTarget.Latest, true, entry.name.endsWith(".tsx") ? ts.ScriptKind.TSX : ts.ScriptKind.TS);
      function visit(node) {
        if (
          (ts.isFunctionDeclaration(node) || ts.isArrowFunction(node) || ts.isFunctionExpression(node)) &&
          node.body &&
          isComponentOrHookFunc(node)
        ) {
          let label = "component";
          if (ts.isFunctionDeclaration(node) && node.name) label = node.name.text;
          else if (node.parent && ts.isVariableDeclaration(node.parent) && ts.isIdentifier(node.parent.name)) {
            label = node.parent.name.text;
          }
          scanFunctionBody(sf, node.body, label);
        }
        ts.forEachChild(node, visit);
      }
      visit(sf);
    }
  }
}

walkDir(srcRoot);
if (violations.length > 0) {
  console.error("React Hooks-Order Guard FAILED:");
  for (const v of violations) {
    console.error("  -", v);
  }
  process.exit(1);
}
console.log("React Hooks-Order Guard passed (0 violations).");
