import {closureImpact} from "../../lib/workStatus";
import { useEffect, useRef, useState } from "react";
import * as Dialog from "@radix-ui/react-alert-dialog";
import * as Collapsible from "@radix-ui/react-collapsible";
import { AlertTriangle, ChevronDown, CheckCircle2, Clock3, FileCheck2, ShieldQuestion } from "lucide-react";
import {
  api,
  ApiError,
  type GateDTO,
  type GateOptionDTO,
  type MatterDTO,
  type RunDTO,
} from "../../api/client";
import {
  choiceLabel,
  consequence,
  decisionKind,
  decisionTitle,
  decisionSummary,
  outcomeText,
} from "../../lib/decisions";
import { formatClock } from "../../lib/format";
import { Button } from "../beautifui/Button";
import { MarkdownText } from "./MarkdownText";

export function Disclosure({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <Collapsible.Root className="decision-more">
      <Collapsible.Trigger>
        <ChevronDown />
        {label}
      </Collapsible.Trigger>
      <Collapsible.Content>{children}</Collapsible.Content>
    </Collapsible.Root>
  );
}

function Confirm({
  title,
  description,
  label,
  danger,
  busy,
  back,
  submit,
  children,
}: {
  title: string;
  description: string;
  label: string;
  danger: boolean;
  busy: boolean;
  back: () => void;
  submit: () => void;
  children?: React.ReactNode;
}) {
  return (
    <Dialog.Root
      open
      onOpenChange={(open) => {
        if (!open && !busy) back();
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="decision-overlay" />
        <Dialog.Content
          className="decision-dialog"
          onEscapeKeyDown={(e) => {
            if (busy) e.preventDefault();
          }}
        >
          <Dialog.Title>{title}</Dialog.Title>
          <Dialog.Description>{description}</Dialog.Description>
          {children}
          <div className="decision-actions">
            <Dialog.Cancel asChild>
              <Button disabled={busy}>返回</Button>
            </Dialog.Cancel>
            <Button
              className={danger ? "decision-danger" : "decision-submit"}
              onClick={submit}
              disabled={busy}
            >
              {busy ? "提交中…" : label}
            </Button>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

export function DecisionRecord({ gate }: { gate: GateDTO }) {
  const opt = gate.options?.find((o) => o.id === gate.chosen_option);
  const closed = gate.state === "resolved";
  const result = closed
    ? opt
      ? choiceLabel(gate, opt)
      : "已处理"
    : gate.state === "expired"
      ? "已过期"
      : gate.state === "canceled"
        ? "已撤销"
        : "处理中";
  return (
    <div className="decision-record">
      <div>
        {closed ? <CheckCircle2 /> : <Clock3 />}
        <strong>
          {decisionKind(gate)} · {result}
        </strong>
        <time>{gate.resolved_at && formatClock(gate.resolved_at)}</time>
      </div>
      {gate.decision_note && <p>{gate.decision_note}</p>}
    </div>
  );
}

function GateCard({
  gate,
  matter,
  run,
  refresh,
  onNotice,
}: {
  gate: GateDTO;
  matter?: MatterDTO;
  run?: RunDTO;
  refresh: () => Promise<void>;
  onNotice: (tone: "info" | "error" | "success", msg: string) => void;
}) {
  const [choice, choose] = useState<GateOptionDTO>();
  const [deferOpen, setDeferOpen] = useState(false);
  const [deferMins, setDeferMins] = useState(60);
  const [deferNote, setDeferNote] = useState("");
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const [record, setRecord] = useState<GateDTO>();
  const [deferredUntil, setDeferredUntil] = useState<string | undefined>(gate.deferred_until);
  const pending = useRef(false);
  const options = gate.options ?? [];
  const summary = decisionSummary(gate);
  const refs = gate.evidence_refs ?? [];
  const sha = refs.find((v) => v.startsWith("head_sha:"))?.slice(9);
  const branch = refs.find((v) => v.startsWith("merge_lease:"))?.split("|")[1];
  const node = run?.node_id || refs.find((v) => v.startsWith("node_id:"))?.slice(8);
  const rawSetupURL = refs.find((v) => v.startsWith("setup_url:"))?.slice(10)?.trim() || "";
  let setupURL = "";
  let setupHost = "";
  if (/^https?:\/\//i.test(rawSetupURL)) {
    try {
      const parsed = new URL(rawSetupURL);
      if (parsed.protocol === "https:" || parsed.protocol === "http:") {
        setupURL = parsed.href;
        setupHost = parsed.host;
      }
    } catch {
      setupURL = "";
    }
  }
  const resumePromptRef = refs.find((v) => v.startsWith("resume_prompt:"))?.slice(14)?.trim() || "";
  const selected = options.find((o) => o.id === choice?.id);
  const expiry = gate.expires_at ? Date.parse(gate.expires_at) : Infinity;
  const [expired, setExpired] = useState(() => expiry <= Date.now());
  useEffect(() => {
    if (!Number.isFinite(expiry)) return;
    let timer: number | undefined;
    const check = () => {
      const remaining = expiry - Date.now();
      if (remaining <= 0) {
        setExpired(true);
        return;
      }
      timer = window.setTimeout(check, Math.min(remaining, 2_147_483_647));
    };
    check();
    return () => window.clearTimeout(timer);
  }, [expiry]);
  async function submit() {
    if (!selected || pending.current || gate.state !== "open" || expiry <= Date.now()) return;
    pending.current = true;
    setBusy(true);
    setProblem("");
    try {
      const resolved = await api.resolveGate(gate.id, selected.id, note.trim());
      setRecord(resolved);
      onNotice("success", "已记录决定 · " + choiceLabel(gate, selected));
    } catch (e) {
      const stale = e instanceof ApiError && [409, 404].includes(e.status);
      const message =
        e instanceof ApiError && e.code === "decision_recorded"
          ? e.message
          : stale
            ? "审批状态已变更，正在核对最新结果。"
            : "未确认提交结果，请先刷新核对。";
      setProblem(message);
      onNotice(stale ? "info" : "error", message);
    } finally {
      choose(undefined);
      try {
        await refresh();
      } catch {
        onNotice("error", "刷新失败，请重新打开会话核对结果。");
      }
      pending.current = false;
      setBusy(false);
    }
  }
  async function submitDefer() {
    if (pending.current || gate.state !== "open" || expiry <= Date.now()) return;
    pending.current = true;
    setBusy(true);
    setProblem("");
    try {
      const updated = await api.deferGate(gate.id, deferMins, deferNote.trim());
      setDeferredUntil(updated.deferred_until);
      setDeferOpen(false);
      setDeferNote("");
      onNotice("info", "已延后处理（审批保持待决定，未拒绝）");
    } catch (e) {
      const message = e instanceof ApiError ? e.message : "延后失败，请刷新核对。";
      setProblem(message);
      onNotice("error", message);
    } finally {
      try {
        await refresh();
      } catch {
        // ignore refresh failure here
      }
      pending.current = false;
      setBusy(false);
    }
  }
  if (record) return <DecisionRecord gate={record} />;
  if (expired) return <DecisionRecord gate={{ ...gate, state: "expired" }} />;
  const isDeferredActive = Boolean(deferredUntil && Date.parse(deferredUntil) > Date.now());
  return (
    <article className="decision-card" aria-label={decisionKind(gate)} data-gate={gate.id}>
      <div className="decision-caption">
        <ShieldQuestion />
        {decisionKind(gate)}
        {gate.priority === "urgent" && <b>紧急</b>}
        {isDeferredActive && (
          <span className="rounded bg-inset px-1.5 py-0.5 text-[11px] font-medium text-ink-2">
            已延后至 {formatClock(deferredUntil!)} · 仍待决定
          </span>
        )}
        <time>{formatClock(gate.created_at)}</time>
      </div>
      <h3>{decisionTitle(gate)}</h3>
      {matter && <p className="decision-subject">作用对象：{matter.title}</p>}
      {summary && <p>{summary}</p>}
      {gate.kind === "permission_request" && setupURL && (
        <a
          className="gate-setup-link"
          href={setupURL}
          title={setupURL}
          target="_blank"
          rel="noopener noreferrer"
        >
          前往授权配置（由 Agent 提供 · {setupHost}） ↗
        </a>
      )}
      {gate.kind === "permission_request" && resumePromptRef && (
        <div className="gate-resume-ref">
          <small>Agent 附带的待续上下文（仅作审阅参考，系统不会以你的身份执行这段文本）：</small>
          <p>{resumePromptRef}</p>
        </div>
      )}
      <div className="decision-facts">
        {node && <span>节点 {node}</span>}
        {run?.model && <span>{run.model}</span>}
        {branch && <span>目标 {branch}</span>}
        {sha && <span>提交 {sha.slice(0, 10)}</span>}
        {gate.kind === "code_merge" && refs.includes("push:true") && <b>包含远端推送</b>}
      </div>
      <Disclosure label="查看原始请求和依据">
        <p>{gate.title}</p>
        <pre>{gate.summary}</pre>
        {gate.run_id && <p>运行 {gate.run_id}</p>}
        {refs
          .filter((x) => !x.startsWith("secret:"))
          .map((ref, i) => (
            <code key={i}>{ref}</code>
          ))}
      </Disclosure>
      <div className="decision-actions">
        {options.map((o) => (
          <Button
            key={o.id}
            disabled={busy || !!problem}
            className={
              o.style === "danger" || o.id === "abort"
                ? "decision-negative"
                : o.style === "primary" || o.id === "continue"
                  ? "decision-submit"
                  : ""
            }
            onClick={() => choose(o)}
          >
            {choiceLabel(gate, o)}
          </Button>
        ))}
        <Button
          disabled={busy || !!problem}
          onClick={() => setDeferOpen(true)}
          title="保留待决定状态并延后提醒，不等同于拒绝"
        >
          <Clock3 className="size-3.5" />
          稍后处理
        </Button>
        {!options.length && <p role="alert">该请求没有可用选项，请刷新会话核对。</p>}
      </div>
      {deferOpen && (
        <Confirm
          title="稍后处理这项审批？"
          label="确认稍后处理"
          description="将记录延后时间并静默提醒，不会拒绝、取消或改变原事项的执行权限。"
          danger={false}
          busy={busy}
          back={() => setDeferOpen(false)}
          submit={() => void submitDefer()}
        >
          <label className="block space-y-1 text-xs text-ink-2">
            <span>延后时长</span>
            <select
              value={deferMins}
              disabled={busy}
              onChange={(e) => setDeferMins(Number(e.target.value))}
              className="w-full rounded-md border border-line bg-surface px-2.5 py-1.5 text-sm text-ink"
            >
              <option value={30}>30 分钟后</option>
              <option value={60}>1 小时后</option>
              <option value={180}>3 小时后</option>
              <option value={1440}>明天再看（24 小时）</option>
            </select>
          </label>
          <label>
            备注（可选）
            <textarea rows={2} value={deferNote} disabled={busy} onChange={(e) => setDeferNote(e.target.value)} />
          </label>
        </Confirm>
      )}
      {problem && (
        <p role="alert">
          {problem}{" "}
          <Button size="xs" onClick={() => void refresh().then(() => setProblem(""))}>
            刷新会话
          </Button>
        </p>
      )}
      {selected && (
        <Confirm
          title={choiceLabel(gate, selected) + "？"}
          label={"确认" + choiceLabel(gate, selected)}
          description={consequence(gate, selected)}
          danger={selected.id === "abort" || selected.style === "danger"}
          busy={busy}
          back={() => choose(undefined)}
          submit={() => void submit()}
        >
          <p>{matter?.title || gate.title}</p>
          {gate.kind === "code_merge" && (
            <p>
              {branch} {sha}
            </p>
          )}
          <label>
            备注（可选）
            <textarea rows={3} value={note} disabled={busy} onChange={(e) => setNote(e.target.value)} />
          </label>
        </Confirm>
      )}
    </article>
  );
}

interface DecisionsProps {
  gates: GateDTO[];
  matter?: MatterDTO;
  runs: RunDTO[];
  refresh: () => Promise<void>;
  onNotice: (tone: "info" | "error" | "success", msg: string) => void;
}
export function Decisions({ gates, runs, ...props }: DecisionsProps) {
  const open = gates.filter((g) => g.state === "open");
  const history = gates
    .filter((g) => g.state !== "open")
    .sort((a, b) => (b.resolved_at || b.created_at || "").localeCompare(a.resolved_at || a.created_at || ""));
  if (!gates.length) return null;
  return (
    <section className="decision-stack" aria-label="审批与回执">
      {history[0] && <DecisionRecord gate={history[0]} />}
      {history.length > 1 && (
        <Disclosure label={"更早的决定 · " + (history.length - 1)}>
          {history.slice(1).map((g) => (
            <DecisionRecord key={g.id} gate={g} />
          ))}
        </Disclosure>
      )}
      {open.map((g) => (
        <GateCard key={g.id} gate={g} run={runs.find((r) => r.id === g.run_id)} {...props} />
      ))}
    </section>
  );
}

export function Acceptance({
  matter,
  runs,
  move,
  files,
}: {
  matter: MatterDTO;
  runs: RunDTO[];
  move: (next: "active" | "done" | "canceled", reason: string) => Promise<void>;
  files: () => void;
}) {
  const [target, setTarget] = useState<"active" | "done" | "canceled">();
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const pending = useRef(false);
  const last = runs.at(-1);
  const conclusion = outcomeText({ ...matter, latest_summary: last?.summary || matter.latest_summary });
  const labels = { active: "退回补充", done: "验收通过", canceled: "取消事项" };
  const help = {
    active: "事项将重新打开，不会自动执行。可在会话中补充要求，确认后再发送。",
    done: "将标记事项完成。请先核对交付物和最后一轮的结论。",
    canceled: "将终止这件事项。",
  };
  async function submitDirect(next: "done") {
    if (pending.current) return;
    pending.current = true;
    setBusy(true);
    try {
      await move(next, labels[next]);
    } finally {
      pending.current = false;
      setBusy(false);
    }
  }
  async function submit() {
    if (!target || pending.current) return;
    pending.current = true;
    setBusy(true);
    try {
      await move(target, note.trim() || labels[target]);
    } finally {
      setTarget(undefined);
      setNote("");
      pending.current = false;
      setBusy(false);
    }
  }
  const latestNode = last?.node_id || matter.latest_node_id;
  const latestHarness = last?.harness_instance_id || matter.latest_harness_id;
  return (
    <article className="decision-card" aria-label="交付验收">
      <div className="decision-caption">
        <FileCheck2 />
        <span>待验收</span>
        {latestNode && <span className="decision-meta-chip">{latestNode}{latestHarness ? ` · ${latestHarness}` : ""}</span>}
      </div>
      <h3>{matter.title || "这次交付符合验收要求吗？"}</h3>
      {conclusion ? (
        <div className="decision-outcome">
          <strong>交付摘要</strong>
          <MarkdownText text={conclusion} />
        </div>
      ) : (
        <p>请核对上方执行结果后确认。</p>
      )}
      {matter.context_pack?.acceptance_criteria?.map((c, i) => (
        <p key={i}>· {c}</p>
      ))}
      {!matter.latest_run_readonly && (
        <p className="text-[12px] text-ink-3">该交付包含代码或文件改动，建议先点「查看文件与变更」核对 diff 再一键通过。</p>
      )}
      <div className="decision-actions">
        {!matter.latest_run_readonly && <Button onClick={files}>查看文件与变更</Button>}
        <Button
          disabled={busy}
          className="decision-submit"
          onClick={() => void submitDirect("done")}
        >
          {busy ? "提交中…" : "一键验收通过"}
        </Button>
        <Button disabled={busy} onClick={() => setTarget("active")}>
          {labels.active}
        </Button>
        <Button disabled={busy} className="decision-negative" onClick={() => setTarget("canceled")}>
          {labels.canceled}
        </Button>
      </div>
      {target && (
        <Confirm
          title={labels[target] + "？"}
          label={"确认" + labels[target]}
          description={help[target] + (target === "active" ? "" : closureImpact(matter))}
          danger={target === "canceled"}
          busy={busy}
          back={() => setTarget(undefined)}
          submit={() => void submit()}
        >
          <p>{matter.title}</p>
          {target === "done" && conclusion && (
            <p className="decision-outcome">
              <AlertTriangle />
              {conclusion}
            </p>
          )}
          {target === "active" && (
            <label>
              补充说明
              <textarea value={note} rows={3} onChange={(e) => setNote(e.target.value)} />
            </label>
          )}
        </Confirm>
      )}
    </article>
  );
}
