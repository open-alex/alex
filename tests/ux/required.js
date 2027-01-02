import { mkdirSync, writeFileSync } from "node:fs";
import { basename, join } from "node:path";

// At least this many cases of each file. Fewer means some were lost.
const REQUIRED = {
  "plans.spec.js": 4,
  "step-owner.spec.js": 7,
  "workspace-views.spec.js": 2,
  "library-views.spec.js": 4,
  "managed-preview.spec.js": 4,
  "settings.spec.js": 13,
  "appearance.spec.js": 6,
  "broken-part.spec.js": 3,
  "patrol.spec.js": 2,
  "seen-pictures.spec.js": 2,
  "partial-table.spec.js": 1,
  "language.spec.js": 8,
  "knowledge.spec.js": 8,
  "known.spec.js": 1,
  "preferences.spec.js": 3,
  "meet.spec.js": 12,
  "repository-map.spec.js": 11,
  "project-repositories.spec.js": 3,
  "skills.spec.js": 3,
  "connectors.spec.js": 2,
  "extensions.spec.js": 4,
  "transition.spec.js": 2,
  "motion.spec.js": 6,
  "conversation.spec.js": 14,
  "composer.spec.js": 37,
  "composer-hints.spec.js": 2,
  "front-desk.spec.js": 8,
  "permission-receipt.spec.js": 2,
  "reconnect.spec.js": 41,
  "stream.spec.js": 13,
  "chat-smooth.spec.js": 4,
  "phone-reading.spec.js": 7,
  "task-sync.spec.js": 3,
  "task-pane.spec.js": 5,
  "task-session.spec.js": 1,
  "narrow-work.spec.js": 2,
  "mission-review.spec.js": 7,
  "table-reader.spec.js": 3,
  "queue-status.spec.js": 2,
  "executors.spec.js": 27,
  "attachments.spec.js": 12,
  "names.spec.js": 7,
  "plain-words.spec.js": 4,
  "no-device.spec.js": 8,
  "words.spec.js": 9,
  "remote-access.spec.js": 4,
  "owner-https.spec.js": 2,
  "mission-recovery.spec.js": 3,
  "delivery.spec.js": 4,
  "hosted.spec.js": 5,
  "uncommitted.spec.js": 19,
  "project-check.spec.js": 2,
  "project-spares.spec.js": 1,
  "audit.spec.js": 5,
  "activity.spec.js": 6,
  "discovery.spec.js": 6,
  "current-chat.spec.js": 2,
  "node-version.spec.js": 4,
  "device-works.spec.js": 3,
  "node-upgrade.spec.js": 9,
  "node-restart.spec.js": 4,
  "moved.spec.js": 3,
  "packages.spec.js": 2,
  "takeover.spec.js": 8,
  "away.spec.js": 8,
  "stuck.spec.js": 2,
  "usage.spec.js": 3,
  "limits.spec.js": 15,
  "changes.spec.js": 4,
  "undo.spec.js": 13,
  "copy.spec.js": 36,
  "thread-list.spec.js": 10,
  "progress.spec.js": 49,
  "mission-autonomy.spec.js": 1,
  "restart.spec.js": 4,
  "after-restart.spec.js": 1,
  "feishu-chat.spec.js": 6,
  "classifier.spec.js": 25,
  "feishu-access.spec.js": 6,
  "chat.spec.js": 23,
  "stop.spec.js": 11,
  "quiet.spec.js": 5,
  "own-words.spec.js": 2,
  "seam.spec.js": 3,
  "followup.spec.js": 8,
  "busy-followups.spec.js": 14,
  "slots.spec.js": 5,
  "which-device.spec.js": 7,
  "channels.spec.js": 10,
  "pairing.spec.js": 1,
  "projects.spec.js": 5,
  "resources.spec.js": 8,
  "workspace.spec.js": 28,
  "automations.spec.js": 18,
  "schedule.spec.js": 5,
  "palette.spec.js": 8,
  "profiles.spec.js": 5,
  "owner-words.spec.js": 18,
  "handover.spec.js": 8,
  "approval-away.spec.js": 5,
  "approval-card.spec.js": 11,
  "claude-approval.spec.js": 13,
  "next-executor.spec.js": 14,
  "permission.spec.js": 33,
  "owner-lane.spec.js": 20,
  "owner-rows.spec.js": 86,
  "owner-notice.spec.js": 6,
  "answer-stays.spec.js": 13,
  "markdown.spec.js": 7,
  "pictures.spec.js": 5,
  "your-turn.spec.js": 17,
  "changed-mind.spec.js": 6,
  "said-again.spec.js": 7,
  "diagrams.spec.js": 19,
  "home-send.spec.js": 8,
  "sending.spec.js": 54,
  "workdir.spec.js": 6,
  "mission-result.spec.js": 2,
  "recap.spec.js": 14,
  "域名 chat.spec.js": 23,
  "域名 conversation.spec.js": 14,
  "域名 owner-words.spec.js": 18,
  "域名 feishu-access.spec.js": 6,
  "域名 permission.spec.js": 33,
  "有量 chat.spec.js": 2,
  "有量 conversation.spec.js": 1,
  "有量 workspace.spec.js": 1,
  "有量 progress.spec.js": 1,
  "有量 projects.spec.js": 1,
  "choices.spec.js": 16,
  "compacted.spec.js": 2,
  "feishu-ok.spec.js": 2,
  "groups.spec.js": 5,
  "域名 groups.spec.js": 5,
  "home-options.spec.js": 4,
  "home-task-card.spec.js": 6,
  "light.spec.js": 3,
  "old-tab.spec.js": 3,
  "look.spec.js": 10,
  "menu.spec.js": 11,
  "one-count.spec.js": 7,
  "pages.spec.js": 4,
  "phone.spec.js": 12,
  "pins.spec.js": 4,
  "filing.spec.js": 3,
  "project-filing.spec.js": 5,
  "project-talk.spec.js": 2,
  "quote.spec.js": 12,
  "reading.spec.js": 2,
  "rereads.spec.js": 4,
  "report-card.spec.js": 6,
  "scheduled-files.spec.js": 2,
  "skin.spec.js": 6,
  "tabs.spec.js": 8,
  "panes.spec.js": 4,
  "aside.spec.js": 3,
  "talk.spec.js": 47,
  "timeline-place.spec.js": 44,
  "timeline-work.spec.js": 2,
  "timeline.spec.js": 68,
  "topics.spec.js": 23,
  "tree.spec.js": 16,
  "usage-work.spec.js": 3,
  "wait-work.spec.js": 4,
  "feishu-forward.spec.js": 1,
  "navigation-project.spec.js": 13,
  "assistant-identity.spec.js": 2,
  "split.spec.js": 2,
  "topic-advice.spec.js": 3,
  "continue-trial.spec.js": 3,
  "portable-settings.spec.js": 4,
  "csv-attachments.spec.js": 2,
  "thread-unread.spec.js": 3,
  "timeline-summary.spec.js": 3,
  "mobile-composer.spec.js": 4,
  "topic-tasks.spec.js": 4,
  "wait-origin.spec.js": 2,
  "work-flow.spec.js": 6,
  "archive-results.spec.js": 2,
  "daily.spec.js": 4,
  "split-routes.spec.js": 3,
  "topic-notes.spec.js": 3,
  "availability.spec.js": 4,
  "feishu-day.spec.js": 1,
};

