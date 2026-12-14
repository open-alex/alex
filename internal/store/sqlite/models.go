package sqlite

// Flat GORM table models mirroring migrations/001_init.sql 1:1.
// Schema DDL is managed exclusively by explicit SQL migrations; AutoMigrate is forbidden.

type tenantRow struct {
	ID        string `gorm:"column:id;primaryKey"`
	Name      string `gorm:"column:name"`
	CreatedAt int64  `gorm:"column:created_at"`
}

func (tenantRow) TableName() string { return "tenants" }

type userRow struct {
	ID        string `gorm:"column:id;primaryKey"`
	TenantID  string `gorm:"column:tenant_id"`
	Username  string `gorm:"column:username"`
	Role      string `gorm:"column:role"`
	CreatedAt int64  `gorm:"column:created_at"`
}

func (userRow) TableName() string { return "users" }

type spaceRow struct {
	ID                  string `gorm:"column:id;primaryKey"`
	TenantID            string `gorm:"column:tenant_id;primaryKey"`
	OwnerUserID         string `gorm:"column:owner_user_id"`
	Name                string `gorm:"column:name"`
	Description         string `gorm:"column:description"`
	Tone                string `gorm:"column:tone"`
	IsDefault           bool   `gorm:"column:is_default"`
	NodePolicyMode      string `gorm:"column:node_policy_mode"`
	LockNodeBoundary    bool   `gorm:"column:lock_node_boundary"`
	DefaultNodeID       string `gorm:"column:default_node_id"`
	DefaultRequiresJSON string `gorm:"column:default_requires_json"`
	CreatedAt           int64  `gorm:"column:created_at"`
	UpdatedAt           int64  `gorm:"column:updated_at"`
}

func (spaceRow) TableName() string { return "spaces" }

type userSpaceSubscriptionRow struct {
	TenantID     string `gorm:"column:tenant_id;primaryKey"`
	UserID       string `gorm:"column:user_id;primaryKey"`
	SpaceID      string `gorm:"column:space_id;primaryKey"`
	State        string `gorm:"column:state"`
	Pinned       bool   `gorm:"column:pinned"`
	SortOrder    int    `gorm:"column:sort_order"`
	NotifyMode   string `gorm:"column:notify_mode"`
	LastViewedAt *int64 `gorm:"column:last_viewed_at"`
	CreatedAt    int64  `gorm:"column:created_at"`
	UpdatedAt    int64  `gorm:"column:updated_at"`
}

func (userSpaceSubscriptionRow) TableName() string { return "user_space_subscriptions" }

type spaceNodeBindingRow struct {
	TenantID  string `gorm:"column:tenant_id;primaryKey"`
	SpaceID   string `gorm:"column:space_id;primaryKey"`
	NodeID    string `gorm:"column:node_id;primaryKey"`
	CreatedAt int64  `gorm:"column:created_at"`
}

func (spaceNodeBindingRow) TableName() string { return "space_node_bindings" }

type projectRow struct {
	ID                  string `gorm:"column:id;primaryKey"`
	TenantID            string `gorm:"column:tenant_id"`
	SpaceID             string `gorm:"column:space_id"`
	OwnerUserID         string `gorm:"column:owner_user_id"`
	Slug                string `gorm:"column:slug"`
	Title               string `gorm:"column:title"`
	Description         string `gorm:"column:description"`
	BrainPath           string `gorm:"column:brain_path"`
	Status              string `gorm:"column:status"`
	NodePolicyMode      string `gorm:"column:node_policy_mode"`
	DefaultRequiresJSON string `gorm:"column:default_requires_json"`
	CreatedAt           int64  `gorm:"column:created_at"`
	UpdatedAt           int64  `gorm:"column:updated_at"`
}

func (projectRow) TableName() string { return "projects" }

type projectNodeBindingRow struct {
	TenantID  string `gorm:"column:tenant_id;primaryKey"`
	ProjectID string `gorm:"column:project_id;primaryKey"`
	NodeID    string `gorm:"column:node_id;primaryKey"`
	CreatedAt int64  `gorm:"column:created_at"`
}

func (projectNodeBindingRow) TableName() string { return "project_node_bindings" }

type repositoryRow struct {
	ID                  string `gorm:"column:id;primaryKey"`
	TenantID            string `gorm:"column:tenant_id"`
	SpaceID             string `gorm:"column:space_id"`
	OwnerUserID         string `gorm:"column:owner_user_id"`
	Slug                string `gorm:"column:slug"`
	Name                string `gorm:"column:name"`
	VCSType             string `gorm:"column:vcs_type"`
	RemoteURL           string `gorm:"column:remote_url"`
	NormalizedRemote    string `gorm:"column:normalized_remote"`
	DefaultBranch       string `gorm:"column:default_branch"`
	ProfilePath         string `gorm:"column:profile_path"`
	ProfileTagsJSON     string `gorm:"column:profile_tags_json"`
	ProfileSummary      string `gorm:"column:profile_summary"`
	ProfileRevision     string `gorm:"column:profile_revision"`
	ProfileNodeID       string `gorm:"column:profile_node_id"`
	AutoFetchEnabled    int    `gorm:"column:auto_fetch_enabled"`
	LastFetchedAt       *int64 `gorm:"column:last_fetched_at"`
	LastProfiledAt      *int64 `gorm:"column:last_profiled_at"`
	LastProfileError    string `gorm:"column:last_profile_error"`
	DeepProfileRevision string `gorm:"column:deep_profile_revision"`
	DeepProfileStatus   string `gorm:"column:deep_profile_status"`
	DeepProfileMatterID string `gorm:"column:deep_profile_matter_id"`
	DeepProfiledAt      *int64 `gorm:"column:deep_profiled_at"`
	CreatedAt           int64  `gorm:"column:created_at"`
	UpdatedAt           int64  `gorm:"column:updated_at"`
}

