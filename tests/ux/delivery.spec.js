// No model traffic. Kill only children started here. The stub's transcript
// records whether the native resume handle, rather than the prompt, was used.
import { test, expect } from "@playwright/test";
import { spawn, execFileSync } from "node:child_process";
import { once } from "node:events";
import {
  mkdir,
  mkdtemp,
  writeFile,
  readFile,
  rm,
  realpath,
} from "node:fs/promises";
import { join, resolve } from "node:path";
import { tmpdir } from "node:os";
import { DatabaseSync } from "node:sqlite";
import { small } from "./small.js";

const peer = `#!${process.execPath}
const fs=require('node:fs'), dir=__dirname+'/', args=process.argv;
if(args.includes('--version')) process.exit(0);${small()}
const again=args.includes('--resume') && args[args.indexOf('--resume')+1]==='qa-resume';
const name=again?'continued':args.at(-1);
fs.appendFileSync(dir+'seen', name+'\\n');
console.log(JSON.stringify({type:'system',subtype:'init',session_id:'qa-resume'}));
function finish() {
 if(process.ppid===1) return process.exit(0);
 if(name==='first' && !fs.existsSync(dir+'release')) return setTimeout(finish,50);
 if(again && fs.existsSync('go.mod'))fs.writeFileSync('result.go','package sample\\nfunc Status() bool {return true}\\n');
 console.log(JSON.stringify({type:'result',result:'done-'+name,usage:{input_tokens:3,output_tokens:1}}));
}
finish();
`;

