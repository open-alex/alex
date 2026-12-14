import type { components, operations } from "./schema.gen";

export type HealthResponse = components["schemas"]["HealthResponse"];
export type LoginResponse = components["schemas"]["LoginResponse"];
export type SessionInfoResponse = components["schemas"]["SessionInfoResponse"];
export type AccessTokenDTO = components["schemas"]["AccessTokenDTO"];
export type CreateAccessTokenRequest = components["schemas"]["CreateAccessTokenRequest"];
export type CreateAccessTokenResponse = components["schemas"]["CreateAccessTokenResponse"];
export type RevokeAccessTokenResponse = components["schemas"]["RevokeAccessTokenResponse"];
export type SessionDTO = components["schemas"]["SessionDTO"];
export type RevokeAllSessionsResponse = components["schemas"]["RevokeAllSessionsResponse"];
export type ChannelFieldSpecDTO = components["schemas"]["ChannelFieldSpecDTO"];
export type ChannelPluginDTO = components["schemas"]["ChannelPluginDTO"];
export type ChannelInstanceDTO = components["schemas"]["ChannelInstanceDTO"];
export type AssistantWhitelistDTO = components["schemas"]["AssistantWhitelistDTO"];
export type AssistantCatalogDocDTO = components["schemas"]["AssistantCatalogDocDTO"];
export type AssistantCatalogToolDTO = components["schemas"]["AssistantCatalogToolDTO"];
export type AssistantWhitelistCatalogDTO = components["schemas"]["AssistantWhitelistCatalogDTO"];
export type GeneratedAssistantConfigDTO = components["schemas"]["GeneratedAssistantConfigDTO"];
export type ChannelExternalAuditDTO = components["schemas"]["ChannelExternalAuditDTO"];
export type ListExternalAuditsResponse = components["schemas"]["ListExternalAuditsResponse"];
export type CreateChannelInstanceRequest = components["schemas"]["CreateChannelInstanceRequest"];
export type CreateChannelInstanceResponse = components["schemas"]["CreateChannelInstanceResponse"];
export type UpdateChannelInstanceRequest = components["schemas"]["UpdateChannelInstanceRequest"];
export type ChannelTestResultDTO = components["schemas"]["ChannelTestResultDTO"];
export type ChannelWizardSessionDTO = components["schemas"]["ChannelWizardSessionDTO"];
export type PollChannelWizardRequest = components["schemas"]["PollChannelWizardRequest"];
export type ChannelWizardPollResponse = components["schemas"]["ChannelWizardPollResponse"];
export type HubSettingsDTO = components["schemas"]["HubSettingsDTO"];
export type UpdateHubSettingsRequest = components["schemas"]["UpdateHubSettingsRequest"];
export type StatusResponse = components["schemas"]["StatusResponse"];
export type HarnessDescriptorDTO = components["schemas"]["HarnessDescriptorDTO"];
export type HarnessHealthDTO = components["schemas"]["HarnessHealthDTO"];
export type NodeDTO = components["schemas"]["NodeDTO"];
export type UpdateNodeRequest = components["schemas"]["UpdateNodeRequest"];
export type CreatePairingTokenResponse = components["schemas"]["CreatePairingTokenResponse"];
export type MatterDTO = components["schemas"]["MatterDTO"];
export type ThreadDTO = components["schemas"]["ThreadDTO"];
export type TurnDTO = components["schemas"]["TurnDTO"];
export type ThreadInboxItemDTO = components["schemas"]["ThreadInboxItemDTO"];
export type InputAttachmentDTO = components["schemas"]["InputAttachmentDTO"];
export type TranscriptMetaDTO = components["schemas"]["TranscriptMetaDTO"];
export type ChannelMaskDTO = components["schemas"]["ChannelMaskDTO"];
export type CreateChannelMaskRequest = components["schemas"]["CreateChannelMaskRequest"];
export type UpdateChannelMaskRequest = components["schemas"]["UpdateChannelMaskRequest"];
export type CapabilityCandidateDTO = components["schemas"]["CapabilityCandidateDTO"];
export type CapabilityProfileDTO = components["schemas"]["CapabilityProfileDTO"];
export type CreateCapabilityProfileRequest = components["schemas"]["CreateCapabilityProfileRequest"];
export type UpdateCapabilityProfileRequest = components["schemas"]["UpdateCapabilityProfileRequest"];
export type ModelIntelDTO = components["schemas"]["ModelIntelDTO"];
export type LocalModelStatsDTO = components["schemas"]["LocalModelStatsDTO"];
export type ModelCatalogResponse = components["schemas"]["ModelCatalogResponse"];
export type StarterCapabilityRecommendationDTO =
  components["schemas"]["StarterCapabilityRecommendationDTO"];
export type SimulateScheduleRequest = components["schemas"]["SimulateScheduleRequest"];
export type SimulateScheduleResponse = components["schemas"]["SimulateScheduleResponse"];
export type JointCandidateDecisionDTO = components["schemas"]["JointCandidateDecisionDTO"];
export type ScheduledTimerDTO = components["schemas"]["ScheduledTimerDTO"];
export type ScheduleWakeupRequest = components["schemas"]["ScheduleWakeupRequest"];
export type ChannelBindingPrefsDTO = components["schemas"]["ChannelBindingPrefsDTO"];
export type ChannelBindingDTO = components["schemas"]["ChannelBindingDTO"];
export type ThreadDetailResponse = components["schemas"]["ThreadDetailResponse"];
export type CreateThreadRequest = components["schemas"]["CreateThreadRequest"];
export type UpdateThreadRequest = components["schemas"]["UpdateThreadRequest"];
export type SendThreadTurnRequest = components["schemas"]["SendThreadTurnRequest"];
export type SendThreadTurnResponse = components["schemas"]["SendThreadTurnResponse"];
export type PromoteThreadRequest = components["schemas"]["PromoteThreadRequest"];
export type PromoteThreadResponse = components["schemas"]["PromoteThreadResponse"];
export type MoveMatterRequest = components["schemas"]["MoveMatterRequest"];
export type ContextPackDTO = components["schemas"]["ContextPackDTO"];
export type UpdateContextPackRequest = components["schemas"]["UpdateContextPackRequest"];
export type DirectiveDTO = components["schemas"]["DirectiveDTO"];
export type PitfallDTO = components["schemas"]["PitfallDTO"];
export type StepDTO = components["schemas"]["StepDTO"];
export type RunDTO = components["schemas"]["RunDTO"];
export type GateDTO = components["schemas"]["GateDTO"];
export type GateOptionDTO = components["schemas"]["GateOptionDTO"];
export type DeferGateRequest = components["schemas"]["DeferGateRequest"];
export type LiveWorkSummaryDTO = components["schemas"]["LiveWorkSummaryDTO"];
export type LiveWorkGoalDTO = components["schemas"]["LiveWorkGoalDTO"];
export type LiveWorkDecisionDTO = components["schemas"]["LiveWorkDecisionDTO"];
export type LiveWorkItemDTO = components["schemas"]["LiveWorkItemDTO"];
export type EventDTO = components["schemas"]["EventDTO"];
export type MatterDetailResponse = components["schemas"]["MatterDetailResponse"];
export type CreateMatterRequest = components["schemas"]["CreateMatterRequest"];
export type DispatchRunRequest = components["schemas"]["DispatchRunRequest"];
export type PlanStepsRequest = components["schemas"]["PlanStepsRequest"];
export type PlanStepsResponse = components["schemas"]["PlanStepsResponse"];
export type PlannedStepSpec = components["schemas"]["PlannedStepSpec"];
export type MergeMatterRequest = components["schemas"]["MergeMatterRequest"];
export type MergeMatterResponse = components["schemas"]["MergeMatterResponse"];
export type InspectRunResponse = components["schemas"]["InspectRunResponse"];
export type RollbackRunResponse = components["schemas"]["RollbackRunResponse"];
export type IngestEventRequest = components["schemas"]["IngestEventRequest"];
export type BrainDocDTO = components["schemas"]["BrainDocDTO"];
export type WriteBrainDocRequest = components["schemas"]["WriteBrainDocRequest"];
export type QuotaBucketDTO = components["schemas"]["QuotaBucketDTO"];
export type QuotaGroupDTO = components["schemas"]["QuotaGroupDTO"];
export type NodeSubscriptionQuotaDTO = components["schemas"]["NodeSubscriptionQuotaDTO"];
export type UsageTotalsDTO = components["schemas"]["UsageTotalsDTO"];
export type UsageDailyPointDTO = components["schemas"]["UsageDailyPointDTO"];
export type UsageBreakdownItemDTO = components["schemas"]["UsageBreakdownItemDTO"];
export type UsageSummaryResponse = components["schemas"]["UsageSummaryResponse"];
export type ExternalMCPServerDTO = components["schemas"]["ExternalMCPServerDTO"];
export type RegisterExternalMCPRequest = components["schemas"]["RegisterExternalMCPRequest"];
export type SecretMetadataDTO = components["schemas"]["SecretMetadataDTO"];
export type PutSecretRequest = components["schemas"]["PutSecretRequest"];