func (repositoryRow) TableName() string { return "repositories" }

type projectRepositoryRow struct {
	TenantID     string `gorm:"column:tenant_id;primaryKey"`
	ProjectID    string `gorm:"column:project_id;primaryKey"`
	RepositoryID string `gorm:"column:repository_id;primaryKey"`
	Alias        string `gorm:"column:alias"`
	IsPrimary    int    `gorm:"column:is_primary"`
	CreatedAt    int64  `gorm:"column:created_at"`
}

func (projectRepositoryRow) TableName() string { return "project_repositories" }

type repoNodeBindingRow struct {
	ID                    string `gorm:"column:id;primaryKey"`
	TenantID              string `gorm:"column:tenant_id"`
	RepositoryID          string `gorm:"column:repository_id"`
	NodeID                string `gorm:"column:node_id"`
	MountMode             string `gorm:"column:mount_mode"`
	LocalPath             string `gorm:"column:local_path"`
	AccessMode            string `gorm:"column:access_mode"`
	VerifyStatus          string `gorm:"column:verify_status"`
	ResolvedDefaultBranch string `gorm:"column:resolved_default_branch"`
	LastError             string `gorm:"column:last_error"`
	VerifiedAt            *int64 `gorm:"column:verified_at"`
	CreatedAt             int64  `gorm:"column:created_at"`
	UpdatedAt             int64  `gorm:"column:updated_at"`
}

func (repoNodeBindingRow) TableName() string { return "repo_node_bindings" }

type artifactRow struct {
	ID          string `gorm:"column:id;primaryKey"`
	TenantID    string `gorm:"column:tenant_id"`
	SpaceID     string `gorm:"column:space_id"`
	ProjectID   string `gorm:"column:project_id"`
	MatterID    string `gorm:"column:matter_id"`
	RunID       string `gorm:"column:run_id"`
	Visibility  string `gorm:"column:visibility"`
	Name        string `gorm:"column:name"`
	MediaType   string `gorm:"column:media_type"`
	BlobRelPath string `gorm:"column:blob_rel_path"`
	SHA256      string `gorm:"column:sha256"`
	SizeBytes   int64  `gorm:"column:size_bytes"`
	CreatedAt   int64  `gorm:"column:created_at"`
	ExpiresAt   *int64 `gorm:"column:expires_at"`
}

func (artifactRow) TableName() string { return "artifacts" }

type matterRow struct {
	ID                     string  `gorm:"column:id;primaryKey"`
	TenantID               string  `gorm:"column:tenant_id"`
	SpaceID                string  `gorm:"column:space_id"`
	ProjectID              string  `gorm:"column:project_id"`
	ParentMatterID         string  `gorm:"column:parent_matter_id"`
	RootMatterID           string  `gorm:"column:root_matter_id"`
	ThreadID               string  `gorm:"column:thread_id"`
	OriginThreadID         string  `gorm:"column:origin_thread_id"`
	OriginTurnID           string  `gorm:"column:origin_turn_id"`
	OwnerUserID            string  `gorm:"column:owner_user_id"`
	Kind                   string  `gorm:"column:kind"`
	Mode                   string  `gorm:"column:mode"`
	State                  string  `gorm:"column:state"`
	Title                  string  `gorm:"column:title"`
	SourceChannel          string  `gorm:"column:source_channel"`
	SourceActor            string  `gorm:"column:source_actor"`
	SourceRef              string  `gorm:"column:source_ref"`
	DedupKey               string  `gorm:"column:dedup_key"`
	ContextPackJSON        string  `gorm:"column:context_pack_json"`
	VisibilityCeiling      string  `gorm:"column:visibility_ceiling"`
	Audience               string  `gorm:"column:audience"`
	ReadOnlyLocked         bool    `gorm:"column:readonly_locked"`
	AllowedToolsRestricted bool    `gorm:"column:allowed_tools_restricted"`
	AllowedToolsJSON       string  `gorm:"column:allowed_tools_json"`
	MaxBudgetUSD           float64 `gorm:"column:max_budget_usd"`
	SpentUSD               float64 `gorm:"column:spent_usd"`
	CreatedAt              int64   `gorm:"column:created_at"`
	UpdatedAt              int64   `gorm:"column:updated_at"`
}

func (matterRow) TableName() string { return "matters" }

