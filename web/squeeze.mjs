// 上线用的构建：页面和它的第一段脚本里写着名字的文件，打开时先要的就是它们，旁边各放一份压到最小的，Hub 直接发。
// 要花几秒，别的文件不放，免得程序变大。平时的构建不用跑，Hub 会现场压。
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import { brotliCompress } from "node:zlib"; // 不给参数就是最高一级

const dist = join(import.meta.dirname, "../internal/webui/dist"), assets = join(dist, "assets");
const page = readFileSync(join(dist, "index.html"), "utf8"), first = /<script[^>]* src="\/([^"]+)"/.exec(page)[1];
const names = new Set((page + readFileSync(join(dist, first), "utf8")).match(/[\w.-]+-[\w-]{8}\.(?:js|css)/g));
await Promise.all([...names].map(async (name) => {
  const whole = readFileSync(join(assets, name)), small = await promisify(brotliCompress)(whole);
  writeFileSync(join(assets, name + ".br"), small);
  console.log(name, whole.length, "→", small.length);
}));
