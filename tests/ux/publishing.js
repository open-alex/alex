import { mkdir, rename, writeFile } from "node:fs/promises";
import { join } from "node:path";

/** 发版工具写自己的那一份：先写临时文件再改名。 */
export async function publish(hubHome, items, board = "site", repository = "") {
  const dir = join(hubHome, "publishing");
  await mkdir(dir, { recursive: true });
  await writeFile(join(dir, board + ".tmp"), JSON.stringify({ repository, items }));
  await rename(join(dir, board + ".tmp"), join(dir, board + ".json"));
}