type stepRow struct {
	ID                    string `gorm:"column:id;primaryKey"`
	TenantID              string `gorm:"column:tenant_id"`
	MatterID              string `gorm:"column:matter_id"`
	Name                  string `gorm:"column:name"`
	State                 string `gorm:"column:state"`
	CapabilityProfile     string `gorm:"column:capability_profile"`
	CapabilityID          string `gorm:"column:capability_id"`
	PreferTagsJSON        string `gorm:"column:prefer_tags_json"`
	PreferredNodeID       string `gorm:"column:preferred_node_id"`
	Model                 string `gorm:"column:model"`
	ReasoningEffort       string `gorm:"column:reasoning_effort"`
	Prompt                string `gorm:"column:prompt"`
	Workdir               string `gorm:"column:workdir"`
	RepoDir               string `gorm:"column:repo_dir"`
	RepoIDsJSON           string `gorm:"column:repo_ids_json"`
	RepoAccessMode        string `gorm:"column:repo_access_mode"`
	BaseRef               string `gorm:"column:base_ref"`
	ReadOnly              bool   `gorm:"column:readonly"`
	FallbackHarnessesJSON string `gorm:"column:fallback_harnesses_json"`
	NodeSelectorJSON      string `gorm:"column:node_selector_json"`
	DependsOnJSON         string `gorm:"column:depends_on_json"`
	MaxHandoffs           int    `gorm:"column:max_handoffs"`
	HandoffCount          int    `gorm:"column:handoff_count"`
	MaxAutoFixRounds      int    `gorm:"column:max_auto_fix_rounds"`
	AutoFixCount          int    `gorm:"column:auto_fix_count"`
	CreatedAt             int64  `gorm:"column:created_at"`
	UpdatedAt             int64  `gorm:"column:updated_at"`
}

func (stepRow) TableName() string { return "steps" }

type runRow struct {
	StopRequested         bool    `gorm:"column:stop_requested"`
	ID                    string  `gorm:"column:id;primaryKey"`
	TenantID              string  `gorm:"column:tenant_id"`
	MatterID              *string `gorm:"column:matter_id"`
	StepID                *string `gorm:"column:step_id"`
	ThreadID              *string `gorm:"column:thread_id"`
	TurnID                *string `gorm:"column:turn_id"`
	NodeID                string  `gorm:"column:node_id"`
	HarnessInstanceID     string  `gorm:"column:harness_instance_id"`
	Model                 string  `gorm:"column:model"`
	ReasoningEffort       string  `gorm:"column:reasoning_effort"`
	State                 string  `gorm:"column:state"`
	ParkedSessionID       string  `gorm:"column:parked_session_id"`
	Workdir               string  `gorm:"column:workdir"`
	RepoDir               string  `gorm:"column:repo_dir"`
	BaseRef               string  `gorm:"column:base_ref"`
	WorktreePath          string  `gorm:"column:worktree_path"`
	LastCheckpointRef     string  `gorm:"column:last_checkpoint_ref"`
	ReadOnly              bool    `gorm:"column:readonly"`
	FallbackHarnessesJSON string  `gorm:"column:fallback_harnesses_json"`
	LastAckedSeq          int64   `gorm:"column:last_acked_seq"`
	TraceID               string  `gorm:"column:trace_id"`
	Prompt                string  `gorm:"column:prompt"`
	AttachmentsJSON       string  `gorm:"column:attachments_json"`
	Summary               string  `gorm:"column:summary"`
	ErrorCode             string  `gorm:"column:error_code"`
	ErrorMessage          string  `gorm:"column:error_message"`
	CacheReadTokens       *int64
	CacheWriteTokens      *int64
	ResumeRequested       *bool
	UsageBasis            string
	UsageBaseID           string
	CostSource            string `gorm:"column:cost_source"`
	WorktreeScope         string `gorm:"column:worktree_scope"`
	MaskFingerprint       string `gorm:"column:mask_fingerprint"`
	ToolProfile           string `gorm:"column:tool_profile"`
	ColdRetry             bool
	ReportedInput         *int64
	ReportedOutput        *int64
	ReportedRead          *int64
	ReportedWrite         *int64
	ReportedCost          *float64
	SessionWorkspace      string
	TokensIn              int64   `gorm:"column:tokens_in"`
	TokensOut             int64   `gorm:"column:tokens_out"`
	CostUSD               float64 `gorm:"column:cost_usd"`
	StartedAt             *int64  `gorm:"column:started_at"`
	FinishedAt            *int64  `gorm:"column:finished_at"`
	CreatedAt             int64   `gorm:"column:created_at"`
	UpdatedAt             int64   `gorm:"column:updated_at"`
}

func (runRow) TableName() string { return "runs" }

type gateRow struct {
	ID               string `gorm:"column:id;primaryKey"`
	TenantID         string `gorm:"column:tenant_id"`
	SpaceID          string `gorm:"column:space_id"`
	ThreadID         string `gorm:"column:thread_id"`
	MatterID         string `gorm:"column:matter_id"`
	StepID           string `gorm:"column:step_id"`
	RunID            string `gorm:"column:run_id"`
	OwnerUserID      string `gorm:"column:owner_user_id"`
	Kind             string `gorm:"column:kind"`
	Priority         string `gorm:"column:priority"`
	State            string `gorm:"column:state"`
	Title            string `gorm:"column:title"`
	Summary          string `gorm:"column:summary"`
	EvidenceRefsJSON string `gorm:"column:evidence_refs_json"`
	OptionsJSON      string `gorm:"column:options_json"`
	IdempotencyKey   string `gorm:"column:idempotency_key"`
	ChosenOption     string `gorm:"column:chosen_option"`
	DecisionNote     string `gorm:"column:decision_note"`
	ActorUserID      string `gorm:"column:actor_user_id"`
	DeferredUntil    *int64 `gorm:"column:deferred_until"`
	ExpiresAt        *int64 `gorm:"column:expires_at"`
	ResolvedAt       *int64 `gorm:"column:resolved_at"`
	CreatedAt        int64  `gorm:"column:created_at"`
	UpdatedAt        int64  `gorm:"column:updated_at"`
}

func (gateRow) TableName() string { return "gates" }

