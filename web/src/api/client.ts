import { t } from "@lingui/core/macro";
import { subscribeToStream } from "./useEvents";
import { HubError, hubRequest, noReply } from "./webAccess";

export interface SlotStatus {
  slot_cap: number;
  active: number;
  waiting_approval: number;
  queued: number;
}

export interface TelemetrySummary {
  event_count: number;
  input_tokens: number;
  cached_input_tokens: number;
  cache_write_tokens: number;
  output_tokens: number;
  total_cost_usd: number;
  cost_reports?: number;
  prefix_reused_count: number;
  prefix_reuse_rate: number;
}

export interface RuntimeConfig {
  default_node?: string;
  default_harness?: string;
  default_model?: string;
  default_effort?: string;
  /** The effective default. Other settings must not write this back. */
  default_permission?: PermissionMode;
  public_hub_url?: string;
  /** 没有就是中文。 */
  language?: "en";
}

export interface VersionInfo {
  version: string;
  prerelease?: string;
  major: number;
  minor: number;
  patch: number;
  protocol_version: number;
  commit: string;
  build_date?: string;
}

export interface TriggerInfo {
  id: string;
  agent_id: string;
  mission_id?: string;
  name: string;
  kind: "cron" | "once" | "interval" | string;
  schedule_expr: string;
  event_topic?: string;
  prompt: string;
  tier?: string;
  target_node?: string;
  mode?: "new_session" | "enqueue" | string;
  coalesce_key?: string;
  enabled: boolean;
  paused_by_restore: boolean;
  last_error?: string;
  run_count: number;
  coalesced_count: number;
  next_run_at: string;
  last_run_at?: string | null;
  /** 在哪个项目里跑，空为不指定。 */
  project_id?: string;
  /** 做完后发到哪：web 只在网页看，feishu 发到飞书私聊，back 回到定它的那条对话。 */
  report?: string;
  /** remind 是到点提醒本人，不起执行器；空是去做。 */
  action?: "remind" | string;
  /** 有新情况才说。 */
  news_only?: boolean;
  /** 什么时候跑，写成人话。 */
  when: string;
  /** 在对话里定的才有：哪一句、本人的原话、哪条对话。 */
  asked_in?: string;
  said?: string;
  thread_id?: string;
  /** 到点了还没跑，写明在等什么。 */
  waiting?: string;
  last_run?: { thread_id: string; status: "running" | "queued" | "offline" | "done" | "failed" | "interrupted" | "unknown"; words: string; at: string };
}

/** 分类器只在 Alex 给的选项里挑一个，不派活。候选要么是地址，要么是执行器加模型。 */
export interface ClassifierCandidate {
  topics?: { total: number; same: number; right: number; wrong: number };
  id?: string;
  endpoint?: string;
  harness?: string;
  model?: string;
  effort?: string;
  has_key?: boolean;
  trial?: { at: string; right: number; of: number; wrong_stops: number; ms: number; problem?: string };
}

export interface RouteRecord {
  classification?: { asked: boolean; reason: string; model?: string; choice?: string; sure: number };
  id: string;
  at: string;
  channel: string;
  by: string;
  choice: string;
  sure: number;
  ms: number;
  skipped?: string;
  title?: string;
  asked?: boolean;
  picked?: string;
  thread_id?: string;
  moved_to?: string;
}

export interface ClassifierConfig {
  desk_sort?: boolean;
  topic_mode?: "" | "suggest" | "auto";
  topic_paused?: boolean;
  on: boolean;
  candidates: ClassifierCandidate[];
  recent: RouteRecord[];
}

/** 分类器没把握时问本人的一道选择题，那句话先留着，选了才办。 */
export interface RouteQuestion {
  parts?: { text: string; choice: string; label: string; sent?: boolean }[];
  destinations?: { choice: string; label: string }[];
  revision?: number;
  id: string;
  said: string;
  text: string;
  options: { choice: string; label: string }[];
  /** 之后本人又说了别的。 */
  passed?: boolean;
}

export type NoticeHours = { start: string; end: string };
export type QuietHours = NoticeHours & { enabled: boolean; weekend?: NoticeHours; zone?: string };
export type NoticePreferences = { remind_again?: boolean; muted?: string[]; quiet?: QuietHours };

export interface FeishuConfig {
  enabled: boolean;
  mode: "ws" | "lark_cli" | "http" | string;
  brand?: "feishu" | "lark" | string;
  display_name?: string;
  app_id?: string;
  owner_open_id?: string;
  base_url?: string;
  bot_open_id?: string;
  context_window?: number;
  default_tier?: string;
  show_process?: boolean;
  /** Missing means on. */
  private_notices?: boolean;
  notice_preferences?: NoticePreferences;
  hub_zone?: string;
  allowed_chat_ids?: string[] | null;
  has_app_secret?: boolean;
}

export interface FeishuRuntimeStatus {
  running: boolean;
  configured?: boolean;
  mode: string;
  brand?: string;
  display_name?: string;
  app_id?: string;
  owner_open_id?: string;
  bot_open_id?: string;
  has_app_secret?: boolean;
  last_error?: string;
  started_at?: string;
  scopes_json?: string;
  /** Private messages, commands and card buttons get no answer, not even the owner's. */
  needs_owner?: boolean;
  /** 分不清群里 @ 的是不是它，所以群里不回答。写的是原因。 */
  nameless?: string;
  /** 主机器人比现在新建的少了哪些权限和事件。 */
  lacks?: string[];
  refused_dm?: { sender_id: string; text: string; at: string };
}

export interface FeishuRegisterStartResponse {
  session_id: string;
  create_url: string;
  qr_svg: string;
  user_code?: string;
  expires_at: string;
  interval_sec: number;
  brand: "feishu" | "lark" | string;
  bot_name: string;
  domain: string;
}

export interface FeishuRegisterPollResponse {
  status: "pending" | "completed" | "expired" | "denied" | string;
  interval_sec?: number;
  app_id?: string;
  owner_open_id?: string;
  brand?: string;
  display_name?: string;
  running?: boolean;
  last_error?: string;
  /** 确认以后飞书还没给的。 */
  lacks?: string[];
  error?: string;
}

export interface FeishuTestResponse {
  ok: boolean;
  brand: string;
  bot_name?: string;
  bot_open_id?: string;
  error?: string;
  hint?: string;
  code?: number;
}

export interface HubStatus {
  version?: VersionInfo;
  /** 这次什么时候启动的。 */
  started_at?: string;
  /** 这一版什么时候换上的。看不出来就没有。 */
  version_since?: string;
  agent: string;
  slot_status: SlotStatus;
  nodes_online: number;
  nodes_total: number;
  pending_approvals: number;
  /** Alex 自己在里面说了话、本人还没看的对话有几条。 */
  unread_threads?: number;
  telemetry: { event_count: number; prefix_reuse_rate: number };
  runtime_config?: RuntimeConfig;
  public_hub_url?: string;
  listen_addr?: string;
  is_loopback_listen?: boolean;
  detected_urls?: string[];
  hostname?: string;
}

export interface BootstrapTarget {
  goos: "darwin" | "linux";
  goarch: "arm64" | "amd64";
  version: string;
  commit: string;
  sha256: string;
  size_bytes: number;
}

export interface CreatePairingTokenResponse {
  pairing_token: string;
  bootstrap_token?: string;
  expires_at: string;
  ttl_seconds: number;
  install_bootstrap_available: boolean;
  available_targets: BootstrapTarget[];
  degraded_reason?: string;
  hub_version?: string;
  hub_commit?: string;
  public_hub_url?: string;
  listen_addr?: string;
  is_loopback_listen?: boolean;
  detected_urls?: string[];
}

export interface ModelOption {
  id: string;
  /** 几台设备的清单合在一起时，它在各处的全部叫法。 */
  names?: string[];
  label: string;
  description?: string;
  is_default?: boolean;
  default_effort?: string;
  supported_efforts?: string[];
}

export interface HarnessCatalog {
  default_model?: string;
  default_effort?: string;
  supported_efforts?: string[];
  models?: ModelOption[];
  source?: string;
  updated_at?: string;
}

/** ask, auto, full access, and reading only, which nobody chooses. The Hub knows no others. */
export type PermissionMode = "default" | "auto" | "bypass" | "plan";

/** What a program works in where that is not the tier of its conversation, and why. */
export interface TierInEffect {
  /** Empty for a workspace grant or an unconfirmed report. */
  unconfirmed?: boolean;
  mode: PermissionMode | "";
  note: string;
}

export interface PermissionTranslation {
  canonical: PermissionMode;
  native_mode: string;
  native_args?: string[];
  degraded?: boolean;
  note?: string;
}

export interface EffortTranslation {
  canonical: string;
  native: string;
  degraded?: boolean;
  note?: string;
}

export interface HarnessCapabilityMatrix {
  harness: string;
  label: string;
  permissions: PermissionTranslation[];
  efforts: EffortTranslation[];
  supports_mcp: boolean;
  notes?: string;
}

export interface CacheSample {
  records: number;
  input: number;
  read: number;
}

export interface UsageTotals {
  cache_hit_rate: number;
  first: CacheSample;
  subsequent: CacheSample;
  runs: number;
  sessions: number;
  interrupted_runs: number;
  quota_runs: number;
  unknown_runs: number;
  succeeded_runs: number;
  failed_runs: number;
  input_tokens: number;
  cached_input_tokens: number;
  cache_write_tokens: number;
  output_tokens: number;
  total_cost_usd: number;
  cost_reports?: number;
  prefix_reuse_rate: number;
}

export interface UsageDailyPoint {
  day: string;
  runs: number;
  cost_usd: number;
  cost_reports?: number;
  input_tokens: number;
  cached_tokens: number;
  output_tokens: number;
  by_harness: Record<string, number>;
}

export interface UsageBreakdownRow {
  key: string;
  label: string;
  harness?: string;
  runs: number;
  input_tokens: number;
  cached_tokens: number;
  output_tokens: number;
  total_tokens: number;
  cost_usd: number;
  cost_reports?: number;
  restarts?: number;
}

export interface SessionUsageSummary {
  turns: number;
  input_tokens: number;
  cached_input_tokens: number;
  output_tokens: number;
  total_tokens: number;
  cost_usd: number;
  cost_reports?: number;
  cache_hit_rate: number;
  latest_input_tokens: number;
  context_window: number;
  context_ratio: number;
}

/** What an executor last said of one of its quotas. */
export interface QuotaTold {
  name: string;
  minutes?: number;
  /** The models it is for, if not all. */
  for?: string;
  /** 0 to 1. */
  used?: number;
  resets_at?: string;
  at: string;
}

export interface UsageWork extends UsageBreakdownRow {
  kind: "mission" | "thread" | "internal" | "unknown";
  turns: number;
  unknown_turns?: boolean;
}

export interface TelemetryUsageReport {
  by_work?: UsageWork[];
  range: "24h" | "7d" | "30d" | "90d" | string;
  since: string;
  totals: UsageTotals;
  daily: UsageDailyPoint[];
  hourly_tokens?: number[] | null;
  by_harness: UsageBreakdownRow[];
  by_model: UsageBreakdownRow[];
  by_node: UsageBreakdownRow[];
}

export interface HarnessHealth {
  state: "healthy" | "rate_limited" | "unavailable" | "half_open" | "needs_auth" | "degraded" | string;
  note?: string;
  cooldown_at?: string | null;
  updated_at?: string;
}

export interface ToolCallDetail {
  id?: string;
  name: string;
  target?: string;
  path?: string;
  status: "ok" | "fail" | "failed" | "error" | "running" | string;
  duration_ms?: number;
  output?: string;
  error?: string;
}

export interface ToolRunSummary {
  scope?: { agent?: string; parent?: string; name?: string; task?: string; background?: boolean; calls?: number };
  progress_before?: string;
  id?: string;
  session_id?: string;
  thread_id?: string;
  message_id?: string;
  /** 为哪一问做的。刚从流里听到、还没读到的没有。 */
  turn?: string;
  kind?: "command" | "file" | "mcp" | "search" | "thinking" | string;
  tool?: string;
  display_name?: string;
  is_internal?: boolean;
  target?: string;
  input_preview?: string;
  output_preview?: string;
  /** 还有内容没带来，点开这一步时用 api.step 取。 */
  more?: boolean;
  /** 没带来的内容里写着的增减行数。 */
  changed?: { added: number; removed: number };
  /** 这一步看过的图，留在那台设备上。 */
  pictures?: { id: string; name?: string }[];
  summary?: string;
  tool_count?: number;
  failed_count?: number;
  duration_ms?: number;
  status?: string;
  started_at?: string;
  completed_at?: string;
  created_at?: string;
  calls?: ToolCallDetail[];
  /** From when to when it waited for the owner, in milliseconds. Worked out on the page. */
  waited?: [number, number][];
}

export interface MessageAttachment {
  id: string;
  name: string;
  content_type: string;
  size_bytes: number;
  url: string;
}

export interface AssetMeta {
  id: string;
  name: string;
  content_type: string;
  size_bytes: number;
  sha256?: string;
  created_at?: string;
}

export interface BudgetStatus {
  daily_cost_limit_usd: number;
  max_consecutive_usage_unknown: number;
  daily_date?: string;
  daily_spend_usd: number;
  cost_reports?: number;
  cost_records?: number;
  consecutive_usage_unknown: number;
  today_usage_unknown_count?: number;
  paused: boolean;
  pause_reason?: string;
}

export interface PatrolError {
  id: string;
  version: string;
  title: string;
  node: string;
  harness: string;
  events: number;
  threads: number;
  latest: string;
  thread_id: string;
  message_id: string;
  goal: string;
  checks: string[];
  baseline?: { mission_id: string; events: number; threads: number };
}

export interface PatrolReview {
  proposals: RSIProposal[];
  acknowledged: RSIProposal[];
  failures: PatrolError[];
  tracked: { title: string; status: string; events: number; threads: number; baseline: NonNullable<PatrolError["baseline"]> }[];
}

export interface RSIProposal {
  id: string;
  version: string;
  quiet_until?: string;
  kind: string;
  title: string;
  evidence: string;
  recommendation: string;
  created_at: string;
}

