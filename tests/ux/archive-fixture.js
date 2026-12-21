import { DatabaseSync } from "node:sqlite";
import { createHash } from "node:crypto";
import { join } from "node:path";
import { mkdir, writeFile } from "node:fs/promises";
import { execFileSync } from "node:child_process";
import assert from "node:assert/strict";

export async function importArchive(home, binary, options) {
  const root = join(home, "old-offline-hub");
  await mkdir(join(root, "db"), { recursive: true });
  await mkdir(join(root, "blobs", "artifacts"), { recursive: true });
  const sample = "old report\n";
  await writeFile(join(root, "blobs", "artifacts", "report.txt"), sample);
  const db = new DatabaseSync(join(root, "db", "alex.db"));
  try {
    db.exec(`
      CREATE TABLE users(id,tenant_id,role);
      INSERT INTO users VALUES('user','space','owner');
      CREATE TABLE threads(id,owner_user_id,tenant_id,title,source_channel,state,created_at,updated_at);
      INSERT INTO threads VALUES ('first','user','space','页面回归','feishu:demo','archived',1700000000000000000,1700000000000000000),('second','user','space','发布记录','web','open',1700000000000000000,1710000000000000000);
      CREATE TABLE turns(id,thread_id,seq,user_text,assistant_text,status,created_at,attachments_json);
      INSERT INTO turns VALUES ('turn1','first',1,'检查按钮','**入口已检查**','succeeded',1700000000000000000,'[{"artifact_id":"asset1"}]'),('turn2','first',2,'再检查一次','完成窄屏回归，已保留结果','succeeded',1700000001000000000,'[]');
      CREATE TABLE matters(id,thread_id,state,title,created_at);
      INSERT INTO matters VALUES ('project','second','waiting_human','核对发布单',1700000000000000000);
      CREATE TABLE steps(id,name);
      INSERT INTO steps VALUES('step','主机检查');
      CREATE TABLE runs(id,thread_id,matter_id,step_id,state,summary,created_at);
      INSERT INTO runs VALUES('job',NULL,'project','step','failed_fatal','原任务已中断，没有重新派发',1700000000000000001);
      CREATE TABLE gates(id,thread_id,matter_id,state,title,summary,decision_note,created_at);
      INSERT INTO gates VALUES('gate','','project','open','旧审批','过去的问题','',1700000000000000002);
      CREATE TABLE artifacts(id,name,size_bytes,sha256,blob_rel_path,run_id,matter_id);
    `);
    db.prepare(
      "INSERT INTO artifacts VALUES('asset1','核对表.txt',?,?,'blobs/artifacts/report.txt',NULL,NULL)",
    ).run(
      Buffer.byteLength(sample),
      createHash("sha256").update(sample).digest("hex"),
    );
  } finally {
    db.close();
  }
  for (let i = 0; i < 2; i++) {
    const receipt = JSON.parse(
      execFileSync(
        binary,
        ["hub", "import-v2", "--source", root],
        options,
      ).toString(),
    );
    assert.deepEqual(receipt.history, {
      threads: 2,
      turns: 2,
      records: 3,
      files: 1,
    });
  }
}