type nodeRow struct {
	ID                     string  `gorm:"column:id;primaryKey"`
	TenantID               string  `gorm:"column:tenant_id"`
	OwnerUserID            string  `gorm:"column:owner_user_id"`
	SharedScope            string  `gorm:"column:shared_scope"`
	Name                   string  `gorm:"column:name"`
	State                  string  `gorm:"column:state"`
	LabelsJSON             string  `gorm:"column:labels_json"`
	HarnessInstancesJSON   string  `gorm:"column:harness_instances_json"`
	HarnessDescriptorsJSON string  `gorm:"column:harness_descriptors_json"`
	CachedRepoKeysJSON     string  `gorm:"column:cached_repo_keys_json"`
	CapacitySlots          int     `gorm:"column:capacity_slots"`
	ActiveSlots            int     `gorm:"column:active_slots"`
	CPUUsage               float64 `gorm:"column:cpu_usage"`
	MemFreeBytes           int64   `gorm:"column:mem_free_bytes"`
	MemTotalBytes          int64   `gorm:"column:mem_total_bytes"`
	DiskFreeBytes          int64   `gorm:"column:disk_free_bytes"`
	DiskTotalBytes         int64   `gorm:"column:disk_total_bytes"`
	Hostname               string  `gorm:"column:hostname"`
	OSVersion              string  `gorm:"column:os_version"`
	Arch                   string  `gorm:"column:arch"`
	CPUCores               int     `gorm:"column:cpu_cores"`
	NodeVersion            string  `gorm:"column:node_version"`
	NodeCommit             string  `gorm:"column:node_commit"`
	CapabilitiesJSON       string  `gorm:"column:capabilities_json"`
	ProtocolVersion        int     `gorm:"column:protocol_version"`
	LastHeartbeatAt        *int64  `gorm:"column:last_heartbeat_at"`
	CreatedAt              int64   `gorm:"column:created_at"`
	UpdatedAt              int64   `gorm:"column:updated_at"`
}

func (nodeRow) TableName() string { return "nodes" }

type harnessHealthRow struct {
	TenantID          string `gorm:"column:tenant_id;primaryKey"`
	NodeID            string `gorm:"column:node_id;primaryKey"`
	HarnessInstanceID string `gorm:"column:harness_instance_id;primaryKey"`
	QuotaPool         string `gorm:"column:quota_pool"`
	State             string `gorm:"column:state"`
	CooldownUntil     *int64 `gorm:"column:cooldown_until"`
	LastReason        string `gorm:"column:last_reason"`
	UpdatedAt         int64  `gorm:"column:updated_at"`
}

func (harnessHealthRow) TableName() string { return "harness_health" }

type eventRow struct {
	ID          string `gorm:"column:id;primaryKey"`
	TenantID    string `gorm:"column:tenant_id"`
	SpaceID     string `gorm:"column:space_id"`
	Visibility  string `gorm:"column:visibility"`
	Admission   string `gorm:"column:admission"`
	Source      string `gorm:"column:source"`
	Identity    string `gorm:"column:identity"`
	Kind        string `gorm:"column:kind"`
	ActorUserID string `gorm:"column:actor_user_id"`
	ThreadID    string `gorm:"column:thread_id"`
	MatterID    string `gorm:"column:matter_id"`
	StepID      string `gorm:"column:step_id"`
	RunID       string `gorm:"column:run_id"`
	NodeID      string `gorm:"column:node_id"`
	GateID      string `gorm:"column:gate_id"`
	TraceID     string `gorm:"column:trace_id"`
	DedupKey    string `gorm:"column:dedup_key"`
	Summary     string `gorm:"column:summary"`
	PayloadJSON string `gorm:"column:payload_json"`
	OccurredAt  int64  `gorm:"column:occurred_at"`
}

func (eventRow) TableName() string { return "events" }

type outboxRow struct {
	ID             string `gorm:"column:id;primaryKey"`
	TenantID       string `gorm:"column:tenant_id"`
	Topic          string `gorm:"column:topic"`
	State          string `gorm:"column:state"`
	PayloadJSON    string `gorm:"column:payload_json"`
	IdempotencyKey string `gorm:"column:idempotency_key"`
	TraceID        string `gorm:"column:trace_id"`
	RunAt          int64  `gorm:"column:run_at"`
	LeasedUntil    *int64 `gorm:"column:leased_until"`
	Attempts       int    `gorm:"column:attempts"`
	MaxAttempts    int    `gorm:"column:max_attempts"`
	LastError      string `gorm:"column:last_error"`
	CreatedAt      int64  `gorm:"column:created_at"`
	UpdatedAt      int64  `gorm:"column:updated_at"`
}

func (outboxRow) TableName() string { return "outbox" }

type timerRow struct {
	OwnerUserID   string `gorm:"column:owner_user_id"`
	ID            string `gorm:"column:id;primaryKey"`
	TenantID      string `gorm:"column:tenant_id"`
	Kind          string `gorm:"column:kind"`
	State         string `gorm:"column:state"`
	Key           string `gorm:"column:key"`
	CancelOnKey   string `gorm:"column:cancel_on_key"`
	PayloadJSON   string `gorm:"column:payload_json"`
	TraceID       string `gorm:"column:trace_id"`
	FireAt        int64  `gorm:"column:fire_at"`
	LeasedUntil   *int64 `gorm:"column:leased_until"`
	Attempts      int    `gorm:"column:attempts"`
	MaxAttempts   int    `gorm:"column:max_attempts"`
	LastError     string `gorm:"column:last_error"`
	FirstFailedAt *int64 `gorm:"column:first_failed_at"`
	CreatedAt     int64  `gorm:"column:created_at"`
	UpdatedAt     int64  `gorm:"column:updated_at"`
}

