package server

import (
	"context"
	"crypto/subtle"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/hostinfo"
	"github.com/open-alex/alex/internal/mcp"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/reactor"
	"github.com/open-alex/alex/internal/server/webui"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/vault"
)

const (
	sessionCookieName  = "alex_session"
	csrfHeaderName     = "X-Alex-CSRF"
	maxAPIRequestBytes = 2 * 1024 * 1024
)

// Config configures the Hub HTTP/WSS/SSE server.
type Config struct {
	HubID             string
	ListenAddr        string
	PublicWebURL      string
	SecureCookie      bool
	MetricsAdminTok   string
	AllowStdioMCP     bool
	TrustedProxies    []netip.Prefix
	SecretStore       domain.SecretStore
	SAG2Index         domain.SAG2Index
	Channels          domain.ChannelController
	SettingsPersister domain.HubSettingsPersister
}

// Server wires together HTTP endpoints, auth, SSE broker, MCP gateway, and NodeHub WSS.
type Server struct {
	cfg               Config
	hubRoot           *fsroot.HubRoot
	brain             domain.BrainStore
	secrets           domain.SecretStore
	store             domain.Store
	engine            *engine.Service
	auth              *vault.AuthService
	mcpGW             *mcp.Gateway
	metrics           *obs.Metrics
	tracer            *obs.TracerBundle
	broker            *sseBroker
	nodeHub           *NodeHub
	presence          *reactor.PresenceTracker
	goalPolicy        *reactor.NotificationPolicy
	feishuSelf        *engine.FeishuSelfSyncManager
	channels          domain.ChannelController
	settingsPersister domain.HubSettingsPersister
	startedAt         time.Time

	settingsMu   sync.RWMutex // guards publicWebURL
	publicWebURL string

	loginMu       sync.Mutex // guards loginLimiters
	loginLimiters map[string]*ipLimiter

	feishuSSOMu       sync.Mutex // guards feishuSSOStates
	feishuSSOStates   map[string]feishuSSOPending
	feishuSSOExchange func(ctx context.Context, prov *feishuSSOProvider, code string) (string, error)
}

type ipLimiter struct {
	lim      *rate.Limiter
	lastSeen time.Time
}

type mcpStepPlannerAdapter struct {
	eng *engine.Service
}

func (a mcpStepPlannerAdapter) PlanAgentSteps(ctx context.Context, scope domain.AuthScope, matterID string, specs []mcp.StepPlanInput) (int, int, error) {
	if a.eng == nil {
		return 0, 0, errors.New("engine unavailable")
	}
	engSpecs := make([]engine.PlannedStepSpec, 0, len(specs))
	for _, s := range specs {
		engSpecs = append(engSpecs, engine.PlannedStepSpec{
			Name:              s.Name,
			CapabilityID:      s.CapabilityID,
			PreferTags:        s.PreferTags,
			PreferredNodeID:   s.PreferredNodeID,
			RepoIDs:           s.RepoIDs,
			HarnessInstanceID: s.HarnessInstanceID,
			Model:             s.Model,
			ReasoningEffort:   s.ReasoningEffort,
			Prompt:            s.Prompt,
			RepoDir:           s.RepoDir,
			BaseRef:           s.BaseRef,
			ReadOnly:          s.ReadOnly,
			DependsOn:         s.DependsOn,
			Selector: domain.NodeSelector{
				Requires: s.NodeRequires,
				Prefers:  s.NodePrefers,
			},
		})
	}
	res, err := a.eng.PlanSteps(ctx, scope, matterID, engSpecs)
	if err != nil {
		return 0, 0, err
	}
	return len(res.Steps), len(res.DispatchedRuns), nil
}

type mcpMatterOpenerAdapter struct {
	eng    *engine.Service
	store  domain.Store
	broker *sseBroker
}

func (a mcpMatterOpenerAdapter) OpenAgentMatter(ctx context.Context, scope domain.AuthScope, in mcp.OpenMatterInput) (domain.Matter, domain.Thread, error) {
	if a.eng == nil {
		return domain.Matter{}, domain.Thread{}, errors.New("engine unavailable")
	}
	var (
		matter domain.Matter
		thread domain.Thread
		err    error
	)
	if in.ThreadID != "" {
		// Always fork when called by an Agent inside a live Thread so the active turn stream stays intact.
		matter, thread, err = a.eng.PromoteThreadToMatter(ctx, scope, in.ThreadID, engine.PromoteThreadInput{
			Title:           in.Title,
			Kind:            in.Kind,
			Mode:            in.Mode,
			Intent:          in.Intent,
			OriginTurnID:    in.OriginTurnID,
			ParentMatterID:  in.ParentMatterID,
			ProjectID:       in.ProjectID,
			RepoIDs:         in.RepoIDs,
			CapabilityID:    in.CapabilityID,
			PreferTags:      in.PreferTags,
			PreferredNodeID: in.PreferredNodeID,
			Selector: domain.NodeSelector{
				Requires: in.NodeRequires,
				Prefers:  in.NodePrefers,
			},
			ReadOnly:              in.ReadOnly,
			CallerVisibility:      in.CallerVisibility,
			CallerToolsRestricted: in.CallerToolsRestricted,
			CallerAllowedTools:    in.CallerAllowedTools,
			MaxBudgetUSD:          in.MaxBudgetUSD,
			Fork:                  true,
			AutoDispatch:          true,
		})
	} else {
		matter, err = a.eng.CreateMatter(ctx, scope, engine.CreateMatterInput{
			SpaceID:               in.SpaceID,
			ProjectID:             in.ProjectID,
			ParentMatterID:        in.ParentMatterID,
			RepoIDs:               in.RepoIDs,
			Title:                 in.Title,
			Kind:                  in.Kind,
			Mode:                  in.Mode,
			Intent:                in.Intent,
			SourceChannel:         "mcp",
			ReadOnly:              in.ReadOnly,
			CallerVisibility:      in.CallerVisibility,
			CallerToolsRestricted: in.CallerToolsRestricted,
			CallerAllowedTools:    in.CallerAllowedTools,
			MaxBudgetUSD:          in.MaxBudgetUSD,
		})
		if err == nil && a.store != nil && matter.ThreadID != "" {
			if t, tErr := a.store.Threads().GetThread(ctx, scope, matter.ThreadID); tErr == nil {
				thread = t
			}
		}
	}
	if err != nil {
		return domain.Matter{}, domain.Thread{}, err
	}
	if a.broker != nil {
		var runID, nodeID, harness, model, sourceChannel, originMsgID string
		var originShowProcess *bool
		if a.store != nil {
			if matter.OriginTurnID != "" {
				if ot, tErr := a.store.Threads().GetTurn(ctx, scope, matter.OriginTurnID); tErr == nil {
					sourceChannel = strings.TrimSpace(ot.SourceChannel)
					originMsgID = strings.TrimSpace(ot.SourceMessageID)
					originShowProcess = ot.ShowProcess
				}
			}
			if sourceChannel == "" && matter.OriginThreadID != "" {
				if oth, thErr := a.store.Threads().GetThread(ctx, scope, matter.OriginThreadID); thErr == nil {
					sourceChannel = strings.TrimSpace(oth.SourceChannel)
				}
			}
			if runs, rErr := a.store.Runs().ListRunsByMatter(ctx, scope, matter.ID); rErr == nil && len(runs) > 0 {
				latest := runs[len(runs)-1]
				runID = latest.ID
				nodeID = latest.NodeID
				harness = latest.HarnessInstanceID
				model = latest.Model
			}
		}
		matterPayload := map[string]any{
			"matter_id":         matter.ID,
			"thread_id":         thread.ID,
			"run_id":            runID,
			"origin_thread_id":  matter.OriginThreadID,
			"origin_turn_id":    matter.OriginTurnID,
			"origin_message_id": originMsgID,
			"source_channel":    sourceChannel,
			"node_id":           nodeID,
			"harness":           harness,
			"model":             model,
			"readonly":          in.ReadOnly,
			"title":             matter.Title,
		}
		if originShowProcess != nil {
			matterPayload["show_process"] = *originShowProcess
		}
		a.broker.Publish(scope.TenantID, "matter.created", matterPayload)
	}
	return matter, thread, nil
}

const maxThreadUpdatesPerRun = 8

type mcpThreadUpdateAdapter struct {
	store  domain.Store
	eng    *engine.Service
	broker *sseBroker

	mu     sync.Mutex // guards counts
	counts map[string]int
}

type mcpPermissionRequesterAdapter struct {
	eng *engine.Service
}

func (a mcpPermissionRequesterAdapter) RequestCapabilityPermission(ctx context.Context, scope domain.AuthScope, in mcp.CapabilityPermissionInput) (domain.Gate, error) {
	return a.eng.RequestCapabilityPermission(ctx, scope, engine.CapabilityPermissionInput{
		SpaceID:       in.SpaceID,
		ThreadID:      in.ThreadID,
		MatterID:      in.MatterID,
		RunID:         in.RunID,
		ReadOnly:      in.ReadOnly,
		Capability:    in.Capability,
		Title:         in.Title,
		Reason:        in.Reason,
		FallbackLabel: in.FallbackLabel,
		SetupURL:      in.SetupURL,
		ResumePrompt:  in.ResumePrompt,
	})
}

func newMCPThreadUpdateAdapter(store domain.Store, eng *engine.Service, broker *sseBroker) *mcpThreadUpdateAdapter {
	return &mcpThreadUpdateAdapter{
		store:  store,
		eng:    eng,
		broker: broker,
		counts: make(map[string]int),
	}
}