export interface LitestreamStatus {
  status: string;
  binary_available: boolean;
  config_path?: string;
  db_path?: string;
  excluded_paths?: string[];
  message?: string;
}

export interface WorktreeDiffFile {
  path: string;
  added: number;
  removed: number;
  status: string;
}

export interface WorktreeDiffResponse {
  branch: string;
  /** A local branch that retains the copy's commits after disposal. */
  saved_branch?: string;
  /** Git state in this copy, separate from any release or owner decision. */
  copy_state?: "modified" | "mixed" | "committed";
  copy_commit?: string;
  base_ref: string;
  dirty_count: number;
  ahead_count: number;
  files: WorktreeDiffFile[];
  diff: string;
  worktree_path: string;
  /** The owner's directory. */
  repo_root: string;
  /** The work is in a copy, and these changes are not in the owner's directory yet. */
  isolated?: boolean;
  read_only?: boolean;
  /** Of all the turns. A device that has only kept the last one shows that. */
  whole?: boolean;
  /** Others worked in the same directory meanwhile. */
  shared?: boolean;
  /** How many files of a copy putting it back brings over. Not told by a device of an older version. */
  goes?: number;
  /** Changed in both places, and both changes can stay. */
  both?: string[];
  /** Changed in the same place, and the conversation has put the two together: that takes the place of the owner's. */
  merged?: string[];
  /** Do not go: the owner's directory has something else there. */
  clash?: string[];
  /** Why, by file. */
  why?: Record<string, string>;
  /** Files of the owner's that are gone then. */
  less?: string[];
  /** Agrees to all of this, as it was shown. */
  key?: string;
  clipped?: boolean;
  /** The last turn changed something, and it can be taken out again. */
  can_undo?: boolean;
  /** Or why not. */
  undo_note?: string;
  /** What Git ignores in a directory of its own, and goes with it. */
  ignored?: string[];
  /** Agrees to that list, as it was shown. */
  ignored_key?: string;
  /** What else is nowhere but there, in words. */
  losses?: string[];
  /** Agrees to both. */
  losses_key?: string;
}

export interface DirectoryWaitInfo {
  thread_id: string;
  title: string;
  since: string;
  command?: string;
  fresh?: boolean;
}

/** A copy of a conversation whose work is not in the owner's directory yet. */
export interface CopyInfo {
  /** The session to ask for it with. */
  session_id: string;
  node_id: string;
  node_name: string;
  cwd: string;
  worktree_path: string;
  /** It is put back by itself once others are done in the owner's directory. */
  waits?: boolean;
}

export interface WorktreeMergeResponse {
  /** Not now, but once others are done there. */
  waits?: boolean;
  /** All of it is in the owner's directory. */
  merged: boolean;
  /** The copy is gone. */
  cleaned: boolean;
  message: string;
}

export interface WorktreeCleanResponse {
  cleaned: boolean;
}

export interface UndoTurnResponse {
  /** Names what is to be undone when going ahead. */
  turn: string;
  /** Get what they held before the turn. */
  back?: string[];
  /** Were not there before it, and go. */
  removed?: string[];
  /** Neither, but Git ignored them then: they stay. */
  kept?: string[];
  /** The changes are in a commit, which stays. */
  committed?: boolean;
  /** Where the files are kept that were changed or removed, or will be. */
  aside?: string;
  aside_files?: number;
  aside_bytes?: number;
}

export interface HarnessUsage {
  harness: string;
  runs: number;
  input_tokens: number;
  cached_tokens: number;
  output_tokens: number;
  cost_usd: number;
  cost_reports?: number;
}

export interface Availability {
  disabled_harnesses: string[];
  disabled_models: { harness: string; model: string }[];
}

export interface ModelCandidate {
  follow?: "default" | "executor";
  listed?: boolean;
  inherited_node_ids?: string[];
  harness: string;
  model?: string;
  effort?: string;
  allowed_node_ids?: string[] | null;
}

export interface ModelTier {
  daily?: ModelCandidate;
  references?: boolean;
  executor_models?: Record<string, string>;
  desk_tier?: string;
  id: string;
  name: string;
  description: string;
  is_default: boolean;
  candidates: ModelCandidate[];
}

export interface NodeHarness {
  /** Set only on a local copy used by the pickers. */
  defaultRemoved?: boolean;
  NodeID: string;
  Harness: string;
  Version: string;
  Status: string;
  Health?: HarnessHealth | null;
  Capabilities?: {
    catalog?: HarnessCatalog;
    refused_models?: string[];
    [key: string]: unknown;
  } | null;
}

export interface NodeUpgradeRun {
  /** waiting 是等手上的做完再开始，能取消。 */
  state: "waiting" | "running" | "done" | "failed" | "timeout" | "cancelled";
  /** 校验和安装是设备收到最后一帧后一口气做完的，中间插不进别的，所以算一步。 */
  step: "download" | "settle" | "install" | "restart" | "reconnect";
  reason?: "busy" | "jobs" | "changed" | "refused" | "offline" | "slow" | "failed" | "old" | "unconfirmed";
  /** 设备拒绝时自己给的原因。 */
  detail?: string;
  version: string;
  sent: number;
  size: number;
  /** 只是重启，不换程序。 */
  restart?: boolean;
  /** 本人确认过会打断在跑的任务。开始换程序时才打断。 */
  interrupts?: boolean;
  /** 设备开着「自动跟上新版」，自己开始的。 */
  auto?: boolean;
  /** 等的时候：还有几件要先做完，里面有没有在等本人批准的。 */
  left?: number;
  asks?: boolean;
  elapsed_ms: number;
}

/** 设备在对话之外做的一种活。holds 是升级要等它做完的，别的会停下来、回头重做。 */
export interface NodeWork { kind: string; name: string; detail?: string; holds?: boolean; count: number; since: string }

/** 本人某个浏览器里的一份资料，可以导入 Alex 的浏览器。 */
export interface BrowserSource { id: string; browser: string; profile?: string; blocked?: boolean }
/** 这份资料里有某个站点的什么。 */
export interface BrowserSite { name: string; last?: string; signed_in?: boolean; password?: boolean }
export interface BrowserWant { source: string; sites?: string[]; passwords?: boolean; history?: boolean; marks?: boolean }
/** 导入之后的结果。 */
export interface BrowserBrought { sites: string[]; failed: string[]; history: number; marks: number; logins: number; without?: string; /** 挑了，可是那个浏览器里没有它的登录 */ none?: string[] }

/** 远程桌面多四种：off 是本人没打开，asks 是打开了、那边的系统还没允许看屏幕，dark 是有桌面、现在没有显示器，unfit 是那种系统还不支持。 */
export type DesktopWay = "open" | "off" | "asks" | "dark" | "closed" | "none" | "unfit" | "old";
export interface DesktopStanding { way: DesktopWay; /** 鼠标和键盘能不能用 */ types?: boolean; /** 要在系统设置里允许的那个程序 */ program?: string; /** macOS 的版本 */ system?: string }
/** closed 是设备限定了目录，none 是它那里没有，old 是它那一版还不会。takeover 是接着一条对话的终端，旧设备也会。 */
export type Ways = Partial<Record<"terminal" | "takeover" | "browser", "open" | "closed" | "none" | "old">> & { desktop?: DesktopWay; /** 那台设备的系统有没有要它允许的 */ consents?: "open" | "none" | "old" };
/** 一项系统授权。program 是要在系统设置里允许的那个程序。 */
export interface Consent { name: "files" | "screen" | "hands" | "control"; state: "given" | "missing" | "unknown"; program: string }
export interface Consents { consents: Consent[] | null; /** macOS 的版本 */ system?: string }
export interface TerminalSize { cols: number; rows: number }
export interface TerminalTicket { id: string; node: string; ticket: string }
/** 设备上开着的一个终端。 */
export interface TerminalThere {
  id: string;
  node: string;
  /** 本人起的名字 */
  name?: string;
  /** 在哪个目录里开的 */
  dir?: string;
  /** 正在前面跑的程序，没有就是命令行自己 */
  running?: string;
  /** 命令行。不是的那种在接着一条对话。 */
  shell?: boolean;
  started_at: string;
  away?: boolean;
  /** 从哪条对话开的 */
  thread?: string;
  title?: string;
}
export interface NodeInfo {
  ID: string;
  Name: string;
  Version?: string;
  Commit?: string;
  Labels: Record<string, string> | null;
  Status: string;
  /** Why a connection of this device was turned away. A stranger says nothing about the device itself. */
  Refused?: { Why: string; Stranger: boolean };
  /** 从设备页发起的上一次升级走到哪了。Hub 重启后不留。 */
  Upgrade?: NodeUpgradeRun;
  /** 对话之外正在做的，只在连着时有。 */
  Doing?: NodeWork[];
  /** 那台的程序太旧，后台在做什么可能没报全。 */
  Partial?: boolean;
  /** 发了新版，空闲时自己升级。 */
  Follow?: boolean;
  /** 随总台一起跑的那台。这一项和下面两项只在连着时有。 */
  InHub?: boolean;
  /** 认得从网页发起的重启。 */
  Restarts?: boolean;
  /** 它自己说由什么管着：none 是前台跑的，关掉终端就停。旧程序不说。 */
  Service?: "systemd" | "launchd" | "guard" | "none";
  /** 本人能用哪些方式连上它，只在连着时有。 */
  Ways?: Ways;
  LastSeenAt: string;
  /** 那台设备上的 Alex 程序和电脑什么时候启动的，是它上次连上时报的。旧程序不报。 */
  StartedAt?: string;
  BootedAt?: string;
  LastHubEventSeq: number;
  Harnesses: NodeHarness[] | null;
  ActiveSlots?: number;
  SlotCap?: number;
  AutoSlotCap?: number;
  SlotSource?: "manual" | "hardware" | "default" | "configured";
  Resources?: { cpu_millis?: number; memory_bytes?: number; cpu_limited?: boolean; memory_limited?: boolean };
}

export interface NodeDetailResponse {
  node: NodeInfo;
  sessions: SessionInfo[] | null;
}

export interface PairNodeResponse {
  ID: string;
  Name: string;
  node: NodeInfo;
  token: string;
  up_command: string;
}

export interface TiersResponse {
  preview?: Record<string, { node?: string; candidate?: ModelCandidate; fallback?: boolean; reason?: string }>;
  cli_choice?: ModelCandidate;
  private_tier?: string;
  tiers: ModelTier[];
  harness_usage: HarnessUsage[] | null;
  /** Who names conversations just now. Nobody does without it. */
  titles_by?: ModelCandidate;
}

export interface ThreadLatestSession {
  session_id: string;
  node_id: string;
  node_name: string;
  harness: string;
  model?: string;
  effort?: string;
  permission_mode?: string;
  cwd?: string;
  worktree_path?: string;
  status?: string;
}

export interface WorkFlow {
  id: string;
  kind: "parallel" | "meet";
  source_id?: string;
  root: string;
  title: string;
  state: string;
  preview?: string;
  detail?: string;
  parts: {
    title: string;
    state: string;
    thread_id?: string;
    source_id?: string;
    reply_id?: string;
    session_id?: string;
    harness?: string;
    node_id?: string;
    model?: string;
    why?: string;
    preview?: string;
    detail?: string;
  }[];
  reply_id?: string;
  why?: string;
  at?: string;
}

export interface ThreadInfo {
  ID: string;
  ChatID: string;
  AgentID: string;
  PersonaID: string;
  MissionID: string;
  TargetNodeID: string;
  Title: string;
  Status: string;
  SlotState: string;
  CreatedAt: string;
  UpdatedAt: string;
  /** Alex 自己在这里说了话，本人还没看。 */
  Unread?: boolean;
  latest_session?: ThreadLatestSession | null;
  /** 群里的对话：在哪个群，哪个机器人答的。 */
  group?: { name?: string; by?: string };
  /** 本人归的项目；没归过就看目标挂着哪个、在哪个项目的目录里做，再没有才看说的是什么，那样归的 by 是 alex。 */
  project?: { id: string; name: string; by?: "alex" };
  /** 和它是一件事的不止它一条。n 是一共几条，归档的也算。 */
  topic?: Topic;
  /** 说的不是一件事：闲聊、问进度、回顾和群里的，归不到哪件里。 */
  no_matter?: boolean;
  /** 本人什么时候置顶的，没有置顶就没有。 */
  pinned_at?: string;
  /** 上次本人发言。空串表示只有自动活动。 */
  last_owner_at?: string;
  /** 谁开的：他自己、Alex、定时任务，或 other（命令行和别的 Agent）。 */
  begun_by?: string;
}

/** 改归属之前在哪个项目、谁归的。 */
export interface WasFiled { id: string; project: string; by: string }
/** 有了新项目以后，把最近没归项目的对话看一遍：看到第几条，归了哪些。for 是因为哪几个项目看的，看完他点掉或撤回了就不在里面。 */
export interface Filing {
  suggestion?: { key: string; threads: string[]; titles: string[] };
  for: string[];
  running: boolean;
  seen: number;
  of: number;
  /** 判断服务没答上来的有几条 */
  mute: number;
  /** to 是归进了哪个项目，其余是原来在哪 */
  moved: (WasFiled & { to: string })[];
  ended?: string;
}

export type DotColor = "none" | "red" | "orange" | "yellow" | "green" | "blue" | "purple" | "gray";
/** 左栏他摆成什么样，换一个浏览器也一样。没摆过的不在里面。 */
export interface PageLayout {
  /** 页面按地址写，照他排的先后。more 是收进「更多」的 */
  menu?: { order: string[]; more: string[]; open: boolean };
  /** shut 是他自己收起或摊开过的那些 */
  tree?: { recent_flat?: boolean; by: "project" | "device" | "state" | "time" | "folder"; shut: Record<string, boolean> };
  /** 项目的颜色，按项目的编号记 */
  colors?: Record<string, DotColor>;
  /** 项目照他排的先后，写的是编号。不在里面的是新的 */
  projects?: string[];
  /** 设备照他排的先后，写的是编号。不在里面的是新的，排在最后 */
  devices?: string[];
  /** 有没有接上别人发消息给他的应用。只读，存的时候不带 */
  messages?: boolean;
}