func (timerRow) TableName() string { return "timers" }

type accessTokenRow struct {
	ID                     string `gorm:"column:id;primaryKey"`
	TenantID               string `gorm:"column:tenant_id"`
	UserID                 string `gorm:"column:user_id"`
	Name                   string `gorm:"column:name"`
	TokenHash              string `gorm:"column:token_hash"`
	ScopesJSON             string `gorm:"column:scopes_json"`
	RunID                  string `gorm:"column:run_id"`
	ThreadID               string `gorm:"column:thread_id"`
	TurnID                 string `gorm:"column:turn_id"`
	MatterID               string `gorm:"column:matter_id"`
	SpaceID                string `gorm:"column:space_id"`
	MaskID                 string `gorm:"column:agent_id"`
	Visibility             string `gorm:"column:visibility"`
	AllowedToolsRestricted int    `gorm:"column:allowed_tools_restricted"`
	AllowedToolsJSON       string `gorm:"column:allowed_tools_json"`
	ExpiresAt              *int64 `gorm:"column:expires_at"`
	RevokedAt              *int64 `gorm:"column:revoked_at"`
	CreatedAt              int64  `gorm:"column:created_at"`
}

func (accessTokenRow) TableName() string { return "access_tokens" }

type sessionRow struct {
	ID            string  `gorm:"column:id;primaryKey"`
	TenantID      string  `gorm:"column:tenant_id"`
	UserID        string  `gorm:"column:user_id"`
	AccessTokenID *string `gorm:"column:access_token_id"`
	SessionHash   string  `gorm:"column:session_hash"`
	CSRFToken     string  `gorm:"column:csrf_token"`
	UserAgent     string  `gorm:"column:user_agent"`
	ClientIP      string  `gorm:"column:client_ip"`
	ExpiresAt     int64   `gorm:"column:expires_at"`
	RevokedAt     *int64  `gorm:"column:revoked_at"`
	CreatedAt     int64   `gorm:"column:created_at"`
}

func (sessionRow) TableName() string { return "sessions" }

type pairingTokenRow struct {
	ID         string `gorm:"column:id;primaryKey"`
	TenantID   string `gorm:"column:tenant_id"`
	UserID     string `gorm:"column:user_id"`
	TokenHash  string `gorm:"column:token_hash"`
	NodeName   string `gorm:"column:node_name"`
	ExpiresAt  int64  `gorm:"column:expires_at"`
	ConsumedAt *int64 `gorm:"column:consumed_at"`
	CreatedAt  int64  `gorm:"column:created_at"`
}

func (pairingTokenRow) TableName() string { return "pairing_tokens" }

type nodeCredentialRow struct {
	ID        string `gorm:"column:id;primaryKey"`
	TenantID  string `gorm:"column:tenant_id"`
	NodeID    string `gorm:"column:node_id"`
	PublicKey []byte `gorm:"column:public_key"`
	TokenHash string `gorm:"column:token_hash"`
	RevokedAt *int64 `gorm:"column:revoked_at"`
	CreatedAt int64  `gorm:"column:created_at"`
}

func (nodeCredentialRow) TableName() string { return "node_credentials" }

type channelInstanceRow struct {
	ID                     string `gorm:"column:id;primaryKey"`
	TenantID               string `gorm:"column:tenant_id"`
	OwnerUserID            string `gorm:"column:owner_user_id"`
	PluginID               string `gorm:"column:plugin_id"`
	InstanceKey            string `gorm:"column:instance_key"`
	DisplayName            string `gorm:"column:display_name"`
	MaskID                 string `gorm:"column:mask_id"`
	Mode                   string `gorm:"column:mode"`
	Enabled                int    `gorm:"column:enabled"`
	IsSystemDefault        int    `gorm:"column:is_system_default"`
	OwnerExternalID        string `gorm:"column:owner_external_id"`
	AccessPolicy           string `gorm:"column:access_policy"`
	NonOwnerReplyText      string `gorm:"column:non_owner_reply_text"`
	AssistantMaskID        string `gorm:"column:assistant_mask_id"`
	AssistantExecMode      string `gorm:"column:assistant_exec_mode"`
	AssistantRiskAccepted  int    `gorm:"column:assistant_risk_accepted"`
	AssistantWhitelistJSON string `gorm:"column:assistant_whitelist_json"`
	ConfigJSON             string `gorm:"column:config_json"`
	HubTokenID             string `gorm:"column:hub_token_id"`
	Status                 string `gorm:"column:status"`
	LastError              string `gorm:"column:last_error"`
	LastHeartbeatAt        *int64 `gorm:"column:last_heartbeat_at"`
	CreatedAt              int64  `gorm:"column:created_at"`
	UpdatedAt              int64  `gorm:"column:updated_at"`
}

func (channelInstanceRow) TableName() string { return "channel_instances" }

type channelExternalAuditRow struct {
	ID               string `gorm:"column:id;primaryKey"`
	TenantID         string `gorm:"column:tenant_id"`
	OwnerUserID      string `gorm:"column:owner_user_id"`
	InstanceID       string `gorm:"column:instance_id"`
	SourceChannel    string `gorm:"column:source_channel"`
	ChatType         string `gorm:"column:chat_type"`
	ChatID           string `gorm:"column:chat_id"`
	SenderExternalID string `gorm:"column:sender_external_id"`
	SenderDisplay    string `gorm:"column:sender_display"`
	ThreadID         string `gorm:"column:thread_id"`
	TurnID           string `gorm:"column:turn_id"`
	ContextTurns     int    `gorm:"column:context_turns"`
	UserText         string `gorm:"column:user_text"`
	DraftReply       string `gorm:"column:draft_reply"`
	FinalReply       string `gorm:"column:final_reply"`
	Verdict          string `gorm:"column:verdict"`
	InputReason      string `gorm:"column:input_reason"`
	OutputReason     string `gorm:"column:output_reason"`
	InputLatencyMS   int64  `gorm:"column:input_latency_ms"`
	OutputLatencyMS  int64  `gorm:"column:output_latency_ms"`
	CreatedAt        int64  `gorm:"column:created_at"`
}