// A deleted spec or a suite full of skips must not silently turn a gate green.
export default class RequiredFlows {
  constructor({ results, strict, selected, retryIds, early, stop = () => process.kill(process.pid, "SIGINT") }) {
    // A list that is short before anything ran stays short. Merging shards replays a finished run.
    this.early = early && !!selected && retryIds === undefined && !process.argv.includes("merge-reports");
    this.stop = stop;
    this.retryIds = selected ? retryIds : undefined;
    this.selected = selected;
    this.results = results;
    this.strict = strict;
  }

  onBegin(_, suite) {
    this.tests = suite.allTests();
    if (!this.early) return;
    const { missing, short } = this.inventory(this.tests.map((test) => this.named(test)));
    if (!missing.length) return;
    this.stopped = true;
    // No tests and no failures: nothing ran, so there is nothing to try again.
    this.write({ tests: [], failed: [], missing, known: [], not_started: true });
    for (const file of missing) console.error("UX_MISSING " + file + (short.has(file) ? `：现有 ${short.get(file)[0]} 条，至少要 ${short.get(file)[1]} 条` : ""));
    console.error("清单不对，没有开跑。补上用例，或者确认是有意减少后改 tests/ux/required.js。");
  }

  // Ends the run as Ctrl-C does, so the global setup is still cleaned up. Not sooner: interrupted
  // before its workers are there, Playwright 1.65 waits for them for ever.
  onTestBegin() {
    if (!this.stopped || this.told) return;
    this.told = true;
    this.stop();
  }

