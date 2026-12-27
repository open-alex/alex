import { execFileSync } from "node:child_process";
import { dirname, isAbsolute } from "node:path";

const ask = (path) => (cmd, ...args) => execFileSync(cmd, args, {
  env: { PATH: path }, encoding: "utf8", stdio: ["ignore", "pipe", "ignore"],
}).trim();

// Every diff in the copy suite launches Git dozens of times. Resolve the
// Apple launcher once for this worker. Keep earlier PATH overrides (including
// the fixture's slow Git), and avoid aliases that change Git's helper path.
export function gitToolPath(path = process.env.PATH, platform = process.platform, read = ask(path)) {
  if (platform !== "darwin" || !path) return path;
  const dirs = path.split(":");
  const system = dirs.indexOf("/usr/bin");
  if (system < 0) return path;
  try {
    const launcher = "/usr/bin/git";
    if (read("/usr/bin/which", "git") !== launcher) return path;
    const git = read("/usr/bin/xcrun", "--find", "git");
    if (!isAbsolute(git) || git === launcher || git.includes(":")) return path;
    for (const args of [["version", "--build-options"], ["--exec-path"]]) {
      if (read(git, ...args) !== read(launcher, ...args)) return path;
    }
    dirs.splice(system, 0, dirname(git));
    return dirs.join(":");
  } catch {
    return path;
  }
}
