// Every disposable project gets its own writable Go build cache. Compile the
// standard test harness once per machine/run, never a project or a test result.
import { execFileSync } from "node:child_process";
import { constants, cp, mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

export default async function prepare() {
  delete process.env.ALEX_UX_GO_SEED;
  const root = await mkdtemp(join(tmpdir(), "alex-ux-go-"));
  const cleanup = () => rm(root, { recursive: true, force: true });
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
  if (process.env.ALEX_UX_STRICT === "1" && from) await cp(from, join(scratch, "go-build"), { recursive: true, mode: constants.COPYFILE_FICLONE });
}