/** What the list of conversations is narrowed to. q is looked for in titles only. */
export interface ThreadFilter {
  q?: string;
  node?: string;
  archived?: boolean;
  /** 不写就没有群里的对话。too 是带上，only 是只要这些。 */
  groups?: "too" | "only";
  /** 置顶的多早都在第一页，群里的也算。只有左栏这样要。 */
  pinned?: boolean;
}

export interface ThreadPage {
  threads: ThreadInfo[] | null;
  /** How many fit the filter, on all pages. */
  total?: number;
  /** Where the next page starts, empty on the last one. */
  next: string;
}

/** One piece of work the owner handed over. */
export interface HandoverRow {
  mission_id?: string;
  thread_id?: string;
  title: string;
  state: string;
  /** The state in words. */
  label?: string;
  note?: string;
  to: string;
}

export interface Handover {
  state: "going" | "ending" | "ended" | "moved" | "list";
  note?: string;
  moved_to?: { id: string; title: string };
  items: HandoverRow[];
}

export interface WorkingStateLedger {
  mission_id?: string;
  revision_no?: number;
  objective: string;
  milestones_done?: string[];
  active_task?: string;
  blockers?: string[];
  next_action?: string;
  key_files?: string[];
  last_error?: string;
}

export interface SessionInfo {
  FollowsDefault?: boolean;
  ID: string;
  ThreadID: string;
  NodeID: string;
  Harness: string;
  Model: string;
  Effort: string;
  Tier?: string;
  HandoffFromSessionID?: string;
  PermissionMode: PermissionMode;
  CWD: string;
  WorktreePath: string;
  Status: string;
  CLISessionRef: string;
  CLIResumeCmd: string;
  PrefixHash: string;
  ToolsHash: string;
  ScopeRoots?: string[];
  Ledger: WorkingStateLedger;
  CreatedAt?: string;
  UpdatedAt: string;
  thread_title?: string;
  title?: string;
}

/** Why a turn ended early, worded by the Hub: Feishu says the same. */
export interface Stopping {
  why: string;
  /** Empty once the conversation went on. */
  next: string;
  /** What the executor reported. */
  detail: string;
  /** Retrying the same request would fail again. */
  change_input?: boolean;
  fresh_session?: boolean;
  /** Going on fails again until someone has signed in on the device. */
  sign_in?: boolean;
  /** Which device and executor that is, with a space between. */
  sign_in_at?: string;
  /** Only the report tells what happened, so it is not folded. */
  open?: boolean;
  /** The turn that goes on by itself when its quota is back, to call that off. */
  wait?: string;
}

export interface MessageInfo {
  HasCompaction?: boolean;
  ID: string;
  ThreadID: string;
  SessionID: string;
  SenderType: string;
  SenderID: string;
  Direction: string;
  Content: string;
  ExternalMsgID?: string;
  Recalled?: boolean;
  Truncated: boolean;
  /** The words broke off here: stopped, failed or cut off. */
  Unfinished?: boolean;
  TranscriptRef: string;
  TokenEstimate: number;
  Attachments?: MessageAttachment[] | null;
  CreatedAt: string;
}

/** Content holds only the part around the match. */
export interface MessageHit extends MessageInfo {
  ThreadTitle: string;
  External: boolean;
}

export interface ApprovalInfo {
  ID: string;
  SessionID: string;
  ThreadID: string;
  NodeID: string;
  Kind: string;
  Payload: string;
  Status: string;
  Resolver: string;
  ExpiresAt: string;
  CreatedAt: string;
  ResolvedAt?: string | null;
  Behind?: number;
  Shown: ApprovalShown; // only while it is pending
}

/** What a request is for, worded by the Hub: the Feishu card says the same. */
export interface ApprovalShown {
  kind: string;
  title: string;
  flags?: string[];
  parts?: { label?: string; text: string; form: "line" | "bash" | "code" | "text"; hidden?: number }[];
  dir?: string;
  says?: string;
}

export interface DirectoryListing {
  path: string;
  parent?: string;
  home?: string;
  roots: string[];
  vcs: string;
  entries: { name: string; path: string }[];
  total: number;
  /** What the device allows there, if one has looked at just this directory. */
  check?: string;
  branch?: string;
  /** 本人能不能在网页上放开、收回这台设备的全部目录。 */
  may_open?: boolean;
  /** 不管这里放开多少，「完全放开」以外的对话不能在这个目录里做。 */
  limited?: boolean;
  /** 新项目的目录默认放在哪。旧版本的设备不会建，也就不说。 */
  new_in?: string;
}

export type RepoSelection={reason?:string;metadata_only?:boolean;id:string;alias:string;primary:boolean;name?:string;remote?:string}
export type ProjectDraft={project_id:string;name:string;description:string;repository_ids:string[];revision:number;primary_id:string;reasons:Record<string,string>}
export interface HandIn { to: "" | "pr" | "release"; how?: string }
export interface Project {
  repositories?:RepoSelection[];
  revision?:string;
  id: string;
  name: string;
  description: string;
  folders: { node_id: string; path: string; repository_id?:string;remote?:string;workdir_id?:string; git_root?:string; vcs?:string }[];
  mission_ids: string[];
  /** 做完以后怎么交。没有就是只提交。 */
  hand_in?: HandIn;
}

/** Go names the project in capitals, the rest as it is sent back. */
/** 一个仓库除了所在的那台，还有哪些设备能接它的活，从哪个分支开始。 */
export type RepositorySpares = {
  id: string;
  name: string;
  /** 项目默认在它里面做 */
  main?: boolean;
  home: string;
  branch: string;
  /** has：那台设备上本来就有这个仓库的目录，不用另留一份 */
  devices: { id: string; name: string; online: boolean; has?: boolean; on: boolean; ready: boolean; problem?: string }[];
};
export type ProjectSpares = { repositories: RepositorySpares[] };
export interface ProjectPolicy {
  ID: string;
  node_id: string;
  repository: string;
  check: string;
  finish: string;
  branch?: string;
  ci_probe?: string;
  default?: boolean;
}

export interface DeliveryCheck {
  step: string;
  passed: boolean;
  missing?: boolean;
  detail: string;
  at: string;
  commit?: string;
  binary_hash?: string;
}

/** Something a conversation has made. */
export interface Product {
  id: string;
  thread_id: string;
  mission_id?: string;
  /** Of his, which it was made for. */
  message_id?: string;
  kind: "code" | "page" | "picture" | "media" | "file" | "change" | "finding" | (string & {});
  title: string;
  note?: string;
  commit?: string;
  url?: string;
  path?: string;
  node_id?: string;
  repository?: string;
  files?: { path: string; added?: number; removed?: number }[];
  file_count?: number;
  added?: number;
  removed?: number;
  /** The copy of the file that Alex keeps. */
  asset_id?: string;
  /** Of a picture, the same view before the change. */
  before_asset_id?: string;
  result_id?: string;
  content_type?: string;
  state: string;
  /** Alex found the state out. Otherwise the executor said so. */
  known: boolean;
  /** The repository has a remote, and the commit was not there when the device was asked. */
  unpushed?: boolean;
  version?: string;
  reason?: string;
  checked?: string;
  unchecked?: string;
  at: string;
  changed_at: string;
}

export interface MilestoneItem {
  number: number;
  text: string;
  evidence?: string;
  reason?: string;
  /** What it rests on, to be opened from here. */
  made?: (Pick<Product, "id" | "result_id" | "kind" | "title" | "state" | "version"> & { known?: boolean })[];
  /** All of that was replaced, dropped or did not go live, so there is no evidence any more. */
  lost?: boolean;
}

export interface MilestoneView {
  count: number;
  total: number;
  missing?: string[];
  items?: MilestoneItem[];
  verified?: { commit: string; branch?: string; live?: boolean; version?: string }[];
}

export interface ReviewNote {
  standards?: MilestoneView;
  unchecked_note?: string;
}

/** What a list shows of a product. The rest is on the page of its result. */
export type ListedProduct = Pick<Product, "kind" | "title" | "note" | "commit" | "added" | "removed" | "asset_id" | "before_asset_id" | "content_type" | "state">;

/** One thing he wanted and can check off, with what was made for it. */
export interface WorkResult<P = Product> extends ReviewNote {
  id: string;
  title: string;
  summary?: string;
  /** His own words that it began with. */
  said?: string;
  thread_id: string;
  /** The goal that it was made for. It belongs to one at most. */
  mission_id?: string;
  /** His word on it: done, or dropped. */
  closed?: string;
  project_id?: string;
  at: string;
  changed_at: string;
  threads: { id: string; title: string }[];
  products: P[];
  state: "owner" | "doing" | "failed" | "idle" | "done" | (string & {});
  /** What it waits for, or what its conversation is at. */
  detail?: string;
  /** Other results of the same conversations. Only on its own page. */
  beside?: { id: string; title: string }[];
  /** The ones next to it in the list. Only on its own page. */
  before?: { id: string; title: string };
  after?: { id: string; title: string };
}
export type ListedResult = WorkResult<ListedProduct>;

export interface ResultList {
  /** The latest first. */
  results: ListedResult[];
  /** How many fit, in the order he reads them, also when not all are in here. */
  groups: { state: string; count: number }[];
  /** How many have come to an end with something to look at. Only for the progress page. */
  made: number;
}
/** Which ones a page needs. Without anything it is all of them. */
export type ResultAsk = { q?: string; limit?: string; mission?: string; for?: "progress" };

export interface CommitFacts { files?: { path: string; added?: number; removed?: number }[]; count: number; added: number; removed: number; diff?: string }

/** A question with a few ways to go on, asked by the model. What he picks is said in the conversation as a sentence of his. It approves nothing. */
export interface OwnerChoice {
  id: string;
  thread_id: string;
  question: string;
  options: { name: string; result: string; recommended?: boolean }[];
  /** Only "open" takes an answer. More may come, and all of them are over. */
  state: "open" | (string & {});
  /** How it ended. */
  note?: string;
  at: string;
}

export interface DeskMatter extends ReviewNote {
  summary?: string;
  remainder?: "pending" | "need_owner" | "missing" | "review" | "left";
  reply?: string;
  source?: string;
  quote?: string;
  version?: string;
  history?: { id: string; title: string; reply?: string }[];
  /** What other conversations wait for and is settled together with this one. */
  same?: DeskMatter[];
  classified?: boolean;
  released?: boolean;
  revision?: number;
  input?: string;
  reply_at?: string;
  live_at?: string;
  id: string;
  title: string;
  state: "answer_only" | "owner" | "doing" | "waiting" | "failed" | "undelivered" | "unverified" | "delivered" | "replied" | "idle";
  detail?: string;
  thread_id?: string;
  mission_id?: string;
  result_id?: string;
  since: string;
}

export interface ProgressItem extends ReviewNote {
  recorded?: boolean;
  /** It fails again until someone has signed in on its device. */
  sign_in?: boolean;
  delay?: { kind: "silent" | "repeating" | "queued" | "offline"; text: string };
  /** Unsent messages for this thread, even if the desk names the whole topic. */
  unsent?: { title: string; words: WaitingWords[] };
  matter?: string;
  wait_id?: string;
  mission_id?: string;
  thread_id?: string;
  approval_id?: string;
  generation?: string;
  title: string;
  detail: string;
  /** "failed" did not get done, "confirm" is done and waits for the owner to say so. */
  phase: "failed" | "confirm" | (string & {});
  since: string;
  /** The last sentence the executor wrote. Never the command it runs. */
  step?: string;
  /** The project of its mission. Two with the same name are not the same work. */
  project?: string;
  /** Titles of what waits for this one. */
  holds?: string[];
  /** Whose failure it is, to say that the owner has seen it. */
  message_id?: string;
  /** A scheduled task that did not run, and where the owner sees to it. */
  trigger_id?: string;
  path?: string;
  /** For "confirm": the version of the goal it is about, and what the owner named as proof that it is done. */
  revision?: number;
  criteria?: string[];
  checked?: number[];
  /** It is being pursued, and how far that is. */
  goal?: { state: Pursuit["state"]; round: number; limit: number; met: number; total: number };
  result_id?: string;
  ask_at?: string;
  next_check?: string;
  evidence?: DeliveryCheck[];
  unassigned?: boolean;
  /** Done, and the receipts prove it. */
  verified?: boolean;
  /** What came of something done, in a sentence. Only on the owner's page. */
  outcome?: string;
  outcome_at?: string;
  /** Whether its change is live: "none" if nothing says so. Without it there is no such thing to say. */
  live?: "live" | "queued" | "none";
  live_at?: string;
  /** What it changed and has not committed. */
  files?: string[];
  /** The answer that has these files checked as they are, while they wait for the owner. */
  recheck?: string;
  /** They are being checked, and that can be stopped. */
  checking?: boolean;
  /** Session with a copy. The workspace is independent of pending decisions. */
  copy?: string;
  copy_read_only?: boolean;
  /** Whether Feishu has it too. Only for what waits for the owner, and only with Feishu set up. */
  notice?: { text: string; at?: string; failed?: boolean };
  /** A question from a group that is up to the owner. */
  group_ask?: GroupAsk;
  /** For "choice": what he is asked to pick. */
  choice?: OwnerChoice;
  /** The turn that goes on by itself when its quota is back, to call that off. */
  limit?: string;
}

export interface GroupAsk {
  id: string;
  /** "unsure" would not post its draft, "failed" could not answer. */
  state: "unsure" | "failed";
  group?: string;
  /** What the bot is called. */
  by: string;
  /** Its profile. The main bot has none. */
  profile?: string;
  question: string;
  why?: string;
  draft?: string;
  /** What kept the draft out of the group. */
  found?: { kind: "secret" | "privacy" | "runtime" | "context" | "code"; text: string }[];
}

/** 批准先来的在上，新来的排在后面，不挤到正要按的那一条上面。 */
const inTurn = (owner: ProgressItem[]) => [
  ...owner.filter((i) => i.approval_id).sort((a, b) => Date.parse(a.since) - Date.parse(b.since)),
  ...owner.filter((i) => !i.approval_id),
];

