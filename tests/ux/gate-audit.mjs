// Exercise the real reporter without starting a browser. The negative fixtures
// deliberately fail, so capture their output and check the receipt and verdict.
import assert from "node:assert/strict";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { test } from "node:test";
import RequiredFlows from "./required.js";
import Listed from "./listed.js";
import prepare, { seedGo } from "./go-seed.js";
import { gitToolPath } from "./git-tool.js";
import { openFixtureDatabase } from "./fixture-db.js";
import { once, EventEmitter } from "node:events";
import { Writable } from "node:stream";
import { watchChanges } from "./watch.js";
import { Worker } from "node:worker_threads";
import browserHealth, { exercise } from "./browser-health.js";

test("only strict runs probe Chromium and a second failure leaves the gate incomplete", async () => {
  const original = process.env.ALEX_UX_STRICT;
  const use = { launchOptions: { args: ["--ignore-certificate-errors"] }, viewport: { width: 1440, height: 900 }, locale: "zh-CN" };
  const config = { projects: [{ use }] };
  let calls = 0;
  const down = async () => { calls++; throw new Error("no frames"); };
  try {
    delete process.env.ALEX_UX_STRICT;
    await browserHealth(config, down);
    assert.equal(calls, 0);
    process.env.ALEX_UX_STRICT = "1";
    await assert.rejects(browserHealth(config, down), /INFRA.*incomplete.*no frames/);
    assert.equal(calls, 2);
    process.env.ALEX_UX_STRICT = "selected";
    await browserHealth(config, async (options) => {
      assert.deepEqual(options, use);
      if (++calls === 3) throw new Error("temporary failure");
    });
    assert.equal(calls, 4);
  } finally {
    if (original === undefined) delete process.env.ALEX_UX_STRICT;
    else process.env.ALEX_UX_STRICT = original;
  }
});

test("the probe requires two frames, a working click and a PNG, and closes the browser on failure", async () => {
  for (const fault of ["frames", "click", "screenshot", null]) {
    let closed = 0, frames = 0, clicked = false, captured = false;
    const page = {
      setDefaultTimeout() {},
      async setContent() {},
      evaluate: (render) => {
        const previous = globalThis.requestAnimationFrame;
        try {
          globalThis.requestAnimationFrame = (fn) => {
            if (++frames === 2 && fault === "frames") return;
            fn();
          };
          return render();
        } finally {
          if (previous === undefined) delete globalThis.requestAnimationFrame;
          else globalThis.requestAnimationFrame = previous;
        }
      },
      getByRole: () => ({
        click: async () => { clicked = true; },
        textContent: async () => clicked && fault !== "click" ? "clicked" : "ready",
      }),
      screenshot: async () => {
        captured = true;
        const png = Buffer.alloc(24);
        png.write("PNG", 1);
        return fault === "screenshot" ? Buffer.alloc(0) : png;
      },
    };
    const chromium = { launch: async () => ({ newPage: async () => page, close: async () => { closed++; } }) };
    const probe = exercise(chromium, {}, 25);
    if (fault) await assert.rejects(probe, new RegExp(fault));
    else await probe;
    assert.equal(frames, 2);
    assert.equal(clicked, fault !== "frames");
    assert.equal(captured, !fault || fault === "screenshot");
    assert.equal(closed, 1);
  }
});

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

test("a short list stops a focused run before its first case, and nothing else stops early", () => {
  const results = mkdtempSync(join(tmpdir(), "alex-short-"));
  const original = console.error, said = [];
  const rows = (name, n) => Array.from({ length: n }, (_, i) => ({ ...record(name + i, "passed"), location: { file: name, line: i + 1 } }));
  const pane = "task-pane.spec.js";
  try {
    console.error = (line) => said.push(line);
    for (const [options, tests, stops] of [
      [{ selected: [pane], early: true }, rows(pane, 4), true],
      [{ selected: [pane], early: true }, rows(pane, 5), false],
      [{ selected: [pane, file], early: true }, rows(pane, 5), true], // a file without one case
      [{ selected: [pane], early: true, retryIds: [pane + 0] }, rows(pane, 1), false],
      [{ selected: [pane] }, rows(pane, 4), false],
      [{ early: true }, rows(pane, 4), false], // the full run, which says so at its end
    ]) {
      let stopped = 0;
      said.length = 0;
      rmSync(join(results, "flows.json"), { force: true });
      const gate = new RequiredFlows({ results, strict: true, ...options, stop: () => stopped++ });
      gate.onBegin({}, { allTests: () => tests });
      assert.equal(stopped, 0);
      for (const one of tests.slice(0, 2)) gate.onTestBegin(one);
      assert.equal(stopped, Number(stops));
      assert.equal(existsSync(join(results, "flows.json")), stops);
      if (!stops) continue;
      assert.match(said.join("\n"), /UX_MISSING \S+：现有 \d+ 条，至少要 \d+ 条/);
      assert.equal(gate.onEnd({ status: "interrupted" }).status, "failed");
      const receipt = JSON.parse(readFileSync(join(results, "flows.json"), "utf8"));
      assert.deepEqual([receipt.scope, receipt.tests, receipt.failed, receipt.missing.length, receipt.not_started], ["selected", [], [], 1, true]);
    }
  } finally {
    console.error = original;
    rmSync(results, { recursive: true, force: true });
  }
});

