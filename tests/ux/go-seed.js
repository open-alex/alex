// Every disposable project gets its own writable Go build cache. Compile the
// standard test harness once per machine/run, never a project or a test result.
import { execFileSync } from "node:child_process";
import { constants, cp, mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

export default async function prepare() {
  delete process.env.ALEX_UX_GO_SEED;
  const all = process.env.ALEX_UX_STRICT === "1";
  const selected = new Set((process.env.ALEX_UX_FILES || "").split(/\s+/));
  // The long uncommitted suite creates 19 temporary Go projects. A
  // hosted-only selection is short enough to keep its cold start, and
  // delivery's restart check always uses an empty cache.
  if (!all && !selected.has("uncommitted.spec.js")) return;
  const root = await mkdtemp(join(tmpdir(), "alex-ux-go-"));
  const cleanup = () => {
    delete process.env.ALEX_UX_GO_SEED;
    return rm(root, { recursive: true, force: true });
  };
  try {
    const cache = join(root, "cache");
    const tmp = join(root, "tmp");
    await mkdir(tmp);
    await mkdir(cache);
    await writeFile(join(root, "go.mod"), "module fixture\n\ngo 1.23\n");
    await writeFile(join(root, "fixture_test.go"), 'package fixture\nimport "testing"\nfunc TestBuild(t *testing.T) {}\n');
    execFileSync("go", ["test", "-c", "-o", "fixture.test", "."], {
      cwd: root,
      env: { PATH: process.env.PATH, HOME: root, TMPDIR: tmp, GOCACHE: cache, GOMODCACHE: join(root, "modules"),
        GOPROXY: "off", GOWORK: "off", GOTOOLCHAIN: "local", GOMAXPROCS: "2" },
    });
    process.env.ALEX_UX_GO_SEED = cache;
    return cleanup;
  } catch (error) {
    await cleanup();
    throw error;
  }
}

export async function seedGo(scratch) {
  const from = process.env.ALEX_UX_GO_SEED;
  if (["1", "selected"].includes(process.env.ALEX_UX_STRICT) && from) await cp(from, join(scratch, "go-build"), { recursive: true, mode: constants.COPYFILE_FICLONE });
}