export interface WaitInfo {
  origin?: { message_id: string; receipt_id?: string; text?: string; recalled?: boolean; action: string };
  id: string;
  mission_id: string;
  thread_id?: string;
  depends_on?: string;
  /** 要先做完的那条对话。 */
  after_thread_id?: string;
  /** 前一件做完就开始，不等本人确认。 */
  early?: boolean;
  /** 前一件没做成，不去管它就不会做完。 */
  broke?: boolean;
  /** 怎样让它做完，这一件也就开始。 */
  way?: string;
  title: string;
  project?: string;
  kind: string;
  target: string;
  /** 这件事对他来说到哪一步了，比如「改好了，排队上线」。有这一句就不写 target。 */
  plain?: string;
  /** 同一句只用一两个词，左栏用。 */
  short?: string;
  action: string;
  commit?: string;
  branch?: string;
  /** 等的是发布结果。 */
  release?: boolean;
  state: "waiting" | "met" | "paused" | "cancelled" | "intervened" | "inactive";
  last_at?: string;
  next_at?: string;
  count: number;
  note?: string;
}

/** 发版工具写的一项改动。unknown 是 Alex 不认识的状态。 */
export interface PublishingItem {
  group?: string;
  commit?: string;
  title: string;
  state: "queued" | "checking" | "live" | "failed" | "held" | "unknown";
  reason?: string;
  at?: string;
  version?: string;
  /** 正等着这个提交的对话。 */
  thread_id?: string;
  /** 各个发版工具各排各的队。 */
  board: string;
  /** 是谁的发布，给人看的名字。 */
  project: string;
  project_ids?: string[];
}

export interface ProgressSnapshot {
  workspaces?: ProgressItem[];
  home?: DeskMatter[];
  desk?: DeskMatter[];
  conditions?: WaitInfo[];
  /** 记着多少条已经结束的等待。conditions 里只有最近的，再早的还有没有看 older_waits，见 waits.ts。 */
  ended_waits?: number;
  older_waits?: boolean;
  replied?: ProgressItem[];
  idle?: ProgressItem[];
  interrupted?: ProgressItem[];
  /** Broke off, and nobody waits for it any more. It can still go on. */
  shelved?: ProgressItem[];
  doing: ProgressItem[];
  owner: ProgressItem[];
  waiting: ProgressItem[];
  done: ProgressItem[];
  summary: string;
  can_answer: boolean;
}

export interface RoundReceipt {
  round: number;
  commands_ok: number;
  commands_failed: number;
  files_changed: number;
  check?: string;
  progress: boolean;
  failed_turn?: boolean;
  decision?: string;
  /** The criteria that had no evidence after it, by their numbers. */
  missing?: number[];
  /** Alex began it, and not something he said. */
  own?: boolean;
  reply_id?: string;
  summary?: string;
}

/** Another model has opened what was made and gone through the criteria. No state as long as it is at it. */
export interface GoalCheck {
  round: number;
  thread_id?: string;
  reply_id?: string;
  harness?: string;
  state?: "passed" | "refused" | "unsure";
  found?: { number: number; verdict: "pass" | "fail" | "unseen"; why?: string }[];
  /** He had said it, and no criterion covers it. */
  left_out?: string[];
  why?: string;
}

/** Alex goes on with a goal by itself, round after round. */
export interface Pursuit {
  id: string;
  thread_id: string;
  mission_id: string;
  revision: number;
  /** "holding" goes on by itself, "asking" needs his word, "reached" looks done and is for him to say. */
  state: "pursuing" | "holding" | "asking" | "paused" | "reached";
  reason?: string;
  /** What it waits for is his to do. */
  for_owner?: boolean;
  round: number;
  limit: number;
  /** How many rounds until he is asked. */
  every: number;
  since: string;
  until: string;
  /** 立下目标以来用掉的。 */
  tokens?: number;
  historical?: boolean;
  rounds: RoundReceipt[] | null;
  checks?: GoalCheck[];
}

/** What the conversation is to come to, above the box he writes in. */
export interface ThreadGoal {
  mission_id: string;
  goal: string;
  status: string;
  revision: number;
  standards?: MilestoneView;
  pursuit?: Pursuit;
}

export interface MissionDetail {
  standards?: MilestoneView;
  pursuit?: Pursuit;
  /** The latest completed mission reply, if the owner can return criteria to its conversation. */
  review?: { result_id: string; thread_id: string; retry?: { request_id: string; failed: number[]; instruction: string } };
  delivery?: {
    verified: boolean;
    passed: number;
    steps: number;
    open_tasks?: number;
    unchecked?: number;
    checklist?: DeliveryCheck[];
    /** Why it cannot be called done right now. The Hub refuses it until then. */
    unfinished?: string;
    /** What stays uncommitted if it is, and the state to say so with. */
    leftover?: string;
    generation?: string;
    /** What became of it, if it was closed without his word and there was nothing to check. */
    ended?: string;
  };
  mission: MissionInfo;
  revisions: MissionRevision[] | null;
  tasks: TaskInfo[] | null;
  threads: ThreadInfo[];
  mailbox: { id: string; goal_round?: number; request_id?: string; failed?: number[]; result_id?: string; author_id?: string; others?: boolean; session_id?:string; reply_message_id?:string; result?:string; result_incomplete?:boolean; node_id?:string; instruction: string; thread_id?: string; status: string; error?: string; enqueued_at: string }[] | null;
  workspace: { project_id: string; checked: number[] };
  latest_result: string;
}

export interface MissionInfo {
  ID: string;
  AgentID: string;
  Title: string;
  Status: string;
  CurrentRevisionNo: number;
  CurrentRevisionID: string;
  Ledger: WorkingStateLedger;
  CreatedAt: string;
  UpdatedAt: string;
}

export interface MissionPage {
  missions: MissionInfo[] | null;
  /** How many there are, on all pages. */
  total: number;
  /** Where the next page starts, empty on the last one. */
  next: string;
}

export interface MissionRevision {
  ID: string;
  MissionID: string;
  RevisionNo: number;
  Goal: string;
  Constraints: string[] | null;
  Milestones: string[] | null;
  AuthorID: string;
  Reason: string;
  CreatedAt: string;
}

export interface TaskInfo {
  ID: string;
  MissionID: string;
  Title: string;
  Status: string;
  ReportSummary: string;
  TranscriptRef: string;
}

/** 分支和原对话共有的那一段。 */
export interface BranchView {
  from: { id: string; title: string };
  /** 从哪条回答分出来的。 */
  message: string;
  messages: MessageInfo[];
  older_messages?: boolean;
}

export interface SendChatPayload {
  /** 新对话从这条回答接着说。 */
  fork?: string;
  /** 分出来只为另外问一句，不接着做那边的事。 */
  side?: boolean;
  from_chat_page?: boolean;
  picked_node?: boolean;
  confirmed_host?: boolean;
  /** 点「继续」说的，不是他写的：里面引的是 Alex 自己记的那件事，写到设备、执行器也不算他指定。 */
  goes_on?: boolean;
  cwd_node?: string;
  project_recognition?:{automatic:boolean;project_id?:string;project_revision?:string;revision:number;name:string;description:string;repository_ids:string[]};
  thread_id?: string;
  mission_id?: string;
  /** 新开的这条列在哪个项目下面。在哪个目录里做另外说。 */
  filed_in?: string;
  tier?: string;
  node?: string;
  harness?: string;
  model?: string;
  effort?: string;
  cwd?: string;
  /** 改了重发的是哪一句。它和后面的都不再算数。 */
  replaces?: string;
  prompt: string;
  asset_ids?: string[];
  permission_mode?: PermissionMode;
  write_intent?: boolean;
  auto_route?: boolean;
  force_new_session?: boolean;
  /** 总台先办这句，手上的先停一停。 */
  urgent?: boolean;
  /** 打 @ 或 # 选中的会话、项目和设备。只说明指的是哪个，不换地方做。 */
  mentions?: { kind: "thread" | "project" | "device"; id: string; name: string }[];
  /** 这句话自己的编号。同一个编号再来，就是同一句话。 */
  external_msg_id?: string;
}

/** 总台主会话，和它收件箱里还没了结的。 */
export interface FrontDesk {
  on: boolean;
  thread_id?: string;
  /** 有能坐总台的设备连着。 */
  ready: boolean;
  items: { id: string; state: "unhandled" | "waiting" | "todo"; line: string; note?: string; thread_id?: string }[];
  /** 派出去还在做的有几件。 */
  at_work: number;
}

/** 说了但还没交出去的一句话。held 会自己发，unsent 等本人决定。 */
export interface WaitingWords {
  id: string;
  text: string;
  status: "held" | "sending" | "unsent" | "apart";
  moved_to?: string;
  moved_title?: string;
  message_id?: string;
  decision?: string;
  note: string;
  attachments?: MessageAttachment[];
  at: string;
  /** 不用等这一轮做完，现在就能让它听到。 */
  now?: boolean;
  stop_next?: string;
  /** 能拿出来另开一条对话。 */
  apart?: boolean;
  auto?: boolean;
}

export interface SendChatResult {
  chat_id: string;
  thread_id: string;
  session_id: string;
  node_id: string;
  node_name: string;
  harness: string;
  model?: string;
  effort?: string;
  tier?: string;
  fallback_used?: boolean;
  queued: boolean;
  steered: boolean;
  held?: boolean;
  worktree_mode: string;
  prefix_hash: string;
  route_action?: string;
  route_reason?: string;
  route_backend?: string;
  route_confidence?: number;
  status_text?: string;
  asking?: RouteQuestion;
  offer_harness?: string;
}

/** 一行的全文和过程，点开才取。 */
export type DraftCuts = Record<string, { part: string; letters: number }>;
export interface TimelineWhole {
  /** text 里有先后几段回答时，最后那一段。 */
  final?: string;
  compaction?: { pre_tokens?: number; post_tokens?: number; summary?: string };
  cuts?: DraftCuts;
  id: string;
  text: string;
  truncated?: boolean;
  incomplete?: boolean;
  session_id?: string;
  /** 他在途中补了话，之前写出来的那几段。 */
  before?: { id: string; at?: string; text: string; incomplete?: boolean }[];
  /** 整一轮的，message_id 写着是哪一段的。 */
  tool_runs?: ToolRunSummary[] | null;
  /** 这一轮最后是谁、用哪个模型、在哪台设备上做的，没记下的不给。他点名要某个模型时没有档位。 */
  ran?: { harness: string; model?: string; effort?: string; node?: string; tier?: string };
  /** 只算这一轮的，input_tokens 已经包含缓存的部分。 */
  usage?: { input_tokens: number; cached_input_tokens: number; output_tokens: number };
}

/** 几条对话是一件事，就是一个话题。编号是其中一条对话的，会换；名字和条数以这里为准，手上的可能不全。只有一条的没有。 */
export interface Topic {
  id: string;
  title: string;
  n: number;
}
/** 改了一次归属。topic 是现在在哪件里，自成一件而且只有一条时没有；moved 是一起动了的那几条。 */
export interface Regrouped {
  change: string;
  topic?: Topic;
  moved: string[];
}

/** 本人说的话、Alex 的回答、回执和提醒排成的一条线里的一行。 */
export interface TimelineRow {
  desk_work?: boolean;
  incomplete?: boolean;
  unread_reply?: boolean;
  also?: { id: string; thread: TimelineRow["thread"]; route: RouteRecord & { movable: boolean } };
  topic_advice?: { id: string; title: string; change?: string };
  id: string;
  kind: "said" | "answer" | "failed" | "receipt" | "result" | "news" | "compacted";
  has_compaction?: boolean;
  at: string;
  text: string;
  /** text 不是全部，点开再取。 */
  more?: boolean;
  /** 那份回答所在的会话，取它提到的文件用。 */
  session_id?: string;
  thread: { id: string; title: string; mission_id?: string; topic?: Topic; no_matter?: boolean; desk?: boolean };
  /** 那一轮的编号，只用来把他的话和结果对上。跑的途中补的话也是同一个。 */
  turn?: string;
  attachments?: MessageAttachment[];
  /** 以下只有本人说的才有。bot 只在不是主机器人时给。 */
  from?: { entry: "web" | "domain" | "feishu"; bot?: string };
  /** 在网页上说的才有：发的时候带的编号。 */
  external_msg_id?: string;
  state?: "unsent" | "queued" | "running" | "owner" | "done" | "failed" | "stopped" | "apart";
  moved_to?: string;
  moved_title?: string;
  decision?: string;
  sending?: boolean;
  /** state 的补充：排第几、为什么没发出、转到哪儿去了。 */
  note?: string;
  /** 还没进对话时的编号，重发、删掉用它。 */
  words?: string;
  now?: boolean;
  stop_next?: string;
  apart?: boolean;
  auto?: boolean;
  route?: RouteRecord & { why: string; movable: boolean };
  /** 他引用的那一句。 */
  quote?: { id: string; kind: "said" | "answer"; thread: TimelineRow["thread"]; text: string };
  /** 以下只有回答和没做完的才有。答的是哪几句。 */
  to?: { id: string; text: string }[];
  half?: boolean;
  /** 那一轮做了几步，没有就不给。 */
  steps?: number;
  has_summary?: boolean;
  /** 从派出去到结束，不知道怎么结束的不给。 */
  took_ms?: number;
  /** 那一轮改过的文件，最多 300 个。没有行数就是 0，或者像图片那样数不出来。 */
  files?: { path: string; added?: number; removed?: number }[];
  /** 交出去的一件事（改了文件，或者做了两分钟以上）怎么样了，用汇报卡写。asked 是问过他，已经有了答复。没有就是平常的问答。 */
  report?: "done" | "failed" | "owner" | "asked";
  stop?: Stopping;
  /** 断之前写出来的那份回答的编号。 */
  wrote?: string;
  /** 这件事还停在这里，值是收起它时要带的编号。 */
  open?: string;
  /** 那一轮问了他什么，答了以后也在。 */
  choice?: OwnerChoice;
  /** 以下只有开着总台主会话才有。他对总台说的，总台自己答的。 */
  at_desk?: boolean;
  /** 这一轮以后事情怎么样了，照登记写：等他定、这一轮没做完、检查没通过、等上线、还没完、做完了。 */
  stands?: "owner" | "broke" | "failed" | "shipping" | "progress" | "done";
  /** 一句结论，text 就是结论时不另给。 */
  brief?: string;
  /** 要他办的。没有编号的是等他批准。 */
  needs?: { id?: string; version?: string; title?: string }[];
  /** 不是直接答哪句话时，这件事他当时是怎么说的。 */
  asked?: { id: string; text: string };
  /** Alex 叫醒总台的那一轮说的：为收件箱里的哪几件，和是哪一件事。不止一件就不写是哪件。 */
  events?: string[];
  matter?: TimelineMatter;
  /** 正在核对，到现在都登记为没有新进展。 */
  checking?: boolean;
}

