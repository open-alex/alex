// Exercise the real reporter without starting a browser. The negative fixtures
// deliberately fail, so capture their output and check the receipt and verdict.
import assert from "node:assert/strict";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { test } from "node:test";
import RequiredFlows from "./required.js";
import prepare, { seedGo } from "./go-seed.js";
import { gitToolPath } from "./git-tool.js";
import { openFixtureDatabase } from "./fixture-db.js";
import { once } from "node:events";
import { Worker } from "node:worker_threads";

test("fixture writes wait for a concurrent Hub transaction without duplicating rows", async () => {
  const dir = mkdtempSync(join(tmpdir(), "alex-test-writer-"));
  const path = join(dir, "test.db");
  const db = openFixtureDatabase(path);
  const writer = new Worker(`
    const { DatabaseSync } = require("node:sqlite");
    const { workerData, parentPort } = require("node:worker_threads");
    const db = new DatabaseSync(workerData);
    db.exec("CREATE TABLE messages(body TEXT); BEGIN IMMEDIATE; INSERT INTO messages VALUES ('hub')");
    parentPort.postMessage("locked");
    setTimeout(() => { db.exec("COMMIT"); db.close(); }, 200);
  `, { eval: true, workerData: path });
  try {
    await once(writer, "message");
    db.exec("BEGIN IMMEDIATE; INSERT INTO messages VALUES ('fixture'); COMMIT");
    assert.deepEqual(db.prepare("SELECT body FROM messages ORDER BY rowid").all().map(x => x.body), ["hub", "fixture"]);
  } finally {
    await writer.terminate();
    db.close();
    rmSync(dir, { recursive: true, force: true });
  }
});

const file = "probe.spec.js";
const record = (id, ...statuses) => ({
  id, title: "example", location: { file, line: 1 },
  parent: { project: () => ({ name: "本机" }) }, titlePath: () => ["", "本机", file, "example"],
  results: statuses.map((status) => ({ status, duration: 10, annotations: [] })),
});

test("selected UI gate requires exactly one pass and a complete runner", () => {
  const results = mkdtempSync(join(tmpdir(), "alex-gate-"));
  const ok = record("one", "passed");
  const log = console.error;
  try {
    console.error = () => {};
    for (const [tests, state, passes] of [
      [[ok], "passed", true],
      [[], "passed", false],
      [[ok, ok], "passed", false],
      [[record("one", "skipped")], "passed", false],
      [[record("one", "failed", "passed")], "passed", false],
      [[ok], "interrupted", false],
    ]) {
      const gate = new RequiredFlows({ results, strict: true, selected: [file] });
      gate.onBegin({}, { allTests: () => tests });
      const verdict = gate.onEnd({ status: state });
      const receipt = JSON.parse(readFileSync(join(results, "flows.json"), "utf8"));
      assert.equal(receipt.scope, "selected");
      assert.equal(!receipt.failed.length && !receipt.missing.length, passes);
      assert.equal((verdict?.status ?? state) === "passed", passes);
    }
  } finally {
    console.error = log;
    rmSync(results, { recursive: true, force: true });
  }
});

test("private caches are independent, and an explicitly chosen Git keeps precedence", async () => {
  const root = mkdtempSync(join(tmpdir(), "alex-ux-seed-"));
  const original = process.env;
  const path = root + delimiter + original.PATH;
  process.env = { ...original, PATH: path, ALEX_UX_STRICT: "selected", ALEX_UX_FILES: "copy.spec.js" };
  try {
    // A real invocation would make this a test of the host's installations.
    writeFileSync(join(root, "git"), "#!/bin/sh\nexit 1\n", { mode: 0o700 });
    writeFileSync(join(root, "go"), `#!/bin/sh
[ "$*" = "test -c -o fixture.test ." ] && [ "$GOPROXY" = off ] || exit 1
printf warm > "$GOCACHE/marker"
`, { mode: 0o700 });
    assert.equal(gitToolPath(), path);
    assert.equal(await prepare(), undefined);
    assert.equal(process.env.ALEX_UX_GO_SEED, undefined);
    process.env.ALEX_UX_FILES = "hosted.spec.js";
    assert.equal(await prepare(), undefined);
    process.env.ALEX_UX_FILES = "uncommitted.spec.js";
    const done = await prepare();
    const from = process.env.ALEX_UX_GO_SEED;
    try {
      await seedGo(join(root, "one"));
      await seedGo(join(root, "two"));
      writeFileSync(join(root, "one/go-build/marker"), "first");
      assert.equal(readFileSync(join(root, "two/go-build/marker"), "utf8"), "warm");
      assert.equal(readFileSync(join(from, "marker"), "utf8"), "warm");
    } finally { await done(); }
    assert.equal(existsSync(from), false);
    assert.equal(process.env.PATH, path);
    process.env.ALEX_UX_FILES = "delivery.spec.js";
    assert.equal(await prepare(), undefined);
    assert.equal(process.env.ALEX_UX_GO_SEED, undefined);
  } finally {
    process.env = original;
    rmSync(root, { recursive: true, force: true });
  }
});

test("only the selected Apple Git with its own helpers avoids the launcher", () => {
  const path = "/custom:/usr/bin:/bin";
  const read = (cmd, arg) => {
    if (cmd === "/usr/bin/which") return "/usr/bin/git";
    if (cmd === "/usr/bin/xcrun") return "/tools/bin/git";
    return arg === "--exec-path" ? "/tools/libexec/git-core" : "version";
  };
  assert.equal(gitToolPath(path, "darwin", read), "/custom:/tools/bin:/usr/bin:/bin");
  assert.equal(gitToolPath(path, "linux", read), path);
  for (const part of ["version", "--exec-path"]) {
    assert.equal(gitToolPath(path, "darwin", (cmd, arg) =>
      cmd === "/tools/bin/git" && arg === part ? "other" : read(cmd, arg)), path);
  }
  assert.equal(gitToolPath(path, "darwin", () => { throw new Error("no tools"); }), path);
});