const CSRF_STORAGE_KEY = "alex_csrf_token";

export class ApiError extends Error {
  status: number;
  code?: string;
  data?: Record<string, unknown>;
  constructor(status: number, message: string, code?: string, data?: Record<string, unknown>) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.data = data;
  }
}

export function getCsrfToken(): string {
  try {
    return window.localStorage.getItem(CSRF_STORAGE_KEY) ?? "";
  } catch {
    return "";
  }
}

export function setCsrfToken(token: string): void {
  try {
    window.localStorage.setItem(CSRF_STORAGE_KEY, token);
  } catch {
    // Ignore storage errors in restricted environments.
  }
}

export function clearCsrfToken(): void {
  try {
    window.localStorage.removeItem(CSRF_STORAGE_KEY);
  } catch {
    // Ignore storage errors.
  }
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const method = (init.method ?? "GET").toUpperCase();
  const headers = new Headers(init.headers);
  if (init.body != null && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }
  if (method !== "GET" && method !== "HEAD") {
    const csrf = getCsrfToken();
    if (csrf) {
      headers.set("X-Alex-CSRF", csrf);
    }
  }
  const resp = await fetch(path, {
    ...init,
    method,
    headers,
    credentials: "same-origin",
  });
  if (resp.status === 204) {
    return undefined as T;
  }
  const contentType = resp.headers.get("Content-Type") ?? "";
  const text = await resp.text();
  if (!resp.ok) {
    let msg = `${resp.status} ${resp.statusText}`;
    let code: string | undefined;
    let data: Record<string, unknown> | undefined;
    if (text) {
      try {
        const parsed = JSON.parse(text) as Record<string, unknown>;
        data = parsed;
        if (typeof parsed.error === "string" && parsed.error) msg = parsed.error;
        if (typeof parsed.code === "string" && parsed.code) code = parsed.code;
      } catch {
        msg = text;
      }
    }
    throw new ApiError(resp.status, msg, code, data);
  }
  if (contentType.includes("application/json") && text) {
    return JSON.parse(text) as T;
  }
  return text as T;
}