/** id 是最早接手的那条对话，没有派出去的是收件箱里的那一件。 */
export interface TimelineMatter { id: string; title: string; thread_id?: string }

/** Alex 叫醒总台核对，没有新进展：首页只写什么时候核对过，id 是那一轮的回答，点开才看。 */
export interface TimelineCheck {
  id: string;
  at: string;
  event: string;
  matter: TimelineMatter;
  /** 这件事在哪几条对话里做。 */
  about?: string[];
  thread: TimelineRow["thread"];
}

export interface TimelineAway {
  from: string;
  to: string;
  done: number;
  failed: number;
  owner: number;
  items: { thread: TimelineRow["thread"]; state: "done" | "failed" | "owner"; note: string }[];
}

/** 从早到晚。seen、away、goes_on 只有最新的一页才有。 */
export interface TimelinePage {
  /** Only on the newest page of a topic. Includes members outside the visible pages. */
  task_scope?: { threads: string[]; missions?: string[] };
  rows: TimelineRow[] | null;
  before: string;
  seen?: { id: string; at: string };
  away?: TimelineAway;
  /** 没有分类器时，现在说的会接着哪条。 */
  goes_on?: TimelineRow["thread"];
  checks?: TimelineCheck[];
}

/** 等到这时候还没有回音，就不再等了，断网、合过盖子的连接会一直挂着。 */
const soon = () => ({ signal: AbortSignal.timeout(25_000) });

export async function reqJSON<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await hubRequest(path, {
    headers: { "Content-Type": "application/json", ...(init?.headers ?? {}) },
    ...init,
  });
  if (!res.ok) throw await refused(res);
  return res.json().catch(cutShort(res.status));
}

/**
 * 发一句话。半分钟里没有回音就不等了，按编号去问送到没有，见 composer.tsx。
 * 总台说了它在等一台刚断开的设备，就再多等那半分钟，最后没送成的原因只有这个回音里有。
 */
async function say(path: string, body: SendChatPayload) {
  const late = new AbortController();
  let limit: AbortSignal | undefined;
  const wait = (ms: number) => {
    const signal = (limit = AbortSignal.timeout(ms));
    signal.addEventListener("abort", () => signal === limit && late.abort());
  };
  wait(25_000);
  const over = subscribeToStream((type, { message }) => {
    if (type === "send.waiting" && message === body.external_msg_id) wait(55_000);
  });
  try {
    return await reqJSON<SendChatResult>(path, { method: "POST", headers: webHeaders, body: JSON.stringify(body), signal: late.signal });
  } catch (e) {
    throw late.signal.aborted ? new HubError(t`没有连上 Alex，请稍后再试`, 0) : e;
  } finally {
    over();
  }
}

const unclear = (status: number) =>
  new HubError([502, 503, 504].includes(status) ? t`没有连上 Alex，请稍后再试` : t`Alex 没有正常回应（${status}），请稍后再试`, status);

/** 有了回音，内容没收全，比如刚按下就刷新。浏览器只给一句英文，不能照写。 */
const cutShort = (status: number) => (e: unknown) => {
  throw e instanceof SyntaxError || e instanceof TypeError ? unclear(status) : e;
};

/** Hub 说的话照写。代理的出错页不是写给本人看的。 */
async function refused(res: Response) {
  const text = (await res.text().catch(cutShort(res.status))).trim();
  if (res.status === 409 && res.headers.get("content-type")?.includes("application/json")) {
    try {
      const choice = JSON.parse(text);
      if (choice.reason && Array.isArray(choice.hosts)) return new HubError(choice.reason, res.status, choice);
    } catch { return unclear(res.status); }
  }
  return !text || text.startsWith("<") ? unclear(res.status) : new HubError(text, res.status);
}

export interface RepositoryMapData {
 /** 扫描在 Hub 上进行，页面关了也继续。 */
 Scanning?:boolean
 /** 上次让它扫，为什么没扫成 */
 ScanProblem?:string
 Removals?:RepositoryRemoval[]|null
 State:{Revision:number;At:string;Automatic:boolean;UseSessions:boolean;Nodes:{Node:string;Name:string;Data:{Problem:string;Roots:number;Skipped:number;Outside:number;Limited:boolean;Unread?:string[]}}[]|null}
 Groups:{ID:string;Name:string;Remote:string;Sessions:number;Locations:{DiscoveryOnly:boolean;Node:string;Name:string;Path:string;Main:string;Remote:string;Branch:string;Tools:string[]|null;Sessions:number}[]}[]|null
}
/** 交给后台删的一个工作目录。做完的留到下一批，没删成的留到本人看过。 */
export interface RepositoryRemoval { Node: string; Path: string; State: "waits" | "runs" | "done" | "failed"; Why: string; Trash: string; Kept: string }
/** 一个工作目录现在的样子，动它之前和之后各看一次。 */
export interface RepositoryStanding {
  Path: string; Main: string; Branch: string; Branches: string[] | null; At: number; Upstream: string; Ahead: number; Behind: number;
  Changed: number; Unpushed: number; Stashes: number; Worktrees: string[] | null; Inside: string[] | null; Seen: string;
  /** 删掉以后在哪，空的表示没有东西要找回 */
  Trash: string; Kept: string;
}
export interface RepositoryScan {
 scan:{root:string;paths:string[]|null;skipped:number;limited:boolean}
 added:number;
 watches:Record<string,{root:string;last:string;added:number;problem?:string}>
}
export interface PersonalSettings {
  who: string;
  nature: string;
  deciding: string;
  taste: string;
  craft: string;
  focus: string;
  /** 哪天写下的，由服务器记。 */
  focus_at: string;
  tools: string;
  name: string;
  preferences: string;
  style: string;
  assistant: string;
  projects: string;
  /** 对我生效：网页、域名、飞书私聊一起开关。 */
  on: boolean;
  revision: string;
}

export interface InstructionVersion {
  revision: number;
  markdown: string;
  on: boolean;
  published_at?: string;
}

export interface InstructionHistory {
  versions: InstructionVersion[];
}

export interface SkillSource {source: string;skill: string;revision:string}
export interface SkillPreview {skill?:ManagedSkill;markdown?:string;digest?:string;sources?:SkillSource[]}
export interface ManagedSkill {
  plugin?:string; local_node?:string;
  can_read_as_text?:boolean; read_as_text?:boolean;
  files?:Record<string,string>;history?:ManagedSkill[];
  name:string; description:string; content:string; revision:number; enabled:boolean;
}
export interface ExpressionSpec { Name:string; Script:string; Event:string }
export interface ExtensionState {
 Library:{ Revision:number; Items:Record<string,{Origin:string;ScanID:string;Spec:ExpressionSpec;Enabled:boolean;Verified:boolean;Node:string;History:ExpressionSpec[]|null}> };
 Result:string; Log:string[]|null;
}
export interface Connections {
 Revision:number; History:string[]|null;
 Items: Record<string,{Plugin?:{Key:string};Origin:string;ScanID:string;Paused:boolean;Ref:{Name:string;Kind:string;Pin:string};Node:string;
 Tools:{Name:string;Digest:string;Description:string|null;Schema:unknown;ReadOnly:boolean}[]|null;
 Allowed:Record<string,boolean>; Reads:Record<string,boolean>; Sources:Record<string,{Revision:string}>}>;
}
export interface ManagedLibrary {
  library:{revision:number;items:ManagedSkill[]};
  digest:string;nodes:{id:string;name:string;managed:boolean;online:boolean;files?:boolean;text?:boolean;receipt?:{session:string;harness:string;digest:string;names:string[];at:string}}[];
}

export type PreferenceAction = "accept" | "dismiss" | "later" | "revoke";
export interface PatrolReport {
  reviews?: Record<string,{revision:string;action:PreferenceAction;at:string;next?:string}>;
  review_version:number;
  classifier?:{endpoint:string;model:string;pin:string};
  meter:{day:string;limit:number;used:number;input:number;output:number;cached:number;pending:number;issue?:string;pin?:string};
  since: string;
  conflicts: string[] | null;
  suggestions: string[] | null;
  missing_sources: number;
  /** 办完了、还没写成条目的事。 */
  waiting: number;
  last_error?: string;
  reports: { at: string;checked: number;changes: number;archived: number;conflicts: number;weekly: boolean;monthly: boolean }[] | null;
}

export interface KnowledgeEntry {
  id: string;
  title: string;
  kind: string;
  content: string;
  source: string;
  updated: string;
  status: string;
  revision: string;
  replaced_by?: string;
  links?: {target:string;rel:string}[];
  valid_until?:string;
  expires?: string;
  visibility: number;
  editable: boolean;
  shared: boolean;
  /** Alex 想让别人也查得到它，还没有答复。 */
  asks_public?: boolean;
  /** 标题和正文的指纹。 */
  digest: string;
  /** 标题和正文之外还能搜到它的词。 */
  words?: string[];
}

export interface MemoryEntry {
  id: string;
  title: string;
  content: string;
}

export interface RegisteredSession {
  node_id: string;
  source: string;
  id: string;
  title: string;
  started?: string;
  updated?: string;
  repo?: string;
  project_id?: string;
  /** suggested 只是建议，本人确认了才算 */
  project_by?: string;
  /** 本人什么时候归的 */
  filed_at?: string;
  /** 说过的话导入了，note 是缺了什么、为什么没有 */
  imported?: boolean;
  note?: string;
}
/** 导入的一句话。有的工具不记时间。 */
export interface ImportedLine {
  n: number;
  mine?: boolean;
  at?: string;
  text: string;
}
export interface DeviceSessionPage {
  sessions: RegisteredSession[];
  sources: { source: string; count: number; problem?: string }[];
  total: number;
  suggested: number;
  imported: number;
  scanned?: string;
}
export const webHeaders = { "Content-Type": "application/json", "X-Alex-Web": "1" };