type mcpEgressAdapter struct {
	eng *engine.Service
}

func (a mcpEgressAdapter) SendOwnerPrivateDM(ctx context.Context, scope domain.AuthScope, preferredChannel, title, body, threadID, matterID string) error {
	if a.eng == nil {
		return errors.New("engine unavailable")
	}
	return a.eng.SendOwnerPrivateDM(ctx, scope, preferredChannel, title, body, threadID, matterID)
}

func (a mcpEgressAdapter) PreviewDisclosure(ctx context.Context, scope domain.AuthScope, draftText string) (bool, []string) {
	if a.eng == nil {
		return true, nil
	}
	res := a.eng.PreviewDisclosure(ctx, scope, draftText)
	if res.Safe {
		return true, nil
	}
	out := make([]string, 0, len(res.Findings))
	for _, f := range res.Findings {
		out = append(out, f.Rule+": "+f.Match)
	}
	return false, out
}

func (a *mcpThreadUpdateAdapter) PostThreadUpdate(ctx context.Context, scope domain.AuthScope, in mcp.ThreadUpdateInput) (mcp.ThreadUpdateResult, error) {
	if a.store == nil {
		return mcp.ThreadUpdateResult{}, errors.New("store unavailable")
	}
	thread, err := a.store.Threads().GetThread(ctx, scope, in.ThreadID)
	if err != nil {
		return mcp.ThreadUpdateResult{}, fmt.Errorf("thread_update.get_thread(%s): %w", in.ThreadID, err)
	}
	if boundSpace := strings.TrimSpace(in.SpaceID); boundSpace != "" && strings.TrimSpace(thread.SpaceID) != boundSpace {
		return mcp.ThreadUpdateResult{}, fmt.Errorf("cross-space thread update denied (%q != %q): %w", thread.SpaceID, boundSpace, domain.ErrForbidden)
	}
	key := strings.TrimSpace(in.RunID)
	if key == "" {
		key = in.ThreadID
	}
	a.mu.Lock()
	if len(a.counts) > 2048 {
		clear(a.counts)
	}
	seq := a.counts[key] + 1
	if in.RunID != "" && seq > maxThreadUpdatesPerRun {
		a.mu.Unlock()
		return mcp.ThreadUpdateResult{}, fmt.Errorf("alex_post_update limit reached (%d per run)", maxThreadUpdatesPerRun)
	}
	a.counts[key] = seq
	a.mu.Unlock()

	now := time.Now().UTC()
	eventID := domain.NewID()
	spaceID := in.SpaceID
	if spaceID == "" {
		spaceID = thread.SpaceID
	}
	matterID := in.MatterID
	replyToMsgID := ""
	if matterID != "" {
		if m, mErr := a.store.Matters().GetMatter(ctx, scope, matterID); mErr == nil && m.OriginTurnID != "" {
			if ot, otErr := a.store.Threads().GetTurn(ctx, scope, m.OriginTurnID); otErr == nil {
				replyToMsgID = strings.TrimSpace(ot.SourceMessageID)
			}
		}
	}
	if replyToMsgID == "" && in.TurnID != "" {
		if t, tErr := a.store.Threads().GetTurn(ctx, scope, in.TurnID); tErr == nil {
			replyToMsgID = strings.TrimSpace(t.SourceMessageID)
		}
	}
	// Tier-3 0ms deterministic egress checkpoint on alex_post_update for shared-group threads (A11.4).
	outTitle := in.Title
	outMarkdown := in.Markdown
	if a.eng != nil {
		isSharedGroup := false
		if bindings, bErr := a.store.Routing().ListChannelBindingsByThread(ctx, scope, thread.ID); bErr == nil {
			for _, b := range bindings {
				if bt := strings.ToLower(strings.TrimSpace(b.ChatType)); bt != "" && bt != "p2p" {
					isSharedGroup = true
					break
				}
			}
		}
		if !isSharedGroup && in.TurnID != "" {
			if t, tErr := a.store.Threads().GetTurn(ctx, scope, in.TurnID); tErr == nil && t.Audience == domain.AudienceSharedGroup {
				isSharedGroup = true
			}
		}
		if isSharedGroup {
			safeMD, diverted := a.eng.GuardSharedGroupEgress(ctx, scope, domain.AudienceSharedGroup, thread.SourceChannel, thread.ID, matterID, outTitle, outTitle+"\n"+outMarkdown)
			if diverted {
				outTitle = ""
				outMarkdown = safeMD
			}
		}
	}
	payloadMap := map[string]any{
		"event_id":            eventID,
		"thread_id":           thread.ID,
		"turn_id":             in.TurnID,
		"run_id":              in.RunID,
		"matter_id":           matterID,
		"space_id":            spaceID,
		"source_channel":      thread.SourceChannel,
		"reply_to_message_id": replyToMsgID,
		"title":               outTitle,
		"markdown":            outMarkdown,
		"link_url":            in.LinkURL,
		"link_label":          in.LinkLabel,
		"seq":                 seq,
		"occurred_at":         now,
	}
	payloadJSON, mErr := json.Marshal(payloadMap)
	if mErr != nil {
		payloadJSON = []byte("{}")
	}
	summary := outTitle
	if summary == "" {
		summary = outMarkdown
	}
	if rs := []rune(summary); len(rs) > 120 {
		summary = string(rs[:120]) + "…"
	}
	if err := a.store.Events().AppendEvent(ctx, scope, domain.Event{
		ID:          eventID,
		SpaceID:     spaceID,
		Visibility:  domain.VisibilityPrivate,
		Source:      "mcp",
		Identity:    domain.IdentityBot,
		Kind:        "thread.update",
		MatterID:    matterID,
		RunID:       in.RunID,
		Summary:     summary,
		PayloadJSON: payloadJSON,
		OccurredAt:  now,
	}); err != nil {
		return mcp.ThreadUpdateResult{}, fmt.Errorf("thread_update.append_event: %w", err)
	}
	if a.broker != nil {
		a.broker.Publish(scope.TenantID, "thread.update", payloadMap)
	}
	return mcp.ThreadUpdateResult{
		EventID:  eventID,
		ThreadID: thread.ID,
		Seq:      seq,
	}, nil
}

type mcpArtifactAdapter struct {
	eng *engine.Service
}

func (a mcpArtifactAdapter) PutArtifact(ctx context.Context, scope domain.AuthScope, in mcp.ArtifactPutRequest) (domain.Artifact, error) {
	if a.eng == nil {
		return domain.Artifact{}, errors.New("engine unavailable")
	}
	return a.eng.PutArtifact(ctx, scope, engine.PutArtifactInput{
		SpaceID:    in.SpaceID,
		ProjectID:  in.ProjectID,
		MatterID:   in.MatterID,
		RunID:      in.RunID,
		Visibility: in.Visibility,
		Name:       in.Name,
		MediaType:  in.MediaType,
		Body:       in.Body,
	})
}

func (a mcpArtifactAdapter) GetArtifact(ctx context.Context, scope domain.AuthScope, id, callerSpaceID string, maxVis domain.Visibility) (domain.Artifact, []byte, error) {
	if a.eng == nil {
		return domain.Artifact{}, nil, errors.New("engine unavailable")
	}
	return a.eng.GetArtifact(ctx, scope, id, callerSpaceID, maxVis)
}