func (channelExternalAuditRow) TableName() string { return "channel_external_audits" }

type mergeQueueRow struct {
	ID             string `gorm:"column:id;primaryKey"`
	TenantID       string `gorm:"column:tenant_id"`
	RepoDir        string `gorm:"column:repo_dir"`
	TargetBranch   string `gorm:"column:target_branch"`
	MatterID       string `gorm:"column:matter_id"`
	NodeID         string `gorm:"column:node_id"`
	WorktreePath   string `gorm:"column:worktree_path"`
	UpstreamIntent string `gorm:"column:upstream_intent"`
	State          string `gorm:"column:state"`
	HeadSHA        string `gorm:"column:head_sha"`
	CreatedAt      int64  `gorm:"column:created_at"`
	UpdatedAt      int64  `gorm:"column:updated_at"`
}

func (mergeQueueRow) TableName() string { return "merge_queue" }

type threadRow struct {
	Topic         string `gorm:"column:topic"`
	ID            string `gorm:"column:id;primaryKey"`
	TenantID      string `gorm:"column:tenant_id"`
	SpaceID       string `gorm:"column:space_id"`
	ProjectID     string `gorm:"column:project_id"`
	RepoIDsJSON   string `gorm:"column:repo_ids_json"`
	OwnerUserID   string `gorm:"column:owner_user_id"`
	Kind          string `gorm:"column:kind"`
	State         string `gorm:"column:state"`
	Title         string `gorm:"column:title"`
	TitleLocked   int    `gorm:"column:title_locked"`
	StatusLine    string `gorm:"column:status_line"`
	OriginMaskID  string `gorm:"column:origin_mask_id"`
	SourceChannel string `gorm:"column:source_channel"`
	SourceActor   string `gorm:"column:source_actor"`
	WorktreeScope string `gorm:"column:worktree_scope"`
	LastTurnAt    *int64 `gorm:"column:last_turn_at"`
	CreatedAt     int64  `gorm:"column:created_at"`
	UpdatedAt     int64  `gorm:"column:updated_at"`
}

func (threadRow) TableName() string { return "threads" }

type turnRow struct {
	ID              string `gorm:"column:id;primaryKey"`
	TenantID        string `gorm:"column:tenant_id"`
	ThreadID        string `gorm:"column:thread_id"`
	Seq             int64  `gorm:"column:seq"`
	SourceChannel   string `gorm:"column:source_channel"`
	SourceActor     string `gorm:"column:source_actor"`
	SourceActorID   string `gorm:"column:source_actor_id"`
	SourceMessageID string `gorm:"column:source_message_id"`
	Origin          string `gorm:"column:origin"`
	SenderTrust     string `gorm:"column:sender_trust"`
	Audience        string `gorm:"column:audience"`
	UserText        string `gorm:"column:user_text"`
	QuotedJSON      string `gorm:"column:quoted_json"`
	AttachmentsJSON string `gorm:"column:attachments_json"`
	AssistantText   string `gorm:"column:assistant_text"`
	ActiveRunID     string `gorm:"column:active_run_id"`
	Status          string `gorm:"column:status"`
	ShowProcess     *int   `gorm:"column:show_process"`
	TriageMetaJSON  string `gorm:"column:triage_meta_json"`
	CreatedAt       int64  `gorm:"column:created_at"`
	CompletedAt     *int64 `gorm:"column:completed_at"`
	UpdatedAt       int64  `gorm:"column:updated_at"`
}

func (turnRow) TableName() string { return "turns" }

type frontDeskDisambiguationRow struct {
	ID               string `gorm:"column:id;primaryKey"`
	TenantID         string `gorm:"column:tenant_id"`
	MainThreadID     string `gorm:"column:main_thread_id"`
	TurnID           string `gorm:"column:turn_id"`
	OriginalPrompt   string `gorm:"column:original_prompt"`
	AttachmentsJSON  string `gorm:"column:attachments_json"`
	OptionsJSON      string `gorm:"column:options_json"`
	TraceJSON        string `gorm:"column:trace_json"`
	Status           string `gorm:"column:status"`
	ResolvedThreadID string `gorm:"column:resolved_thread_id"`
	CreatedAt        int64  `gorm:"column:created_at"`
	UpdatedAt        int64  `gorm:"column:updated_at"`
}

func (frontDeskDisambiguationRow) TableName() string { return "frontdesk_disambiguations" }

type threadSessionRow struct {
	TenantID          string `gorm:"column:tenant_id;primaryKey"`
	ThreadID          string `gorm:"column:thread_id;primaryKey"`
	MaskID            string `gorm:"column:mask_id;primaryKey"`
	NodeID            string `gorm:"column:node_id;primaryKey"`
	HarnessInstanceID string `gorm:"column:harness_instance_id;primaryKey"`
	WorkdirKey        string `gorm:"column:workdir_key;primaryKey"`
	NativeSessionID   string `gorm:"column:native_session_id"`
	MaskFingerprint   string `gorm:"column:mask_fingerprint"`
	ToolProfile       string `gorm:"column:tool_profile"`
	UpdatedAt         int64  `gorm:"column:updated_at"`
}

