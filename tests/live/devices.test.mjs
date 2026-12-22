// 只用替身检查两台设备的验收脚本自己：能不能考出结果、收不收得干净。哪一项没过是产品的事，不在这里管。
// 用法：UX_BIN=<alex 程序> node --test tests/live/
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";

const box = realpathSync(mkdtempSync(join(tmpdir(), "devices-test-")));
after(() => rmSync(box, { recursive: true, force: true }));
mkdirSync(box + "/tmp");
const run = (...args) => {
  const { status, stdout, stderr } = spawnSync(process.execPath, [join(import.meta.dirname, "devices.mjs"), ...args], { encoding: "utf8", env: { PATH: "/usr/bin:/bin:/usr/sbin", HOME: box, TMPDIR: box + "/tmp", UX_BIN: process.env.UX_BIN, UX_RESULTS: box + "/out" } });
  return { code: status, text: stdout + stderr };
};

test("写错步骤、没给开关时什么都不启动", () => {
  for (const [args, said] of [[["stpo"], /不认识 stpo/], [["real"], /要和 mbp 一起写/], [["mbp", "real"], /共 4 轮/]]) {
    const { code, text } = run(...args);
    assert.equal(code, 2, text);
    assert.match(text, said);
  }
  assert.ok(!existsSync(box + "/out"));
});

test("两台设备都真的干了活，跑完不留东西", () => {
  const { text } = run("stop", "fit");
  const [dir] = readdirSync(box + "/out"), { items } = JSON.parse(readFileSync(join(box, "out", dir, "result.json"), "utf8")), of = id => items.find(i => i.id === id);
  assert.deepEqual(items.filter(i => i.state === "没跑"), [], text);
  assert.equal(of("harness").state, "通过", text);
  assert.match(of("button").detail, /第二台的进程没了；本机那件照跑/, text);
  assert.deepEqual(readdirSync(box + "/tmp"), [], "临时目录要删干净");
  assert.ok(!execFileSync("ps", ["-axo", "command="], { encoding: "utf8" }).includes(box + "/tmp"), "不许留下进程");
});