// New constructs a Server ready to mount on an http.Server.
func New(
	cfg Config,
	hubRoot *fsroot.HubRoot,
	store domain.Store,
	eng *engine.Service,
	auth *vault.AuthService,
	metrics *obs.Metrics,
	tracer *obs.TracerBundle,
) *Server {
	hostinfo.Process()
	if cfg.HubID == "" {
		cfg.HubID = fsroot.DefaultHubID
	}
	if metrics == nil {
		metrics = obs.NewMetrics()
	}
	if tracer == nil {
		tracer = obs.NewLocalTracer(512)
	}
	broker := newSSEBroker(metrics)
	var (
		writeHTML        func(relPath string, data []byte) error
		appendTranscript TranscriptAppender
		brainStore       domain.BrainStore
		concreteBrain    *fsroot.BrainStore
		secretStore      domain.SecretStore
	)
	if hubRoot != nil {
		writeHTML = func(relPath string, data []byte) error {
			return hubRoot.WriteAtomic(relPath, data, 0o600)
		}
		appendTranscript = hubRoot.AppendTranscript
		concreteBrain = fsroot.NewBrainStore(hubRoot)
		brainStore = concreteBrain
		if cfg.SecretStore != nil {
			secretStore = cfg.SecretStore
		} else if ss, ssErr := vault.OpenFileSecretStore(hubRoot); ssErr == nil {
			secretStore = ss
		} else {
			obs.Logger(context.Background()).Error("failed to initialize vault secret store", "err", ssErr)
		}
	} else if cfg.SecretStore != nil {
		secretStore = cfg.SecretStore
	}
	presence := reactor.NewPresenceTracker(2 * time.Minute)
	notifier := reactor.NewNotificationPolicy(presence, reactor.NotificationPolicyConfig{})
	adminAdapter := &mcpAdminAdapter{}
	mcpGW := mcp.NewGateway(mcp.Deps{
		Access:             store.Capabilities(),
		ExternalMCP:        store.ExternalMCP(),
		Events:             store.Events(),
		Matters:            store.Matters(),
		Nodes:              store.Nodes(),
		Capabilities:       mcpCapabilityListerAdapter{eng: eng, store: store},
		ProjectMeta:        mcpProjectMetaAdapter{eng: eng},
		Admin:              adminAdapter,
		Brain:              brainStore,
		Knowledge:          eng,
		Graph:              eng,
		Secrets:            secretStore,
		Pinner:             eng,
		Pitfalls:           eng,
		Planner:            mcpStepPlannerAdapter{eng: eng},
		MatterOpener:       mcpMatterOpenerAdapter{eng: eng, store: store, broker: broker},
		TimerScheduler:     mcpTimerSchedulerAdapter{eng: eng},
		Updates:            newMCPThreadUpdateAdapter(store, eng, broker),
		Egress:             mcpEgressAdapter{eng: eng},
		SecretGrants:       eng,
		PermissionRequests: mcpPermissionRequesterAdapter{eng: eng},
		Artifacts:          mcpArtifactAdapter{eng: eng},
		Metrics:            metrics,
		WriteHTML:          writeHTML,
		OnPolicyRotated: func(scope domain.AuthScope, serverName, _, _ string) {
			if broker != nil {
				broker.Publish(scope.TenantID, "mcp.policy_rotated", map[string]any{
					"kind":        "mcp.policy_rotated",
					"server_name": serverName,
					"notice":      true,
					"summary":     fmt.Sprintf("外部 MCP 服务「%s」工具目录已变更，旧授权已失效，请在能力接入页重新确认范围。", serverName),
					"occurred_at": time.Now().UTC(),
				})
			}
		},
		AllowStdioMCP: cfg.AllowStdioMCP,
	})
	nodeHub := NewNodeHub(cfg.HubID, store, auth, eng, metrics, broker, appendTranscript)
	nodeHub.SetSecretStore(secretStore)
	if eng != nil {
		eng.SetBrainStore(brainStore)
		if hubRoot != nil {
			eng.SetArtifactStore(hubRoot)
		}
		if secretStore != nil {
			eng.SetSecretStore(secretStore)
		}
		if cfg.SAG2Index != nil {
			eng.SetSAG2Index(cfg.SAG2Index)
			if concreteBrain != nil {
				concreteBrain.SetOnWriteHook(func(ctx context.Context, scope domain.AuthScope, doc domain.BrainDoc) {
					if iErr := eng.IndexBrainDoc(ctx, scope, doc); iErr != nil {
						obs.Logger(ctx).Warn("incremental sag2 index failed", "path", doc.Path, "err", iErr)
					}
				})
				concreteBrain.SetOnDeleteHook(func(ctx context.Context, scope domain.AuthScope, docPath string) {
					if dErr := cfg.SAG2Index.DeleteDoc(ctx, scope, docPath); dErr != nil {
						obs.Logger(ctx).Warn("incremental sag2 delete failed", "path", docPath, "err", dErr)
					}
				})
			}
		}
		eng.SetCommander(nodeHub)
		eng.SetGateOpenedHook(func(g domain.Gate) {
			now := time.Now().UTC()
			decision := notifier.Evaluate(reactor.NotificationRequest{
				UserID:   g.OwnerUserID,
				MatterID: g.MatterID,
				DedupKey: "gate:" + g.ID,
				Priority: g.Priority,
				Kind:     "gate.opened",
			}, now)
			auditPayload, mErr := json.Marshal(map[string]any{
				"gate_id":           g.ID,
				"priority":          string(g.Priority),
				"escalate_external": decision.Deliver,
				"reason":            decision.Reason,
				"coalesced":         decision.Coalesced,
				"quiet_hours":       decision.SuppressedByQuietHours,
				"rate_limited":      decision.RateLimited,
			})
			if mErr != nil {
				auditPayload = []byte("{}")
			}
			scope := domain.AuthScope{TenantID: g.TenantID, UserID: g.OwnerUserID}
			if scope.TenantID != "" {
				if err := store.Events().AppendEvent(context.Background(), scope, domain.Event{
					SpaceID:     g.SpaceID,
					Visibility:  domain.VisibilityPrivate,
					Source:      "presence",
					Identity:    domain.IdentitySystem,
					Kind:        "decision.presence.evaluated",
					MatterID:    g.MatterID,
					GateID:      g.ID,
					Summary:     fmt.Sprintf("gate escalation=%t (%s)", decision.Deliver, decision.Reason),
					PayloadJSON: auditPayload,
					OccurredAt:  now,
				}); err != nil {
					obs.Logger(context.Background()).Warn("append presence decision audit failed", "gate_id", g.ID, "err", err)
				}
			}
			sourceChannel := ""
			originMsgID := ""
			if scope.TenantID != "" && g.MatterID != "" {
				if m, mLookupErr := store.Matters().GetMatter(context.Background(), scope, g.MatterID); mLookupErr == nil {
					sourceChannel = m.SourceChannel
					if m.OriginTurnID != "" {
						if ot, otErr := store.Threads().GetTurn(context.Background(), scope, m.OriginTurnID); otErr == nil {
							originMsgID = strings.TrimSpace(ot.SourceMessageID)
						}
					}
				}
			}
			if sourceChannel == "" && scope.TenantID != "" && g.ThreadID != "" {
				if th, tLookupErr := store.Threads().GetThread(context.Background(), scope, g.ThreadID); tLookupErr == nil {
					sourceChannel = th.SourceChannel
				}
			}
			if originMsgID == "" && scope.TenantID != "" && g.ThreadID != "" {
				if turns, tErr := store.Threads().ListTurnsByThread(context.Background(), scope, g.ThreadID, 5); tErr == nil {
					for i := len(turns) - 1; i >= 0; i-- {
						if mid := strings.TrimSpace(turns[i].SourceMessageID); mid != "" && turns[i].Origin == "channel" {
							originMsgID = mid
							break
						}
					}
				}
			}
			targetChannel := sourceChannel
			if isUnboundSourceChannel(targetChannel) && store != nil && scope.TenantID != "" {
				if defInst, okDef, dErr := store.Channels().GetSystemDefaultChannelInstance(context.Background(), scope); dErr == nil && okDef && defInst.Enabled && strings.TrimSpace(defInst.OwnerExternalID) != "" {
					targetChannel = defInst.SourceChannelTag()
				} else {
					targetChannel = ""
				}
			}
			ownerOnlyDelivery := domain.IsSensitiveGateKind(g.Kind)
			// Opus A10 P2-2 + A11.4: even non-sensitive Gates on shared_group threads divert to Owner DM
			// when their title/summary contains host paths, internal IPs, or private environment terms.
			if !ownerOnlyDelivery && eng != nil && scope.TenantID != "" {
				isSharedGroup := false
				if g.MatterID != "" {
					if m, mErr := store.Matters().GetMatter(context.Background(), scope, g.MatterID); mErr == nil && m.Audience == domain.AudienceSharedGroup {
						isSharedGroup = true
					}
				}
				if !isSharedGroup && g.ThreadID != "" {
					if bindings, bErr := store.Routing().ListChannelBindingsByThread(context.Background(), scope, g.ThreadID); bErr == nil {
						for _, b := range bindings {
							if bt := strings.ToLower(strings.TrimSpace(b.ChatType)); bt != "" && bt != "p2p" {
								isSharedGroup = true
								break
							}
						}
					}
				}
				if isSharedGroup && !eng.PreviewDisclosure(context.Background(), scope, g.Title+"\n"+g.Summary).Safe {
					ownerOnlyDelivery = true
				}
			}
			broker.Publish(g.TenantID, "gate.opened", map[string]any{
				"gate":                toGateDTO(g),
				"source_channel":      sourceChannel,
				"target_channel":      targetChannel,
				"origin_message_id":   originMsgID,
				"escalate_external":   decision.Deliver,
				"presence_reason":     decision.Reason,
				"owner_only_delivery": ownerOnlyDelivery,
			})
		})
		eng.SetTurnCreatedHook(func(tenantID string, turn domain.Turn, run domain.Run, linkedMatter *domain.Matter, mergedCount int) {
			matterID := ""
			if linkedMatter != nil {
				matterID = linkedMatter.ID
			}
			turnPayload := map[string]any{
				"thread_id":         turn.ThreadID,
				"turn_id":           turn.ID,
				"run_id":            run.ID,
				"matter_id":         matterID,
				"origin":            turn.Origin,
				"source_channel":    turn.SourceChannel,
				"source_message_id": turn.SourceMessageID,
				"user_text":         turn.UserText,
				"harness":           run.HarnessInstanceID,
				"model":             run.Model,
				"from_inbox":        mergedCount > 0,
				"merged_count":      mergedCount,
			}
			if turn.ShowProcess != nil {
				turnPayload["show_process"] = *turn.ShowProcess
			}
			broker.Publish(tenantID, "turn.created", turnPayload)
		})
		eng.SetTurnTerminalHook(func(tenantID string, run domain.Run) {
			broker.Publish(tenantID, "turn.terminal", map[string]any{
				"thread_id":           run.ThreadID,
				"turn_id":             run.TurnID,
				"run_id":              run.ID,
				"matter_id":           run.MatterID,
				"node_id":             run.NodeID,
				"harness_instance_id": run.HarnessInstanceID,
				"model":               run.Model,
				"terminal_state":      string(run.State),
				"error_code":          run.ErrorCode,
				"error_message":       run.ErrorMessage,
				"tokens_in":           run.TokensIn,
				"tokens_out":          run.TokensOut,
				"cost_usd":            run.CostUSD,
			})
		})
		eng.SetThreadInboxHook(func(tenantID, threadID string, queuedCount int) {
			broker.Publish(tenantID, "thread.inbox.updated", map[string]any{
				"thread_id":    threadID,
				"queued_count": queuedCount,
			})
		})
		eng.SetThreadUpdatedHook(func(tenantID string, th domain.Thread) {
			broker.Publish(tenantID, "thread.updated", map[string]any{
				"thread_id": th.ID,
				"space_id":  th.SpaceID,
				"title":     th.Title,
			})
		})
		eng.SetMatterMilestoneHook(func(payload engine.MatterMilestonePayload, turn domain.Turn) {
			var decision reactor.NotificationDecision
			if payload.SuppressExternalEcho {
				decision = reactor.NotificationDecision{
					Deliver: false,
					Reason:  "suppressed_owner_manual_action",
				}
			} else {
				prio := domain.GatePriorityNormal
				if payload.ToState == domain.MatterStateWaitingHuman {
					prio = domain.GatePriorityUrgent
				}
				srcCh := strings.ToLower(strings.TrimSpace(payload.SourceChannel))
				fromExternalChannel := srcCh != "" && srcCh != "web" && srcCh != "engine" && srcCh != "system" && srcCh != "mcp"
				isChannelRelevant := payload.ToState == domain.MatterStateVerifying ||
					payload.ToState == domain.MatterStateDone ||
					payload.ToState == domain.MatterStateWaitingHuman ||
					payload.ToState == domain.MatterStateCanceled
				decision = notifier.Evaluate(reactor.NotificationRequest{
					UserID:         payload.UserID,
					MatterID:       payload.MatterID,
					DedupKey:       fmt.Sprintf("milestone:%s:%s:%d", payload.MatterID, payload.ToState, payload.OccurredAt.Unix()),
					Priority:       prio,
					Kind:           "matter.milestone",
					BypassPresence: fromExternalChannel && isChannelRelevant,
				}, time.Now().UTC())
			}
			originMsgID := ""
			if payload.TenantID != "" && payload.OriginTurnID != "" {
				lookupScope := domain.AuthScope{TenantID: payload.TenantID, UserID: payload.UserID}
				if origTurn, tErr := store.Threads().GetTurn(context.Background(), lookupScope, payload.OriginTurnID); tErr == nil {
					originMsgID = strings.TrimSpace(origTurn.SourceMessageID)
				}
			}
			targetChannel := strings.TrimSpace(payload.SourceChannel)
			if isUnboundSourceChannel(targetChannel) && store != nil && payload.TenantID != "" {
				lookupScope := domain.AuthScope{TenantID: payload.TenantID, UserID: payload.UserID}
				if lookupScope.UserID == "" {
					lookupScope.UserID = domain.DefaultOwnerUserID
				}
				if defInst, okDef, dErr := store.Channels().GetSystemDefaultChannelInstance(context.Background(), lookupScope); dErr == nil && okDef && defInst.Enabled && strings.TrimSpace(defInst.OwnerExternalID) != "" {
					targetChannel = defInst.SourceChannelTag()
				} else {
					targetChannel = ""
				}
			}
			outSummary := payload.Summary
			outText := turn.AssistantText
			if payload.Audience == domain.AudienceSharedGroup && eng != nil {
				egressScope := domain.AuthScope{TenantID: payload.TenantID, UserID: payload.UserID}
				if egressScope.UserID == "" {
					egressScope.UserID = domain.DefaultOwnerUserID
				}
				if safeSum, div := eng.GuardSharedGroupEgress(context.Background(), egressScope, domain.AudienceSharedGroup, payload.SourceChannel, payload.OriginThreadID, payload.MatterID, payload.Title, outSummary); div {
					outSummary = safeSum
				}
				if safeTxt, div := eng.GuardSharedGroupEgress(context.Background(), egressScope, domain.AudienceSharedGroup, payload.SourceChannel, payload.OriginThreadID, payload.MatterID, payload.Title, outText); div {
					outText = safeTxt
				}
			}
			broker.Publish(payload.TenantID, "matter.milestone", map[string]any{
				"matter_id":              payload.MatterID,
				"matter_thread_id":       payload.MatterThreadID,
				"origin_thread_id":       payload.OriginThreadID,
				"origin_turn_id":         payload.OriginTurnID,
				"origin_message_id":      originMsgID,
				"source_channel":         payload.SourceChannel,
				"target_channel":         targetChannel,
				"turn_id":                turn.ID,
				"title":                  payload.Title,
				"from_state":             string(payload.FromState),
				"to_state":               string(payload.ToState),
				"summary":                outSummary,
				"readonly":               payload.ReadOnly,
				"suppress_external_echo": payload.SuppressExternalEcho,
				"outcome":                payload.Outcome,
				"error_code":             payload.ErrorCode,
				"text":                   outText,
				"occurred_at":            payload.OccurredAt,
				"escalate_external":      decision.Deliver,
				"notification_reason":    decision.Reason,
			})
		})
		if hubRoot != nil {
			eng.SetHTMLPublisher(func(_ context.Context, title, markdownBody string) (string, error) {
				doc, err := mcpGW.RenderPublishedHTML(title, markdownBody)
				if err != nil {
					return "", err
				}
				pubID := domain.NewID()
				rel := filepath.Join("blobs", "published", pubID, "index.html")
				if err := hubRoot.WriteAtomic(rel, doc, 0o600); err != nil {
					return "", err
				}
				return "/p/" + pubID, nil
			})
		}
	}

	srv := &Server{
		cfg:               cfg,
		hubRoot:           hubRoot,
		brain:             brainStore,
		secrets:           secretStore,
		store:             store,
		engine:            eng,
		auth:              auth,
		mcpGW:             mcpGW,
		metrics:           metrics,
		tracer:            tracer,
		broker:            broker,
		nodeHub:           nodeHub,
		presence:          presence,
		goalPolicy:        notifier,
		feishuSelf:        engine.NewFeishuSelfSyncManager(nil),
		channels:          cfg.Channels,
		settingsPersister: cfg.SettingsPersister,
		startedAt:         time.Now().UTC(),
		publicWebURL:      strings.TrimRight(strings.TrimSpace(cfg.PublicWebURL), "/"),
		loginLimiters:     make(map[string]*ipLimiter),
	}
	adminAdapter.srv = srv
	broker.SetChannelResolver(srv.resolveSSEEventChannels)
	if eng != nil {
		eng.SetOwnerDMNoticeHook(func(ctx context.Context, scope domain.AuthScope, preferredChannel, title, body, threadID, matterID string) {
			srv.PublishOwnerDMNotice(ctx, scope, preferredChannel, title, body, threadID, matterID)
		})
		eng.SetAssistantToolCatalog(func(_ context.Context, scope domain.AuthScope) []engine.AssistantCatalogTool {
			if mcpGW == nil {
				return nil
			}
			raw := mcpGW.ListExternalSafeReadOnlyTools(scope)
			out := make([]engine.AssistantCatalogTool, 0, len(raw))
			for _, t := range raw {
				out = append(out, engine.AssistantCatalogTool{
					Name:        t.Name,
					Source:      t.Source,
					Description: t.Description,
					ReadOnly:    t.ReadOnly,
					External:    t.External,
				})
			}
			return out
		})
	}
	return srv
}