  named(test) {
    // Count the other runs of a case apart, or they would hide a deleted local one.
    const project = test.parent.project().name;
    return { file: (project === "本机" ? "" : project + " ") + basename(test.location.file), id: test.id, line: test.location.line, title: test.title };
  }

  write(receipt) {
    mkdirSync(this.results, { recursive: true });
    writeFileSync(join(this.results, "flows.json"), JSON.stringify({ scope: this.selected ? "selected" : "full", ...receipt }, null, 2));
  }

  /** What the list of cases alone says is missing, without a result of any. */
  inventory(tests) {
    // A focused run has its own directory and receipt. It can never replace a full gate.
    const wanted = this.selected ? new Set(this.selected) : null;
    const expected = new Map(Object.entries(REQUIRED).filter(([file]) => !wanted || wanted.has(file.split(" ").at(-1))));
    if (wanted) for (const file of wanted) if (!expected.has(file)) expected.set(file, 1);
    const missing = [], short = new Map(), ids = new Set(), count = new Map();
    for (const test of tests) {
      if (ids.has(test.id)) {
        missing.push("duplicate: " + test.file + ":" + test.line + " " + test.title);
        continue;
      }
      ids.add(test.id);
      count.set(test.file, (count.get(test.file) ?? 0) + 1);
    }
    // An exact retry has a list of its own instead.
    if (this.retryIds === undefined) for (const [file, minimum] of expected) if ((count.get(file) ?? 0) < minimum) {
      missing.push(file);
      short.set(file, [count.get(file) ?? 0, minimum]);
    }
    if (!expected.size || !tests.length) missing.push("empty test selection");
    return { missing, short, ids };
  }

  onEnd(result) {
    if (this.stopped) return { status: "failed" };
    const tests = this.tests.map((test) => ({
      ...this.named(test),
      suite: test.titlePath().slice(3, -1),
      durationMs: test.results.reduce((ms, result) => ms + result.duration, 0),
      attempts: test.results.map((r) => r.status),
      known: test.results.flatMap((r) => r.annotations).filter((a) => a.type === "known").map((a) => a.description),
    }));
    const known = tests
      .flatMap((t) => t.known.map((pkg) => pkg + " " + t.file + " " + t.title))
      .sort(new Intl.Collator("zh", { numeric: true }).compare);
    if (known.length) console.log(["已知未修 " + known.length + " 条", ...known].join("\n  "));
    if (!this.strict) return;
    const failed = tests.filter(
      (t) => t.attempts.length !== 1 || t.attempts[0] !== "passed",
    );
    const wanted = this.selected ? new Set(this.selected) : null;
    const { missing, ids } = this.inventory(tests);
    if (this.retryIds !== undefined) {
      const requested = new Set(this.retryIds);
      if (!requested.size || requested.size !== this.retryIds.length) missing.push("invalid retry selection");
      for (const id of requested) if (!ids.has(id)) missing.push("absent ID: " + id);
      for (const test of tests) {
        if (!requested.has(test.id) || !wanted.has(test.file.split(" ").at(-1))) missing.push("unexpected ID: " + test.id);
      }
    }
    if (result.status !== "passed" && !failed.length) missing.push("runner: " + result.status);
    this.write({ tests, failed, missing, known });
    if (failed.length || missing.length) {
      for (const test of failed) console.error(`UX_FAILED ${test.file}:${test.line} ${test.title} (${test.attempts.join(", ") || "not run"})`);
      for (const file of missing) console.error("UX_MISSING " + file);
      console.error("Incomplete UI regression", join(this.results, "report/index.html"));
      if (result.status === "passed") return { status: "failed" };
    }
  }
}