export type DiscoveryEntry={ID:string;Name:string;Source:string;File:string;Kind:string;Reason:string};
export const api = {
  discover: (Node:string,Kind:"mcp"|"hooks")=>reqJSON<{Items:DiscoveryEntry[]|null;Issues:string[]|null}>("/api/v1/settings/discovery",{method:"POST",headers:webHeaders,body:JSON.stringify({Node,Kind}),cache:"no-store"}),
  assistantDescription: () => reqJSON<InstructionHistory>("/api/v1/settings/instructions?scope=assistant", { headers: webHeaders, cache: "no-store" }),
  publishDescription: (version: InstructionVersion) =>
    reqJSON<InstructionHistory>("/api/v1/settings/instructions?scope=assistant", {method:"PUT", headers:webHeaders, body:JSON.stringify(version)}),
  instructions: () => reqJSON<InstructionHistory>("/api/v1/settings/instructions", { headers: webHeaders, cache: "no-store" }),
  publishInstructions: (version: InstructionVersion) =>
    reqJSON<InstructionHistory>("/api/v1/settings/instructions", {method:"PUT", headers:webHeaders, body:JSON.stringify(version)}),
  projectDraft:(id:string)=>reqJSON<ProjectDraft>("/api/v1/projects/draft?id="+encodeURIComponent(id),{headers:webHeaders,cache:"no-store"}),
  suggestRepositories:(input:Record<string,unknown>)=>reqJSON<{Candidates:{ID:string;Alias:string;Reasons:string[];Primary:boolean}[]|null}>("/api/v1/projects/map",{method:"POST",headers:webHeaders,body:JSON.stringify(input)}),
  repositoryMap: () => reqJSON<RepositoryMapData>("/api/v1/projects/map",{headers:webHeaders,cache:"no-store"}),
  changeRepository: (input: { Node: string; Do: "look" | "branches" | "branch" | "pull" | "move" | "delete"; Path: string; To?: string; Seen?: string }) => reqJSON<{ Standing: RepositoryStanding; Use: { Projects: string[] | null; Talks: number; Busy: boolean } }>("/api/v1/projects/map/change", { method: "POST", headers: webHeaders, body: JSON.stringify(input) }),
  removeRepositories: (input: { Items: { Node: string; Path: string; Seen: string }[] } | { SeenFailed: true }) => reqJSON<{ Removals: RepositoryRemoval[] | null }>("/api/v1/projects/map/remove", { method: "POST", headers: webHeaders, body: JSON.stringify(input) }),
  changeRepositoryMap: (input:Record<string,unknown>) => reqJSON<RepositoryMapData>("/api/v1/projects/map",{method:"POST",headers:webHeaders,body:JSON.stringify(input)}),
  repositories: () => reqJSON<RepositoryScan>("/api/v1/projects/repositories",{headers:webHeaders,cache:"no-store"}),
  scanRepositories: (input:{action:string;node:string;root:string;paths?:string[]}) => reqJSON<RepositoryScan>("/api/v1/projects/repositories",{headers:webHeaders,method:"POST",body:JSON.stringify(input)}),
  settings: () => reqJSON<PersonalSettings>("/api/v1/settings", { headers: webHeaders }),
  saveSettings: (settings: PersonalSettings) =>
    reqJSON<PersonalSettings>("/api/v1/settings", { method: "PUT", headers: webHeaders, body: JSON.stringify(settings) }),
  extensions: () => reqJSON<ExtensionState>("/api/v1/settings/extensions",{headers:webHeaders,cache:"no-store"}),
  changeExtension: (input:Record<string,unknown>) =>
    reqJSON<ExtensionState>("/api/v1/settings/extensions",{method:"POST",headers:webHeaders,body:JSON.stringify(input)}),
  connectors: () => reqJSON<Connections>("/api/v1/settings/connectors",{headers:webHeaders,cache:"no-store"}),
  changeConnector: (input:Record<string,string|number|boolean>) =>
    reqJSON<Connections>("/api/v1/settings/connectors",{method:"POST",headers:webHeaders,body:JSON.stringify(input)}),
  managedSkills: () => reqJSON<ManagedLibrary>("/api/v1/settings/skills",{headers:webHeaders,cache:"no-store"}),
  skillPreview: (input:{node?:string;query?:SkillSource;zip?:string;files?:Record<string,string>}) =>
    reqJSON<SkillPreview>("/api/v1/settings/skills/preview",{method:"POST",headers:webHeaders,body:JSON.stringify(input)}),
  changeSkill: (input:{action:string;read_as_text?:boolean;name?:string;markdown?:string;revision:number;files?:Record<string,string>;version?:number}) =>
    reqJSON<ManagedLibrary>("/api/v1/settings/skills",{method:"POST",headers:webHeaders,body:JSON.stringify(input)}),
  setPreferenceBudget: (input:{daily_calls:number;pin:string}) =>
    reqJSON<PatrolReport>("/api/v1/settings/knowledge/patrol",{method:"PUT",headers:webHeaders,body:JSON.stringify(input)}),
  reviewPreference: (input:{id:string;revision:string;action:PreferenceAction;expected:number}) =>
    reqJSON<PatrolReport>("/api/v1/settings/knowledge/patrol",{method:"PATCH",headers:webHeaders,body:JSON.stringify(input)}),
  knowledgePatrol: () => reqJSON<PatrolReport>("/api/v1/settings/knowledge/patrol",{headers:webHeaders,cache:"no-store"}),
  runKnowledgePatrol: (enabled:boolean|null) => reqJSON<PatrolReport>("/api/v1/settings/knowledge/patrol",{
    method:enabled===null?"POST":"PUT", headers:webHeaders,body:enabled===null?undefined:JSON.stringify({enabled})
  }),
  knowledge: () => reqJSON<KnowledgeEntry[]>("/api/v1/settings/knowledge", {headers:webHeaders, cache:"no-store"}),
  changeKnowledge: (body: {action:string;id:string;revision:string;content:string;confirm?:string;valid_until?:string}) =>
    reqJSON<KnowledgeEntry[]>("/api/v1/settings/knowledge", {method:"POST",headers:webHeaders,body:JSON.stringify(body)}),
  memories: () => reqJSON<MemoryEntry[]>("/api/v1/settings/memories", { headers: webHeaders }),
  addMemory: (title: string, content: string) =>
    reqJSON<MemoryEntry[]>("/api/v1/settings/memories", { method: "POST", headers: webHeaders, body: JSON.stringify({ title, content }) }),
  forgetMemory: (id: string) =>
    reqJSON<MemoryEntry[]>("/api/v1/settings/memories?id=" + encodeURIComponent(id), { method: "DELETE", headers: webHeaders }),
  /** 有没有连上就看它。八秒没有回音就算没连上。 */
  status: () => reqJSON<HubStatus>("/api/v1/status", { signal: AbortSignal.timeout(8_000) }),
  config: () => reqJSON<RuntimeConfig>("/api/v1/config"),
  availability: () => reqJSON<Availability>("/api/v1/settings/availability"),
  changeAvailability: (body: { harness: string; model?: string; restore: boolean }) =>
    reqJSON<Availability>("/api/v1/settings/availability", { method: "PATCH", body: JSON.stringify(body) }),
  updateConfig: (body: RuntimeConfig & { confirmed?: boolean }) =>
    reqJSON<RuntimeConfig>("/api/v1/config", { method: "PATCH", body: JSON.stringify(body) }),
  nodes: () => reqJSON<{ nodes: NodeInfo[] | null }>("/api/v1/nodes").then((r) => r.nodes ?? []),
  nodeDetail: (id: string) =>
    reqJSON<NodeDetailResponse>(`/api/v1/nodes/${encodeURIComponent(id)}`),
  outsideSessions: () => reqJSON<DeviceSessionPage>("/api/v1/device-sessions", { headers: webHeaders, cache: "no-store" }),
  sessionWords: (node: string, source: string, id: string, before: number) =>
    reqJSON<{ lines: ImportedLine[]; problem?: string }>(`/api/v1/nodes/${[node, "sessions", source, id].map(encodeURIComponent).join("/")}?before=${before}`, { headers: webHeaders, cache: "no-store" }),
  projectSessions: (id: string) =>
    reqJSON<DeviceSessionPage>(`/api/v1/projects/${encodeURIComponent(id)}/sessions`, { headers: webHeaders, cache: "no-store" }),
  fileDeviceSessions: (id: string, sessions: { source: string; id: string; project_id: string }[]) =>
    reqJSON<{ filed: number }>(`/api/v1/nodes/${encodeURIComponent(id)}/sessions/filing`, { method: "POST", headers: webHeaders, body: JSON.stringify({ sessions }) }),
  deviceSessions: (id: string, source: string, limit: number, suggested: boolean) =>
    reqJSON<DeviceSessionPage>(`/api/v1/nodes/${encodeURIComponent(id)}/sessions?${new URLSearchParams({ source, limit: String(limit), ...(suggested && { suggested: "1" }) })}`, { headers: webHeaders, cache: "no-store" }),
  scanDeviceSessions: (id: string) =>
    reqJSON<DeviceSessionPage>(`/api/v1/nodes/${encodeURIComponent(id)}/sessions`, { method: "POST", headers: webHeaders }),
  pairNode: (name: string, labels?: Record<string, string>) =>
    reqJSON<PairNodeResponse>("/api/v1/nodes/pair", {
      method: "POST",
      body: JSON.stringify({ name, labels: labels ?? {} }),
    }),
  createPairingToken: (node_name: string, node_id: string, ttl_seconds: number, replace: boolean) =>
    reqJSON<CreatePairingTokenResponse>("/api/v1/nodes/pair/tokens", {
      method: "POST",
      body: JSON.stringify({ node_name, node_id, ttl_seconds, replace }),
    }),
  updateNode: (id: string, body: { name?: string; labels?: Record<string, string>; turns?: number; auto_turns?: true }) =>
    reqJSON<NodeInfo>(`/api/v1/nodes/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(body),
    }),
  deleteNode: (id: string, force = false) =>
    reqJSON<{ deleted: string }>(
      `/api/v1/nodes/${encodeURIComponent(id)}${force ? "?force=true" : ""}`,
      { method: "DELETE" },
    ),
  refreshNodeCatalog: (nodeId: string) =>
    reqJSON<NodeInfo>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/refresh-catalog`, { method: "POST" }),
  tiers: () => reqJSON<TiersResponse>("/api/v1/tiers"),
  editModels: (edit: { tier: string; purpose: "daily" | "light" | "exceptions"; before?: ModelCandidate; choice?: ModelCandidate; desk_tier?: string; executor_models?: Record<string, string> }) =>
    reqJSON<{ tiers: ModelTier[] }>("/api/v1/tiers/choices", { method: "PATCH", body: JSON.stringify(edit) }),
  updateTier: (id: string, tier: ModelTier) =>
    reqJSON<{ tiers: ModelTier[] }>(`/api/v1/tiers/${encodeURIComponent(id)}`, {
      method: "PUT",
      body: JSON.stringify(tier),
    }),
  /** topic 是只看哪一件，写那件事里任何一条对话的编号。 */
  timeline: (topic: string, before: string, signal?: AbortSignal) =>
    reqJSON<TimelinePage>(`/api/v1/timeline?${new URLSearchParams({ limit: "60", ...(topic && { topic }), ...(before && { before }) })}`, { headers: webHeaders, cache: "no-store", signal }),
  timelineRow: (id: string, signal?: AbortSignal) =>
    reqJSON<TimelineWhole>(`/api/v1/timeline/${encodeURIComponent(id)}`, { headers: webHeaders, cache: "no-store", signal }),
  /** 本人看到了最下面这一行。 */
  timelineSeen: (id: string) =>
    reqJSON<unknown>("/api/v1/timeline/seen", { method: "POST", headers: webHeaders, body: JSON.stringify({ id }) }),
  threads: () => reqJSON<{ threads: ThreadInfo[] | null }>("/api/v1/threads", { headers: webHeaders }).then((r) => r.threads ?? []),
  threadPage: ({ q = "", node = "", archived, groups, pinned }: ThreadFilter, limit: number, before: string, signal?: AbortSignal) =>
    reqJSON<ThreadPage>(`/api/v1/threads?${new URLSearchParams({ limit: String(limit), before, q, node, archived: archived ? "1" : "", groups: groups ?? "", ...(pinned && { pinned: "1" }) })}`, { headers: webHeaders, signal }),
  layout: () => reqJSON<PageLayout>("/api/v1/settings/layout", { headers: webHeaders }),
  /** 只写变了的那几样，别的不动。 */
  saveLayout: (change: PageLayout) => reqJSON<PageLayout>("/api/v1/settings/layout", { method: "PUT", headers: webHeaders, body: JSON.stringify(change) }),
  changeThread: (id: string, change: { title?: string; archived?: boolean; settle?: "complete" | "shelve" | "split"; input?: string; remainder_id?: string; remainder_version?: string; same?: { thread_id: string; remainder_id: string; remainder_version: string }[] }) =>
    reqJSON<object>(`/api/v1/threads/${encodeURIComponent(id)}`, { method: "PATCH", headers: webHeaders, body: JSON.stringify(change) }),
  pinThread: (id: string, on: boolean) => reqJSON<{ pinned: boolean }>(`/api/v1/threads/${encodeURIComponent(id)}/pin`, { method: on ? "PUT" : "DELETE", headers: webHeaders }),
  /** 只改列在哪个项目下面，空的就是不归项目。 */
  fileInProject: (id: string, project: string) => reqJSON<{ was: WasFiled[] }>(`/api/v1/threads/${encodeURIComponent(id)}/project`, { method: "PUT", headers: webHeaders, body: JSON.stringify({ project }) }),
  /** was 是归的时候给的，每条都回到原来的地方。 */
  fileBack: (id: string, was: WasFiled[]) => reqJSON<{ was: WasFiled[] }>(`/api/v1/threads/${encodeURIComponent(id)}/project`, { method: "PUT", headers: webHeaders, body: JSON.stringify({ back: was }) }),
  /** 归属的编号都可以是话题的，也可以是里面任何一条对话的。 */
  fileThread: (id: string, into: string) => reqJSON<Regrouped>(`/api/v1/threads/${encodeURIComponent(id)}/topic`, { method: "PUT", headers: webHeaders, body: JSON.stringify({ with: into }) }),
  dismissTopic: (id: string, target: string) => reqJSON<{ dismissed: boolean }>(`/api/v1/threads/${encodeURIComponent(id)}/topic?advice=${encodeURIComponent(target)}`, { method: "DELETE", headers: webHeaders }),
  splitThread: (id: string) => reqJSON<Regrouped>(`/api/v1/threads/${encodeURIComponent(id)}/topic`, { method: "DELETE", headers: webHeaders }),
  mergeTopic: (id: string, into: string) => reqJSON<Regrouped>(`/api/v1/topics/${encodeURIComponent(id)}/merge`, { method: "POST", headers: webHeaders, body: JSON.stringify({ into }) }),
  undoRegroup: (change: string) => reqJSON<Regrouped>(`/api/v1/topics/changes/${encodeURIComponent(change)}/undo`, { method: "POST", headers: webHeaders }),
  threadDetail: (id: string, reply = "", signal?: AbortSignal) =>
    reqJSON<{
      thread: ThreadInfo;
      unread_reply?: string;
      topic?: Topic;
      project?: ThreadInfo["project"];
      no_matter?: boolean;
      /** 归档了的还能打开看，再说一句就回来 */
      archived?: boolean;
      pinned_at?: string;
      /** 没归成项目时最像的几个，最像的在前。归了或说了不归，就没有。 */
      project_guesses?: { id: string; name: string }[];
      messages: MessageInfo[] | null;
      /** By message ID. */
      stops?: Record<string, Stopping>;
      followups?: WaitingWords[];
      /** While waiting for approval the owner can still change their mind. */
      hears_now?: boolean;
      /** Messages left out before and after the ones above. */
      older_messages?: boolean;
      newer_messages?: boolean;
      session: SessionInfo | null;
      /** What the next words here work with. */
      permission_mode: PermissionMode;
      permission_actual?: TierInEffect | null;
      approvals: ApprovalInfo[] | null;
      /** All that was ever asked here, the first one first. */
      choices?: OwnerChoice[];
      /** What it has made, the latest first. */
      products?: Product[];
      /** What the executor says while the model does not answer and is asked again. */
      asking_again?: string;
      /** Why nothing can be said here, for a conversation with a group. */
      read_only?: string;
      live_draft?: string;
      live_draft_id?: string;
      live_draft_revision?: number;
      live_draft_at?: string;
      current_input?: string;
      cuts?: DraftCuts;
      reply_inputs?: Record<string, string>;
      /** The handover below, as an answer about the progress puts it. */
      coverage?: string;
      handover?: Handover;
      flows?: WorkFlow[];
      /** The conversation this one was opened from. */
      desk_task?: { message: string; title: string; source?: string; reply?: string };
      came_from?: { id: string; title: string };
      /** What was said before it was branched off there. */
      branch?: BranchView;
      stop_note?: string;
      /** Where the turn that has not ended is, as in ProgressItem. */
      where?: { state: string; text: string; last?: { at: string; kind?: string; text?: string } } | null;
      /** Where its device put a conversation that is about no directory. */
      work_dir?: string;
      routes?: Record<string, RouteRecord>;
      tool_runs?: ToolRunSummary[] | null;
      /** All it still has, the latest one first. */
      copies?: CopyInfo[] | null;
      directory_wait?: DirectoryWaitInfo;
      goal?: ThreadGoal;
      session_usage?: SessionUsageSummary | null;
      /** Only on the owner's page: how its device can be connected to. Empty while that is away. */
      ways?: Ways;
    }>(`/api/v1/threads/${encodeURIComponent(id)}?${reply ? "reply="+encodeURIComponent(reply)+"&" : ""}steps=brief`, { headers: webHeaders, cache: "no-store", signal }),
  /** 一步的全部内容。 */
  step: (id: string, signal?: AbortSignal) => reqJSON<ToolRunSummary>(`/api/v1/steps/${encodeURIComponent(id)}`, { headers: webHeaders, cache: "no-store", signal }),
  /** 从一条回答分出新对话之前要看的：前面的内容，和它接着用什么做。 */
  branch: (answer: string, signal?: AbortSignal) =>
    reqJSON<{ branch: BranchView; session: SessionInfo; work_dir?: string; permission_mode: PermissionMode }>(`/api/v1/branches/${encodeURIComponent(answer)}`, { headers: webHeaders, cache: "no-store", signal }),
  resendWords: (id: string, auto?: boolean) => reqJSON<unknown>(`/api/v1/followups/${encodeURIComponent(id)}/resend${auto ? "?mode=auto" : ""}`, { method: "POST", headers: webHeaders }),
  stopNext: (id: string, turn: string) => reqJSON<unknown>(`/api/v1/followups/${encodeURIComponent(id)}/stop-next/${encodeURIComponent(turn)}`, { method: "POST", headers: webHeaders }),
  sayNow: (id: string) => reqJSON<unknown>(`/api/v1/followups/${encodeURIComponent(id)}/now`, { method: "POST", headers: webHeaders }),
  sayApart: (id: string) => reqJSON<SendChatResult>(`/api/v1/followups/${encodeURIComponent(id)}/apart`, { method: "POST", headers: webHeaders }),
  dropWords: (id: string) => reqJSON<unknown>(`/api/v1/followups/${encodeURIComponent(id)}`, { method: "DELETE", headers: webHeaders }),
  worktreeDiff: (sessionId: string, of: "all" | "turn" = "all") =>
    reqJSON<WorktreeDiffResponse>(`/api/v1/sessions/${encodeURIComponent(sessionId)}/worktree/diff?of=${of}`),
  worktreeMerge: (sessionId: string, keep: boolean, agreed?: string) =>
    reqJSON<WorktreeMergeResponse>(`/api/v1/sessions/${encodeURIComponent(sessionId)}/worktree/merge`, {
      method: "POST",
      body: JSON.stringify({ keep, agreed }),
    }),
  worktreeClean: (sessionId: string, force: boolean, agreed?: string) =>
    reqJSON<WorktreeCleanResponse>(`/api/v1/sessions/${encodeURIComponent(sessionId)}/worktree/clean`, {
      method: "POST",
      body: JSON.stringify({ force, agreed }),
    }),
  undoPlan: (sessionId: string) => reqJSON<UndoTurnResponse>(`/api/v1/sessions/${encodeURIComponent(sessionId)}/undo`),
  undoTurn: (sessionId: string, turn: string) =>
    reqJSON<UndoTurnResponse>(`/api/v1/sessions/${encodeURIComponent(sessionId)}/undo`, { method: "POST", body: JSON.stringify({ turn }) }),
  sendChat: (body: SendChatPayload) => say("/api/v1/chat/send", body),
  /** 按编号问一句话送到没有。没送到是 404；还在问归哪条时，thread_id 是空的。 */
  whereSaid: (number: string) => reqJSON<{ thread_id: string }>("/api/v1/chat/said/" + number, soon()),
  intakeSend: (body: SendChatPayload) => say("/api/v1/intake/send", body),
  desk: () => reqJSON<FrontDesk>("/api/v1/desk", { headers: webHeaders }),
  switchDesk: (on: boolean) => reqJSON<FrontDesk>("/api/v1/desk", { method: "PUT", headers: webHeaders, body: JSON.stringify({ on }) }),
  dismissDesk: (id: string) => reqJSON<{ status: string }>(`/api/v1/desk/events/${encodeURIComponent(id)}`, { method: "DELETE", headers: webHeaders }),
  classifier: () => reqJSON<ClassifierConfig>("/api/v1/classifier"),
  updateClassifier: (body: Pick<ClassifierConfig, "on" | "candidates" | "topic_mode" | "desk_sort"> & { keys?: Record<string, string> }) =>
    reqJSON<ClassifierConfig>("/api/v1/classifier", { method: "PUT", headers: webHeaders, body: JSON.stringify(body) }),
  tryClassifier: (id: string, topics = false) =>
    reqJSON<ClassifierConfig>(`/api/v1/classifier/${encodeURIComponent(id)}/try${topics ? "?topics=1" : ""}`, { method: "POST", headers: webHeaders }),
  pickChoice: (id: string, option: number) =>
    reqJSON<{ choice: OwnerChoice; held: boolean; status_text: string }>(`/api/v1/choices/${encodeURIComponent(id)}/pick`, { method: "POST", headers: webHeaders, body: JSON.stringify({ option }) }),
  dismissChoice: (id: string) => reqJSON<{ choice: OwnerChoice }>(`/api/v1/choices/${encodeURIComponent(id)}/dismiss`, { method: "POST", headers: webHeaders }),
  routeQuestions: () => reqJSON<RouteQuestion[]>("/api/v1/routes/waiting", { headers: webHeaders }),
  /** choice 留空就是这句不发了。 */
  pickRoute: (id: string, choice: string, revision?: number, edit?: { part: number; to: string }) =>
    reqJSON<SendChatResult>(`/api/v1/routes/${encodeURIComponent(id)}/pick`, { method: "POST", headers: webHeaders, body: JSON.stringify({ choice, revision, ...edit }) }),
  /** 这句之后，本人在同一条对话里接着说的。 */
  saidAfter: (id: string) => reqJSON<{ id: string; text: string }[]>(`/api/v1/routes/${encodeURIComponent(id)}/after`, { headers: webHeaders }),
  /** threadId 留空就是另开一条；withThem 是跟着一起挪走的后面几句。 */
  moveRoute: (id: string, threadId: string, withThem: string[]) =>
    reqJSON<SendChatResult>(`/api/v1/routes/${encodeURIComponent(id)}/move`, { method: "POST", headers: webHeaders, body: JSON.stringify({ thread_id: threadId, with: withThem }) }),
  /** 每台设备上开着的终端。设备不在线的也列着，它们在那边还跑着。 */
  terminals: () => reqJSON<TerminalThere[]>("/api/v1/terminals", { headers: webHeaders, cache: "no-store" }),
  /** 在一台设备上，或者在一条对话干活的目录里，新开一个。 */
  openTerminal: (at: { node: string } | { thread: string }, size: TerminalSize) =>
    reqJSON<TerminalTicket>("/api/v1/terminals", { method: "POST", headers: webHeaders, body: JSON.stringify({ ...at, ...size }) }),
  /** 接回开着的那个，它没了是 410，不会另开。 */
  enterTerminal: (id: string, node?: string) =>
    reqJSON<TerminalTicket>(`/api/v1/terminals/${encodeURIComponent(id)}/open`, { method: "POST", headers: webHeaders, body: JSON.stringify({ node }) }),
  nameTerminal: (id: string, name: string) => reqJSON<TerminalThere>(`/api/v1/terminals/${encodeURIComponent(id)}`, { method: "PUT", headers: webHeaders, body: JSON.stringify({ name }) }),
  /** 在终端里接着这条对话。stopping 是这一轮还没停好，过一会儿再问。 */
  takeOver: (threadId: string, size: TerminalSize) =>
    reqJSON<Partial<TerminalTicket> & { stopping?: boolean }>(`/api/v1/threads/${encodeURIComponent(threadId)}/takeover`, { method: "POST", headers: webHeaders, body: JSON.stringify(size) }),
  /** at 是 threads/编号 或者 devices/编号：看一条对话的那几页，还是这台设备自己的。 */
  openBrowser: (at: string) => reqJSON<{ ticket: string }>(`/api/v1/${at}/browser`, { method: "POST", headers: webHeaders }),
  openDesktop: (device: string) => reqJSON<{ ticket: string }>(`/api/v1/nodes/${encodeURIComponent(device)}/desktop`, { method: "POST", headers: webHeaders }),
  /** 打开或者关掉；ask 是让那边的系统弹出来问。什么都不给就只看看现在怎样。 */
  setDesktop: (device: string, body: { open?: boolean; ask?: boolean } = {}) =>
    reqJSON<DesktopStanding>(`/api/v1/nodes/${encodeURIComponent(device)}/desktop/setup`, { method: "POST", headers: webHeaders, body: JSON.stringify(body) }),
  /** 那台设备的系统允许了 Alex 什么。ask 会在那台设备的屏幕上打开系统设置；不给就只看看。 */
  consents: (device: string, ask?: Consent["name"]) =>
    reqJSON<Consents>(`/api/v1/nodes/${encodeURIComponent(device)}/consents`, { method: "POST", headers: webHeaders, body: JSON.stringify({ ask }) }),
  browserSources: (device: string) => reqJSON<BrowserSource[] | null>(`/api/v1/devices/${encodeURIComponent(device)}/browser/sources`, { headers: webHeaders }).then((it) => it ?? []),
  browserSites: (device: string, source: string) =>
    reqJSON<BrowserSite[] | null>(`/api/v1/devices/${encodeURIComponent(device)}/browser/sites?source=${encodeURIComponent(source)}`, { headers: webHeaders }).then((it) => it ?? []),
  importBrowser: (at: string, from: string, want: BrowserWant) =>
    reqJSON<BrowserBrought>(`/api/v1/${at}/browser/import`, { method: "POST", headers: webHeaders, body: JSON.stringify({ from, want }) }),
  endTerminal: (id: string) => reqJSON<unknown>(`/api/v1/terminals/${encodeURIComponent(id)}/end`, { method: "POST", headers: webHeaders }),
  detachSession: (sessionId: string, reason?: string) =>
    reqJSON<SessionInfo>(`/api/v1/sessions/${encodeURIComponent(sessionId)}/detach`, {
      method: "POST",
      body: JSON.stringify({ reason: reason ?? "owner took over CLI" }),
    }),
  detachThread: (threadId: string, reason?: string) =>
    reqJSON<SessionInfo>(`/api/v1/threads/${encodeURIComponent(threadId)}/detach`, {
      method: "POST",
      body: JSON.stringify({ reason: reason ?? "owner took over CLI" }),
    }),
  handBack: (sessionId: string) =>
    reqJSON<SessionInfo>(`/api/v1/sessions/${encodeURIComponent(sessionId)}/handback`, { method: "POST", body: "{}" }),
  triggers: () => reqJSON<{ triggers: TriggerInfo[] | null }>("/api/v1/triggers").then((r) => r.triggers ?? []),
  /** 照这个时间，下一次是什么时候。由 Hub 算，页面不另算一遍。 */
  nextRun: (kind: string, expr: string) =>
    reqJSON<{ next_run_at: string }>(`/api/v1/triggers/next?${new URLSearchParams({ kind, expr })}`).then((r) => r.next_run_at),
  triggersPaused: () => reqJSON<{ paused: boolean }>("/api/v1/triggers/paused").then((r) => r.paused),
  pauseTriggers: (paused: boolean) =>
    reqJSON<{ paused: boolean }>("/api/v1/triggers/paused", { method: "PUT", body: JSON.stringify({ paused }) }),
  createTrigger: (body: Partial<TriggerInfo>) =>
    reqJSON<TriggerInfo>("/api/v1/triggers", { method: "POST", body: JSON.stringify(body) }),
  updateTrigger: (id: string, body: Partial<TriggerInfo>) =>
    reqJSON<TriggerInfo>(`/api/v1/triggers/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(body) }),
  deleteTrigger: (id: string) =>
    reqJSON<{ deleted: string }>(`/api/v1/triggers/${encodeURIComponent(id)}`, { method: "DELETE" }),
  fireTrigger: (id: string) =>
    reqJSON<{ trigger: TriggerInfo; coalesced: boolean; again: boolean }>(`/api/v1/triggers/${encodeURIComponent(id)}/fire`, { method: "POST" }),
  resumeTrigger: (id: string) =>
    reqJSON<TriggerInfo>(`/api/v1/triggers/${encodeURIComponent(id)}/resume`, { method: "POST" }),
  feishuConfig: () => reqJSON<FeishuConfig>("/api/v1/channels/feishu/config"),
  updateFeishuConfig: (body: FeishuConfig & { app_secret?: string; start_now?: boolean }) =>
    reqJSON<FeishuConfig>("/api/v1/channels/feishu/config", { method: "PUT", body: JSON.stringify(body) }),
  unbindFeishu: () =>
    reqJSON<FeishuRuntimeStatus>("/api/v1/channels/feishu/config", { method: "DELETE" }),
  feishuStatus: () => reqJSON<FeishuRuntimeStatus>("/api/v1/channels/feishu/status"),
  startFeishu: () => reqJSON<FeishuRuntimeStatus>("/api/v1/channels/feishu/start", { method: "POST" }),
  stopFeishu: () => reqJSON<FeishuRuntimeStatus>("/api/v1/channels/feishu/stop", { method: "POST" }),
  startFeishuRegister: (body: { bot_name: string; brand: "feishu" | "lark" } | { again: true }) =>
    reqJSON<FeishuRegisterStartResponse>("/api/v1/channels/feishu/register/start", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  pollFeishuRegister: (sessionId: string) =>
    reqJSON<FeishuRegisterPollResponse>(`/api/v1/channels/feishu/register/${encodeURIComponent(sessionId)}`, { method: "POST" }),
  testFeishuConnection: (body?: { brand?: string; app_id?: string; app_secret?: string }) =>
    reqJSON<FeishuTestResponse>("/api/v1/channels/feishu/test", {
      method: "POST",
      body: JSON.stringify(body ?? {}),
    }),
  sendFeishuTestMessage: () =>
    reqJSON<{ sent: boolean }>("/api/v1/channels/feishu/test-message", { method: "POST" }),
  seenThread: (threadId: string, reply?: string) =>
    reqJSON<unknown>(`/api/v1/threads/${encodeURIComponent(threadId)}/seen${reply ? "?reply=" + encodeURIComponent(reply) : ""}`, { method: "POST", headers: webHeaders }),
  /** It does not go on by itself any more when its quota is back. */
  noNeed: (threadId: string, turn: string) =>
    reqJSON<{ text: string }>(`/api/v1/threads/${encodeURIComponent(threadId)}/wait/${encodeURIComponent(turn)}`, { method: "DELETE", headers: webHeaders, ...soon() }),
  interruptFlow: (root: string, flow: string) =>
    reqJSON<{ message: string }>(`/api/v1/threads/${encodeURIComponent(root)}/interrupt?flow=${encodeURIComponent(flow)}`, { method: "POST", headers: webHeaders }),
  useCopy: (threadId: string, command: string) =>
    reqJSON<{ accepted: boolean }>(`/api/v1/threads/${encodeURIComponent(threadId)}/use-copy?command=${encodeURIComponent(command)}`, { method: "POST", headers: webHeaders }),
  interruptThread: (threadId: string) =>
    reqJSON<{ message: string }>(`/api/v1/threads/${encodeURIComponent(threadId)}/interrupt`, {
      method: "POST",
      body: JSON.stringify({ reason: "web operator interrupt" }),
    }),
  changeHandover: (threadId: string, body: { action: "drop" | "take"; mission_id?: string; thread_id?: string; days?: number }) =>
    reqJSON<{ message: string }>(`/api/v1/threads/${encodeURIComponent(threadId)}/handover`, { method: "POST", headers: webHeaders, body: JSON.stringify(body) }),
  /** 新的在前。没有发版工具写过就是空的。 */
  publishing: () => reqJSON<{ items: PublishingItem[] }>("/api/v1/publishing", { headers: webHeaders, cache: "no-store" }),
  progress: () =>
    reqJSON<ProgressSnapshot>("/api/v1/progress", { headers: webHeaders, cache: "no-store" }).then((p) => ({ ...p, owner: inTurn(p.owner) })),
  results: (ask: ResultAsk) => reqJSON<ResultList>(`/api/v1/results?${new URLSearchParams(ask)}`, { headers: webHeaders, cache: "no-store" }),
  resultCount: () => reqJSON<{ count: number }>("/api/v1/results/count", { headers: webHeaders, cache: "no-store" }).then((r) => r.count),
  result: (id: string) => reqJSON<WorkResult>(`/api/v1/results/${encodeURIComponent(id)}`, { headers: webHeaders, cache: "no-store" }),
  changeResult: (id: string, change: { title?: string; closed?: "" | "done" | "dropped" }) =>
    reqJSON<unknown>(`/api/v1/results/${encodeURIComponent(id)}`, { method: "POST", headers: webHeaders, body: JSON.stringify(change), ...soon() }),
  productDiff: (id: string, file: string) => reqJSON<CommitFacts>(`/api/v1/products/${encodeURIComponent(id)}/diff?file=${encodeURIComponent(file)}`, { headers: webHeaders }),
  productFiles: (id: string) => reqJSON<CommitFacts>(`/api/v1/products/${encodeURIComponent(id)}/files`, { headers: webHeaders }),
  controlMission: (id:string,action:"wait"|"answer"|"cancel-wait",body: Record<string, unknown>) =>
    reqJSON<{mission_id:string;receipt:string}>(`/api/v1/missions/${encodeURIComponent(id)}/${action}`, {
      method:"POST",headers:webHeaders,body:JSON.stringify(body),
      // 登记等待要先到设备上核对，可以慢一些。
      ...(action !== "wait" && soon()),
    }),
  /** 没做完的那一轮已经看过了，不再列在“等你”里。之后再失败会重新出现。 */
  seen: (message_id: string) =>
    reqJSON<unknown>("/api/v1/progress/seen", { method: "POST", headers: webHeaders, body: JSON.stringify({ message_id }), ...soon() }),
  /** 本人定下来往群里发的话，发到了才算。 */
  answerAsk: (id: string, text: string) =>
    reqJSON<unknown>(`/api/v1/groups/asks/${encodeURIComponent(id)}/answer`, { method: "POST", headers: webHeaders, body: JSON.stringify({ text }) }),
  settleAsk: (id: string, how: "dismiss" | "retry") =>
    reqJSON<unknown>(`/api/v1/groups/asks/${encodeURIComponent(id)}/${how}`, { method: "POST", headers: webHeaders, ...soon() }),
  missions: () => api.missionPage("", "").then((r) => r.missions ?? []),
  /** q is looked for in titles, goals and numbers. */
  missionPage: (q: string, before: string, signal?: AbortSignal) =>
    reqJSON<MissionPage>("/api/v1/missions" + (q || before ? "?" + new URLSearchParams({ q, before }) : ""), { signal }),
  browseProject: (node_id: string, path: string, filter: string, hidden: boolean, offset: number,signal: AbortSignal) =>
    reqJSON<DirectoryListing>("/api/v1/projects/browse", {
      method: "POST", headers: webHeaders, signal,
      body: JSON.stringify({node_id,path,filter,hidden,offset}),
    }),
  openDirectories: (node_id: string, path: string, everything: boolean) =>
    reqJSON<DirectoryListing>("/api/v1/projects/browse", { method: "POST", headers: webHeaders, body: JSON.stringify({ node_id, path, everything }) }),
  projectFolder: (node_id: string, path: string) =>
    reqJSON<DirectoryListing>("/api/v1/projects/browse", { method: "POST", headers: webHeaders, body: JSON.stringify({ node_id, path, inspect_only: true }) }),
  projectPolicies: () => reqJSON<ProjectPolicy[]|null>("/api/v1/projects/policy", { headers: webHeaders }).then((r) => r ?? []),
  saveProjectPolicy: (project_id: string, policy: Omit<ProjectPolicy, "ID"> | null) =>
    reqJSON<unknown>("/api/v1/projects/policy", { method: "PUT", headers: webHeaders, body: JSON.stringify(policy ? { project_id, policy } : { project_id, disable: true }) }),
  saveHandIn: (project_id: string, { to, how }: HandIn) =>
    reqJSON<unknown>("/api/v1/projects/hand-in", { method: "PUT", headers: webHeaders, body: JSON.stringify({ project_id, to, how }) }),
  projectSpares: (id: string) => reqJSON<ProjectSpares>("/api/v1/projects/spares?project=" + encodeURIComponent(id), { headers: webHeaders, cache: "no-store" }),
  saveProjectSpares: (project_id: string, repository_id: string, nodes: string[], branch: string) =>
    reqJSON<ProjectSpares>("/api/v1/projects/spares", { method: "PUT", headers: webHeaders, body: JSON.stringify({ project_id, repository_id, nodes, branch }) }),
  projects: () => reqJSON<Project[]>("/api/v1/projects", { headers: webHeaders }),
  deleteProject: (id: string) => reqJSON<{ id: string }>("/api/v1/projects?id=" + encodeURIComponent(id), { method: "DELETE", headers: webHeaders }),
  filing: () => reqJSON<Filing>("/api/v1/projects/filing", { headers: webHeaders, cache: "no-store" }),
  /** 把 from 整个并进 into，from 就没有了。 */
  mergeProject: (from: string, into: string) => reqJSON<{ id: string }>("/api/v1/projects/merge", { method: "POST", headers: webHeaders, body: JSON.stringify({ from, into }) }),
  /** 这个项目的那句结果看过了，不写项目就是全部；back 是一起撤回的那几条。 */
  answerProjectSuggestion: (suggestion: string, name?: string) => reqJSON<{ id: string }>("/api/v1/projects/filing", { method: "POST", headers: webHeaders, body: JSON.stringify({ suggestion, name }) }),
  closeFiling: (project: string, back: string[]) => reqJSON<{ back: number }>("/api/v1/projects/filing", { method: "POST", headers: webHeaders, body: JSON.stringify({ project, back }) }),
  editProject: (p: Pick<Project, "id" | "revision" | "name" | "description">) =>
    reqJSON<{ id: string }>("/api/v1/projects", { method: "POST", headers: webHeaders, body: JSON.stringify({ edit: p }) }),
  saveProject: (p: Omit<Project,"mission_ids">&{repository_ids?:string[];map_revision?:number;make?:{node_id:string;path:string;git:boolean;reuse:boolean}}) =>
    reqJSON<{ id: string }>("/api/v1/projects", { method: "POST", headers: webHeaders, body: JSON.stringify(p) }),
  steerPursuit: (id: string, to: { action: "pause" | "resume" | "every"; every?: number; thread_id?: string }) =>
    reqJSON<{ pursuit?: Pursuit }>(`/api/v1/missions/${encodeURIComponent(id)}/pursuit`, { method: "POST", headers: webHeaders, body: JSON.stringify(to) }),
  missionDetail: (id: string) => reqJSON<MissionDetail>(`/api/v1/missions/${encodeURIComponent(id)}`, { headers: webHeaders }),
  createMission: (title: string, goal: string, milestones: string[]=[], project_id="", thread_id="") =>
    reqJSON<{ mission: MissionInfo; revision: MissionRevision }>("/api/v1/missions", {
      method: "POST", headers: webHeaders, body: JSON.stringify({ title, goal, milestones, project_id, thread_id }),
    }),
  linkMission: (id:string, thread_id:string) =>
    reqJSON<{thread_id:string}>(`/api/v1/missions/${encodeURIComponent(id)}/threads`, {
      method:"POST", headers:webHeaders, body:JSON.stringify({thread_id}),
    }),
  changeMission: (id:string, revision:number, data:{project_id?:string; checked?:number[]; action?:string; leave?:string; result_id?:string; expected_checked?:number[]; expected_input?:string; expected_wait?:string}) =>
    reqJSON<{mission_id:string}>(`/api/v1/missions/${encodeURIComponent(id)}/workspace`, {
      method:"POST", headers:webHeaders, body:JSON.stringify({revision,...data}), ...soon(),
    }),
  reviewMissionRun: (id:string,item:string) =>
    reqJSON<{item_id:string}>(`/api/v1/missions/${encodeURIComponent(id)}/review/${encodeURIComponent(item)}`, {
      method:"POST",headers:webHeaders,body:"{}",
    }),
  instructMission: (id:string, data:{request_id:string;instruction:string; thread_id?:string; node?:string; cwd?:string; tier?:string; resume?:boolean; revision?:number; result_id?:string; failed?:number[]; retry_of?:string}) =>
    reqJSON<{dispatched:boolean; item:{id:string;thread_id?:string;request_id?:string;instruction:string;failed?:number[];result_id?:string;status:string;error?:string};send_result?:SendChatResult}>(`/api/v1/missions/${encodeURIComponent(id)}/instruct`, {
      method:"POST", headers:webHeaders, body:JSON.stringify(data),
    }),
  reviseMission: (id: string, goal: string, reason: string, milestones: string[]=[], constraints:string[]=[]) =>
    reqJSON<{ mission: MissionInfo; revision: MissionRevision }>(`/api/v1/missions/${encodeURIComponent(id)}/revise`, {
      method: "POST", headers:webHeaders, body: JSON.stringify({ goal, reason, milestones,constraints }),
    }),
  approvals: (status = "pending") =>
    reqJSON<{ approvals: ApprovalInfo[] | null }>(`/api/v1/approvals?status=${encodeURIComponent(status)}`).then((r) => r.approvals ?? []),
  resolveApproval: (id: string, approved: boolean) =>
    reqJSON<{ approval_id: string; approved: boolean; saved: string }>(`/api/v1/approvals/${encodeURIComponent(id)}/resolve`, {
      method: "POST",
      body: JSON.stringify({ approved, resolver: "owner-web" }),
      ...soon(),
    }).catch((e: Error) => {
      throw noReply(e) ? new HubError(t`没收到回音，请看它还在不在等批准`, 0) : e;
    }),
  telemetry: () => reqJSON<TelemetrySummary>("/api/v1/telemetry"),
  telemetryUsage: (range: "24h" | "7d" | "30d" | "90d" = "7d", origin = "") =>
    reqJSON<TelemetryUsageReport>(`/api/v1/telemetry/usage?range=${encodeURIComponent(range)}${origin ? "&begun_by=" + encodeURIComponent(origin) : ""}`, { headers: webHeaders }),
  usageOfDay: () => reqJSON<{ by_harness: HarnessUsage[] }>("/api/v1/telemetry/day"),
  quotas: () => reqJSON<{ harness: string; told: QuotaTold[] }[]>("/api/v1/telemetry/quotas"),
  capabilities: () =>
    reqJSON<{ capabilities: HarnessCapabilityMatrix[] }>("/api/v1/capabilities").then(
      (r) => r.capabilities ?? [],
    ),
  budget: () => reqJSON<BudgetStatus>("/api/v1/budget"),
  updateBudget: (body: { daily_cost_limit_usd: number; max_consecutive_usage_unknown: number }) =>
    reqJSON<BudgetStatus>("/api/v1/budget", { method: "PATCH", body: JSON.stringify(body) }),
  resumeBudget: () => reqJSON<BudgetStatus>("/api/v1/budget/resume", { method: "POST" }),
  patrolReview: () => reqJSON<PatrolReview>("/api/v1/rsi/proposals?review=1", { headers: webHeaders, cache: "no-store" }),
  reviewFinding: (body: { action: "acknowledge" | "restore" | "record"; id: string; version: string }) =>
    reqJSON<{ mission_id: string }>("/api/v1/rsi/review", { method: "POST", headers: webHeaders, body: JSON.stringify(body) }),
  rsiProposals: () =>
    reqJSON<{ proposals: RSIProposal[] }>("/api/v1/rsi/proposals").then((r) => r.proposals),
  runRSIPatrol: () =>
    reqJSON<{ created: RSIProposal[] }>("/api/v1/rsi/patrol", { method: "POST" }).then((r) => r.created),
  litestreamStatus: () => reqJSON<LitestreamStatus>("/api/v1/backup/litestream/status"),
  saveLitestreamConfig: (body: Record<string, unknown>) =>
    reqJSON<LitestreamStatus>("/api/v1/backup/litestream/config", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  assetInlineUrl: (id: string) => `/api/v1/assets/${encodeURIComponent(id)}?inline=1`,
  assetDownloadUrl: (id: string) => `/api/v1/assets/${encodeURIComponent(id)}`,
  uploadAsset: async (file: File): Promise<AssetMeta> => {
    const fd = new FormData();
    fd.append("file", file);
    const res = await hubRequest("/api/v1/assets", { method: "POST", body: fd });
    if (!res.ok) throw await refused(res);
    return (await res.json()) as AssetMeta;
  },
  search: (q: string, signal?: AbortSignal) =>
    reqJSON<{ hits: MessageHit[] | null }>(`/api/v1/search?q=${encodeURIComponent(q)}`,{headers:webHeaders,cache:"no-store",signal}).then((r) => r.hits ?? []),
};