for (const scenario of ["resume", "changed", "active", "hosted"]) {
  test(
    "持久指令 " + scenario + " · 断开重连按回执判断，原指令只执行一次",
    async ({ page }, info) => {
      const hosted = scenario === "hosted";
      test.setTimeout(hosted ? 125000 : 57000);
      const home = await realpath(await mkdtemp(join(tmpdir(), "alex-del-")));
      const cwd = join(home, "work");
      const exe = resolve(process.env.UX_BIN || "./bin/alex");
      const options = {
        cwd: home,
        env: {
          HOME: home,
          ALEX_HOME: home,
          PATH: home + ":" + (hosted ? process.env.PATH : "/usr/bin:/bin"),
          TMPDIR: tmpdir(),
        },
      };
      const children = new Set();
      const start = (args, env = {}) => {
        const child = spawn(exe, args, {
          ...options,
          env: { ...options.env, ...env },
        });
        children.add(child);
        child.log = "";
        child.stderr.on("data", (b) => (child.log += b));
        return child;
      };
      async function stop(c) {
        if (c.exitCode !== null || c.signalCode !== null) return;
        const exit = once(c, "exit");
        c.kill("SIGKILL");
        await exit;
      }
      let base, hub, node;
      const call = async (path, data, method = "POST") => {
        const r = await fetch(
          base + "/api/v1/" + path,
          data
            ? {
                method,
                body: JSON.stringify(data),
                headers: {
                  "X-Alex-Web": "1",
                  Origin: base,
                  "Content-Type": "application/json",
                },
              }
            : {},
        );
        if (!r.ok) throw Error(path + " " + r.status + " " + (await r.text()));
        return r.json();
      };
      const connected = async () =>
        expect
          .poll(async () => (await call("status")).nodes_online, {
            timeout: 13000,
          })
          .toBe(1);
      async function restart() {
        hub = start([
          "hub",
          "serve",
          "--local-node=false",
          "--addr",
          base ? new URL(base).host : "127.0.0.1:0",
        ]);
        await expect.poll(() => hub.log).toContain("hub listening on");
        base = hub.log.match(/listening on (http:\/\/127\.0\.0\.1:\d+)/)[1];
      }
      const up = (token) =>
        start(
          [
            "node",
            "up",
            "--node-id",
            "runner",
            "--name",
            "Runner",
            "--hub-url",
            base,
            "--harnesses",
            "cc",
          ],
          token ? { ALEX_PAIR_TOKEN: token } : {},
        );
      const seen = async () =>
        (await readFile(join(home, "seen"), "utf8").catch(() => ""))
          .trim()
          .split("\n");
      try {
        await mkdir(cwd);
        execFileSync("git", ["init", "-q", "-b", "main"], { cwd });
        if (hosted) {
          await writeFile(join(cwd, "go.mod"), "module sample\n\ngo 1.23\n");
          await writeFile(
            join(cwd, "result_test.go"),
            'package sample\nimport "testing"\nfunc TestResult(t *testing.T){if !Status(){t.Fatal("missing recovery")}}\n',
          );
          execFileSync("git", ["add", "go.mod", "result_test.go"], { cwd });
        }
        execFileSync(
          "git",
          [
            "-c",
            "user.name=QA",
            "-c",
            "user.email=qa@local",
            "-c",
            "core.hooksPath=/dev/null",
            "commit",
            "-qm",
            "start",
            "--allow-empty",
          ],
          { cwd },
        );
        execFileSync(exe, ["hub", "init"], options);
        const head = () =>
          execFileSync("git", ["rev-parse", "HEAD"], {
            cwd,
            encoding: "utf8",
          }).trim();
        const prior = head();
        if (hosted) {
          const nodeDir = join(home, "nodes", "runner"),
            scratch = join(home, "scratch");
          await mkdir(nodeDir, { recursive: true });
          await mkdir(scratch);
          await writeFile(
            join(nodeDir, "project-roots.json"),
            JSON.stringify([cwd]),
          );
          await writeFile(
            join(nodeDir, "workspace-grant.json"),
            JSON.stringify({
              work_root: cwd,
              scratch_root: scratch,
              checkout: cwd,
              target_branch: "main",
              verification: "go-test",
            }),
          );
        }
        await writeFile(join(home, "claude"), peer, { mode: 0o700 });
        await restart();
        const pair = await call("nodes/pair/tokens", {
          node_name: "Runner",
          node_id: "runner",
        });
        node = up(pair.pairing_token);
        await connected();
        let project;
        if (hosted) {
          const node_id = (await call("nodes")).nodes[0].ID;
          project = await call("projects", {
            name: "恢复后仍要验收",
            folders: [{ node_id, path: cwd }],
          });
          await call(
            "projects/policy",
            {
              project_id: project.id,
              policy: {
                node_id,
                check: "go-test",
                repository: cwd,
                branch: "main",
                finish: "commit",
                default: true,
              },
            },
            "PUT",
          );
        }
        const sent = await call("chat/send", {
          prompt: "first",
          node: "Runner",
          harness: "cc",
          cwd,
          permission_mode: hosted ? "default" : "plan",
        });
        const current = () => call("threads/" + sent.thread_id);
        await expect.poll(seen).toEqual(["first"]);
        await expect
          .poll(async () => (await current()).session?.CLISessionRef)
          .toBe("qa-resume");
        for (let i = 0; i < 2; i++) {
          await stop(hub);
          await restart();
          await connected();
          await expect
            .poll(async () => (await call("status")).slot_status.active)
            .toBe(1);
          expect((await current()).thread.Status).toBe("running");
          expect(await seen()).toEqual(["first"]);
        }
        if (scenario === "active") {
          await writeFile(join(home, "release"), "ok");
        } else {
          await stop(node);
          await expect
            .poll(async () => (await call("status")).nodes_online)
            .toBe(0);
          if (scenario === "changed")
            await writeFile(join(cwd, "owner-change"), "must stay");
          node = up();
          await connected();
        }
        await expect
          .poll(async () => (await current()).thread.Status, { timeout: 14000 })
          .toBe(scenario === "changed" ? "failed" : "completed");
        const expected =
          scenario === "resume" || hosted ? ["first", "continued"] : ["first"];
        expect(await seen()).toEqual(expected);
        const thread = await current();
        expect(
          thread.messages.filter((m) => m.SenderType === "user"),
        ).toHaveLength(1);
        expect(
          thread.messages.filter((m) => m.SenderType === "assistant"),
        ).toHaveLength(scenario === "changed" ? 0 : 1);
        const db = new DatabaseSync(join(home, "alex.db"), { readOnly: true });
        const receipts = db
          .prepare(
            "SELECT id,prior_id,delivery,project_id,length(queue_json) bytes FROM instructions ORDER BY rowid",
          )
          .all();
        db.close();
        expect(receipts[0].bytes).toBe(0);
        if (scenario !== "active") {
          expect(receipts).toHaveLength(2);
          expect(receipts[1].prior_id).toBe(receipts[0].id);
          expect(receipts[0].delivery).toBe("interrupted");
        }
        if (scenario === "changed")
          expect(await readFile(join(cwd, "owner-change"), "utf8")).toBe(
            "must stay",
          );
        if (hosted) {
          expect(receipts.map((r) => r.project_id)).toEqual([
            project.id,
            project.id,
          ]);
          const mid = (await current()).thread.MissionID;
          expect(mid).toBeTruthy();
          await expect
            .poll(
              async () => (await call("missions/" + mid)).delivery?.verified,
              { timeout: 85000, intervals: [1000] },
            )
            .toBe(true);
          expect(head()).not.toBe(prior);
          expect(
            execFileSync("git", ["rev-parse", "HEAD^"], {
              cwd,
              encoding: "utf8",
            }).trim(),
          ).toBe(prior);
          expect(await seen()).toEqual(["first", "continued"]);
        }
        await info.attach("receipts.json", {
          body: JSON.stringify({ receipts, seen: await seen() }),
          contentType: "application/json",
        });
        await page.goto(base + "/c/" + sent.thread_id);
        if (scenario === "changed")
          await expect(page.getByText(/未能核实中断前的工作区/)).toBeVisible();
        else
          await expect(
            page.getByText("done-" + expected.at(-1), { exact: true }),
          ).toBeVisible();
      } finally {
        for (const c of children) await stop(c);
        await info.attach("events.log", {
          body: [...children].map((c) => c.log).join("\n"),
          contentType: "text/plain",
        });
        await rm(home, { recursive: true, force: true });
      }
    },
  );
}