// Close shuts down active SSE streams, the NodeHub, Engine background tasks, and external MCP sessions.
func (s *Server) Close() {
	if s.engine != nil {
		s.engine.Close()
	}
	if s.broker != nil {
		s.broker.CloseAll()
	}
	s.nodeHub.Close()
	if s.mcpGW != nil {
		if err := s.mcpGW.Close(); err != nil {
			obs.Logger(context.Background()).Warn("close mcp gateway failed", "err", err)
		}
	}
}

// NodeHub returns the Hub-side WebSocket manager (used to register OutboxTopicNodeStartRun).
func (s *Server) NodeHub() *NodeHub {
	return s.nodeHub
}

// RestoreExternalMCPServers reconnects persisted external MCP servers on Hub startup.
func (s *Server) RestoreExternalMCPServers(ctx context.Context) error {
	if s.mcpGW == nil {
		return nil
	}
	return s.mcpGW.RestoreExternalServers(ctx)
}

// PublishNotice broadcasts a system notice (such as Active Supervisor alerts) to connected SSE clients
// of the default tenant, stamping Hub-authoritative target_channel to the single System Default Notification Bot
// (never silently drifting to another bot when the default bot is disabled, unpaired, or unset).
func (s *Server) PublishNotice(kind, summary string) {
	if s.broker != nil {
		targetChannel := s.resolveSystemDefaultChannelTag(context.Background(), domain.DefaultAuthScope())
		s.broker.Publish(domain.DefaultTenantID, kind, map[string]any{
			"kind":           kind,
			"summary":        summary,
			"target_channel": targetChannel,
			"occurred_at":    time.Now().UTC(),
		})
	}
}

// PublishOwnerDMNotice sends a private DM notice strictly to Owner's DM on preferredChannel
// (or the System Default Notification Bot if preferredChannel is empty/unbound).
func (s *Server) PublishOwnerDMNotice(ctx context.Context, scope domain.AuthScope, preferredChannel, title, body, threadID, matterID string) string {
	targetChannel := strings.TrimSpace(preferredChannel)
	if isUnboundSourceChannel(targetChannel) {
		targetChannel = s.resolveSystemDefaultChannelTag(ctx, scope)
	}
	if s.broker != nil {
		s.broker.Publish(scope.TenantID, "owner.dm_notice", map[string]any{
			"target_channel": targetChannel,
			"title":          strings.TrimSpace(title),
			"body":           strings.TrimSpace(body),
			"thread_id":      strings.TrimSpace(threadID),
			"matter_id":      strings.TrimSpace(matterID),
			"occurred_at":    time.Now().UTC(),
		})
	}
	return targetChannel
}