func (threadSessionRow) TableName() string { return "thread_sessions" }

type channelBindingRow struct {
	TenantID       string `gorm:"column:tenant_id;primaryKey"`
	Channel        string `gorm:"column:channel;primaryKey"`
	SessionKey     string `gorm:"column:session_key;primaryKey"`
	ChatID         string `gorm:"column:chat_id"`
	ThreadKey      string `gorm:"column:thread_key"`
	ChatType       string `gorm:"column:chat_type"`
	ActiveThreadID string `gorm:"column:active_thread_id"`
	MaskIDOverride string `gorm:"column:mask_id_override"`
	PrefsJSON      string `gorm:"column:prefs_json"`
	UpdatedAt      int64  `gorm:"column:updated_at"`
}

func (channelBindingRow) TableName() string { return "channel_bindings" }

type channelBindingThreadRow struct {
	TenantID     string `gorm:"column:tenant_id;primaryKey"`
	OwnerUserID  string `gorm:"column:owner_user_id"`
	Channel      string `gorm:"column:channel;primaryKey"`
	SessionKey   string `gorm:"column:session_key;primaryKey"`
	ThreadID     string `gorm:"column:thread_id;primaryKey"`
	Role         string `gorm:"column:role"`
	AutoCreated  int    `gorm:"column:auto_created"`
	LastRoutedAt int64  `gorm:"column:last_routed_at"`
	CreatedAt    int64  `gorm:"column:created_at"`
}

func (channelBindingThreadRow) TableName() string { return "channel_binding_threads" }

type channelMessageRefRow struct {
	TenantID          string `gorm:"column:tenant_id;primaryKey"`
	Channel           string `gorm:"column:channel;primaryKey"`
	ExternalMessageID string `gorm:"column:external_message_id;primaryKey"`
	ThreadID          string `gorm:"column:thread_id"`
	TurnID            string `gorm:"column:turn_id"`
	CreatedAt         int64  `gorm:"column:created_at"`
}

func (channelMessageRefRow) TableName() string { return "channel_message_refs" }

type channelLiveCardRow struct {
	ID                  string `gorm:"column:id;primaryKey"`
	TenantID            string `gorm:"column:tenant_id"`
	OwnerUserID         string `gorm:"column:owner_user_id"`
	Channel             string `gorm:"column:channel"`
	SessionKey          string `gorm:"column:session_key"`
	ChatID              string `gorm:"column:chat_id"`
	ThreadKey           string `gorm:"column:thread_key"`
	ChatType            string `gorm:"column:chat_type"`
	SubjectKind         string `gorm:"column:subject_kind"`
	ThreadID            string `gorm:"column:thread_id"`
	TurnID              string `gorm:"column:turn_id"`
	MatterID            string `gorm:"column:matter_id"`
	OriginMessageID     string `gorm:"column:origin_message_id"`
	CurrentRunID        string `gorm:"column:current_run_id"`
	ShowProcess         int    `gorm:"column:show_process"`
	Title               string `gorm:"column:title"`
	NodeID              string `gorm:"column:node_id"`
	Harness             string `gorm:"column:harness"`
	Model               string `gorm:"column:model"`
	WebURL              string `gorm:"column:web_url"`
	RenderStateJSON     string `gorm:"column:render_state_json"`
	LastRenderedVersion int64  `gorm:"column:last_rendered_version"`
	StartedAt           int64  `gorm:"column:started_at"`
	SettledAt           *int64 `gorm:"column:settled_at"`
	UpdatedAt           int64  `gorm:"column:updated_at"`
}

func (channelLiveCardRow) TableName() string { return "channel_live_cards" }

type threadInboxRow struct {
	ID                    string `gorm:"column:id;primaryKey"`
	TenantID              string `gorm:"column:tenant_id"`
	ThreadID              string `gorm:"column:thread_id"`
	SourceChannel         string `gorm:"column:source_channel"`
	SourceActor           string `gorm:"column:source_actor"`
	SourceActorID         string `gorm:"column:source_actor_id"`
	SourceMessageID       string `gorm:"column:source_message_id"`
	Origin                string `gorm:"column:origin"`
	SenderTrust           string `gorm:"column:sender_trust"`
	Audience              string `gorm:"column:audience"`
	Prompt                string `gorm:"column:prompt"`
	QuotedJSON            string `gorm:"column:quoted_json"`
	AttachmentsJSON       string `gorm:"column:attachments_json"`
	HarnessInstanceID     string `gorm:"column:harness_instance_id"`
	Model                 string `gorm:"column:model"`
	ReasoningEffort       string `gorm:"column:reasoning_effort"`
	Workdir               string `gorm:"column:workdir"`
	RepoDir               string `gorm:"column:repo_dir"`
	BaseRef               string `gorm:"column:base_ref"`
	ReadOnly              int    `gorm:"column:readonly"`
	ShowProcess           *int   `gorm:"column:show_process"`
	PreferredNodeID       string `gorm:"column:preferred_node_id"`
	SelectorJSON          string `gorm:"column:selector_json"`
	FallbackHarnessesJSON string `gorm:"column:fallback_harnesses_json"`
	Status                string `gorm:"column:status"`
	ConsumedTurnID        string `gorm:"column:consumed_turn_id"`
	CreatedAt             int64  `gorm:"column:created_at"`
	UpdatedAt             int64  `gorm:"column:updated_at"`
}