test("pages put off are counted before the release, and only a short list leaves a receipt", () => {
  const results = mkdtempSync(join(tmpdir(), "alex-listed-"));
  const original = console.error, env = process.env;
  const pane = "task-pane.spec.js", receipt = join(results, "flows.json");
  const rows = (n) => Array.from({ length: n }, (_, i) => ({ ...record(pane + i), location: { file: pane, line: i + 1 } }));
  try {
    console.error = () => {};
    process.env = { ...env, UX_RESULTS: results, ALEX_UX_FILES: pane };
    for (const [n, short] of [[5, false], [4, true], [0, true]]) {
      const gate = new Listed();
      gate.onBegin({}, { allTests: () => rows(n) });
      assert.equal(gate.onEnd({ status: "passed" })?.status, short ? "failed" : undefined);
      assert.equal(existsSync(receipt), short);
      if (short) assert.deepEqual(JSON.parse(readFileSync(receipt, "utf8")).missing.slice(0, 1), [pane]);
    }
  } finally {
    console.error = original;
    process.env = env;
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

test("only an exact retry uses an ID manifest, and the full gate still requires every file", () => {
  const results = mkdtempSync(join(tmpdir(), "alex-retry-"));
  const original = console.error;
  const one = record("first", "passed"), two = record("second", "passed");
  for (const row of [one, two]) row.location.file = "progress.spec.js";
  try {
    console.error = () => {};
    for (const [selected, retryIds, tests, pass] of [
      [["progress.spec.js"], ["first"], [one], true],
      [["progress.spec.js"], ["first", "second"], [one], false],
      [["progress.spec.js"], ["first"], [one, two], false],
      [["progress.spec.js"], ["first"], [two], false],
      [["progress.spec.js"], ["first", "first"], [one], false],
      [["progress.spec.js"], [], [one], false],
      [["stop.spec.js"], ["first"], [one], false],
      [["progress.spec.js"], undefined, [one], false],
      [undefined, ["first"], [one], false],
    ]) {
      const gate = new RequiredFlows({ results, strict: true, selected, retryIds });
      gate.onBegin({}, { allTests: () => tests });
      const status = gate.onEnd({status: "passed"});
      const receipt = JSON.parse(readFileSync(join(results, "flows.json"), "utf8"));
      assert.equal(receipt.scope, selected ? "selected" : "full");
      assert.equal(!receipt.failed.length && !receipt.missing.length, pass);
      assert.equal((status?.status ?? "passed") === "passed", pass);
    }
  } finally {
    console.error = original;
    rmSync(results, { recursive: true, force: true });
  }
});

test("watch retains edits during a failed run; only explicit full mode launches all lanes", { timeout: 5000 }, async () => {
  const listeners = new Map(), runs = new EventEmitter();
  const observe = (dir, ...args) => {
    listeners.set(dir, args.at(-1));
    return { close: () => listeners.delete(dir) };
  };
  function launch(cmd, args) {
    const child = new EventEmitter(), run = { cmd, args, child };
    if (cmd === "python3") {
      child.stdin = new Writable({ write(chunk, enc, next) {
        run.changes = JSON.parse(chunk);
        runs.emit("run", run);
        next();
      } });
    } else runs.emit("run", run);
    return child;
  }
  const start = full => watchChanges({ full, observe, launch, delay: 5, log: () => {} });
  const stop = start(false);
  try {
    const [first] = await once(runs, "run");
    assert.equal(first.cmd, "python3");
    assert.deepEqual(first.args, ["tests/ux/fast.py", "--watch"]);
    assert.deepEqual(first.changes, { discover: true, paths: [] });
    listeners.get(".github/workflows")("rename", "ci.yml");
    listeners.get("docs/design/prototypes")("change", "other.html");
    listeners.get("docs/design/prototypes")("rename", "managed.html");
    listeners.get("internal")("change", "webui/dist/index.html");
    listeners.get("tests")("change", "ux/node_modules/file.js");
    listeners.get("tests")("change", "ux/fast.py");
    listeners.get("tests")("change", "ux/fast.py");
    listeners.get("web/src")("change", "components/Meet.tsx");
    // A debounce expiring before the child exits must not discard edits.
    await new Promise(resolve => setTimeout(resolve, 25));
    const next = once(runs, "run");
    first.child.emit("close", 1);
    const [second] = await next;
    assert.deepEqual(second.changes, { discover: false,
      paths: [".github/workflows/ci.yml", "docs/design/prototypes/managed.html", "tests/ux/fast.py", "web/src/components/Meet.tsx"] });
    second.child.emit("close", 0);
  } finally {
    stop();
  }
  assert.equal(listeners.size, 0);
  const stopFull = start(true);
  try {
    const [full] = await once(runs, "run");
    assert.equal(full.cmd, "bash");
    assert.deepEqual(full.args, ["tests/ux/run.sh", "all"]);
    full.child.emit("close", 0);
  } finally {
    stopFull();
  }
});