// resolveSSEEventChannels returns the list of channel instance SourceTags permitted to receive an SSE event.
// Executed outside sseBroker.mu so SQLite lookups never contend on broker broadcast locks (A11.4).
func (s *Server) resolveSSEEventChannels(ctx context.Context, tenantID, event string, data any) []string {
	isBridgeEvent := event == "turn.created" ||
		event == "turn.terminal" ||
		strings.HasPrefix(event, "run.") ||
		event == "gate.opened" ||
		event == "matter.created" ||
		event == "matter.milestone" ||
		event == "thread.update" ||
		event == "system.notice" ||
		strings.HasPrefix(event, "system.watchdog.") ||
		event == "owner.dm_notice"
	if !isBridgeEvent {
		return nil
	}
	m, ok := data.(map[string]any)
	if !ok {
		return nil
	}
	var allowed []string
	add := func(tag string) {
		tag = strings.TrimSpace(tag)
		if tag == "" || isUnboundSourceChannel(tag) {
			return
		}
		if !slices.Contains(allowed, tag) {
			allowed = append(allowed, tag)
		}
	}
	if tc, ok := m["target_channel"].(string); ok {
		add(tc)
	}
	// System notices and owner DM notices are strictly target_channel-routed; never fan out by thread bindings.
	if event == "system.notice" || strings.HasPrefix(event, "system.watchdog.") || event == "owner.dm_notice" {
		return allowed
	}
	if sc, ok := m["source_channel"].(string); ok {
		add(sc)
	}
	if ch, ok := m["channel"].(string); ok {
		add(ch)
	}
	if s.store == nil || tenantID == "" {
		return allowed
	}
	scope := domain.AuthScope{TenantID: tenantID, UserID: domain.DefaultOwnerUserID}
	addThreadBindings := func(tid string) {
		tid = strings.TrimSpace(tid)
		if tid == "" {
			return
		}
		if bindings, err := s.store.Routing().ListChannelBindingsByThread(ctx, scope, tid); err == nil {
			for _, b := range bindings {
				add(b.Channel)
			}
		}
		if th, err := s.store.Threads().GetThread(ctx, scope, tid); err == nil {
			add(th.SourceChannel)
		}
	}
	for _, key := range []string{"thread_id", "origin_thread_id", "matter_thread_id"} {
		if tid, ok := m[key].(string); ok && tid != "" {
			addThreadBindings(tid)
		}
	}
	if mid, ok := m["matter_id"].(string); ok && strings.TrimSpace(mid) != "" {
		if mt, err := s.store.Matters().GetMatter(ctx, scope, strings.TrimSpace(mid)); err == nil {
			add(mt.SourceChannel)
			if mt.OriginThreadID != "" {
				addThreadBindings(mt.OriginThreadID)
			}
			if mt.ThreadID != "" {
				addThreadBindings(mt.ThreadID)
			}
		}
	}
	if gateMap, ok := m["gate"].(openapi.GateDTO); ok {
		if gateMap.ThreadId != nil {
			addThreadBindings(*gateMap.ThreadId)
		}
		if gateMap.MatterId != nil && strings.TrimSpace(*gateMap.MatterId) != "" {
			if mt, err := s.store.Matters().GetMatter(ctx, scope, strings.TrimSpace(*gateMap.MatterId)); err == nil {
				add(mt.SourceChannel)
				if mt.OriginThreadID != "" {
					addThreadBindings(mt.OriginThreadID)
				}
			}
		}
	}
	return allowed
}