func (threadInboxRow) TableName() string { return "thread_inbox" }

type channelMaskRow struct {
	ID                     string `gorm:"column:id;primaryKey"`
	TenantID               string `gorm:"column:tenant_id;primaryKey"`
	OwnerUserID            string `gorm:"column:owner_user_id"`
	DisplayName            string `gorm:"column:display_name"`
	Description            string `gorm:"column:description"`
	Visibility             string `gorm:"column:visibility"`
	ReadOnlyDefault        int    `gorm:"column:readonly_default"`
	AllowedToolsRestricted int    `gorm:"column:allowed_tools_restricted"`
	AllowedToolsJSON       string `gorm:"column:allowed_tools_json"`
	DefaultSpaceID         string `gorm:"column:default_space_id"`
	DefaultCapabilityID    string `gorm:"column:default_capability_id"`
	PassRulesToSteps       int    `gorm:"column:pass_rules_to_steps"`
	Enabled                int    `gorm:"column:enabled"`
	CreatedAt              int64  `gorm:"column:created_at"`
	UpdatedAt              int64  `gorm:"column:updated_at"`
}

func (channelMaskRow) TableName() string { return "channel_masks" }

type eventAdmissionRuleRow struct {
	ID                  string `gorm:"column:id;primaryKey"`
	TenantID            string `gorm:"column:tenant_id"`
	SpaceID             string `gorm:"column:space_id"`
	OwnerUserID         string `gorm:"column:owner_user_id"`
	Name                string `gorm:"column:name"`
	SourcePattern       string `gorm:"column:source_pattern"`
	KindPattern         string `gorm:"column:kind_pattern"`
	SenderAllowlistJSON string `gorm:"column:sender_allowlist_json"`
	Admission           string `gorm:"column:admission"`
	Action              string `gorm:"column:action"`
	TargetThreadID      string `gorm:"column:target_thread_id"`
	AgentID             string `gorm:"column:agent_id"`
	Enabled             int    `gorm:"column:enabled"`
	Priority            int    `gorm:"column:priority"`
	CreatedAt           int64  `gorm:"column:created_at"`
	UpdatedAt           int64  `gorm:"column:updated_at"`
}

func (eventAdmissionRuleRow) TableName() string { return "event_admission_rules" }

type capabilityProfileRow struct {
	ID                 string `gorm:"column:id;primaryKey"`
	TenantID           string `gorm:"column:tenant_id;primaryKey"`
	Name               string `gorm:"column:name"`
	AllowedNodeIDsJSON string `gorm:"column:allowed_node_ids_json"`
	HarnessInstanceID  string `gorm:"column:harness_instance_id"`
	Model              string `gorm:"column:model"`
	ReasoningEffort    string `gorm:"column:reasoning_effort"`
	CandidatesJSON     string `gorm:"column:candidates_json"`
	FollowCapabilityID string `gorm:"column:follow_capability_id"`
	Tier               string `gorm:"column:tier"`
	TagsJSON           string `gorm:"column:tags_json"`
	WhenToUse          string `gorm:"column:when_to_use"`
	CostTier           string `gorm:"column:cost_tier"`
	SpeedTier          string `gorm:"column:speed_tier"`
	SupportsVision     bool   `gorm:"column:supports_vision"`
	FallbackIDsJSON    string `gorm:"column:fallback_ids_json"`
	Priority           int    `gorm:"column:priority"`
	IsDefault          bool   `gorm:"column:is_default"`
	Enabled            bool   `gorm:"column:enabled"`
	CreatedAt          int64  `gorm:"column:created_at"`
	UpdatedAt          int64  `gorm:"column:updated_at"`
}

func (capabilityProfileRow) TableName() string { return "capability_profiles" }

type externalMCPServerRow struct {
	ID              string `gorm:"column:id;primaryKey"`
	TenantID        string `gorm:"column:tenant_id"`
	OwnerUserID     string `gorm:"column:owner_user_id"`
	Name            string `gorm:"column:name"`
	PolicyKey       string `gorm:"column:policy_key"`
	URL             string `gorm:"column:url"`
	Command         string `gorm:"column:command"`
	ArgsJSON        string `gorm:"column:args_json"`
	BearerSecretRef string `gorm:"column:bearer_secret_ref"`
	ToolsSHA256     string `gorm:"column:tools_sha256"`
	ExternalSafe    int    `gorm:"column:external_safe"`
	CreatedAt       int64  `gorm:"column:created_at"`
	UpdatedAt       int64  `gorm:"column:updated_at"`
}

func (externalMCPServerRow) TableName() string { return "external_mcp_servers" }

type approvedSecretGrantRow struct {
	ID              string `gorm:"column:id;primaryKey"`
	TenantID        string `gorm:"column:tenant_id"`
	ActorUserID     string `gorm:"column:actor_user_id"`
	MatterID        string `gorm:"column:matter_id"`
	SpaceID         string `gorm:"column:space_id"`
	SecretName      string `gorm:"column:secret_name"`
	GrantedByGateID string `gorm:"column:granted_by_gate_id"`
	ReservedByRunID string `gorm:"column:reserved_by_run_id"`
	ConsumedByRunID string `gorm:"column:consumed_by_run_id"`
	ConsumedAt      *int64 `gorm:"column:consumed_at"`
	CreatedAt       int64  `gorm:"column:created_at"`
}

func (approvedSecretGrantRow) TableName() string { return "approved_secret_grants" }