export type TopicEntryInput = components["schemas"]["TopicEntryInput"];
export type TopicEntry = components["schemas"]["TopicEntryDTO"];
export type WorkspaceReview = components["schemas"]["WorkspaceReview"];
export type ReviewQuery = operations["reviewWorkspace"]["parameters"]["query"];
export type Goal = components["schemas"]["GoalRevision"];
export type GoalChange = components["schemas"]["GoalChange"];
export type GoalBatch = components["schemas"]["GoalBatch"];
export type InboxMessage=components["schemas"]["InboxMessage"];
export type InboxChoice=components["schemas"]["InboxChoice"];
export type InboxPage=components["schemas"]["InboxPage"];
export type InboxReplyDraftRequest=components["schemas"]["InboxReplyDraftRequest"];
export type InboxReplyDraftResponse=components["schemas"]["InboxReplyDraftResponse"];
export type InboxSendReplyRequest=components["schemas"]["InboxSendReplyRequest"];
export type InboxSendReplyResponse=components["schemas"]["InboxSendReplyResponse"];
export type QuotedMessageDTO=components["schemas"]["QuotedMessageDTO"];
export type AgentAction = components["schemas"]["AgentAction"];
export type AgentRecord = components["schemas"]["AgentRecord"];
export type AgentDirectory = components["schemas"]["AgentDirectory"];
export type ToolPolicy = components["schemas"]["ToolPolicy"];
export type ToolDirectory = components["schemas"]["ToolDirectory"];
export const api = {
  toolPolicies:(space:string)=>request<ToolDirectory>(`/api/v1/spaces/${encodeURIComponent(space)}/tool-policy`),
  setToolPolicy:(space:string,input:ToolPolicy)=>request<void>(`/api/v1/spaces/${encodeURIComponent(space)}/tool-policy`,{method:"PUT",body:JSON.stringify(input)}),
  agents:(space:string)=>request<AgentDirectory>(`/api/v1/spaces/${encodeURIComponent(space)}/agents`),
  agentAction:(space:string,input:AgentAction)=>request<AgentRecord>(`/api/v1/spaces/${encodeURIComponent(space)}/agents`,{method:"POST",body:JSON.stringify(input)}),
  inbox:(space:string,options:Record<string,string>,signal?:AbortSignal)=>request<InboxPage>(`/api/v1/spaces/${encodeURIComponent(space)}/inbox?${new URLSearchParams(options)}`,{signal}),
  classifyInbox:(space:string,choice:InboxChoice)=>request<void>(`/api/v1/spaces/${encodeURIComponent(space)}/inbox`,{method:"POST",body:JSON.stringify(choice)}),
  draftInboxReply:(space:string,id:string,body:InboxReplyDraftRequest={})=>request<InboxReplyDraftResponse>(`/api/v1/spaces/${encodeURIComponent(space)}/inbox/${encodeURIComponent(id)}/draft-reply`,{method:"POST",body:JSON.stringify(body)}),
  sendInboxReply:(space:string,id:string,body:InboxSendReplyRequest)=>request<InboxSendReplyResponse>(`/api/v1/spaces/${encodeURIComponent(space)}/inbox/${encodeURIComponent(id)}/send-reply`,{method:"POST",body:JSON.stringify(body)}),
  goals: (space: string, goal = "", before?: number, importTurn = "") =>
    request<Goal[]>(`/api/v1/spaces/${encodeURIComponent(space)}/goals?${new URLSearchParams({goal,...(importTurn ? {import_turn:importTurn}:{}),...(before ? {before:String(before)}:{})})}`),
  changeGoals: (space:string, batch: GoalBatch) =>
    request<void>(`/api/v1/spaces/${encodeURIComponent(space)}/goals`, {method:"POST",body: JSON.stringify(batch)}),
  topicEntries: (id: string, cursor = "", signal?: AbortSignal, plans = false) =>
    request<TopicEntry[]>(
      `/api/v1/threads/${encodeURIComponent(id)}/topic-entries?cursor=${encodeURIComponent(cursor)}&plans=${plans}`,
      { signal },
    ),
  addTopicEntry: (id: string, body: TopicEntryInput) =>
    request<void>(`/api/v1/threads/${encodeURIComponent(id)}/topic-entries`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  threadCatalog: (space_id: string, q = "", cursor = "", topic = "", signal?: AbortSignal, includeSystem = false, excludeArchived = false) =>
    request<ThreadDTO[]>(`/api/v1/threads/catalog?${new URLSearchParams({ space_id, q, cursor, topic, include_system: String(includeSystem), exclude_archived: String(excludeArchived) })}`, {
      signal,
    }),
  reviewWorkspace: (runId: string, query: ReviewQuery, signal?: AbortSignal) => {
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(query)) if (value !== undefined) params.set(key, String(value));
    return request<WorkspaceReview>(`/api/v1/runs/${encodeURIComponent(runId)}/workspace?${params}`, {
      signal,
    });
  },
  healthz: () => request<HealthResponse>("/healthz"),

  login: async (accessToken: string, remember = true): Promise<LoginResponse> => {
    const res = await request<LoginResponse>("/api/v1/auth/login", {
      method: "POST",
      body: JSON.stringify({ access_token: accessToken, remember }),
    });
    setCsrfToken(res.csrf_token);
    return res;
  },

  getSession: async (): Promise<SessionInfoResponse> => {
    const res = await request<SessionInfoResponse>("/api/v1/auth/session");
    if (res.csrf_token) {
      setCsrfToken(res.csrf_token);
    }
    return res;
  },

  listAccessTokens: (includeEphemeral = false) =>
    request<AccessTokenDTO[]>(`/api/v1/auth/tokens${includeEphemeral ? "?include_ephemeral=true" : ""}`),
  createAccessToken: (body: CreateAccessTokenRequest) =>
    request<CreateAccessTokenResponse>("/api/v1/auth/tokens", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  revokeAccessToken: (tokenId: string) =>
    request<RevokeAccessTokenResponse>(`/api/v1/auth/tokens/${encodeURIComponent(tokenId)}/revoke`, {
      method: "POST",
    }),

  listAuthSessions: (includeInactive = false) =>
    request<SessionDTO[]>(`/api/v1/auth/sessions${includeInactive ? "?include_inactive=true" : ""}`),
  revokeAuthSession: (sessionId: string) =>
    request<StatusResponse>(`/api/v1/auth/sessions/${encodeURIComponent(sessionId)}/revoke`, {
      method: "POST",
    }),
  revokeAllAuthSessions: (keepCurrent = true) =>
    request<RevokeAllSessionsResponse>("/api/v1/auth/sessions/revoke-all", {
      method: "POST",
      body: JSON.stringify({ keep_current: keepCurrent }),
    }),

  listChannelPlugins: () => request<ChannelPluginDTO[]>("/api/v1/channels/plugins"),
  startChannelWizard: (pluginId: string, botName = "Alex") =>
    request<ChannelWizardSessionDTO>(
      `/api/v1/channels/plugins/${encodeURIComponent(pluginId)}/wizard/start`,
      { method: "POST", body: JSON.stringify({ bot_name: botName }) },
    ),
  pollChannelWizard: (pluginId: string, sessionId: string, body: PollChannelWizardRequest) =>
    request<ChannelWizardPollResponse>(
      `/api/v1/channels/plugins/${encodeURIComponent(pluginId)}/wizard/${encodeURIComponent(sessionId)}/poll`,
      { method: "POST", body: JSON.stringify(body) },
    ),
  listChannelInstances: () => request<ChannelInstanceDTO[]>("/api/v1/channels/instances"),
  createChannelInstance: (body: CreateChannelInstanceRequest) =>
    request<CreateChannelInstanceResponse>("/api/v1/channels/instances", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  updateChannelInstance: (id: string, body: UpdateChannelInstanceRequest) =>
    request<ChannelInstanceDTO>(`/api/v1/channels/instances/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(body),
    }),
  deleteChannelInstance: (id: string) =>
    request<void>(`/api/v1/channels/instances/${encodeURIComponent(id)}`, { method: "DELETE" }),
  startChannelInstance: (id: string) =>
    request<ChannelInstanceDTO>(`/api/v1/channels/instances/${encodeURIComponent(id)}/start`, {
      method: "POST",
    }),
  stopChannelInstance: (id: string) =>
    request<ChannelInstanceDTO>(`/api/v1/channels/instances/${encodeURIComponent(id)}/stop`, {
      method: "POST",
    }),
  testChannelInstance: (id: string, sendPreview = true, targetOpenId = "") =>
    request<ChannelTestResultDTO>(`/api/v1/channels/instances/${encodeURIComponent(id)}/test`, {
      method: "POST",
      body: JSON.stringify({
        send_preview: sendPreview,
        target_open_id: targetOpenId || undefined,
      }),
    }),
  setSystemDefaultChannel: (id: string, enabled = true) =>
    request<ChannelInstanceDTO>(
      `/api/v1/channels/instances/${encodeURIComponent(id)}/system-default`,
      {
        method: "POST",
        body: JSON.stringify({ enabled }),
      },
    ),
  getChannelAssistantCatalog: (id: string) =>
    request<AssistantWhitelistCatalogDTO>(
      `/api/v1/channels/instances/${encodeURIComponent(id)}/assistant/catalog`,
    ),
  generateChannelAssistantConfig: (id: string, prompt: string) =>
    request<GeneratedAssistantConfigDTO>(
      `/api/v1/channels/instances/${encodeURIComponent(id)}/assistant/generate-config`,
      {
        method: "POST",
        body: JSON.stringify({ prompt }),
      },
    ),
  listChannelAssistantAudits: (
    id: string,
    opts?: { limit?: number; verdict?: string; senderId?: string },
  ) => {
    const qs = new URLSearchParams();
    if (opts?.limit) qs.set("limit", String(opts.limit));
    if (opts?.verdict) qs.set("verdict", opts.verdict);
    if (opts?.senderId) qs.set("sender_id", opts.senderId);
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return request<ListExternalAuditsResponse>(
      `/api/v1/channels/instances/${encodeURIComponent(id)}/assistant/audits${suffix}`,
    );
  },

  getHubSettings: () => request<HubSettingsDTO>("/api/v1/settings"),
  updateHubSettings: (body: UpdateHubSettingsRequest) =>
    request<HubSettingsDTO>("/api/v1/settings", {
      method: "PATCH",
      body: JSON.stringify(body),
    }),

  logout: async (): Promise<void> => {
    try {
      await request<StatusResponse>("/api/v1/auth/logout", { method: "POST" });
    } finally {
      clearCsrfToken();
    }
  },

  getSystemInfo: () => request<SystemInfoDTO>("/api/v1/system"),
  listNodes: () => request<NodeDTO[]>("/api/v1/nodes"),
  listNodeDir: (
    nodeId: string,
    path = "",
    opts?: { includeHidden?: boolean; maxEntries?: number; signal?: AbortSignal },
  ) => {
    const qs = new URLSearchParams();
    if (path.trim()) qs.set("path", path.trim());
    if (opts?.includeHidden) qs.set("include_hidden", "true");
    if (opts?.maxEntries) qs.set("max_entries", String(opts.maxEntries));
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return request<ListNodeDirResponse>(
      `/api/v1/nodes/${encodeURIComponent(nodeId)}/fs${suffix}`,
      { signal: opts?.signal },
    );
  },
  inspectNodePath: (
    nodeId: string,
    body: { local_path: string; access_mode?: RepoAccessMode },
    signal?: AbortSignal,
  ) =>
    request<InspectNodePathResponse>(
      `/api/v1/nodes/${encodeURIComponent(nodeId)}/fs/inspect`,
      { method: "POST", body: JSON.stringify(body), signal },
    ),
  revokeNode: (nodeId: string) =>
    request<StatusResponse>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/revoke`, { method: "POST" }),
  updateNode: (nodeId: string, body: UpdateNodeRequest) =>
    request<NodeDTO>(`/api/v1/nodes/${encodeURIComponent(nodeId)}`, {
      method: "PATCH",
      body: JSON.stringify(body),
    }),
  deleteNode: (nodeId: string) =>
    request<void>(`/api/v1/nodes/${encodeURIComponent(nodeId)}`, { method: "DELETE" }),
  createPairingToken: (nodeName: string, ttlSeconds = 600) =>
    request<CreatePairingTokenResponse>("/api/v1/nodes/pair/tokens", {
      method: "POST",
      body: JSON.stringify({ node_name: nodeName, ttl_seconds: ttlSeconds }),
    }),

  listThreads: (params?: { spaceId?: string; kind?: "main" | "topic" | "matter"; state?: "open" | "archived" }) => {
    const qs = new URLSearchParams();
    if (params?.spaceId) qs.set("space_id", params.spaceId);
    if (params?.kind) qs.set("kind", params.kind);
    if (params?.state) qs.set("state", params.state);
    const tail = qs.toString();
    return request<ThreadDTO[]>(`/api/v1/threads${tail ? `?${tail}` : ""}`);
  },
  listSpaces: (includeHidden = true) =>
    request<SpaceDTO[]>(`/api/v1/spaces?include_hidden=${includeHidden ? "true" : "false"}`),
  getSpace: (id: string) => request<SpaceDTO>(`/api/v1/spaces/${encodeURIComponent(id)}`),
  createSpace: (body: CreateSpaceRequest) =>
    request<SpaceDTO>("/api/v1/spaces", { method: "POST", body: JSON.stringify(body) }),
  updateSpace: (id: string, body: UpdateSpaceRequest) =>
    request<SpaceDTO>(`/api/v1/spaces/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(body),
    }),
  updateSpaceNodePolicy: (id: string, body: UpdateSpaceNodePolicyRequest) =>
    request<UpdateSpaceNodePolicyResponse>(
      `/api/v1/spaces/${encodeURIComponent(id)}/node-policy`,
      { method: "PUT", body: JSON.stringify(body) },
    ),
  updateSpaceSubscription: (id: string, body: UpdateSpaceSubscriptionRequest) =>
    request<SpaceDTO>(`/api/v1/spaces/${encodeURIComponent(id)}/subscription`, {
      method: "PUT",
      body: JSON.stringify(body),
    }),
  deleteSpace: (id: string) =>
    request<void>(`/api/v1/spaces/${encodeURIComponent(id)}`, { method: "DELETE" }),

  getMainThread: (spaceId?: string) => {
    const tail = spaceId ? `?space_id=${encodeURIComponent(spaceId)}` : "";
    return request<ThreadDetailResponse>(`/api/v1/threads/main${tail}`);
  },
  createThread: (body: CreateThreadRequest = {}) =>
    request<ThreadDTO>("/api/v1/threads", { method: "POST", body: JSON.stringify(body) }),
  getThreadDetail: (id: string) =>
    request<ThreadDetailResponse>(`/api/v1/threads/${encodeURIComponent(id)}`),
  updateThread: (id: string, body: UpdateThreadRequest) =>
    request<ThreadDTO>(`/api/v1/threads/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(body),
    }),
  summarizeThreadTitle: (id: string) =>
    request<ThreadDTO>(`/api/v1/threads/${encodeURIComponent(id)}/summarize-title`, {
      method: "POST",
    }),
  sendThreadTurn: (id: string, body: SendThreadTurnRequest) =>
    request<SendThreadTurnResponse>(`/api/v1/threads/${encodeURIComponent(id)}/turns`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  cancelThreadInbox: (id: string, itemId = "") => {
    const qs = itemId ? `?item_id=${encodeURIComponent(itemId)}` : "";
    return request<{ canceled: number }>(`/api/v1/threads/${encodeURIComponent(id)}/inbox${qs}`, {
      method: "DELETE",
    });
  },
  promoteThreadToMatter: (id: string, body: PromoteThreadRequest) =>
    request<PromoteThreadResponse>(`/api/v1/threads/${encodeURIComponent(id)}/promote`, {
      method: "POST",
      body: JSON.stringify(body),
    }),

  listChannelMasks: () => request<ChannelMaskDTO[]>("/api/v1/masks"),
  createChannelMask: (body: CreateChannelMaskRequest) =>
    request<ChannelMaskDTO>("/api/v1/masks", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  updateChannelMask: (id: string, body: UpdateChannelMaskRequest) =>
    request<ChannelMaskDTO>(`/api/v1/masks/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(body),
    }),
  deleteChannelMask: (id: string) =>
    request<void>(`/api/v1/masks/${encodeURIComponent(id)}`, { method: "DELETE" }),

  listCapabilities: () => request<CapabilityProfileDTO[]>("/api/v1/capabilities"),
  createCapability: (body: CreateCapabilityProfileRequest) =>
    request<CapabilityProfileDTO>("/api/v1/capabilities", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  updateCapability: (id: string, body: UpdateCapabilityProfileRequest) =>
    request<CapabilityProfileDTO>(`/api/v1/capabilities/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify(body),
    }),
  deleteCapability: (id: string) =>
    request<void>(`/api/v1/capabilities/${encodeURIComponent(id)}`, { method: "DELETE" }),
  listCapabilityRecommendations: (template?: "general" | "engineering" | "research" | "minimal") => {
    const qs = template ? `?template=${encodeURIComponent(template)}` : "";
    return request<StarterCapabilityRecommendationDTO[]>(`/api/v1/capabilities/recommendations${qs}`);
  },
  getModelCatalog: (opts?: { refresh?: boolean; model?: string }) => {
    const qs = new URLSearchParams();
    if (opts?.refresh) qs.set("refresh", "true");
    if (opts?.model?.trim()) qs.set("model", opts.model.trim());
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return request<ModelCatalogResponse>(`/api/v1/catalog/models${suffix}`);
  },
  simulateSchedule: (body: SimulateScheduleRequest) =>
    request<SimulateScheduleResponse>("/api/v1/capabilities/simulate", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  listScheduledTimers: (threadId = "") => {
    const qs = threadId ? `?thread_id=${encodeURIComponent(threadId)}` : "";
    return request<ScheduledTimerDTO[]>(`/api/v1/timers${qs}`);
  },
  scheduleWakeupTimer: (body: ScheduleWakeupRequest) =>
    request<ScheduledTimerDTO>("/api/v1/timers", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  changeTimerSchedule: (id: string, body: components["schemas"]["TimerScheduleChange"]) =>
    request<ScheduledTimerDTO>(`/api/v1/timers/${encodeURIComponent(id)}`, {
      method: "PATCH", body: JSON.stringify(body),
    }),
  cancelScheduledTimer: (id: string) =>
    request<{ canceled: number }>(`/api/v1/timers/${encodeURIComponent(id)}`, {
      method: "DELETE",
    }),

  listMatters: async () => {
    const rows = new Map<string,MatterDTO>();
    let before = "";
    for (;;) {
      const page = await request<MatterDTO[]>("/api/v1/matters" + (before ? "?before=" + encodeURIComponent(before) : ""));
      const last = page.at(-1);
      if (last && rows.has(last.id)) throw new Error("事项分页重复，请刷新重试");
      for (const m of page) rows.set(m.id,m);
      if (!last || page.length < 100) return [...rows.values()];
      before = last.id;
    }
  },
  createMatter: (body: CreateMatterRequest) =>
    request<MatterDTO>("/api/v1/matters", { method: "POST", body: JSON.stringify(body) }),
  getMatterDetail: (id: string) => request<MatterDetailResponse>(`/api/v1/matters/${encodeURIComponent(id)}`),
  moveMatter: (id: string, state: MoveMatterRequest["state"], reason = "") =>
    request<MatterDTO>(`/api/v1/matters/${encodeURIComponent(id)}/move`, {
      method: "POST",
      body: JSON.stringify({ state, reason: reason || undefined }),
    }),
  completeMatter: (id: string, summary = "") =>
    request<MatterDTO>(`/api/v1/matters/${encodeURIComponent(id)}/complete`, {
      method: "POST",
      body: JSON.stringify({ summary }),
    }),
  cancelMatter: (id: string, reason = "") =>
    request<MatterDTO>(`/api/v1/matters/${encodeURIComponent(id)}/cancel`, {
      method: "POST",
      body: JSON.stringify({ reason }),
    }),
  updateContextPack: (id: string, body: UpdateContextPackRequest) =>
    request<ContextPackDTO>(`/api/v1/matters/${encodeURIComponent(id)}/context-pack`, {
      method: "PATCH",
      body: JSON.stringify(body),
    }),

  pinDirective: (matterId: string, text: string, sourceRef = "web") =>
    request<ContextPackDTO>(`/api/v1/matters/${encodeURIComponent(matterId)}/directives`, {
      method: "POST",
      body: JSON.stringify({ text, source_ref: sourceRef }),
    }),

  recordPitfall: (matterId: string, pitfall: PitfallDTO) =>
    request<ContextPackDTO>(`/api/v1/matters/${encodeURIComponent(matterId)}/pitfalls`, {
      method: "POST",
      body: JSON.stringify(pitfall),
    }),

  requestDesignConfirm: (matterId: string, draftTitle: string, draftSummary: string) =>
    request<GateDTO>(`/api/v1/matters/${encodeURIComponent(matterId)}/design-confirm`, {
      method: "POST",
      body: JSON.stringify({ draft_title: draftTitle, draft_summary: draftSummary }),
    }),

  dispatchRun: (matterId: string, body: DispatchRunRequest) =>
    request<RunDTO>(`/api/v1/matters/${encodeURIComponent(matterId)}/dispatch`, {
      method: "POST",
      body: JSON.stringify(body),
    }),

  planSteps: (matterId: string, body: PlanStepsRequest) =>
    request<PlanStepsResponse>(`/api/v1/matters/${encodeURIComponent(matterId)}/plan`, {
      method: "POST",
      body: JSON.stringify(body),
    }),

  resumeMatterPlan: (matterId: string) =>
    request<PlanStepsResponse>(`/api/v1/matters/${encodeURIComponent(matterId)}/resume-plan`, {
      method: "POST",
    }),

  skipStep: (stepId: string) =>
    request<StepDTO>(`/api/v1/steps/${encodeURIComponent(stepId)}/skip`, { method: "POST" }),

  mergeMatter: (matterId: string, body: MergeMatterRequest) =>
    request<MergeMatterResponse>(`/api/v1/matters/${encodeURIComponent(matterId)}/merge`, {
      method: "POST",
      body: JSON.stringify(body),
    }),

  inspectRun: (runId: string) =>
    request<InspectRunResponse>(`/api/v1/runs/${encodeURIComponent(runId)}/inspect`),
  getRunTranscript: (runId: string) =>
    request<string>(`/api/v1/runs/${encodeURIComponent(runId)}/transcript`),
  cancelRun: (runId: string) =>
    request<RunDTO>(`/api/v1/runs/${encodeURIComponent(runId)}/cancel`, { method: "POST" }),
  rollbackRun: (runId: string, checkpointRef: string) =>
    request<RollbackRunResponse>(`/api/v1/runs/${encodeURIComponent(runId)}/rollback`, {
      method: "POST",
      body: JSON.stringify({ checkpoint_ref: checkpointRef }),
    }),

  listOpenGates: (spaceId = "") =>
    request<GateDTO[]>(`/api/v1/gates${spaceId ? "?space_id=" + encodeURIComponent(spaceId) : ""}`),
  resolveGate: (gateId: string, chosenOption: string, note = "") =>
    request<GateDTO>(`/api/v1/gates/${encodeURIComponent(gateId)}/resolve`, {
      method: "POST",
      body: JSON.stringify({ chosen_option: chosenOption, note }),
    }),
  deferGate: (gateId: string, snoozeMinutes = 60, note = "") =>
    request<GateDTO>(`/api/v1/gates/${encodeURIComponent(gateId)}/defer`, {
      method: "POST",
      body: JSON.stringify({ snooze_minutes: snoozeMinutes, note }),
    }),
  getSpaceLiveWork: (spaceId: string, threadId?: string, signal?: AbortSignal) => {
    const q = new URLSearchParams();
    if (threadId) q.set("thread_id", threadId);
    const qs = q.toString();
    return request<LiveWorkSummaryDTO>(
      `/api/v1/spaces/${encodeURIComponent(spaceId)}/live-work${qs ? `?${qs}` : ""}`,
      { signal },
    );
  },

  ingestEvent: (body: IngestEventRequest) =>
    request<EventDTO>("/api/v1/events", { method: "POST", body: JSON.stringify(body) }),
  searchEvents: (q = "", spaceId = "") => {
    const params = new URLSearchParams();
    if (q) params.set("q", q);
    if (spaceId) params.set("space_id", spaceId);
    const qs = params.toString();
    return request<EventDTO[]>(`/api/v1/events/search${qs ? `?${qs}` : ""}`);
  },

  listBrainDocs: (q = "", spaceId = "") => {
    const params = new URLSearchParams();
    if (q) params.set("q", q);
    if (spaceId) params.set("space_id", spaceId);
    const qs = params.toString();
    return request<BrainDocDTO[]>(`/api/v1/brain/docs${qs ? `?${qs}` : ""}`);
  },
  readBrainDoc: (path: string) =>
    request<BrainDocDTO>(`/api/v1/brain/doc?path=${encodeURIComponent(path)}`),
  writeBrainDoc: (body: WriteBrainDocRequest) =>
    request<BrainDocDTO>("/api/v1/brain/docs", { method: "POST", body: JSON.stringify(body) }),
  deleteBrainDoc: (path: string) =>
    request<void>(`/api/v1/brain/docs?path=${encodeURIComponent(path)}`, { method: "DELETE" }),

  listExternalMCP: () => request<ExternalMCPServerDTO[]>("/api/v1/mcp/servers"),
  registerExternalMCP: (body: RegisterExternalMCPRequest) =>
    request<ExternalMCPServerDTO>("/api/v1/mcp/servers", { method: "POST", body: JSON.stringify(body) }),

  listVaultSecrets: (spaceId = "") => {
    const qs = spaceId ? `?space_id=${encodeURIComponent(spaceId)}` : "";
    return request<SecretMetadataDTO[]>(`/api/v1/vault/secrets${qs}`);
  },
  putVaultSecret: (body: PutSecretRequest) =>
    request<SecretMetadataDTO>("/api/v1/vault/secrets", { method: "POST", body: JSON.stringify(body) }),
  deleteVaultSecret: (space: string, name: string) =>
    request<void>(`/api/v1/vault/secrets/${encodeURIComponent(space)}/${encodeURIComponent(name)}`, {
      method: "DELETE",
    }),

  sendPresenceHeartbeat: (activeMatterId = "") =>
    request<{ status: string }>("/api/v1/presence/heartbeat", {
      method: "POST",
      body: JSON.stringify({ active_matter_id: activeMatterId }),
    }),

  listFrontDeskStreams: (spaceId = "") => {
    const qs = spaceId ? `?space_id=${encodeURIComponent(spaceId)}` : "";
    return request<FrontDeskStreamsResponse>(`/api/v1/frontdesk/streams${qs}`);
  },
  sendFrontDesk: (body: FrontDeskSendRequest) =>
    request<FrontDeskResultDTO>("/api/v1/frontdesk/send", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  resolveFrontDeskDisambiguation: (disambigId: string, threadId: string) =>
    request<FrontDeskResultDTO>(
      `/api/v1/frontdesk/disambiguations/${encodeURIComponent(disambigId)}/resolve`,
      { method: "POST", body: JSON.stringify({ thread_id: threadId }) },
    ),
  reassignFrontDeskTurn: (turnId: string, targetThreadId: string) =>
    request<FrontDeskResultDTO>(
      `/api/v1/frontdesk/turns/${encodeURIComponent(turnId)}/reassign`,
      { method: "POST", body: JSON.stringify({ target_thread_id: targetThreadId }) },
    ),
  promoteOneShotTurn: (turnId: string) =>
    request<ThreadDTO>(`/api/v1/frontdesk/turns/${encodeURIComponent(turnId)}/promote`, {
      method: "POST",
    }),

  getTriageSettings: () => request<TriageSettingsDTO>("/api/v1/settings/triage"),
  updateTriageSettings: (body: UpdateTriageSettingsRequest) =>
    request<TriageSettingsDTO>("/api/v1/settings/triage", {
      method: "PUT",
      body: JSON.stringify(body),
    }),
  testTriageSettings: () =>
    request<TriageBackendTestResultDTO>("/api/v1/settings/triage/test", { method: "POST" }),

  getOwnerSettings: () => request<OwnerSettingsResponseDTO>("/api/v1/settings/owner"),
  updateOwnerSettings: (body: UpdateOwnerProfileRequest) =>
    request<OwnerSettingsResponseDTO>("/api/v1/settings/owner", {
      method: "PUT",
      body: JSON.stringify(body),
    }),
  resolveOwnerSuggestion: (id: string, accept: boolean) =>
    request<{ suggestion: OwnerProfileSuggestionDTO; settings: OwnerSettingsResponseDTO }>(
      `/api/v1/settings/owner/suggestions/${encodeURIComponent(id)}/resolve`,
      { method: "POST", body: JSON.stringify({ accept }) },
    ),

  searchBrainSAG2: (query: string, spaceId?: string, limit = 12) => {
    const qs = new URLSearchParams({ q: query, limit: String(limit) });
    if (spaceId) qs.set("space_id", spaceId);
    return request<SAG2SearchResultDTO>(`/api/v1/brain/search?${qs.toString()}`);
  },
  getSAG2Status: () => request<SAG2StatusDTO>("/api/v1/brain/sag2/status"),
  rebuildSAG2: () => request<SAG2StatusDTO>("/api/v1/brain/sag2/rebuild", { method: "POST" }),

  getUsageSummary: (range: "24h" | "7d" | "30d" = "7d",spaceId="") =>
    request<UsageSummaryResponse>(`/api/v1/usage/summary?${new URLSearchParams({range,space_id:spaceId,timezone:Intl.DateTimeFormat().resolvedOptions().timeZone})}`),
  refreshUsageSummary: (range: "24h" | "7d" | "30d" = "7d",spaceId="") =>
    request<UsageSummaryResponse>(`/api/v1/usage/refresh?${new URLSearchParams({range,space_id:spaceId,timezone:Intl.DateTimeFormat().resolvedOptions().timeZone})}`, {
      method: "POST",
    }),

  getFeishuSelfStatus: (spaceId?: string) => {
    const tail = spaceId ? `?space_id=${encodeURIComponent(spaceId)}` : "";
    return request<FeishuSelfStatusDTO>(`/api/v1/integrations/feishu-self/status${tail}`);
  },
  createFeishuSelfAuthURL: (body: {
    space_id: string;
    domain: string;
    app_id: string;
    app_secret?: string;
    redirect_uri?: string;
  }) =>
    request<{ authorize_url: string; callback_url: string; state: string }>(
      "/api/v1/integrations/feishu-self/auth-url",
      { method: "POST", body: JSON.stringify(body) },
    ),
  syncFeishuSelf: (spaceId?: string) =>
    request<FeishuSelfSyncResultDTO>("/api/v1/integrations/feishu-self/sync", {
      method: "POST",
      body: JSON.stringify(spaceId ? { space_id: spaceId } : {}),
    }),
  disconnectFeishuSelf: (spaceId?: string) => {
    const tail = spaceId ? `?space_id=${encodeURIComponent(spaceId)}` : "";
    return request<{ disconnected: boolean; space_id: string }>(
      `/api/v1/integrations/feishu-self/disconnect${tail}`,
      { method: "DELETE" },
    );
  },

  sedimentThread: (threadId: string, archive = true, cascadeChildren = false) =>
    request<SedimentThreadResultDTO>(
      `/api/v1/threads/${encodeURIComponent(threadId)}/sediment`,
      { method: "POST", body: JSON.stringify({ archive, cascade_children: cascadeChildren }) },
    ),

  listProjects: (spaceId: string, includeArchived = false) => {
    const qs = includeArchived ? "?include_archived=true" : "";
    return request<ProjectDTO[]>(`/api/v1/spaces/${encodeURIComponent(spaceId)}/projects${qs}`);
  },
  createProject: (spaceId: string, body: CreateProjectRequest) =>
    request<ProjectMutationResponse>(`/api/v1/spaces/${encodeURIComponent(spaceId)}/projects`, {
      method: "POST",
      body: JSON.stringify(body),
    }),
  getProject: (projectId: string) =>
    request<ProjectDTO>(`/api/v1/projects/${encodeURIComponent(projectId)}`),
  updateProject: (projectId: string, body: UpdateProjectRequest) =>
    request<ProjectMutationResponse>(`/api/v1/projects/${encodeURIComponent(projectId)}`, {
      method: "PATCH",
      body: JSON.stringify(body),
    }),
  deleteProject: (projectId: string) =>
    request<void>(`/api/v1/projects/${encodeURIComponent(projectId)}`, { method: "DELETE" }),
  updateProjectNodePolicy: (projectId: string, body: UpdateProjectNodePolicyRequest) =>
    request<ProjectMutationResponse>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/node-policy`,
      { method: "PUT", body: JSON.stringify(body) },
    ),
  linkProjectRepository: (projectId: string, body: LinkProjectRepositoryRequest) =>
    request<ProjectMutationResponse>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/repositories`,
      { method: "POST", body: JSON.stringify(body) },
    ),
  unlinkProjectRepository: (projectId: string, repoId: string) =>
    request<ProjectDTO>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/repositories/${encodeURIComponent(repoId)}`,
      { method: "DELETE" },
    ),

  listRepositories: (spaceId: string) =>
    request<RepositoryDTO[]>(`/api/v1/spaces/${encodeURIComponent(spaceId)}/repositories`),
  createRepository: (spaceId: string, body: CreateRepositoryRequest) =>
    request<RepositoryMutationResponse>(
      `/api/v1/spaces/${encodeURIComponent(spaceId)}/repositories`,
      { method: "POST", body: JSON.stringify(body) },
    ),
  retryRepositoryIndex: (repoId: string) => {
    const body: components["schemas"]["RefreshRepositoryProfileRequest"] = {
      mode: "sync", force: true, fetch_remote: true,
    };
    return request<components["schemas"]["RefreshRepositoryProfileResponse"]>(
      `/api/v1/repositories/${encodeURIComponent(repoId)}/refresh-profile`,
      { method: "POST", body: JSON.stringify(body) },
    );
  },
  getRepository: (repoId: string) =>
    request<RepositoryDTO>(`/api/v1/repositories/${encodeURIComponent(repoId)}`),
  deleteRepository: (repoId: string, cleanupManaged = false) => {
    const qs = cleanupManaged ? "?cleanup_managed=true" : "";
    return request<void>(`/api/v1/repositories/${encodeURIComponent(repoId)}${qs}`, {
      method: "DELETE",
    });
  },
  bindRepositoryNode: (repoId: string, body: RepoBindingRequest) =>
    request<RepositoryMutationResponse>(
      `/api/v1/repositories/${encodeURIComponent(repoId)}/bindings`,
      { method: "POST", body: JSON.stringify(body) },
    ),
  verifyRepositoryNodeBinding: (repoId: string, nodeId: string) =>
    request<RepoNodeBindingDTO>(
      `/api/v1/repositories/${encodeURIComponent(repoId)}/bindings/${encodeURIComponent(nodeId)}/verify`,
      { method: "POST" },
    ),
  unbindRepositoryNode: (repoId: string, nodeId: string, cleanupManaged = false) => {
    const qs = cleanupManaged ? "?cleanup_managed=true" : "";
    return request<UnbindRepositoryNodeResponse>(
      `/api/v1/repositories/${encodeURIComponent(repoId)}/bindings/${encodeURIComponent(nodeId)}${qs}`,
      { method: "DELETE" },
    );
  },

  listMatterArtifacts: (matterId: string, limit = 100) =>
    request<ArtifactDTO[]>(
      `/api/v1/matters/${encodeURIComponent(matterId)}/artifacts?limit=${limit}`,
    ),
  createArtifact: (body: CreateArtifactRequest) =>
    request<ArtifactDTO>("/api/v1/artifacts", {
      method: "POST",
      body: JSON.stringify(body),
    }),
  getArtifactMeta: (artifactId: string, spaceId?: string) => {
    const qs = new URLSearchParams({ meta: "true" });
    if (spaceId) qs.set("space_id", spaceId);
    return request<ArtifactDTO>(
      `/api/v1/artifacts/${encodeURIComponent(artifactId)}?${qs.toString()}`,
    );
  },

  uploadAttachment: (
    spaceId: string,
    file: File | Blob,
    opts?: {
      filename?: string;
      origin?: "web" | "web_mic";
      durationMs?: number;
      transcribe?: boolean;
      processVideo?: boolean;
      signal?: AbortSignal;
      onProgress?: (pct: number) => void;
    },
  ): Promise<InputAttachmentDTO> =>
    new Promise((resolve, reject) => {
      const form = new FormData();
      if (spaceId) form.set("space_id", spaceId);
      const fname =
        opts?.filename || (file instanceof File && file.name ? file.name : "attachment.bin");
      form.set("name", fname);
      if (file.type) form.set("media_type", file.type);
      form.set("origin", opts?.origin ?? "web");
      if (opts?.durationMs && opts.durationMs > 0) {
        form.set("duration_ms", String(Math.round(opts.durationMs)));
      }
      form.set("file", file, fname);

      const qs = new URLSearchParams();
      if (opts?.transcribe) qs.set("transcribe", "1");
      if (opts?.processVideo) qs.set("process", "1");
      const url = `/api/v1/attachments${qs.toString() ? `?${qs.toString()}` : ""}`;

      const xhr = new XMLHttpRequest();
      xhr.open("POST", url, true);
      xhr.withCredentials = true;
      const csrf = getCsrfToken();
      if (csrf) xhr.setRequestHeader("X-Alex-CSRF", csrf);
      xhr.upload.onprogress = (ev) => {
        if (ev.lengthComputable && ev.total > 0) {
          opts?.onProgress?.(Math.min(99, Math.round((ev.loaded / ev.total) * 100)));
        }
      };
      const onAbort = () => xhr.abort();
      if (opts?.signal) {
        if (opts.signal.aborted) {
          reject(new DOMException("Aborted", "AbortError"));
          return;
        }
        opts.signal.addEventListener("abort", onAbort, { once: true });
      }
      const cleanup = () => {
        opts?.signal?.removeEventListener("abort", onAbort);
      };
      xhr.onerror = () => {
        cleanup();
        reject(new Error("网络错误，上传失败"));
      };
      xhr.onabort = () => {
        cleanup();
        reject(new DOMException("Aborted", "AbortError"));
      };
      xhr.onload = () => {
        cleanup();
        const text = xhr.responseText ?? "";
        if (xhr.status >= 200 && xhr.status < 300) {
          try {
            opts?.onProgress?.(100);
            resolve(JSON.parse(text) as InputAttachmentDTO);
          } catch {
            reject(new Error("解析上传响应失败"));
          }
          return;
        }
        let msg = `${xhr.status} ${xhr.statusText}`;
        try {
          const parsed = JSON.parse(text) as Record<string, unknown>;
          if (typeof parsed.error === "string" && parsed.error) msg = parsed.error;
        } catch {
          if (text) msg = text;
        }
        reject(new ApiError(xhr.status, msg));
      };
      xhr.send(form);
    }),

  getArtifactText: (artifactId: string, spaceId?: string) => {
    const qs = new URLSearchParams();
    if (spaceId) qs.set("space_id", spaceId);
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return request<string>(`/api/v1/artifacts/${encodeURIComponent(artifactId)}${suffix}`);
  },

  transcribeArtifact: (artifactId: string, spaceId?: string, durationMs?: number) =>
    request<TranscriptMetaDTO>(
      `/api/v1/artifacts/${encodeURIComponent(artifactId)}/transcribe`,
      {
        method: "POST",
        body: JSON.stringify({
          space_id: spaceId || undefined,
          duration_ms: durationMs && durationMs > 0 ? Math.round(durationMs) : undefined,
        }),
      },
    ),

  retryTurnAttachmentTranscribe: (turnId: string, artifactId: string) =>
    request<TurnDTO>(
      `/api/v1/turns/${encodeURIComponent(turnId)}/attachments/${encodeURIComponent(artifactId)}/retry-transcribe`,
      { method: "POST" },
    ),

  getMediaSettings: () => request<MediaSettingsDTO>("/api/v1/settings/media"),
  updateMediaSettings: (body: UpdateMediaSettingsRequest) =>
    request<MediaSettingsDTO>("/api/v1/settings/media", {
      method: "PUT",
      body: JSON.stringify(body),
    }),
  testMediaSettings: () =>
    request<STTTestResultDTO>("/api/v1/settings/media/test", {
      method: "POST",
    }),
};

export interface MediaSettingsDTO {
  max_file_bytes: number;
  max_video_bytes: number;
  max_attachments: number;
  max_video_keyframes: number;
  stt_enabled: boolean;
  stt_base_url: string;
  stt_model: string;
  stt_language: string;
  stt_timeout_ms: number;
  stt_max_duration_sec: number;
  stt_key_configured: boolean;
  ffmpeg_available: boolean;
  ffprobe_available: boolean;
}

export interface UpdateMediaSettingsRequest {
  max_file_bytes?: number;
  max_video_bytes?: number;
  max_attachments?: number;
  max_video_keyframes?: number;
  stt_enabled?: boolean;
  stt_base_url?: string;
  stt_model?: string;
  stt_language?: string;
  stt_timeout_ms?: number;
  stt_max_duration_sec?: number;
  stt_api_key?: string;
  clear_stt_api_key?: boolean;
}

export interface STTTestResultDTO {
  configured: boolean;
  ok: boolean;
  detail: string;
  latency_ms: number;
}

export function artifactInlineUrl(artifactId: string, spaceId?: string): string {
  const qs = new URLSearchParams({ inline: "1" });
  if (spaceId) qs.set("space_id", spaceId);
  return `/api/v1/artifacts/${encodeURIComponent(artifactId)}?${qs.toString()}`;
}

export function artifactDownloadUrl(artifactId: string, spaceId?: string): string {
  const qs = new URLSearchParams();
  if (spaceId) qs.set("space_id", spaceId);
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  return `/api/v1/artifacts/${encodeURIComponent(artifactId)}${suffix}`;
}

export type TriageMode = "auto" | "jev_and_local" | "local_only" | "off";
export type TriageLane =
  | "direct_route"
  | "direct_answer"
  | "read_status"
  | "one_shot_lookup"
  | "route_stream"
  | "disambiguate"
  | "spawn_streams"
  | "crystallize";

export interface TriageProbability {
  label: string;
  prob: number;
}

export interface TriageTrace {
  layer: string;
  backend: string;
  latency_ms: number;
  decision: string;
  probs?: TriageProbability[];
  fallback_reason?: string;
}

export interface TriageDisambiguationOption {
  thread_id: string;
  label: string;
  prob?: number;
}

export interface TurnTriageMeta {
  goal_refs?: string[];
  lane?: TriageLane;
  explicit_target_title?: string;
  routed_thread_id?: string;
  routed_turn_id?: string;
  routed_inbox_id?: string;
  spawned_thread_ids?: string[];
  disambiguation_id?: string;
  disambiguation_options?: TriageDisambiguationOption[];
  resolved_thread_id?: string;
  resolved_thread_title?: string;
  one_shot_promoted_thread_id?: string;
  trace?: TriageTrace;
}

export type FrontDeskStreamItemDTO = components["schemas"]["FrontDeskStreamItemDTO"];

export type FrontDeskStreamsResponse = components["schemas"]["FrontDeskStreamsResponseDTO"];

export interface FrontDeskSendRequest {
  space_id?: string;
  prompt?: string;
  attachments?: InputAttachmentDTO[];
  viewed_turn_id?: string;
  target_thread_id?: string;
  harness_instance_id?: string;
  model?: string;
  reasoning_effort?: string;
  workdir?: string;
  repo_dir?: string;
  project_id?: string;
  repo_ids?: string[];
  repo_access_mode?: RepoAccessMode;
  readonly?: boolean;
  explicit_node_id?: string;
  preferred_node_id?: string;
}

export interface FrontDeskStreamRefDTO {
  thread_id: string;
  title: string;
  status_line: string;
  group: string;
}

export interface FrontDeskResultDTO {
  lane: TriageLane;
  main_thread_id: string;
  turn?: TurnDTO;
  run?: RunDTO;
  queued?: boolean;
  queued_count?: number;
  reply_text?: string;
  routed_stream?: FrontDeskStreamRefDTO;
  spawned_streams?: FrontDeskStreamRefDTO[];
  trace?: TriageTrace;
}

export type TriageRuleMatchKind = "keyword_any" | "prefix" | "source_channel";
export type TriageRuleAction =
  | "route_thread"
  | "direct_answer"
  | "force_space_readonly"
  | "spawn_with_capability";

export interface TriageRuleDTO {
  id: string;
  name?: string;
  enabled: boolean;
  match_kind: TriageRuleMatchKind;
  match_value: string;
  action: TriageRuleAction;
  target_thread?: string;
  target_space?: string;
  target_capability_id?: string;
}

export interface TriageSettingsDTO {
  mode: TriageMode;
  jev_url: string;
  jev_model: string;
  local_url: string;
  local_model: string;
  timeout_ms: number;
  disambiguate_threshold: number;
  auto_crystallize_turns: number;
  rules: TriageRuleDTO[];
  space_modes?: Record<string, TriageMode>;
  jev_key_configured: boolean;
  local_key_configured: boolean;
}

export interface UpdateTriageSettingsRequest {
  mode?: TriageMode;
  jev_url?: string;
  jev_model?: string;
  local_url?: string;
  local_model?: string;
  timeout_ms?: number;
  disambiguate_threshold?: number;
  auto_crystallize_turns?: number;
  rules?: TriageRuleDTO[];
  space_modes?: Record<string, TriageMode>;
  jev_api_key?: string;
  clear_jev_api_key?: boolean;
  local_api_key?: string;
  clear_local_api_key?: boolean;
}

export interface TriageBackendTestResultDTO {
  jev_configured: boolean;
  jev_ok: boolean;
  jev_latency_ms: number;
  jev_detail: string;
  local_configured: boolean;
  local_ok: boolean;
  local_latency_ms: number;
  local_detail: string;
}

export interface OwnerProfileDTO {
  name: string;
  location: string;
  timezone: string;
  preferences: string;
  active_projects: string;
  dispatch_playbook?: string;
  updated_at?: string;
}

export interface OwnerProfileSuggestionDTO {
  id: string;
  field: string;
  proposed_text: string;
  reason: string;
  source_thread_id?: string;
  status: "pending" | "accepted" | "dismissed";
  created_at: string;
  resolved_at?: string;
}

export interface OwnerSettingsResponseDTO {
  profile: OwnerProfileDTO;
  l0_preview: string;
  l3_preview: string;
  suggestions: OwnerProfileSuggestionDTO[];
  brain_path: string;
}

export interface UpdateOwnerProfileRequest {
  name?: string;
  location?: string;
  timezone?: string;
  preferences?: string;
  active_projects?: string;
  dispatch_playbook?: string;
}

export interface SAG2HitDTO {
  path: string;
  space_id: string;
  category: string;
  title: string;
  heading?: string;
  visibility: string;
  snippet: string;
  bm25_score: number;
  evidence_score?: number;
  hop: number;
  updated_at: string;
}

export interface SAG2SearchResultDTO {
  query: string;
  level: number;
  backend: string;
  hops: number;
  degraded_reason?: string;
  hits: SAG2HitDTO[];
  related_paths?: string[];
}

export interface SAG2StatusDTO {
  available: boolean;
  indexed_docs: number;
  indexed_chunks: number;
  last_indexed_at?: string;
  jev_breaker: string;
  llm_breaker: string;
  degradation_hint: string;
}

export interface FeishuSelfStatusDTO {
  space_id: string;
  domain: string;
  app_id?: string;
  app_id_configured: boolean;
  connected: boolean;
  user_name?: string;
  user_email?: string;
  last_sync_at?: string;
  synced_files: string[];
  last_sync_note?: string;
  callback_url?: string;
}

export interface FeishuSelfSyncResultDTO {
  space_id: string;
  user_name?: string;
  synced_files: string[];
  warnings?: string[];
}

export interface SedimentThreadResultDTO {
  archive_path: string;
  title: string;
  summary: string;
  used_llm: boolean;
  thread_archived: boolean;
  cascaded_archived_count?: number;
  suggestions_created: OwnerProfileSuggestionDTO[];
}

export type SpaceTone = "accent" | "emerald" | "amber" | "violet" | "rose" | "slate";
export type SpaceNodePolicyMode = "all" | "explicit";
export type SpaceSubscriptionState = "active" | "muted" | "hidden";
export type SpaceNotifyMode = "all" | "deliverables_only" | "mentions_only";

export interface SpaceSubscriptionDTO {
  space_id: string;
  state: SpaceSubscriptionState;
  pinned: boolean;
  sort_order: number;
  notify_mode: SpaceNotifyMode;
  last_viewed_at?: string | null;
}

export interface TopologyDerivedReasonDTO {
  node_id: string;
  source_type: string;
  source_id: string;
  source_label?: string;
  project_id?: string;
}

export interface ResolvedNodeBindingDTO {
  mode: "all" | "explicit" | "inherit";
  explicit_node_ids: string[];
  derived_node_ids: string[];
  effective_node_ids: string[];
  derived_reasons: TopologyDerivedReasonDTO[];
  expanded_to_all: boolean;
}

export interface TopologyAutoExpansionDTO {
  entity_type: string;
  entity_id: string;
  added_node_ids: string[];
  expanded_to_all: boolean;
  reasons: TopologyDerivedReasonDTO[];
}

export interface SpaceUsageCountsDTO {
  projects: number;
  repositories?: number;
  active_matters: number;
  open_threads: number;
  agents: number;
  channel_instances: number;
  secrets: number;
}

export interface SpaceDTO {
  id: string;
  name: string;
  description: string;
  tone: SpaceTone;
  is_default: boolean;
  node_policy_mode: SpaceNodePolicyMode;
  lock_node_boundary: boolean;
  default_node_id?: string;
  default_requires: Record<string, string>;
  subscription: SpaceSubscriptionDTO;
  node_binding: ResolvedNodeBindingDTO;
  usage?: SpaceUsageCountsDTO;
  created_at: string;
  updated_at: string;
}

export interface CreateSpaceRequest {
  id: string;
  name: string;
  description?: string;
  tone?: SpaceTone;
  default_node_id?: string;
  default_requires?: Record<string, string>;
  node_policy_mode?: SpaceNodePolicyMode;
  lock_node_boundary?: boolean;
  explicit_node_ids?: string[];
  is_default?: boolean;
  pinned?: boolean;
  sort_order?: number;
  notify_mode?: SpaceNotifyMode;
}

export interface UpdateSpaceRequest {
  name?: string;
  description?: string;
  tone?: SpaceTone;
  default_node_id?: string;
  default_requires?: Record<string, string>;
  is_default?: boolean;
}

export interface UpdateSpaceNodePolicyRequest {
  node_policy_mode: SpaceNodePolicyMode;
  lock_node_boundary?: boolean;
  explicit_node_ids?: string[];
}

export interface UpdateSpaceNodePolicyResponse {
  space: SpaceDTO;
  auto_expanded: TopologyAutoExpansionDTO[];
}

export interface UpdateSpaceSubscriptionRequest {
  state?: SpaceSubscriptionState;
  pinned?: boolean;
  sort_order?: number;
  notify_mode?: SpaceNotifyMode;
  mark_viewed?: boolean;
}

export type ProjectStatus = "active" | "archived";
export type ProjectNodePolicyMode = "inherit" | "all" | "explicit";
export type RepoMountMode = "managed" | "attached";
export type RepoAccessMode = "read_only" | "read_write";
export type RepoVerifyStatus = "pending" | "ok_ro" | "ok_rw" | "failed" | "stale";

export interface RepoNodeBindingDTO {
  id: string;
  repository_id: string;
  node_id: string;
  mount_mode: RepoMountMode;
  local_path: string;
  effective_path_hint: string;
  access_mode: RepoAccessMode;
  verify_status: RepoVerifyStatus;
  resolved_default_branch: string;
  last_error: string;
  verified_at?: string | null;
  created_at: string;
  updated_at: string;
}

export type RepositoryCoreDTO = components["schemas"]["RepositoryCoreDTO"];

export interface LinkedProjectSummaryDTO {
  project_id: string;
  title: string;
  slug: string;
  alias: string;
  is_primary: boolean;
}

export interface RepositoryDTO extends RepositoryCoreDTO {
  bindings: RepoNodeBindingDTO[];
  linked_project_count: number;
  linked_projects: LinkedProjectSummaryDTO[];
}

export interface ProjectRepoSummaryDTO {
  project_id: string;
  repository_id: string;
  alias: string;
  is_primary: boolean;
  created_at: string;
  repository: RepositoryCoreDTO;
  bindings: RepoNodeBindingDTO[];
}

export interface ProjectDTO {
  id: string;
  space_id: string;
  slug: string;
  title: string;
  description: string;
  brain_path: string;
  status: ProjectStatus;
  node_policy_mode: ProjectNodePolicyMode;
  default_requires: Record<string, string>;
  node_binding: ResolvedNodeBindingDTO;
  repositories: ProjectRepoSummaryDTO[];
  created_at: string;
  updated_at: string;
}

export interface CreateProjectRequest {
  slug: string;
  title: string;
  description?: string;
  brain_path?: string;
  node_policy_mode?: ProjectNodePolicyMode;
  explicit_node_ids?: string[];
  default_requires?: Record<string, string>;
  initial_repositories?: LinkProjectRepositoryRequest[];
}

export interface UpdateProjectRequest {
  title?: string;
  description?: string;
  brain_path?: string;
  status?: ProjectStatus;
  default_requires?: Record<string, string>;
}

export interface UpdateProjectNodePolicyRequest {
  node_policy_mode: ProjectNodePolicyMode;
  explicit_node_ids?: string[];
}

export interface LinkProjectRepositoryRequest {
  repository_id: string;
  alias?: string;
  is_primary?: boolean;
}

export interface ProjectMutationResponse {
  project: ProjectDTO;
  auto_expanded: TopologyAutoExpansionDTO[];
}

export interface RepoBindingRequest {
  node_id: string;
  mount_mode: RepoMountMode;
  local_path?: string;
  access_mode?: RepoAccessMode;
  allow_pending?: boolean;
}

export interface SystemInfoDTO {
  hub_id: string;
  version: string;
  commit?: string;
  listen_addr?: string;
  public_url?: string;
  data_dir?: string;
  hostname?: string;
  os?: string;
  os_version?: string;
  arch?: string;
  cpu_cores?: number;
  cpu_usage?: number;
  mem_total_bytes?: number;
  mem_free_bytes?: number;
  disk_total_bytes?: number;
  disk_free_bytes?: number;
  started_at?: string;
  nodes_total: number;
  nodes_revoked?: number;
  nodes_online: number;
  active_slots: number;
  capacity_slots: number;
  spaces_count: number;
  cached_mirrors_count: number;
}

export interface NodeDirEntryDTO {
  name: string;
  path: string;
  is_git: boolean;
}

export interface ListNodeDirResponse {
  ok: boolean;
  path: string;
  home_dir?: string;
  parent?: string;
  is_git: boolean;
  entries: NodeDirEntryDTO[];
  more?: boolean;
  error_code?: string;
  message?: string;
}

export interface InspectNodePathResponse {
  ok: boolean;
  verify_status: RepoVerifyStatus;
  vcs_type?: "git" | "directory" | "";
  detected_remote_url?: string;
  canonical_path?: string;
  shareable?: boolean;
  resolved_default_branch?: string;
  normalized_origin?: string;
  error_code?: string;
  message?: string;
}

export type RepoVCSType = "git" | "directory";

export interface CreateRepositoryRequest {
  slug: string;
  name?: string;
  vcs_type?: RepoVCSType;
  remote_url?: string;
  default_branch?: string;
  initial_bindings: RepoBindingRequest[];
  reuse_if_remote_exists?: boolean;
  project_id?: string;
  alias?: string;
  is_primary?: boolean;
}

export interface RepositoryMutationResponse {
  repository: RepositoryDTO;
  reused?: boolean;
  auto_expanded: TopologyAutoExpansionDTO[];
}

export interface UnbindRepositoryNodeResponse {
  repository: RepositoryDTO;
  cleanup_outcome?: { ok: boolean; removed: boolean; pruned: boolean; message?: string };
  cleanup_warning?: string;
}

export interface ArtifactDTO {
  id: string;
  space_id: string;
  project_id: string;
  matter_id: string;
  run_id: string;
  visibility: "private" | "space" | "external_safe";
  name: string;
  media_type: string;
  sha256: string;
  size_bytes: number;
  created_at: string;
  expires_at?: string | null;
}

export interface CreateArtifactRequest {
  space_id: string;
  project_id?: string;
  matter_id?: string;
  run_id?: string;
  visibility?: "private" | "space" | "external_safe";
  name: string;
  media_type?: string;
  content: string;
  encoding?: "utf8" | "base64";
}

export interface SSEEnvelope {
  event: string;
  data: Record<string, unknown>;
}

export function subscribeSSE(
  onEvent: (env: SSEEnvelope) => void,
  onStatusChange?: (connected: boolean) => void,
): () => void {
  const es = new EventSource("/api/v1/events/stream");
  es.onopen = () => onStatusChange?.(true);
  es.onerror = () => onStatusChange?.(false);
  es.onmessage = (msg) => {
    try {
      const parsed = JSON.parse(msg.data) as SSEEnvelope;
      if (parsed && typeof parsed.event === "string") {
        onEvent(parsed);
      }
    } catch {
      // Ignore malformed SSE frames.
    }
  };
  return () => {
    es.close();
    onStatusChange?.(false);
  };
}