// Handler builds the root http.Handler with recovery, tracing, and Prometheus instrumentation.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /", s.handleWebUI)
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /metrics", s.handleMetrics)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	mux.HandleFunc("GET /api/v1/auth/session", s.handleGetSession)
	mux.HandleFunc("GET /api/v1/auth/feishu/status", s.handleFeishuSSOStatus)
	mux.HandleFunc("GET /api/v1/auth/feishu/start", s.handleFeishuSSOStart)
	mux.HandleFunc("GET /api/v1/auth/feishu/callback", s.handleFeishuSSOCallback)
	mux.HandleFunc("GET /api/v1/auth/tokens", s.withAuth(s.handleListAccessTokens, false))
	mux.HandleFunc("POST /api/v1/auth/tokens", s.withAuth(s.handleCreateAccessToken, true))
	mux.HandleFunc("POST /api/v1/auth/tokens/{id}/revoke", s.withAuth(s.handleRevokeAccessToken, true))
	mux.HandleFunc("GET /api/v1/auth/sessions", s.withAuth(s.handleListSessions, false))
	mux.HandleFunc("POST /api/v1/auth/sessions/{id}/revoke", s.withAuth(s.handleRevokeSession, true))
	mux.HandleFunc("POST /api/v1/auth/sessions/revoke-all", s.withAuth(s.handleRevokeAllSessions, true))
	mux.HandleFunc("POST /api/v1/nodes/pair/exchange", s.handlePairExchange)
	mux.HandleFunc("GET /ws/node", s.nodeHub.HandleNodeWS)
	mux.HandleFunc("GET /p/{id}", s.handlePublishedHTML)

	// Authenticated API routes
	mux.HandleFunc("GET /api/v1/system", s.withAuth(s.handleGetSystemInfo, false))
	mux.HandleFunc("GET /api/v1/nodes", s.withAuthScopes(s.handleListNodes, false, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("GET /api/v1/nodes/{id}/fs", s.withAuth(s.handleListNodeDir, false))
	mux.HandleFunc("POST /api/v1/nodes/{id}/fs/inspect", s.withAuth(s.handleInspectNodePath, true))
	mux.HandleFunc("POST /api/v1/nodes/pair/tokens", s.withAuth(s.handleCreatePairToken, true))
	mux.HandleFunc("POST /api/v1/nodes/{id}/revoke", s.withAuth(s.handleRevokeNode, true))
	mux.HandleFunc("PATCH /api/v1/nodes/{id}", s.withAuth(s.handleUpdateNode, true))
	mux.HandleFunc("DELETE /api/v1/nodes/{id}", s.withAuth(s.handleDeleteNode, true))
	mux.HandleFunc("GET /api/v1/spaces", s.withAuth(s.handleListSpaces, false))
	mux.HandleFunc("POST /api/v1/spaces", s.withAuth(s.handleCreateSpace, true))
	mux.HandleFunc("GET /api/v1/spaces/{id}", s.withAuth(s.handleGetSpace, false))
	mux.HandleFunc("PATCH /api/v1/spaces/{id}", s.withAuth(s.handleUpdateSpace, true))
	mux.HandleFunc("PUT /api/v1/spaces/{id}/node-policy", s.withAuth(s.handleUpdateSpaceNodePolicy, true))
	mux.HandleFunc("PUT /api/v1/spaces/{id}/subscription", s.withAuth(s.handleUpdateSpaceSubscription, true))
	mux.HandleFunc("DELETE /api/v1/spaces/{id}", s.withAuth(s.handleDeleteSpace, true))
	mux.HandleFunc("GET /api/v1/spaces/{id}/projects", s.withAuth(s.handleListProjects, false))
	mux.HandleFunc("POST /api/v1/spaces/{id}/projects", s.withAuth(s.handleCreateProject, true))
	mux.HandleFunc("GET /api/v1/projects/{id}", s.withAuth(s.handleGetProject, false))
	mux.HandleFunc("PATCH /api/v1/projects/{id}", s.withAuth(s.handleUpdateProject, true))
	mux.HandleFunc("DELETE /api/v1/projects/{id}", s.withAuth(s.handleDeleteProject, true))
	mux.HandleFunc("PUT /api/v1/projects/{id}/node-policy", s.withAuth(s.handleUpdateProjectNodePolicy, true))
	mux.HandleFunc("POST /api/v1/projects/{id}/repositories", s.withAuth(s.handleLinkProjectRepository, true))
	mux.HandleFunc("DELETE /api/v1/projects/{id}/repositories/{repo_id}", s.withAuth(s.handleUnlinkProjectRepository, true))
	mux.HandleFunc("GET /api/v1/spaces/{id}/repositories", s.withAuth(s.handleListRepositories, false))
	mux.HandleFunc("POST /api/v1/spaces/{id}/repositories", s.withAuth(s.handleCreateRepository, true))
	mux.HandleFunc("GET /api/v1/repositories/{id}", s.withAuth(s.handleGetRepository, false))
	mux.HandleFunc("DELETE /api/v1/repositories/{id}", s.withAuth(s.handleDeleteRepository, true))
	mux.HandleFunc("POST /api/v1/repositories/{id}/bindings", s.withAuth(s.handleBindRepositoryNode, true))
	mux.HandleFunc("POST /api/v1/repositories/{id}/bindings/{node_id}/verify", s.withAuth(s.handleVerifyRepositoryNodeBinding, true))
	mux.HandleFunc("POST /api/v1/repositories/{id}/refresh-profile", s.withAuth(s.handleRefreshRepositoryProfile, true))
	mux.HandleFunc("DELETE /api/v1/repositories/{id}/bindings/{node_id}", s.withAuth(s.handleUnbindRepositoryNode, true))
	mux.HandleFunc("GET /api/v1/matters/{id}/artifacts", s.withAuth(s.handleListMatterArtifacts, false))
	mux.HandleFunc("POST /api/v1/artifacts", s.withAuth(s.handleCreateArtifact, true))
	mux.HandleFunc("GET /api/v1/artifacts/{id}", s.withAuth(s.handleGetArtifact, false))
	mux.HandleFunc("POST /api/v1/attachments", s.withAuthScopes(s.handleUploadAttachment, true, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("GET /api/v1/runs/{run_id}/artifacts/{id}", s.handleGetRunArtifact)
	mux.HandleFunc("GET /api/v1/spaces/{space}/tool-policy", s.withAuth(s.handleToolPolicy, false))
	mux.HandleFunc("PUT /api/v1/spaces/{space}/tool-policy", s.withAuth(s.handleToolPolicy, true))
	mux.HandleFunc("GET /api/v1/spaces/{space}/agents", s.withAuth(s.handleAgentDirectory, false))
	mux.HandleFunc("POST /api/v1/spaces/{space}/agents", s.withAuth(s.handleAgentDirectory, true))
	mux.HandleFunc("GET /api/v1/spaces/{space}/inbox", s.withAuth(s.handleInbox, false))
	mux.HandleFunc("POST /api/v1/spaces/{space}/inbox", s.withAuth(s.handleInbox, true))
	mux.HandleFunc("POST /api/v1/spaces/{space}/inbox/{id}/draft-reply", s.withAuth(s.handleInboxDraftReply, true))
	mux.HandleFunc("POST /api/v1/spaces/{space}/inbox/{id}/send-reply", s.withAuth(s.handleInboxSendReply, true))
	mux.HandleFunc("GET /api/v1/spaces/{space}/live-work", s.withAuth(s.handleSpaceLiveWork, false))
	mux.HandleFunc("GET /api/v1/spaces/{space}/goals", s.withAuth(s.handleGoals, false))
	mux.HandleFunc("POST /api/v1/spaces/{space}/goals", s.withAuth(s.handleGoals, true))
	mux.HandleFunc("GET /api/v1/threads/{id}/topic-entries", s.withAuth(s.handleTopicEntries, false))
	mux.HandleFunc("POST /api/v1/threads/{id}/topic-entries", s.withAuth(s.handleAddTopicEntry, true))
	mux.HandleFunc("GET /api/v1/threads/catalog", s.withAuth(s.handleThreadCatalog, false))
	mux.HandleFunc("GET /api/v1/runs/{id}/workspace", s.withAuth(s.handleWorkspaceReview, false))
	mux.HandleFunc("GET /api/v1/threads", s.withAuth(s.handleListThreads, false))
	mux.HandleFunc("POST /api/v1/threads", s.withAuth(s.handleCreateThread, true))
	mux.HandleFunc("GET /api/v1/threads/main", s.withAuth(s.handleGetMainThread, false))
	mux.HandleFunc("GET /api/v1/threads/{id}", s.withAuth(s.handleGetThreadDetail, false))
	mux.HandleFunc("PATCH /api/v1/threads/{id}", s.withAuth(s.handleUpdateThread, true))
	mux.HandleFunc("POST /api/v1/threads/{id}/turns", s.withAuthScopes(s.handleSendThreadTurn, true, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("DELETE /api/v1/threads/{id}/inbox", s.withAuth(s.handleCancelThreadInbox, true))
	mux.HandleFunc("POST /api/v1/threads/{id}/promote", s.withAuthScopes(s.handlePromoteThread, true, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("POST /api/v1/threads/{id}/sediment", s.withAuth(s.handleSedimentThread, true))
	mux.HandleFunc("POST /api/v1/threads/{id}/summarize-title", s.withAuth(s.handleSummarizeThreadTitle, true))
	mux.HandleFunc("GET /api/v1/frontdesk/streams", s.withAuth(s.handleListFrontDeskStreams, false))
	mux.HandleFunc("POST /api/v1/frontdesk/send", s.withAuth(s.handleFrontDeskSend, true))
	mux.HandleFunc("POST /api/v1/frontdesk/disambiguations/{id}/resolve", s.withAuth(s.handleResolveFrontDeskDisambiguation, true))
	mux.HandleFunc("POST /api/v1/frontdesk/turns/{id}/reassign", s.withAuth(s.handleReassignFrontDeskTurn, true))
	mux.HandleFunc("POST /api/v1/frontdesk/turns/{id}/promote", s.withAuth(s.handlePromoteOneShotTurn, true))
	mux.HandleFunc("GET /api/v1/settings/triage", s.withAuth(s.handleGetTriageSettings, false))
	mux.HandleFunc("PUT /api/v1/settings/triage", s.withAuth(s.handleUpdateTriageSettings, true))
	mux.HandleFunc("POST /api/v1/settings/triage/test", s.withAuth(s.handleTestTriageSettings, true))
	mux.HandleFunc("GET /api/v1/settings/media", s.withAuth(s.handleGetMediaSettings, false))
	mux.HandleFunc("PUT /api/v1/settings/media", s.withAuth(s.handleUpdateMediaSettings, true))
	mux.HandleFunc("POST /api/v1/settings/media/test", s.withAuth(s.handleTestMediaSettings, true))
	mux.HandleFunc("POST /api/v1/artifacts/{id}/transcribe", s.withAuth(s.handleTranscribeArtifact, true))
	mux.HandleFunc("POST /api/v1/turns/{id}/attachments/{artifact_id}/retry-transcribe", s.withAuth(s.handleRetryTurnAttachmentTranscribe, true))
	mux.HandleFunc("GET /api/v1/settings/owner", s.withAuth(s.handleGetOwnerSettings, false))
	mux.HandleFunc("PUT /api/v1/settings/owner", s.withAuth(s.handleUpdateOwnerSettings, true))
	mux.HandleFunc("POST /api/v1/settings/owner/suggestions/{id}/resolve", s.withAuth(s.handleResolveOwnerSuggestion, true))
	mux.HandleFunc("GET /api/v1/integrations/feishu-self/status", s.withAuth(s.handleFeishuSelfStatus, false))
	mux.HandleFunc("POST /api/v1/integrations/feishu-self/auth-url", s.withAuth(s.handleFeishuSelfAuthURL, true))
	mux.HandleFunc("GET /api/v1/integrations/feishu-self/callback", s.handleFeishuSelfCallback)
	mux.HandleFunc("POST /api/v1/integrations/feishu-self/sync", s.withAuth(s.handleFeishuSelfSync, true))
	mux.HandleFunc("DELETE /api/v1/integrations/feishu-self/disconnect", s.withAuth(s.handleFeishuSelfDisconnect, true))
	mux.HandleFunc("GET /api/v1/masks", s.withAuth(s.handleListChannelMasks, false))
	mux.HandleFunc("POST /api/v1/masks", s.withAuth(s.handleCreateChannelMask, true))
	mux.HandleFunc("GET /api/v1/masks/{id}", s.withAuth(s.handleGetChannelMask, false))
	mux.HandleFunc("PATCH /api/v1/masks/{id}", s.withAuth(s.handleUpdateChannelMask, true))
	mux.HandleFunc("DELETE /api/v1/masks/{id}", s.withAuth(s.handleDeleteChannelMask, true))
	mux.HandleFunc("GET /api/v1/capabilities", s.withAuth(s.handleListCapabilities, false))
	mux.HandleFunc("POST /api/v1/capabilities", s.withAuth(s.handleCreateCapability, true))
	mux.HandleFunc("GET /api/v1/capabilities/recommendations", s.withAuth(s.handleListCapabilityRecommendations, false))
	mux.HandleFunc("GET /api/v1/catalog/models", s.withAuth(s.handleGetModelCatalog, false))
	mux.HandleFunc("PATCH /api/v1/capabilities/{id}", s.withAuth(s.handleUpdateCapability, true))
	mux.HandleFunc("DELETE /api/v1/capabilities/{id}", s.withAuth(s.handleDeleteCapability, true))
	mux.HandleFunc("POST /api/v1/capabilities/simulate", s.withAuth(s.handleSimulateSchedule, true))
	mux.HandleFunc("GET /api/v1/timers", s.withAuth(s.handleListScheduledTimers, false))
	mux.HandleFunc("POST /api/v1/timers", s.withAuth(s.handleScheduleWakeupTimer, true))
	mux.HandleFunc("PATCH /api/v1/timers/{id}", s.withAuth(s.handleChangeTimerSchedule, true))
	mux.HandleFunc("DELETE /api/v1/timers/{id}", s.withAuth(s.handleCancelScheduledTimer, true))
	mux.HandleFunc("GET /api/v1/matters", s.withAuth(s.handleListMatters, false))
	mux.HandleFunc("POST /api/v1/matters", s.withAuth(s.handleCreateMatter, true))
	mux.HandleFunc("GET /api/v1/matters/{id}", s.withAuth(s.handleGetMatterDetail, false))
	mux.HandleFunc("POST /api/v1/matters/{id}/move", s.withAuth(s.handleMoveMatter, true))
	mux.HandleFunc("POST /api/v1/matters/{id}/complete", s.withAuth(s.handleCompleteMatter, true))
	mux.HandleFunc("POST /api/v1/matters/{id}/cancel", s.withAuth(s.handleCancelMatter, true))
	mux.HandleFunc("PATCH /api/v1/matters/{id}/context-pack", s.withAuth(s.handleUpdateContextPack, true))
	mux.HandleFunc("POST /api/v1/matters/{id}/directives", s.withAuth(s.handlePinDirective, true))
	mux.HandleFunc("POST /api/v1/matters/{id}/pitfalls", s.withAuth(s.handleRecordPitfall, true))
	mux.HandleFunc("POST /api/v1/matters/{id}/design-confirm", s.withAuth(s.handleDesignConfirm, true))
	mux.HandleFunc("POST /api/v1/matters/{id}/dispatch", s.withAuth(s.handleDispatchRun, true))
	mux.HandleFunc("POST /api/v1/matters/{id}/plan", s.withAuth(s.handlePlanSteps, true))
	mux.HandleFunc("POST /api/v1/matters/{id}/resume-plan", s.withAuth(s.handleResumeMatterPlan, true))
	mux.HandleFunc("POST /api/v1/matters/{id}/merge", s.withAuth(s.handleMergeMatter, true))
	mux.HandleFunc("POST /api/v1/steps/{id}/skip", s.withAuth(s.handleSkipStep, true))
	mux.HandleFunc("GET /api/v1/runs/{id}/inspect", s.withAuth(s.handleInspectRun, false))
	mux.HandleFunc("GET /api/v1/runs/{id}/transcript", s.withAuthScopes(s.handleGetRunTranscript, false, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("POST /api/v1/runs/{id}/cancel", s.withAuthScopes(s.handleCancelRun, true, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("POST /api/v1/runs/{id}/rollback", s.withAuth(s.handleRollbackRun, true))
	mux.HandleFunc("GET /api/v1/gates", s.withAuth(s.handleListOpenGates, false))
	mux.HandleFunc("POST /api/v1/gates/{id}/resolve", s.withAuthScopes(s.handleResolveGate, true, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("POST /api/v1/gates/{id}/defer", s.withAuth(s.handleDeferGate, true))
	mux.HandleFunc("POST /api/v1/events", s.withAuthScopes(s.handleIngestEvent, true, vault.ScopeAPIFull, vault.ScopeEventsIngest, vault.ScopeChannelBridge))
	mux.HandleFunc("GET /api/v1/events/rules", s.withAuth(s.handleListEventRules, false))
	mux.HandleFunc("POST /api/v1/events/rules", s.withAuth(s.handleCreateEventRule, true))
	mux.HandleFunc("DELETE /api/v1/events/rules/{id}", s.withAuth(s.handleDeleteEventRule, true))
	mux.HandleFunc("GET /api/v1/events/search", s.withAuth(s.handleSearchEvents, false))
	mux.HandleFunc("GET /api/v1/events/stream", s.withAuthScopes(s.handleSSEStream, false, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("GET /api/v1/brain/docs", s.withAuth(s.handleListBrainDocs, false))
	mux.HandleFunc("POST /api/v1/brain/docs", s.withAuth(s.handleWriteBrainDoc, true))
	mux.HandleFunc("DELETE /api/v1/brain/docs", s.withAuth(s.handleDeleteBrainDoc, true))
	mux.HandleFunc("GET /api/v1/brain/doc", s.withAuth(s.handleReadBrainDoc, false))
	mux.HandleFunc("GET /api/v1/brain/search", s.withAuth(s.handleSearchBrainSAG2, false))
	mux.HandleFunc("GET /api/v1/brain/sag2/status", s.withAuth(s.handleGetSAG2Status, false))
	mux.HandleFunc("POST /api/v1/brain/sag2/rebuild", s.withAuth(s.handleRebuildSAG2, true))
	mux.HandleFunc("GET /api/v1/usage/summary", s.withAuth(s.handleGetUsageSummary, false))
	mux.HandleFunc("POST /api/v1/usage/refresh", s.withAuth(s.handleRefreshUsageSummary, true))
	mux.HandleFunc("GET /api/v1/mcp/servers", s.withAuth(s.handleListExternalMCP, false))
	mux.HandleFunc("POST /api/v1/mcp/servers", s.withAuth(s.handleRegisterExternalMCP, true))
	mux.HandleFunc("DELETE /api/v1/mcp/servers/{name}", s.withAuth(s.handleUnregisterExternalMCP, true))
	mux.HandleFunc("POST /api/v1/mcp/servers/{name}/reconnect", s.withAuth(s.handleReconnectExternalMCP, true))
	mux.HandleFunc("GET /api/v1/vault/secrets", s.withAuth(s.handleListVaultSecrets, false))
	mux.HandleFunc("POST /api/v1/vault/secrets", s.withAuth(s.handlePutVaultSecret, true))
	mux.HandleFunc("DELETE /api/v1/vault/secrets/{space}/{name}", s.withAuth(s.handleDeleteVaultSecret, true))
	mux.HandleFunc("GET /api/v1/channels/plugins", s.withAuth(s.handleListChannelPlugins, false))
	mux.HandleFunc("GET /api/v1/channels/plugins/{plugin_id}/icon", s.withAuth(s.handleGetChannelPluginIcon, false))
	mux.HandleFunc("POST /api/v1/channels/route", s.withAuthScopes(s.handleRouteInboundChannel, true, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("GET /api/v1/channels/bindings", s.withAuthScopes(s.handleListChannelBindings, false, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("PATCH /api/v1/channels/bindings", s.withAuthScopes(s.handleUpdateChannelBindingPrefs, true, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("POST /api/v1/channels/bindings/reset", s.withAuthScopes(s.handleResetChannelBinding, true, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("GET /api/v1/channels/bindings/threads", s.withAuthScopes(s.handleListChannelBindingThreads, false, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("POST /api/v1/channels/message-refs", s.withAuthScopes(s.handleRecordChannelMessageRef, true, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("POST /api/v1/channels/live-cards", s.withAuthScopes(s.handleUpsertChannelLiveCard, true, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("PATCH /api/v1/channels/live-cards/{id}", s.withAuthScopes(s.handleUpdateChannelLiveCard, true, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("GET /api/v1/channels/live-cards/reconcile", s.withAuthScopes(s.handleReconcileChannelLiveCards, false, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("POST /api/v1/channels/assistant/reply", s.withAuthScopes(s.handleExternalAssistantReply, true, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("POST /api/v1/channels/plugins/{plugin_id}/wizard/start", s.withAuth(s.handleStartChannelWizard, true))
	mux.HandleFunc("POST /api/v1/channels/plugins/{plugin_id}/wizard/{session_id}/poll", s.withAuth(s.handlePollChannelWizard, true))
	mux.HandleFunc("GET /api/v1/channels/instances", s.withAuth(s.handleListChannelInstances, false))
	mux.HandleFunc("POST /api/v1/channels/instances", s.withAuth(s.handleCreateChannelInstance, true))
	mux.HandleFunc("PATCH /api/v1/channels/instances/{id}", s.withAuth(s.handleUpdateChannelInstance, true))
	mux.HandleFunc("DELETE /api/v1/channels/instances/{id}", s.withAuth(s.handleDeleteChannelInstance, true))
	mux.HandleFunc("POST /api/v1/channels/instances/{id}/start", s.withAuth(s.handleStartChannelInstance, true))
	mux.HandleFunc("POST /api/v1/channels/instances/{id}/stop", s.withAuth(s.handleStopChannelInstance, true))
	mux.HandleFunc("POST /api/v1/channels/instances/{id}/test", s.withAuth(s.handleTestChannelInstance, true))
	mux.HandleFunc("POST /api/v1/channels/instances/{id}/heartbeat", s.withAuthScopes(s.handleHeartbeatChannelInstance, true, vault.ScopeAPIFull, vault.ScopeChannelBridge))
	mux.HandleFunc("POST /api/v1/channels/instances/{id}/system-default", s.withAuth(s.handleSetSystemDefaultChannel, true))
	mux.HandleFunc("GET /api/v1/channels/instances/{id}/assistant/catalog", s.withAuth(s.handleGetAssistantCatalog, false))
	mux.HandleFunc("POST /api/v1/channels/instances/{id}/assistant/generate-config", s.withAuth(s.handleGenerateAssistantConfig, true))
	mux.HandleFunc("GET /api/v1/channels/instances/{id}/assistant/audits", s.withAuth(s.handleListAssistantAudits, false))
	mux.HandleFunc("GET /api/v1/settings", s.withAuth(s.handleGetHubSettings, false))
	mux.HandleFunc("PATCH /api/v1/settings", s.withAuth(s.handleUpdateHubSettings, true))
	mux.HandleFunc("POST /api/v1/presence/heartbeat", s.withAuth(s.handlePresenceHeartbeat, true))
	mux.HandleFunc("POST /mcp", s.handleMCPAuthed)
	mux.HandleFunc("GET /mcp", s.handleMCPAuthed)
	mux.HandleFunc("DELETE /mcp", s.handleMCPAuthed)

	return s.wrapMiddleware(mux)
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	w.code = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Flush() {
	if fl, ok := w.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (s *Server) wrapMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				obs.Logger(r.Context()).Error("http handler panic recovered", "panic", rec, "path", r.URL.Path)
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
		}()

		// Do not wrap WebSocket hijacker responses.
		if r.URL.Path == "/ws/node" {
			next.ServeHTTP(w, r)
			return
		}

		start := time.Now()
		ctx := obs.ExtractTraceparent(r.Context(), r.Header.Get("traceparent"))
		ctx, span := s.tracer.Tracer("http").Start(ctx, r.Method+" "+r.URL.Path)
		defer span.End()

		sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
		sw.Header().Set("X-Content-Type-Options", "nosniff")
		if !strings.HasPrefix(r.URL.Path, "/p/") {
			sw.Header().Set("Referrer-Policy", "same-origin")
		}
		reqWithCtx := r.WithContext(ctx)
		next.ServeHTTP(sw, reqWithCtx)
		routeLabel := reqWithCtx.Pattern
		if routeLabel == "" {
			routeLabel = "unmatched"
		}
		s.metrics.HTTPDuration.WithLabelValues(routeLabel, strconv.Itoa(sw.code)).Observe(time.Since(start).Seconds())
	})
}

type authedHandler func(w http.ResponseWriter, r *http.Request, scope domain.AuthScope)

func (s *Server) withAuth(fn authedHandler, mutating bool) http.HandlerFunc {
	return s.withAuthScopes(fn, mutating, vault.ScopeAPIFull)
}

func (s *Server) withAuthScopes(fn authedHandler, mutating bool, requiredScopes ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if raw := extractBearer(r.Header.Get("Authorization")); raw != "" {
			rec, err := s.auth.AuthenticateBearerRecord(r.Context(), raw)
			if err != nil {
				s.metrics.SecurityDenials.WithLabelValues("bearer_auth").Inc()
				writeJSONError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			if !vault.HasScope(rec.Scopes, requiredScopes...) {
				s.metrics.SecurityDenials.WithLabelValues("bearer_scope").Inc()
				writeJSONError(w, http.StatusForbidden, "token lacks required scope for this endpoint")
				return
			}
			scope := domain.AuthScope{TenantID: rec.TenantID, UserID: rec.UserID}
			cp, cpErr := s.lookupChannelPrincipal(r.Context(), scope, rec.ID)
			if cpErr != nil {
				obs.Logger(r.Context()).Warn("lookup channel principal failed", "token_id", rec.ID, "err", cpErr)
				writeJSONError(w, http.StatusInternalServerError, "failed to verify channel principal")
				return
			}
			if cp != nil {
				if !isChannelBridgeAllowedEndpoint(r) {
					s.metrics.SecurityDenials.WithLabelValues("channel_bridge_endpoint").Inc()
					writeJSONError(w, http.StatusForbidden, "channel bridge token is not permitted on this endpoint")
					return
				}
				r = r.WithContext(withChannelPrincipal(r.Context(), cp))
			}
			fn(w, r, scope)
			return
		}
		if ck, err := r.Cookie(sessionCookieName); err == nil {
			scope, err := s.auth.AuthenticateSession(r.Context(), ck.Value, r.Header.Get(csrfHeaderName), mutating)
			if err != nil {
				code := http.StatusUnauthorized
				if errors.Is(err, domain.ErrForbidden) {
					code = http.StatusForbidden
				}
				s.metrics.SecurityDenials.WithLabelValues("session_auth").Inc()
				writeJSONError(w, code, err.Error())
				return
			}
			fn(w, r, scope)
			return
		}
		s.metrics.SecurityDenials.WithLabelValues("missing_auth").Inc()
		writeJSONError(w, http.StatusUnauthorized, "authentication required")
	}
}

func (s *Server) handleWebUI(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") ||
		strings.HasPrefix(r.URL.Path, "/ws/") ||
		strings.HasPrefix(r.URL.Path, "/p/") ||
		r.URL.Path == "/mcp" {
		http.NotFound(w, r)
		return
	}
	assets := webui.Assets()
	cleaned := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if cleaned != "" && cleaned != "." && cleaned != ".placeholder" {
		if info, err := fs.Stat(assets, cleaned); err == nil && !info.IsDir() {
			if strings.HasPrefix(cleaned, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.ServeFileFS(w, r, assets, cleaned)
			return
		}
	}
	indexBytes, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		if _, wErr := io.WriteString(w, "Alex Web UI bundle not built. Run 'make build-web' and rebuild 'alex'.\n"); wErr != nil {
			obs.Logger(r.Context()).Debug("write web ui notice failed", "err", wErr)
		}
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(indexBytes); err != nil {
		obs.Logger(r.Context()).Debug("write web ui failed", "err", err)
	}
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, openapi.HealthResponse{
		Status: "ok",
		HubId:  s.cfg.HubID,
	})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	// If an admin token is configured, ALWAYS enforce it (even on loopback, protecting behind
	// local reverse proxies such as Nginx, Caddy, or Tailscale Serve). Otherwise only direct loopback
	// requests without forwarding headers are permitted.
	if s.cfg.MetricsAdminTok != "" {
		tok := extractBearer(r.Header.Get("Authorization"))
		if subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.MetricsAdminTok)) != 1 {
			s.metrics.SecurityDenials.WithLabelValues("metrics_auth").Inc()
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
	} else if !isLoopbackRequest(r) || hasProxyHeaders(r) {
		s.metrics.SecurityDenials.WithLabelValues("metrics_non_loopback").Inc()
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	s.metrics.Handler().ServeHTTP(w, r)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := s.resolveClientIP(r)
	if !s.allowLogin(ip) {
		s.metrics.SecurityDenials.WithLabelValues("login_rate_limit").Inc()
		writeJSONError(w, http.StatusTooManyRequests, "too many login attempts")
		return
	}
	var req openapi.LoginRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Channel bridge tokens cannot be exchanged for an interactive browser Cookie session (Opus A10 P2-1).
	if rec, authErr := s.auth.AuthenticateBearerRecord(r.Context(), req.AccessToken); authErr == nil {
		scope := domain.AuthScope{TenantID: rec.TenantID, UserID: rec.UserID}
		cp, cpErr := s.lookupChannelPrincipal(r.Context(), scope, rec.ID)
		if cpErr != nil {
			obs.Logger(r.Context()).Warn("lookup channel principal during login failed", "token_id", rec.ID, "err", cpErr)
			writeJSONError(w, http.StatusInternalServerError, "failed to verify token principal")
			return
		}
		if cp != nil {
			s.metrics.SecurityDenials.WithLabelValues("channel_token_login").Inc()
			writeJSONError(w, http.StatusForbidden, "channel bridge tokens cannot be used for interactive login")
			return
		}
	}
	remember := req.Remember == nil || *req.Remember
	sess, err := s.auth.LoginWithToken(r.Context(), req.AccessToken, vault.LoginOptions{
		Ephemeral: !remember,
		UserAgent: r.UserAgent(),
		ClientIP:  ip,
	})
	if err != nil {
		code := http.StatusUnauthorized
		reason := "login_invalid_token"
		msg := "invalid access token"
		if errors.Is(err, domain.ErrForbidden) {
			code = http.StatusForbidden
			reason = "login_scope_denied"
			msg = "token lacks interactive login scope"
		}
		s.metrics.SecurityDenials.WithLabelValues(reason).Inc()
		writeJSONError(w, code, msg)
		return
	}
	cookie := &http.Cookie{
		Name:     sessionCookieName,
		Value:    sess.SessionToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.shouldUseSecureCookie(r),
		SameSite: http.SameSiteLaxMode,
	}
	if sess.Persistent {
		cookie.Expires = sess.ExpiresAt
		cookie.MaxAge = max(int(time.Until(sess.ExpiresAt).Seconds()), 1)
	}
	w.Header().Set("Cache-Control", "no-store")
	http.SetCookie(w, cookie)
	sid := sess.SessionID
	tid := sess.AccessTokenID
	rem := sess.Persistent
	writeJSON(w, http.StatusOK, openapi.LoginResponse{
		CsrfToken:     sess.CSRFToken,
		ExpiresAt:     sess.ExpiresAt,
		SessionId:     &sid,
		AccessTokenId: &tid,
		Remember:      &rem,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	ck, err := r.Cookie(sessionCookieName)
	if err != nil || strings.TrimSpace(ck.Value) == "" {
		writeJSONError(w, http.StatusUnauthorized, "no active session")
		return
	}
	info, inspectErr := s.auth.InspectSession(r.Context(), ck.Value)
	if _, authErr := s.auth.AuthenticateSession(r.Context(), ck.Value, r.Header.Get(csrfHeaderName), true); authErr != nil {
		code := http.StatusUnauthorized
		if errors.Is(authErr, domain.ErrForbidden) {
			code = http.StatusForbidden
		}
		s.metrics.SecurityDenials.WithLabelValues("logout_auth").Inc()
		writeJSONError(w, code, authErr.Error())
		return
	}
	if err := s.auth.Logout(r.Context(), ck.Value); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if inspectErr == nil && info.SessionID != "" {
		s.broker.DisconnectBySession(info.Scope.TenantID, info.SessionID)
	}
	w.Header().Set("Cache-Control", "no-store")
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		Secure:   s.shouldUseSecureCookie(r),
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

const maxLoginLimiterEntries = 4096

func (s *Server) allowLogin(ip string) bool {
	now := time.Now()
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	entry, ok := s.loginLimiters[ip]
	if !ok {
		if len(s.loginLimiters) >= maxLoginLimiterEntries {
			// Evict stale entries older than 10 minutes instead of wiping active attacker throttles.
			cutoff := now.Add(-10 * time.Minute)
			for k, v := range s.loginLimiters {
				if v.lastSeen.Before(cutoff) {
					delete(s.loginLimiters, k)
				}
			}
			if len(s.loginLimiters) >= maxLoginLimiterEntries {
				return false
			}
		}
		entry = &ipLimiter{lim: rate.NewLimiter(rate.Every(2*time.Second), 5)}
		s.loginLimiters[ip] = entry
	}
	entry.lastSeen = now
	return entry.lim.Allow()
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func isLoopbackRequest(r *http.Request) bool {
	ip := net.ParseIP(clientIP(r))
	return ip != nil && ip.IsLoopback()
}

func hasProxyHeaders(r *http.Request) bool {
	return r.Header.Get("X-Forwarded-For") != "" ||
		r.Header.Get("X-Real-IP") != "" ||
		r.Header.Get("Forwarded") != ""
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAPIRequestBytes))
	if err != nil {
		return fmt.Errorf("read request body: %w", err)
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("decode json: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if _, err := w.Write(raw); err != nil {
		obs.Logger(context.Background()).Debug("write json response failed", "err", err)
	}
}

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
