package hub

import (
	"cmp"
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
	"github.com/open-alex/alex/internal/webui"
)

type Config struct {
	ContinueTrial string // explicit local endpoint for this Hub process only
	ContinueModel string
	PrivateWeb    *PrivateWeb
	AllowedHosts  []string
	DefaultAgent  string
	ListenAddr    string
	// ListenAddrs lists every bound address when the Hub listens on more than
	// one. ListenAddr stays the primary (first) address for older callers.
	ListenAddrs                []string
	HomeDir                    string
	ReleasesDir                string
	DisableSelfBinaryBootstrap bool
	TurnsPerDevice             int // at once, unless the owner gave a device another number; 0 is the usual number
}

// Hub coordinates routing, slot scheduling, sessions, approvals, mission revisions,
// MCPGateway enforcement, and WSS control plane for registered Nodes.
type Hub struct {
	health     healthMonitor
	classifier classifierState
	filings    filings
	lines      sync.Map // a lock for each conversation and each scheduled task, see hold and inLine
	importing  sync.Map // devices whose conversations are being fetched, see importWords
	placing    sync.Map // sentences being placed right now, see holdRoute
	scanMu     sync.Mutex
	store      *store.Store
	vault      *store.Vault
	slots      *SlotManager
	gateway    *MCPGateway
	nodes      *NodeHub
	circuit    *CircuitBreaker
	spent      spentModels
	bus        *EventBus
	cfg        Config

	mu                   sync.Mutex
	settingsMu           sync.Mutex
	connectorMu          sync.Mutex
	expressionMu         sync.Mutex
	knowledgeMu          sync.Mutex
	learningMu           sync.Mutex
	nowFn                func() time.Time
	startedAt            time.Time
	activeWorkdirs       map[string]map[domain.SessionID]struct{} // key: nodeID + "|" + cwd -> active session IDs
	alerts               []string
	ending               endings // turns being settled right now, see underWay
	turnPrompt           map[domain.SessionID]turnInput
	askedAgain           map[domain.SessionID]waitsForModel
	feishuClient         feishu.Client
	feishuMgr            feishuManager
	feishuLive           *feishuLiveManager
	outboxWorker         *OutboxWorker
	groups               groupDesk
	missionMu            sync.Mutex
	releaseChecks        chan struct{}
	projectReview        chan struct{}
	projectChecks        chan domain.MissionID
	missionInFlight      map[domain.SessionID]missionFlightRef
	recoveries           map[string]store.Delivery
	missionDispatching   map[domain.MissionID]string
	missionDispatchFn    func(ctx context.Context, req SendRequest) (SendResult, error)
	assets               *feishu.AssetStore
	sag2Ready            bool
	budget               *budgetManager
	rsiMu                sync.Mutex
	principalMu          sync.Mutex
	requirePrincipalAuth bool
	publicHubURL         string
	pairExchangeLimiter  *rateLimiter
	pairBootLimiter      *rateLimiter
	artifactCache        map[string]cachedArtifact
	decisions            decisions
	upgrades             upgradeRuns
}

func New(st *store.Store, vault *store.Vault, cfg Config) *Hub {
	if len(cfg.AllowedHosts) == 0 {
		cfg.AllowedHosts = []string{"127.0.0.1", "localhost", "::1"}
	}
	if cfg.DefaultAgent == "" {
		cfg.DefaultAgent = "alex"
	}
	h := &Hub{
		health:              healthMonitor{changed: make(chan struct{}, 1)},
		startedAt:           time.Now(),
		store:               st,
		vault:               vault,
		slots:               NewSlotManager(cfg.TurnsPerDevice),
		gateway:             NewMCPGateway(st, vault),
		circuit:             NewCircuitBreaker(),
		bus:                 NewEventBus(),
		cfg:                 cfg,
		activeWorkdirs:      make(map[string]map[domain.SessionID]struct{}),
		turnPrompt:          make(map[domain.SessionID]turnInput),
		askedAgain:          make(map[domain.SessionID]waitsForModel),
		ending:              endings{now: map[domain.ThreadID]int{}},
		pairExchangeLimiter: newRateLimiter(),
		pairBootLimiter:     newRateLimiter(),
		artifactCache:       make(map[string]cachedArtifact),
		missionInFlight:     make(map[domain.SessionID]missionFlightRef),
		projectChecks:       make(chan domain.MissionID, 64),
		releaseChecks:       make(chan struct{}, 1),
		projectReview:       make(chan struct{}, 1),
		recoveries:          map[string]store.Delivery{},
		missionDispatching:  make(map[domain.MissionID]string),
		budget:              &budgetManager{reported: map[domain.SessionID]bool{}},
	}
	h.gateway.recordTool = h.recordGatewayTool
	h.feishuLive = newFeishuLiveManager(h)
	h.nodes = NewNodeHub(st, h.gateway, h.slots, h.processNodeEvent)
	h.nodes.clock = h.now
	h.nodes.SetOnNodeChange(func(ctx context.Context, nodeID domain.NodeID, online bool) {
		if online {
			h.circuit.Reconnected(nodeID)
			h.upgradeOf(nodeID) // it counts as back even if no page is open
			go importWords(context.WithoutCancel(ctx), h, nodeID)
		} else {
			h.health.disconnected(nodeID, h.now())
			h.rememberDisconnect(ctx, nodeID)
			resendDecisions(ctx, h, nodeID, nil)
		}
		// Do not let the snapshot taken before local registration stand for
		// the first ten seconds. Never block reconciliation on sampling.
		select {
		case h.health.changed <- struct{}{}:
		default:
		}
		h.bus.Publish("node.updated", map[string]any{
			"node_id": nodeID,
			"online":  online,
		})
	})
	h.nodes.onBack = h.cameBack
	h.nodes.onStranger = func(id domain.NodeID) { h.bus.Publish("node.updated", map[string]any{"node_id": id, "online": false}) }
	h.nodes.onAnswer = func(ctx context.Context, conn *nodeConn, id string, refused *protocol.WireError) {
		answerHeard(ctx, h, conn, domain.ApprovalID(id), refused)
		go turnedAway(context.WithoutCancel(ctx), h, id, refused)
	}
	h.nodes.SetOnReconcile(func(ctx context.Context, nodeID domain.NodeID, activeIDs []domain.SessionID) {
		reconcileStops(ctx, h, nodeID, activeIDs)
		h.reconcileDeliveries(ctx, nodeID, activeIDs)
		_, _ = h.ReconcileOrphanSessions(ctx, nodeID, activeIDs, defaultOrphanGraceAge)
		keepLeftDrafts(ctx, h, nodeID, activeIDs)
		resendDecisions(ctx, h, nodeID, activeIDs)
		startQueued(ctx, h, nodeID)
		go sendWaiting(context.WithoutCancel(ctx), h)
	})
	h.nodes.onLeftOut = func(ctx context.Context, ev protocol.NodeEventParams) { tellLeftOut(ctx, h, ev) }
	h.gateway.hub = h
	h.gateway.SetSessionSender(func(ctx context.Context, from domain.Session, to domain.SessionID, message string, notification bool) (map[string]any, error) {
		return carryWords(ctx, h, from, to, message, notification)
	})
	if cfg.HomeDir != "" {
		h.assets = feishu.NewAssetStore(st, filepath.Join(cfg.HomeDir, "hub", "blobs", "assets"), 0)
	}
	return h
}

func (h *Hub) Nodes() *NodeHub          { return h.nodes }
func (h *Hub) Circuit() *CircuitBreaker { return h.circuit }
func (h *Hub) Slots() *SlotManager      { return h.slots }
func (h *Hub) Store() *store.Store      { return h.store }
func (h *Hub) Gateway() *MCPGateway     { return h.gateway }
func (h *Hub) Bus() *EventBus           { return h.bus }

func (h *Hub) SetClock(fn func() time.Time) {
	h.mu.Lock()
	h.nowFn = fn
	h.mu.Unlock()
}

func (h *Hub) now() time.Time {
	h.mu.Lock()
	fn := h.nowFn
	h.mu.Unlock()
	if fn != nil {
		return fn().UTC()
	}
	return time.Now().UTC()
}

// EnsureDefaults ensures a default agent ("alex") and persona ("chief-of-staff") exist.
func (h *Hub) EnsureDefaults(ctx context.Context) (domain.Agent, domain.Persona, error) {
	if cfg := h.GetRuntimeConfig(ctx); cfg.PublicHubURL != "" {
		if clean, err := sanitizePublicHubURL(cfg.PublicHubURL); err == nil {
			h.mu.Lock()
			if h.publicHubURL == "" {
				h.publicHubURL = clean
			}
			h.mu.Unlock()
		}
	}
	if h.cfg.HomeDir != "" {
		h.mu.Lock()
		needSAG2 := !h.sag2Ready
		if needSAG2 {
			h.sag2Ready = true
		}
		h.mu.Unlock()
		if needSAG2 {
			dbPath := filepath.Join(h.cfg.HomeDir, "hub", "cache", "sag2.db")
			kbDir := filepath.Join(h.cfg.HomeDir, "hub", "knowledge")
			if idx, sErr := sag2.Open(ctx, dbPath, kbDir); sErr == nil {
				idx.SetRewriter(sag2.LocalRewrite)
				idx.SetScorer(sag2.LocalEvidenceScore)
				idx.SetJudge(judgeEvidence(h))
				if changed, err := idx.CatchUp(ctx); err != nil {
					log.Printf("alex hub: the knowledge index may be behind its files: %v", err)
				} else if changed {
					log.Print("alex hub: rebuilt the knowledge index from its files")
				}
				h.gateway.SetSAG2(idx)
			} else {
				h.mu.Lock()
				h.sag2Ready = false
				h.mu.Unlock()
			}
		}
	}
	there := func() (ag domain.Agent, per domain.Persona, err error) {
		if ag, err = h.store.GetAgentByName(ctx, h.cfg.DefaultAgent); err == nil {
			per, err = h.store.GetPersona(ctx, ag.DefaultPersonaID)
		}
		return ag, per, err
	}
	if ag, per, err := there(); err == nil {
		return ag, per, nil
	}
	// The first two sentences ever may come at once. Only one of them makes these.
	line, _ := h.lines.LoadOrStore("defaults", &sync.Mutex{})
	line.(*sync.Mutex).Lock()
	defer line.(*sync.Mutex).Unlock()
	if ag, per, err := there(); err == nil {
		return ag, per, nil
	}
	ag := domain.Agent{
		ID:           domain.AgentID(domain.NewID("agt")),
		Name:         h.cfg.DefaultAgent,
		SystemPrompt: defaultAgentPrompt,
		DefaultModel: "default",
	}
	per := domain.Persona{
		ID:          domain.PersonaID(domain.NewID("per")),
		Name:        "chief-of-staff",
		StylePrompt: defaultStyle,
		ToolAllow:   []string{"read", "write"},
	}
	ag.DefaultPersonaID = per.ID
	if err := h.store.CreateAgent(ctx, ag); err != nil {
		return ag, per, err
	}
	if err := h.store.CreatePersona(ctx, per); err != nil {
		return ag, per, err
	}
	return ag, per, nil
}

const runtimeConfigKey = "runtime_config"

func normalizeConfigValue(v string) string {
	s := strings.TrimSpace(v)
	switch strings.ToLower(s) {
	case "", "auto", "default":
		return ""
	default:
		return s
	}
}

func (h *Hub) getPublicHubURL() string {
	h.mu.Lock()
	u := h.publicHubURL
	h.mu.Unlock()
	return u
}

// Keep transient model context out of the conversation, routing, ledger and FTS.
type turnInput struct {
	workPicks      string // original desk work selection, separate from its executor
	nodes          []domain.NodeID
	missionItemID  string
	ownerEntry     string
	coordinator    bool
	recognition    *projectRecognition
	proposalKey    string
	hasAnswer      bool
	extensionOwner bool
	contextStamp   string
	labels         map[string]string
	by             speaker
	ownerBinding   string
	saidAt, text   string
	picked         domain.PermissionMode // what was said brought it along
	directoryAuto  bool
	placed, small  bool // see SendRequest
	modelPrompt    string
	controlNotice  string
	onlyTool       string
	asked          time.Time
	unanswered     string // Alex breaks it off for this, see leaveUnanswered
	unopened       bool   // handed a native conversation that has not opened yet
	begun
}

type SendRequest struct {
	UseDefault           bool `json:"use_default,omitempty"`
	notification         *store.Notification
	transfer             *store.FollowupTransfer // consumed atomically by queueTurn
	answers              bool                    // his answer to what Alex asked about the work under way
	afterQuota           []quotaPart             // already done for the same request before waiting
	PickedNode           bool                    `json:"picked_node,omitempty"`    // explicitly selected, even if unchanged
	ConfirmedHost        bool                    `json:"confirmed_host,omitempty"` // answer to a host choice
	CWDNode              string                  `json:"cwd_node,omitempty"`       // device on which a directory was selected
	FromChatPage         bool                    `json:"from_chat_page,omitempty"` // UI origin only; never grants access
	Recognition          *projectRecognition     `json:"project_recognition,omitempty"`
	saidAt               string                  // where the owner said what is now handed to another executor
	controlNotice        string
	boundedWork          bool
	onlyTool             string // the turn has this tool and no other
	coordinator          bool
	settles              bool // it only settles what a goal does next, and does none of it
	by                   speaker
	reading              *reading
	begun                store.Origin // of a conversation this begins, when the request itself does not tell
	title                string       // for a conversation this begins, when its first sentence says little about it
	program              bool         // it came over HTTP, and not from the owner's page
	directoryAuto        bool         // a directory grant narrowed this turn alone
	placed               bool         // it was not said in the conversation itself, but Alex or the owner put it there. Its tier is its own
	small                bool         // small talk or a look back, which are no work in a project
	chose                bool         // the owner picked it from what a model offered him, see pickChoice
	asked                string       // the question of a model's that it answers, see saidInstead
	moved                bool         // the owner took it out of another conversation, together with what came before it
	observedProject      store.HostedProject
	firing               *store.Firing         // of the scheduled task that says this
	Quote                domain.MessageID      `json:"quote,omitempty"`    // what the owner quotes on the page, see quoteOnPage
	Fork                 domain.MessageID      `json:"fork,omitempty"`     // the answer that a new conversation goes on from, see branchOff
	Side                 bool                  `json:"side,omitempty"`     // the fork is for asking something aside, see branching.begin
	Mentions             []mention             `json:"mentions,omitempty"` // what he picked by "@" or "#", see mentionsOnPage
	Replaces             domain.MessageID      `json:"replaces,omitempty"` // the sentence of his that he has rewritten, see sayAnew
	quoted               *feishu.Quote         // what the owner replied to in Feishu, or quotes on the page
	newTopic             bool                  // "/new"
	freshFiles           bool                  // a separate private upload, or a question after a failed batch
	wordless             bool                  // Prompt is Alex's own, for files that came without a word
	missionItemID        string                // only assigned by the serialized mission dispatcher
	Isolation            string                `json:"isolation,omitempty"`
	ownerBinding         string                // trusted connector metadata, not a request field
	ownerEntry           string                // the owner said this earlier, at this entry; grants no access to the profile
	feishuRoute          *OutboxPayload        // set by HandleFeishuInbound, never decoded from HTTP
	modelPrompt          string                // internal only, never accepted from the HTTP API
	Channel              string                `json:"channel"`
	ExternalChatID       string                `json:"external_chat_id"`
	ThreadID             domain.ThreadID       `json:"thread_id,omitempty"`
	MissionID            domain.MissionID      `json:"mission_id,omitempty"`
	NodeName             string                `json:"node,omitempty"`
	Nodes                []domain.NodeID       `json:"nodes,omitempty"`      // any of these will do
	ProjectID            string                `json:"project_id,omitempty"` // for a new conversation
	FiledIn              string                `json:"filed_in,omitempty"`   // the project a new conversation is listed in. It says nothing about where the work is done
	Repository           *namedRepository      `json:"repository,omitempty"` // the work is in it, see placeTurn
	Tier                 string                `json:"tier,omitempty"`
	Harness              domain.HarnessKind    `json:"harness,omitempty"`
	Model                string                `json:"model,omitempty"`
	Effort               string                `json:"effort,omitempty"`
	PermissionMode       domain.PermissionMode `json:"permission_mode,omitempty"`
	CWD                  string                `json:"cwd,omitempty"`
	ScopeRoots           []string              `json:"scope_roots,omitempty"`
	Prompt               string                `json:"prompt"`
	AssetIDs             []string              `json:"asset_ids,omitempty"`
	Labels               map[string]string     `json:"labels,omitempty"`
	AgentName            string                `json:"agent,omitempty"`
	PersonaName          string                `json:"persona,omitempty"`
	WriteIntent          bool                  `json:"write_intent,omitempty"`
	spareFailed          string                // why it is not done on the device that was chosen first
	copyFrom             domain.NodeID         // manual transfer of the same queued request, pinned to its device
	copyInfo             *protocol.WorkdirInfo // same-device handoff after a work_in_copy call
	AutoRoute            bool                  `json:"auto_route,omitempty"`
	ForceNewSession      bool                  `json:"force_new_session,omitempty"`
	Urgent               bool                  `json:"urgent,omitempty"` // the front desk is to hear it at once, see atDesk
	picks                string                // what the owner chose for the work that the desk hands out
	ExternalMsgID        string                `json:"external_msg_id,omitempty"`
	executorSwitchReason string                // set when Alex hands a turn to another executor by itself
	switchedFrom         domain.SessionID      // whose turn that was
	taken                *turnInput            // what that one was given
	message              domain.MessageID      // what the sentence is called in the conversation, if it has a name already
	followup             string                // the kept sentence this is, see followup.go
	again                string                // the turn that has it already, see sayNarrower
	adding               *store.Followup       // for the running turn or for none
	home                 *placing              // which devices were tried for it
	together             []store.Followup      // the kept sentences that make up this turn
	maybe                domain.HarnessKind    // the executor they may have named, see goWith
	aside                string                // what the one they did name goes without
}

type SendResult struct {
	heldID          string             // identifies the waiting sentence for its Feishu reply
	ChatID          domain.ChatID      `json:"chat_id"`
	ThreadID        domain.ThreadID    `json:"thread_id"`
	SessionID       domain.SessionID   `json:"session_id"`
	NodeID          domain.NodeID      `json:"node_id"`
	NodeName        string             `json:"node_name"`
	Tier            string             `json:"tier,omitempty"`
	Harness         domain.HarnessKind `json:"harness"`
	Model           string             `json:"model,omitempty"`
	Effort          string             `json:"effort,omitempty"`
	FallbackUsed    bool               `json:"fallback_used,omitempty"`
	Queued          bool               `json:"queued"`
	QueuePos        int                `json:"queue_pos"`
	Steered         bool               `json:"steered"`
	Held            bool               `json:"held,omitempty"` // waits for the turn that is under way, see StatusText
	WorktreeMode    string             `json:"worktree_mode"`
	PrefixHash      string             `json:"prefix_hash"`
	RouteAction     string             `json:"route_action,omitempty"`
	RouteReason     string             `json:"route_reason,omitempty"`
	RouteBackend    string             `json:"route_backend,omitempty"`
	RouteConfidence float64            `json:"route_confidence,omitempty"`
	OfferHarness    domain.HarnessKind `json:"offer_harness,omitempty"` // the owner may have meant this executor
	StatusText      string             `json:"status_text,omitempty"`
	Notice          string             `json:"notice,omitempty"` // why the turn runs in a new session, or without a skill
	Asking          *RouteQuestion     `json:"asking,omitempty"` // Alex does not know what is meant and has done nothing yet
}

// startTurn begins the next turn of a conversation that is at rest, or adds to
// the one under way. Send decides which.
func (h *Hub) startTurn(ctx context.Context, req SendRequest) (_ SendResult, failed error) {
	req.modelPrompt, req.Channel, req.ExternalChatID = cmp.Or(req.modelPrompt, req.Prompt), cmp.Or(req.Channel, "cli"), cmp.Or(req.ExternalChatID, "main")
	if domain.InGroup(req.ExternalChatID) || req.feishuRoute != nil && req.feishuRoute.ChatType != "p2p" {
		return SendResult{}, errOfAGroup
	}
	if err := notOfAGroup(ctx, h.store, req.ThreadID); err != nil {
		return SendResult{}, err
	}
	available, err := h.nodes.availability(ctx)
	if err != nil {
		return SendResult{}, err
	}
	rtCfg := h.GetRuntimeConfig(ctx)
	picked := req.PermissionMode
	req.PermissionMode = tierOf(ctx, h, req)
	if req.directoryAuto { // rebuilding a turn that had already been narrowed
		req.PermissionMode = lesser(req.PermissionMode, domain.PermAuto)
	}
	implicitFull := req.PermissionMode == domain.PermBypass && req.by.mayNarrowFull(picked, req.placed)
	among, err := placeTurn(ctx, h, &req)
	if err != nil {
		return SendResult{}, err
	}

	// Why the conversation goes on in a new session, and whether that one has
	// to do without what was said so far.
	fresh, clean := req.executorSwitchReason, req.ForceNewSession
	if clean {
		fresh = say.T("你选了重新开始")
	}
	var priorSess *domain.Session
	var skipImages bool
	if req.ThreadID != "" {
		if latest, lErr := h.store.GetLatestSessionByThread(ctx, req.ThreadID); lErr == nil {
			if latest, err = goesOnIn(ctx, h, req, latest); err != nil {
				return SendResult{}, err
			}
			if err := inATerminal(ctx, h, req, latest); err != nil {
				return SendResult{}, err
			}
			priorSess = &latest
			gone, err := givenUp(ctx, h, latest.ID)
			if err != nil {
				return SendResult{}, err
			}
			fresh = cmp.Or(fresh, gone)
			skipImages = say.Is(gone, "原会话太大，模型收不下")
		}
	}
	// What a session has heard cannot be taken back from it.
	var backTo domain.Session
	var again bool
	if req.Replaces != "" && priorSess != nil {
		var before bool
		if backTo, before, err = goesBackTo(ctx, h, req.ThreadID, req.message); err != nil {
			return SendResult{}, err
		}
		again = !before && !clean // a branch goes back to where it was branched off
		fresh, clean = say.T("你改了前面的一句重发"), clean || !before
	}

	var branch *branching // a conversation that begins where another one was
	if priorSess == nil || again {
		if branch, err = branchFor(ctx, h, req); err != nil {
			return SendResult{}, err
		}
	}

	// Keep hard constraints across warm resumes and quota handoffs.
	iso := strings.ToUpper(strings.TrimSpace(req.Isolation))
	labelIso := strings.ToUpper(strings.TrimSpace(req.Labels["isolation"]))
	if iso == "" {
		iso = labelIso
	}
	if labelIso != "" && labelIso != iso {
		return SendResult{}, fmt.Errorf("%w conflicting isolation requirements", ErrNoCapable)
	}
	if req.ThreadID != "" {
		prior, err := h.store.GetSystemState(ctx, "isolation:"+string(req.ThreadID))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return SendResult{}, err
		}
		if prior == domain.IsolationL1 {
			if iso != "" && iso != prior {
				return SendResult{}, fmt.Errorf("%w cannot lower thread isolation", ErrNoCapable)
			}
			iso = prior
		}
	}
	if iso != "" {
		req.Labels = maps.Clone(req.Labels)
		if req.Labels == nil {
			req.Labels = make(map[string]string)
		}
		req.Labels["isolation"] = iso
	}
	fresh = cmp.Or(fresh, onToOneThatAsks(ctx, h, &req, priorSess))
	if p := req.home; priorSess != nil && p != nil && p.begins && p.project.ID != "" && p.tried == 0 {
		fresh = cmp.Or(fresh, say.T("从这句起在「%s」的目录里做", p.project.Name))
	}
	reqNodeName := strings.TrimSpace(req.NodeName)
	if strings.EqualFold(reqNodeName, "auto") {
		reqNodeName = ""
	}
	reqHarness := domain.HarnessKind(strings.TrimSpace(string(req.Harness)))
	if strings.EqualFold(string(reqHarness), "auto") {
		reqHarness = ""
	}

	ag, per, err := h.resolveAgentAndPersona(ctx, req.AgentName, req.PersonaName)
	if err == nil {
		per, err = voiceOf(ctx, h, req, per)
	}
	if err != nil {
		return SendResult{}, err
	}
	chat, err := h.store.UpsertChat(ctx, domain.Chat{
		Channel:        req.Channel,
		ExternalChatID: req.ExternalChatID,
		AgentID:        ag.ID,
		PersonaID:      per.ID,
	})
	if err != nil {
		return SendResult{}, err
	}

	external := req.feishuRoute != nil && domain.IsExternalTrustDomain(req.ExternalChatID)
	if external {
		if err := h.store.SetChatTrustDomain(ctx, chat.ID, req.ExternalChatID, nil); err != nil {
			return SendResult{}, err
		}
	}

	rawModel := strings.TrimSpace(req.Model)
	rawEffort := strings.TrimSpace(req.Effort)
	modelReset := strings.EqualFold(rawModel, "default")
	effortReset := strings.EqualFold(rawEffort, "default") || strings.EqualFold(rawEffort, "auto")

	var node domain.Node
	var harness domain.HarnessKind
	var model, effort string
	var fallbackUsed bool
	tierUsed := tierFor(ctx, h, req, reqHarness, priorSess)
	if tierUsed != "" {
		// Multi-tier candidate chain routing with circuit breaker fallback.
		var cand domain.ModelCandidate
		// A native CLI reference is local to its node.
		var stay domain.Session
		if req.feishuRoute != nil && priorSess != nil && priorSess.Tier == tierUsed && fresh == "" && (priorSess.Status != domain.SessionFailed || priorSess.CLISessionRef != "") {
			stay = *priorSess
			if err := h.waitForWarmNode(ctx, stay.NodeID); err != nil {
				return SendResult{}, err
			}
		} else if priorSess != nil { // another model, but its directory is on that device
			stay = domain.Session{NodeID: priorSess.NodeID, CWD: priorSess.CWD}
		} else {
			stay.CWD = req.CWD
		}
		stay.PermissionMode = req.PermissionMode
		node, cand, fallbackUsed, err = resolveNow(ctx, h, tierUsed, reqNodeName, reqHarness, modelPick{rawModel, rawEffort}, req.Labels, stay, among)
		if implicitFull && errors.As(err, new(feishu.RefusalError)) {
			// A tier can rule out the only device before we see its live grant.
			stay.PermissionMode = domain.PermAuto
			node, cand, fallbackUsed, err = resolveNow(ctx, h, tierUsed, reqNodeName, reqHarness, modelPick{rawModel, rawEffort}, req.Labels, stay, among)
		}
		if err != nil {
			return SendResult{}, err
		}
		harness = cand.Harness
		switch {
		case modelReset:
			model = ""
		case rawModel != "":
			model = rawModel
		default:
			model = cand.Model
		}
		switch {
		case effortReset:
			effort = ""
		case rawEffort != "":
			effort = rawEffort
		default:
			effort = cand.Effort
		}
	} else {
		// On existing threads, inherit omitted node/harness when not explicitly changed.
		if priorSess != nil {
			if reqNodeName == "" && among.has(priorSess.NodeID) && (reqHarness == "" || reqHarness == priorSess.Harness) {
				reqNodeName = string(priorSess.NodeID)
			}
			if reqHarness == "" {
				reqHarness = priorSess.Harness
			}
		} else {
			if reqHarness == "" && rtCfg.DefaultHarness != "" {
				reqHarness = domain.HarnessKind(rtCfg.DefaultHarness)
			}
		}
		switch {
		case modelReset:
			model = ""
		case rawModel != "":
			model = rawModel
		case priorSess != nil && reqHarness == priorSess.Harness:
			model = priorSess.Model
		case priorSess == nil && rtCfg.DefaultModel != "" && (rtCfg.DefaultHarness == "" || string(reqHarness) == rtCfg.DefaultHarness):
			model = rtCfg.DefaultModel
		case priorSess == nil && reqHarness != "":
			model = sharedModels(h.GetModelTiers(ctx)).ExecutorModels[reqHarness]
		}
		among, err = available.whereAvailable(ctx, h, among, reqHarness, model)
		if err != nil {
			return SendResult{}, err
		}
		if priorSess == nil {
			if reqNodeName == "" {
				among = whereWilling(ctx, h, among, reqHarness, req.PermissionMode, req.Labels)
			}
			if reqNodeName == "" && len(req.Labels) == 0 {
				reqNodeName = string(defaultNode(ctx, h, req.CWD, reqHarness, among))
			}
		}

		node, err = selectNow(ctx, h, domain.NodeID(reqNodeName), reqHarness, req.Labels, among)
		if err != nil {
			return SendResult{}, err
		}
		harness = reqHarness
		if harness == "" {
			choices := node
			choices.Harnesses = available.eligibleHere(node, model)
			harness = cmp.Or(chooseDefaultHarness(willing(choices, req.PermissionMode)), chooseDefaultHarness(choices.Harnesses))
		}

		switch {
		case effortReset:
			effort = ""
		case rawEffort != "":
			effort = rawEffort
		case priorSess != nil && harness == priorSess.Harness:
			effort = priorSess.Effort
		case priorSess == nil && rtCfg.DefaultEffort != "":
			effort = rtCfg.DefaultEffort
		}
	}
	if req.UseDefault {
		if err = checkDefaultSwitch(ctx, h, req, priorSess, node, harness, model); err != nil {
			return SendResult{}, err
		}
		tierUsed = "default"
	}
	if model, err = available.model(node, harness, model); err != nil {
		return SendResult{}, err
	}
	effort = effortOn(node, harness, model, effort)
	if tierUsed == "" && priorSess != nil && harness == priorSess.Harness && model == priorSess.Model && effort == priorSess.Effort {
		tierUsed = priorSess.Tier // the others there can still take over, though it goes on in a new session
	}

	if tierUsed == "" && branch != nil && harness == branch.from.Harness && model == branch.from.Model && effort == branch.from.Effort {
		tierUsed = branch.from.Tier
	}

	var th domain.Thread
	if req.ThreadID != "" {
		th, err = h.store.GetThread(ctx, req.ThreadID)
		if err != nil {
			return SendResult{}, err
		}
		if err = seesTheCut(ctx, h, req, th); err != nil {
			return SendResult{}, err
		}
		if req.MissionID != "" && th.MissionID != req.MissionID {
			return SendResult{}, say.Errorf("请先将对话关联到当前事项")
		}
		if th.ChatID != "" {
			origin, e := h.store.GetChat(ctx, th.ChatID)
			if e != nil {
				return SendResult{}, e
			}
			external = external || domain.IsExternalTrustDomain(origin.TrustDomain)
		}
	}
	if external {
		req.PermissionMode = domain.PermPlan
		req.by, req.ownerBinding = speaker{}, ""
		if priorSess != nil && priorSess.PermissionMode != domain.PermPlan {
			fresh = cmp.Or(fresh, say.T("认不出是不是本人，只能用只读权限"))
		}
	}
	if req.PermissionMode == domain.PermBypass && !h.acceptsFull(node, harness, vouched(whoSays(ctx, h, req), req.settles)) {
		if !implicitFull {
			return SendResult{}, fullAccessRefusal(node)
		}
		req.PermissionMode, req.directoryAuto = domain.PermAuto, true
	}
	if err := cmp.Or(notThere(node, harness, req.PermissionMode), runsFor(ctx, h, req, th.MissionID)); err != nil {
		return SendResult{}, err
	}
	var spare *spareWork
	if s := among[node.ID].spare; s != nil {
		if spare, err = s.open(ctx, h, node.ID, req.ThreadID); err != nil {
			if _, pinned := errors.AsType[spareHandoffError](err); pinned {
				return SendResult{}, err
			}
			// It is not ready any more, so the next choice is made without it.
			req.spareFailed = say.T("%s 上没能准备好「%s」的代码，改在别的设备上做", node.Name, s.Name)
			if e := s.failed(ctx, h, node.ID, err); e != nil {
				return SendResult{}, e
			}
			return h.startTurn(ctx, req)
		}
		among[node.ID] = spot{dir: spare.Dir + among[node.ID].dir}
	}
	cwd := cmp.Or(among[node.ID].dir, req.CWD)
	if cwd == "" && priorSess != nil {
		cwd = priorSess.CWD
	}
	known := among[node.ID]
	if req.copyInfo != nil && priorSess != nil && node.ID == priorSess.NodeID && cwd == req.CWD {
		known.info = req.copyInfo
	}
	cwd, workdir, exclusiveKey, err := workplaceFor(ctx, h, &req, th, priorSess, node, cmp.Or(cwd, "."), known)
	if err != nil {
		return SendResult{}, err
	}
	copies, err := h.store.CopiesOfThread(ctx, req.ThreadID)
	if err != nil {
		return SendResult{}, err
	}
	place, err := copyFor(copies, domain.Session{NodeID: node.ID, PermissionMode: req.PermissionMode, CWD: cwd}, req.WriteIntent, exclusiveKey == "")
	if err != nil {
		return SendResult{}, err
	}
	fresh = cmp.Or(fresh, req.reading.first(priorSess))
	if req.ThreadID == "" {
		th, err = beginThread(ctx, h, domain.Thread{
			ID: req.firing.NewThread(), ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, MissionID: req.MissionID, TargetNodeID: node.ID,
			Title: initialTitle(req), Status: "open", SlotState: domain.SlotIdle,
		}, originOf(ctx, h, req))
		if err != nil {
			return SendResult{}, err
		}
		defer dropUnsaid(ctx, h, th.ID, &failed)
		if err = fileBegun(ctx, h, req, th.ID); err != nil {
			return SendResult{}, err
		}
	}
	if req.WriteIntent && req.missionItemID == "" {
		if err := h.store.SetSystemState(ctx, choseCopies+string(th.ID), "1"); err != nil {
			return SendResult{}, err
		}
	}

	if req.feishuRoute != nil && th.ChatID != chat.ID && !pageConversation(ctx, h, req, th) {
		return SendResult{}, fmt.Errorf("feishu thread outside chat")
	}
	if iso == domain.IsolationL1 {
		if err := h.store.SetSystemState(ctx, "isolation:"+string(th.ID), iso); err != nil {
			return SendResult{}, err
		}
	}
	if !external {
		if err := keepTier(ctx, h, req, picked, th.ID); err != nil {
			return SendResult{}, err
		}
	}
	owner := !external && h.verifiedOwner(ctx, req.ownerBinding)
	if owner && priorSess != nil && place == (ownPlace{}) && readsMeanwhile(ctx, h, &req, *priorSess, node.ID, cmp.Or(exclusiveKey, WorkdirLockKey(node.ID, workdir))) {
		exclusiveKey = ""
	}
	said := saidAt(req)
	speaks := owner && said != "" // not where others read along
	// A task of his knows him too, and keeps to what he set up. How a session begins goes
	// by whose conversation it is. Where he says something is no part of it: he may go on
	// from anywhere, and another beginning would cost him the session.
	knows, entry := req.ownerBinding, said
	if !external && knows == "" {
		knows, entry = whoseTask(ctx, h, req.by, th)
	}
	his := entry != "" && h.verifiedOwner(ctx, knows)
	next := domain.Session{NodeID: node.ID, Harness: harness, Model: model, Effort: effort, PermissionMode: req.PermissionMode, CWD: cwd}
	chatNetwork := speaks && codexOnline(ctx, h, req, th, next)
	if chatNetwork && req.chose && priorSess != nil { // it gives a session nothing that it did not have
		if chatNetwork, err = online(ctx, h, priorSess.ID); err != nil {
			return SendResult{}, err
		}
	}
	same, why, err := sameTalk(ctx, h, req, priorSess, next, chatNetwork, owner && th.AgentID == ag.ID && th.PersonaID == per.ID)
	if err != nil {
		return SendResult{}, err
	}
	fresh = cmp.Or(fresh, why)
	mainAssistant := ag.Name == h.cfg.DefaultAgent && (per.ID == ag.DefaultPersonaID || store.ProfileVoice(per))
	extensionOwner := mainAssistant && speaks && !req.boundedWork
	by := vouched(whoSays(ctx, h, req), req.settles)
	if req.boundedWork {
		// The binding selects whose conversation it is. It never makes
		// an unattended turn the owner's own.
		by = vouched(req.by, false)
		if by != protocol.ByTask || !supportsBounded(h, node.ID, harness) {
			return SendResult{}, say.Errorf("设备不支持受限执行，已停止接着做。")
		}
	}
	begins, err := beginningOf(ctx, h, ag, per, node.ID, harness, req.PermissionMode, by, his, turnDirs(req.boundedWork || req.onlyTool != "", cwd, req.ScopeRoots)...)
	if err != nil {
		return SendResult{}, err
	}
	skills, as := begins.skills, 0
	if req.automaticApart() {
		h.nodes.mu.RLock()
		canRead := h.nodes.conns[node.ID].canReadApart(harness, skills.digest != "")
		h.nodes.mu.RUnlock()
		if req.PermissionMode != domain.PermPlan || !canRead {
			return SendResult{}, errApartRights
		}
	}
	if req.boundedWork && harness == domain.HarnessCC && skills.digest == "" {
		skills.digest = protocol.SkillDigest(skills.list)
	}
	if priorSess != nil && fresh == "" && priorSess.PrefixHash != "" {
		as = begins.was(*priorSess, per)
	}
	if branch != nil {
		branch.began = begins.was(branch.from, per)
		as = max(branch.began, 0)
	}
	ag.SystemPrompt = begins.texts[max(as, 0)]
	if as < 0 {
		fresh = say.T("全局指令、角色或技能和上一轮不同")
		if priorSess.NodeID == node.ID && priorSess.Harness == harness && managed(ctx, h, priorSess.ID) != (skills.digest != "") {
			fresh = say.T("%s 在这台设备上能动的范围和上一轮不同", feishu.FriendlyHarnessName(string(harness)))
		}
	}
	knowledgeRevision, err := h.knowledgeGeneration(ctx)
	if err != nil {
		return SendResult{}, err
	}
	if priorSess != nil && !clean {
		forget, e := mustForget(ctx, h, *priorSess, knowledgeRevision)
		if e != nil {
			return SendResult{}, e
		}
		if forget {
			fresh, clean = say.T("你改过记忆或个人档案，旧会话里可能还留着删掉的内容"), true
		}
	}
	if branch != nil {
		if branch.clean, err = mustForget(ctx, h, branch.from, knowledgeRevision); err != nil {
			return SendResult{}, err
		}
	}
	if extensionOwner && (priorSess == nil || fresh != "") && req.adding == nil {
		if err := h.hooks(ctx, "SessionStart", string(harness)); err != nil {
			return SendResult{}, err
		}
	}
	ownerData := askedBy(req, h.ownerTurnData(ctx, knows, ag, req.Prompt))
	knowledge, err := turnKnowledge(ctx, h, req, th, &ownerData, mainAssistant && speaks && !external)
	if err != nil {
		return SendResult{}, err
	}
	if priorSess != nil && !clean {
		if match, e := topicStampMatches(ctx, h, priorSess.ID, knowledge.topicStamp); e != nil {
			return SendResult{}, e
		} else if !match {
			fresh, clean = say.T("原会话里有你的个人档案，这一轮不能用"), true
		}
	}
	privateContext := ownerData.render()
	if err := needsNote(ctx, h, req, priorSess, ownerData.Shared); err != nil {
		return SendResult{}, err
	}
	ownerData.HandIn = handInHere(ctx, h, !external && h.verifiedOwner(ctx, knows), th.ID, node.ID, cwd)
	if owner {
		ownerData.Named, ownerData.Sends = namedRepositories(ctx, h, node.ID, cwd, req.Prompt), said == "feishu"
	}
	if req.firing != nil && h.verifiedOwner(ctx, knows) {
		if tr, err := h.store.GetTrigger(ctx, req.firing.Trigger); err == nil {
			ownerData.Sends = entry == entryFeishu || (tr.Report == domain.ReportBack || tr.Report == entryFeishu) && noticesOn(h.GetFeishuConfig(ctx))
		}
	}
	if owner && (h.cfg.HomeDir == "" || ownerData.Shared) && priorSess == nil && branch == nil && !req.moved && !req.freshFiles && ownWords(ctx, h, req) && ag.Name == h.cfg.DefaultAgent && req.firing == nil && th.MissionID == "" {
		ownerData.Lately = lately(ctx, h, th, min(latelyLimit, hookLimit-utf8.RuneCountInString(privateContext)))
	}
	// A native session retains its earlier model inputs. A turn without
	// access must not resume or steer a previously personalized session.
	if priorSess != nil && !ownerData.Shared {
		var wasPrivate bool
		if err := h.store.Reader().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM system_state WHERE key=?)", "personalized:"+string(priorSess.ID)).Scan(&wasPrivate); err != nil {
			return SendResult{}, err
		}
		if wasPrivate && !clean {
			fresh = say.T("原会话里有你的个人档案，这一轮不能用")
		}
	}
	msgAttachments, dispatchAttachments, err := attachments(ctx, h, req.AssetIDs)
	if err != nil {
		return SendResult{}, err
	}
	if req.copyFrom != "" && (req.copyFrom != node.ID || !place.apart || priorSess == nil || priorSess.CWD != cwd) {
		return SendResult{}, say.Errorf("设备或目录已变，这句没有发出，请重新选择副本")
	}
	if place.apart && priorSess != nil && (req.copyFrom == "" || !resumesInCopy(harness) || priorSess.CLISessionRef == "") {
		fresh = cmp.Or(fresh, say.T("你要这件事在副本里改"))
	}
	if req.adding != nil {
		if priorSess == nil || fresh != "" || whyOther(*priorSess, next) != "" {
			return SendResult{}, errNextTurn
		}
		if mainAssistant {
			heard, answered := noteOwnerWord(ctx, h, req, th, domain.Message{ID: req.message, SenderType: "user"}, owner, said)
			req.modelPrompt += heard + answered
		}
		res, err := addToTurn(ctx, h, req, chat.ID, *priorSess, ownerData)
		if err == nil && req.directoryAuto {
			// The device has already accepted the steer. A receipt failure must
			// not put these words back in the queue.
			res.Notice, _ = noteOwnTier(ctx, h, req, th, *priorSess, req.message)
		}
		return res, err
	}
	if ownerData.Shared && priorSess != nil && !clean {
		ownerData.Revised = revisedSince(ctx, h, ag.ID, priorSess.CreatedAt)
	}
	input := domain.Message{
		ChatID:        chat.ID,
		ThreadID:      th.ID,
		SenderType:    "user",
		SenderID:      req.Channel,
		Direction:     "inbound",
		Content:       req.Prompt,
		Attachments:   msgAttachments,
		ExternalMsgID: req.ExternalMsgID,
	}
	if req.followup == "" { // or it waited, and he said it before he was asked
		saidInstead(ctx, h, &req)
	}
	words, err := sayWords(ctx, h, req, asNotice(input, req))
	if err != nil {
		return SendResult{}, err
	}
	inputMsg, news := words[len(words)-1], ""
	for _, m := range words {
		if mainAssistant && req.taken == nil {
			heard, answered := noteOwnerWord(ctx, h, req, th, m, owner, said)
			req.modelPrompt, news = req.modelPrompt+answered, news+heard
		}
	}
	scopes := req.ScopeRoots
	if len(scopes) == 0 && cwd != "" {
		scopes = []string{cwd}
	}

	var ledger domain.WorkingStateLedger
	if th.MissionID != "" {
		if mis, _, err := h.store.GetMission(ctx, th.MissionID); err == nil {
			ledger = mis.Ledger
		}
	} else if priorSess != nil && priorSess.Ledger.Objective != "" {
		ledger = priorSess.Ledger
		ledger.ActiveTask = req.Prompt
	} else {
		ledger = domain.WorkingStateLedger{Objective: th.Title, ActiveTask: req.Prompt}
	}

	if !same {
		fresh = cmp.Or(fresh, req.home.whyElsewhere(ctx, h, node.Name), whyMoved(ctx, h, priorSess, next))
	}
	reuseExisting := priorSess != nil && fresh == ""
	var sess domain.Session
	var snap domain.PrefixSnapshot
	if reuseExisting {
		sess = *priorSess
		snap = freezePrefix(sess.ID, ag.SystemPrompt, per, begins.style)
	} else {
		snap = freezePrefix(req.firing.NewSession(), ag.SystemPrompt, per, begins.style)
	}

	wdKey := WorkdirLockKey(node.ID, workdir)
	wtMode := "none"
	var other domain.SessionID
	var alternative *copyOption
	copyNotice := ""
	fromCommit := req.copyFrom != ""
	if fromCommit {
		copyNotice = say.T("这轮在副本里做，不带原目录未提交的改动。%s", say.T(copyReturn))
	}
	h.mu.Lock()
	set := h.activeWorkdirs[wdKey]
	if exclusiveKey == "" && cwd != "." && req.PermissionMode != domain.PermPlan {
		if place.dir != "" {
			exclusiveKey = WorkdirLockKey(node.ID, place.dir)
		} else if place.apart || len(set) > 0 && !reuseExisting {
			wtMode = "auto"
		} else {
			exclusiveKey = wdKey
			for id := range set {
				if id != snap.SessionID {
					other = id
					break
				}
			}
		}
	}
	if exclusiveKey != "" && place.dir == "" { // who works in a copy keeps nobody from the directory itself
		if set == nil {
			set = make(map[domain.SessionID]struct{})
			h.activeWorkdirs[wdKey] = set
		}
		set[snap.SessionID] = struct{}{}
	}
	h.mu.Unlock()
	if other != "" && reuseExisting && owner && req.firing == nil && req.missionItemID == "" && req.switchedFrom == "" &&
		req.onlyTool == "" && req.controlNotice == "" && len(req.together) <= 1 && h.localProfileAllowed(ctx, th) {
		copyNotice, fromCommit, alternative = aroundWriter(ctx, h, sess, harness, node.ID, workdir, other)
		if copyNotice != "" {
			wtMode, exclusiveKey = "auto", ""
			h.releaseWorkdir(sess.ID)
		}
	}
	if !reuseExisting {
		var from domain.SessionID
		if priorSess != nil && !clean {
			from = priorSess.ID
		}
		sess, err = h.store.CreateSession(ctx, domain.Session{
			ID:                   snap.SessionID,
			ThreadID:             th.ID,
			NodeID:               node.ID,
			Harness:              harness,
			Model:                model,
			Effort:               effort,
			Tier:                 tierUsed,
			HandoffFromSessionID: from,
			PermissionMode:       req.PermissionMode,
			CWD:                  cwd,
			WorktreePath:         place.dir,
			ScopeRoots:           scopes,
			Status:               domain.SessionStarting,
			PrefixHash:           snap.PrefixHash,
			ToolsHash:            snap.ToolsHash,
			Ledger:               ledger,
		})
		if err != nil {
			h.releaseWorkdir(snap.SessionID)
			return SendResult{}, err
		}
	}

	if err = rememberModel(ctx, h, req, priorSess, sess, fallbackUsed); err != nil {
		h.releaseWorkdir(snap.SessionID)
		return SendResult{}, err
	}
	var note, notice string
	var before []protocol.AttachmentRef
	var fork *protocol.Fork
	if branch != nil {
		fork, note, before, err = branch.begin(ctx, h, handoff{thread: th, to: sess, with: req.AssetIDs, allowed: owner, shared: ownerData.Shared, private: privateContext}, knowledge.topicStamp, chatNetwork)
	} else if req.Replaces != "" && priorSess != nil && !clean {
		fork, err = cutBefore(ctx, h, handoff{thread: th, from: backTo, to: sess, said: words[0].ID, allowed: true, shared: ownerData.Shared, private: privateContext}, knowledgeRevision)
	}
	if branch == nil && err == nil && fork == nil && priorSess != nil && sess.CLISessionRef == "" {
		from, why := *priorSess, fresh
		if req.Replaces != "" {
			if from = backTo; clean {
				from, why = *priorSess, "" // nothing came before, so nothing is missing
			}
		}
		note, notice, before, err = handOver(ctx, h, handoff{thread: th, from: from, to: sess, said: words[0].ID, with: req.AssetIDs, why: why, clean: clean, skipImages: skipImages, taken: req.quotaNote(),
			allowed: owner && th.AgentID == ag.ID && th.PersonaID == per.ID, shared: ownerData.Shared, private: privateContext, task: req.firing != nil})
	} else if reuseExisting {
		m := handoff{thread: th, to: sess, said: words[0].ID, shared: ownerData.Shared, private: privateContext}
		note = meanwhile(ctx, h, m)
		if told, n := lastTold(ctx, h, sess); n > told.Compacted && owner && req.firing == nil {
			ownerData.Asked, err = inHisWords(ctx, h, m)
		}
	}
	if req.Replaces != "" && err == nil {
		var left string
		left, err = notUndone(ctx, h, th.ID, req.message)
		note = strings.TrimSpace(note + "\n" + left)
	}
	aside, e := tellAside(ctx, h, th, sess.ID, skills.aside)
	if err = cmp.Or(err, e); err != nil {
		h.releaseWorkdir(sess.ID)
		return SendResult{}, err
	}
	if spare != nil {
		spare.Thread = th.ID
		spare.Pending = spare.Handoff != ""
		if err := spare.save(ctx, h); err != nil {
			h.releaseWorkdir(sess.ID)
			return SendResult{}, err
		}
	}
	if req.spareFailed != "" {
		saySpare(ctx, h, th.ID, sess.ID, req.spareFailed)
	}
	if fallbackUsed && !reuseExisting {
		why := say.T("主选在可用设备上暂时无法接手，本次使用备用模型 %s。", strings.TrimSpace(string(harness)+" "+model))
		if _, err = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: why}); err != nil {
			h.releaseWorkdir(sess.ID)
			return SendResult{}, err
		}
		notice = strings.TrimSpace(notice + " " + why)
	}
	notice = cmp.Or(notice, sayAway(ctx, h, req, th, sess.ID, node.Name), req.reading.note(ctx, h, th, sess.ID, priorSess))
	// A resumed CLI already has the transcript, but for what it was saying when it
	// was cut off and what others asked meanwhile. Queue state, global alerts, message
	// echoes and unmodified personal data do not belong in a turn.
	if external {
		ledger, note, before = domain.WorkingStateLedger{}, "", nil
	} else {
		own, err := noteOwnTier(ctx, h, req, th, sess, words[0].ID)
		since := ""
		if err == nil && sess.CLISessionRef != "" {
			since, err = sinceThen(ctx, h, sess, words)
		}
		if err != nil {
			h.releaseWorkdir(sess.ID)
			return SendResult{}, err
		}
		notice, note = strings.TrimSpace(notice+"\n\n"+own), strings.TrimSpace(note+"\n"+since)
	}
	deltaBlock, stamp := h.turnDelta(ctx, sess, reuseExisting, ownerData, ledger, note)
	marks := map[string]string{}
	if err := knowledge.pin(ctx, h, sess.ID); err != nil {
		h.releaseWorkdir(sess.ID)
		return SendResult{}, err
	}
	if privateContext != "" {
		marks["personalized:"] = "1"
	}
	if knowledgeRevision != "" && !reuseExisting {
		marks["knowledge-generation:"] = knowledgeRevision
	}
	for key, value := range marks {
		if err := h.store.SetSystemState(ctx, key+string(sess.ID), value); err != nil {
			h.releaseWorkdir(sess.ID)
			return SendResult{}, err
		}
	}
	if err := noteRights(ctx, h, req, priorSess, sess, chatNetwork); err != nil {
		h.releaseWorkdir(sess.ID)
		return SendResult{}, err
	}
	dispatch := protocol.DispatchCommandParams{
		By: by, Skills: skills.list, SkillDigest: skills.digest,
		ChatNetwork:    chatNetwork && !req.boundedWork,
		CommandID:      domain.NewID("cmd"),
		SessionID:      sess.ID,
		ThreadID:       th.ID,
		Harness:        harness,
		Model:          model,
		Effort:         effort,
		PermissionMode: req.PermissionMode,
		CWD:            cwd,
		ScopeRoots:     scopes,
		WorktreeMode:   wtMode,
		FromCommit:     fromCommit,
		CopyNotice:     copyNotice,
		ResumeRef:      sess.CLISessionRef,
		Fork:           fork,
		OwnDir:         cwd == "." && req.CWD == "." && (priorSess == nil || given(priorSess.CWD) != "" || priorSess.NodeID != node.ID),
		EarlierSession: cmp.Or(earlierHere(ctx, h, sess), branch.filesIn(sess)),
		Follows:        place.from,
		Copy:           place.dir,
		CopyGoesBack:   goesBack(ctx, h, th.ID, inputMsg.ID),
		PrefixBlock:    snap.SystemText,
		LedgerBlock:    deltaBlock,
		UserPrompt:     req.modelPrompt + news,
		Attachments:    append(dispatchAttachments, before...),
		ToolsHash:      snap.ToolsHash,
		PrefixHash:     snap.PrefixHash,
		ExtRevision:    externalRevision(ctx, h, harness, extensionOwner && req.controlNotice == "" && req.onlyTool == ""),
		OnlyTool:       req.onlyTool,
		BoundedWork:    req.boundedWork,
	}

	if req.missionItemID != "" {
		dispatch.CommandID = req.missionItemID
		if req.switchedFrom == "" { // a handoff moves the existing binding in QueueDelivery
			if err := h.store.BindMissionRun(ctx, th.MissionID, req.missionItemID, th.ID, sess.ID, node.ID, inputMsg.ID); err != nil {
				h.releaseWorkdir(sess.ID)
				return SendResult{}, err
			}
		}
	}
	req.observedProject = h.observeProject(ctx, req, th, &dispatch, node.ID)
	turn := QueuedTurn{
		ExclusiveKey: exclusiveKey,
		alternative:  alternative,
		Background:   req.Channel == "mission" || req.firing != nil,
		AgentID:      ag.ID,
		ThreadID:     th.ID,
		SessionID:    sess.ID,
		NodeID:       node.ID,
		Dispatch:     dispatch,
	}
	if len(req.together) > 0 {
		turn.waitedAt, turn.firstWord, turn.placed = req.together[0].At, req.together[0].Message, req.placed
	}
	if err := h.queueTurn(ctx, turn, th.MissionID, inputMsg, req, picked, external); err != nil {
		if req.notification != nil {
			h.releaseWorkdir(sess.ID)
			_ = h.store.UpdateSessionStatus(ctx, sess.ID, req.notification.Session, "", "", "")
			return SendResult{}, err
		}
		if h.releaseWorkdir(sess.ID); req.firing == nil || req.firing.Saved { // or whoever began it takes out what is there
			closeUnsent(ctx, h, turn, err)
		}
		return SendResult{}, err
	}
	letGo(ctx, h, priorSess, sess.ID)
	follow(ctx, h, req, th, sess)
	// Publish before enqueue so a fast promotion cannot be overwritten.
	_ = h.store.UpdateThreadState(ctx, sess.ID, domain.SlotQueued, "queued")
	asked := h.now()
	h.mu.Lock()
	if req.missionItemID != "" {
		h.missionInFlight[sess.ID] = missionFlightRef{MissionID: th.MissionID, ItemID: req.missionItemID}
	}
	h.turnPrompt[sess.ID] = turnInput{workPicks: req.picks, nodes: slices.Clone(req.Nodes), missionItemID: req.missionItemID, ownerEntry: req.ownerEntry, coordinator: req.coordinator,
		recognition: req.Recognition, extensionOwner: extensionOwner && req.controlNotice == "", contextStamp: stamp, labels: maps.Clone(req.Labels), text: req.Prompt, modelPrompt: dispatch.UserPrompt, controlNotice: req.controlNotice, onlyTool: req.onlyTool, by: req.by, ownerBinding: req.ownerBinding, saidAt: said, asked: asked, picked: picked, directoryAuto: req.directoryAuto, placed: req.placed, small: req.small, unopened: dispatch.ResumeRef != ""}
	h.mu.Unlock()
	noteBegun(ctx, h, sess, req, words)
	if req.ThreadID == "" && said != "" && ownWords(ctx, h, req) && req.firing == nil {
		go nameBegun(context.WithoutCancel(ctx), h, th.ID)
	} else if req.ThreadID == "" && !external && req.FiledIn == "" {
		go considerProject(context.WithoutCancel(ctx), h, th.ID)
	}
	res := SendResult{
		ChatID:       chat.ID,
		ThreadID:     th.ID,
		SessionID:    sess.ID,
		NodeID:       node.ID,
		NodeName:     node.Name,
		Tier:         tierUsed,
		Harness:      harness,
		Model:        model,
		Effort:       effort,
		FallbackUsed: fallbackUsed,
		WorktreeMode: wtMode,
		PrefixHash:   snap.PrefixHash,
		Notice:       strings.TrimSpace(notice + "\n\n" + aside),
	}
	if acquired, qPos := h.slots.TryAcquire(turn); !acquired {
		res.Queued, res.QueuePos = true, qPos
		return res, nil
	}

	// A slot can open while a queued request is being rebuilt. That skips
	// dispatchPromoted, so perform its permission check here as well.
	if !turn.waitedAt.IsZero() && recheckTier(ctx, h, turn) {
		res.Queued = true
		return res, nil
	}

	_ = h.store.UpdateSessionStatus(ctx, sess.ID, domain.SessionRunning, "", "", "")
	_ = h.store.UpdateThreadState(ctx, sess.ID, domain.SlotActive, "running")
	if err := h.sendQueued(ctx, node.ID, dispatch); err != nil {
		closeUnsent(ctx, h, turn, err)
		if req.missionItemID != "" && !errors.Is(err, store.ErrStopped) {
			return SendResult{}, errMissionSendUncertain
		}
		req.PermissionMode = picked // the next try goes by what is allowed then
		return keptAside(ctx, h, req, res, dispatch.CommandID, err)
	}
	if paused, reason := h.IsBudgetPaused(ctx); paused {
		res.StatusText = "budget warning (manual turn allowed): " + reason
	}
	return res, nil
}

func (h *Hub) resolveAgentAndPersona(ctx context.Context, agentName, personaName string) (domain.Agent, domain.Persona, error) {
	if agentName == "" {
		ag, per, err := h.EnsureDefaults(ctx)
		if err != nil {
			return ag, per, err
		}
		if personaName != "" {
			if custom, err := h.store.GetPersonaByName(ctx, personaName); err == nil {
				return ag, custom, nil
			}
		}
		return ag, per, nil
	}
	ag, err := h.store.GetAgentByName(ctx, agentName)
	if err != nil {
		return domain.Agent{}, domain.Persona{}, err
	}
	if personaName != "" {
		per, err := h.store.GetPersonaByName(ctx, personaName)
		if err == nil {
			return ag, per, nil
		}
	}
	per, err := h.store.GetPersona(ctx, ag.DefaultPersonaID)
	if err != nil {
		return ag, domain.Persona{}, nil
	}
	return ag, per, nil
}

func (h *Hub) processNodeEvent(ctx context.Context, ev protocol.NodeEventParams) error {
	sess, err := h.store.GetSession(ctx, ev.SessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	th, err := h.store.GetThread(ctx, sess.ThreadID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	if ev.NodeID != "" && ev.NodeID != sess.NodeID {
		return nil
	}
	var meta turnMeta
	_ = json.Unmarshal(ev.Payload, &meta)
	if meta.ID == "" && strings.HasPrefix(meta.Command, "mbx_") {
		meta.ID = meta.Command
	}
	if meta.ID != "" {
		items, err := h.store.ListMissionMailbox(ctx, th.MissionID)
		if err != nil {
			return err
		}
		valid := false
		for _, it := range items {
			if !it.Restored && cmp.Or(it.QuotaCommand, it.CommandID) == meta.ID && (meta.Command == "" || meta.Command == meta.ID) && it.NodeID == sess.NodeID && it.SessionID == sess.ID && it.ThreadID == th.ID && (it.Status == "in_flight" || it.Status == "needs_review") {
				// Only the current attempt can answer the original instruction.
				meta.ID, meta.Command = it.ID, it.ID
				valid = true
				break
			}
		}
		if !valid {
			return nil
		}
	}
	busPayload := map[string]any{
		"thread_id":  th.ID,
		"session_id": sess.ID,
		"node_id":    sess.NodeID,
	}
	noteAskedAgain(h, ev)

	switch ev.EventType {
	case "session.environment":
		var info struct {
			Digest string   `json:"digest"`
			Names  []string `json:"names"`
		}
		if json.Unmarshal(ev.Payload, &info) != nil || len(info.Digest) != 64 {
			return nil
		}
		receipt, _ := json.Marshal(map[string]any{"session": sess.ID, "harness": sess.Harness, "digest": info.Digest, "names": info.Names, "at": h.now(), "command": meta.Command})
		if err := h.store.SetSystemState(ctx, "environment:"+string(sess.ID), string(receipt)); err != nil {
			return err
		}
		return h.store.SetSystemState(ctx, "node-environment:"+string(sess.NodeID), string(receipt))
	case protocol.EventTerminalEnded:
		terminalOver(ctx, h, ev, th, sess)
		return nil
	case protocol.EventSessionStarted:
		if err := takeOpening(ctx, h, ev, sess, meta); err != nil {
			return err
		}

	case protocol.EventAssistantDelta:
		h.mu.Lock()
		input := h.turnPrompt[sess.ID]
		structured := sess.Harness == domain.HarnessCC && input.recognition != nil
		if n := len(input.words); n > 0 {
			busPayload["input_message_id"] = input.words[n-1].ID
		}
		h.mu.Unlock()
		if structured {
			break
		}
		if err := hear(ctx, h, ev, sess, busPayload); err != nil {
			return err
		}

	case protocol.EventToolStarted:
		var p struct {
			Scope        domain.StepScope `json:"scope"`
			ID           string           `json:"id"`
			Kind         string           `json:"kind"`
			Tool         string           `json:"tool"`
			Target       string           `json:"target"`
			InputPreview string           `json:"input_preview"`
			Status       string           `json:"status"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		if p.ID == "" {
			p.ID = domain.NewID("trn")
		}
		if p.Status == "" {
			p.Status = "running"
		}
		tr, err := h.store.StartStep(ctx, domain.ToolRun{
			Scope:        p.Scope,
			ID:           p.ID,
			SessionID:    sess.ID,
			ThreadID:     th.ID,
			Kind:         p.Kind,
			Tool:         p.Tool,
			Target:       p.Target,
			InputPreview: p.InputPreview,
			Status:       p.Status,
			StartedAt:    h.now(),
		})
		if err != nil {
			return err
		}
		if err := showToolStep(ctx, h, tr, meta.Command, ev.EventType, busPayload); err != nil {
			return err
		}

	case protocol.EventToolCompleted:
		var p struct {
			Scope         domain.StepScope `json:"scope"`
			ID            string           `json:"id"`
			Kind          string           `json:"kind"`
			Tool          string           `json:"tool"`
			Target        string           `json:"target"`
			InputPreview  string           `json:"input_preview"`
			OutputPreview string           `json:"output_preview"`
			Status        string           `json:"status"`
			DurationMS    int64            `json:"duration_ms"`

			Pictures []domain.Picture `json:"pictures"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		if p.ID == "" {
			p.ID = domain.NewID("trn")
		}
		p.Status = stepEnded(ctx, h, sess.ID, p.Status)
		doneAt := h.now()
		tr, err := h.store.UpsertToolRun(ctx, domain.ToolRun{
			Scope:         p.Scope,
			ID:            p.ID,
			SessionID:     sess.ID,
			ThreadID:      th.ID,
			Kind:          p.Kind,
			Tool:          p.Tool,
			Target:        p.Target,
			InputPreview:  p.InputPreview,
			OutputPreview: p.OutputPreview,
			Status:        p.Status,
			DurationMS:    p.DurationMS,
			Pictures:      p.Pictures,
			CompletedAt:   &doneAt,
		})
		if err != nil {
			return err
		}
		if err := showToolStep(ctx, h, tr, meta.Command, ev.EventType, busPayload); err != nil {
			return err
		}

	case protocol.EventActivityNote:
		takeActivity(ctx, h, ev, th, sess, meta, busPayload)

	case protocol.EventContextCompacted:
		keepNotice(ctx, h, ev, th, sess, meta, store.CompactedSender, say.T("前面的内容已压缩"))

	case protocol.EventAssistantMessage:
		if err := takeAnswer(ctx, h, ev, th, sess, meta); err != nil {
			return err
		}

	case protocol.EventApprovalRequested:
		var p struct {
			ApprovalID domain.ApprovalID   `json:"approval_id"`
			Kind       domain.ApprovalKind `json:"kind"`
			Payload    string              `json:"payload"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		if p.Kind == "" {
			p.Kind = domain.ApprovalToolPerm
		}
		createdApr, aprErr := h.store.CreateApproval(ctx, domain.Approval{
			CreatedAt: h.now(),
			ID:        p.ApprovalID,
			SessionID: sess.ID,
			ThreadID:  th.ID,
			NodeID:    sess.NodeID,
			Kind:      p.Kind,
			Payload:   protocol.MaskApproval(p.Payload),
		})
		if aprErr != nil {
			if _, err := h.lookupApproval(ctx, p.ApprovalID); err == nil {
				return nil // sent again
			}
			return aprErr
		}
		if asksInVain(ctx, h, sess, createdApr) {
			return nil
		}
		for _, next := range h.slots.ReleaseForApproval(sess.NodeID, sess.ID) {
			h.dispatchPromoted(ctx, next)
		}
		if h.feishuLive != nil {
			h.feishuLive.OnApprovalRequested(ctx, createdApr, th)
		}

	case protocol.EventUsageReported, protocol.EventQuotaReported:
		if err := takeUsage(ctx, h, ev, th, sess, meta); err != nil {
			return err
		}

	case protocol.EventSessionCompleted, protocol.EventSessionError:
		if err := h.endTurn(ctx, ev, th, sess, meta); err != nil {
			return err
		}
	}
	h.bus.Publish(ev.EventType, busPayload)
	return nil
}

// routes holds every request there is. Who may make those that write is in doors.go.
func routes(h *Hub) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/web/access", h.webAccess)
	healthRoutes(h, mux)
	mux.HandleFunc("/api/v1/progress", h.progressHTTP)
	projectRoutes(h, mux)
	mux.HandleFunc("/api/v1/settings", h.settingsHandler)
	mux.HandleFunc("/api/v1/settings/availability", availabilityHandler(h))
	mux.HandleFunc("/api/v1/settings/meet", h.meetHandler)
	mux.HandleFunc("/api/v1/settings/look", h.settingsHandler)
	mux.HandleFunc("/api/v1/settings/layout", h.settingsHandler)
	mux.HandleFunc("/api/v1/settings/versions", h.settingsHandler)
	mux.HandleFunc("/api/v1/settings/instructions", h.settingsHandler)
	mux.HandleFunc("/api/v1/settings/knowledge", h.settingsHandler)
	mux.HandleFunc("/api/v1/settings/extensions", h.settingsHandler)
	mux.HandleFunc("/api/v1/settings/discovery", h.settingsHandler)
	mux.HandleFunc("/api/v1/settings/connectors", h.settingsHandler)
	mux.HandleFunc("/api/v1/settings/market", marketHandler(h))
	mux.HandleFunc("/api/v1/settings/skills", h.settingsHandler)
	mux.HandleFunc("/api/v1/settings/skills/preview", h.settingsHandler)
	mux.HandleFunc("/api/v1/settings/knowledge/patrol", h.settingsHandler)
	mux.HandleFunc("/api/v1/settings/knowledge/learning", func(w http.ResponseWriter, r *http.Request) {
		learningHandler(h, w, r)
	})
	mux.HandleFunc("/api/v1/settings/memories", h.settingsHandler)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	// Direct HTTP /mcp access MUST fail closed: CLIs must only connect via Node UDS mcp-shim.
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "direct HTTP /mcp disabled; use Node UDS mcp-shim", http.StatusForbidden)
	})
	mux.HandleFunc("/mcp/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "direct HTTP /mcp disabled; use Node UDS mcp-shim", http.StatusForbidden)
	})

	mux.HandleFunc("/ws/node", h.nodes.ServeWS)
	mux.HandleFunc("/api/v1/events", h.bus.ServeSSE)
	mux.HandleFunc("/api/v1/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		ag, _, err := h.EnsureDefaults(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		nodes, _ := h.store.ListNodes(r.Context())
		online, slots := 0, SlotStatus{}
		for _, n := range nodes {
			s := h.slots.Status(n.ID)
			slots.Active, slots.WaitingApproval, slots.Queued = slots.Active+s.Active, slots.WaitingApproval+s.WaitingApproval, slots.Queued+s.Queued
			if h.nodes.IsOnline(n.ID) {
				online++
				slots.SlotCap += s.SlotCap
			}
		}
		pendingAprs, _ := h.store.ListApprovals(r.Context(), "pending")
		reuse, _ := h.store.GetPrefixReuse(r.Context())
		unread, _ := h.store.UnreadThreads(r.Context())
		detectedURLs, isLoopback := DetectListenURLs(h.listenAddrs())
		hn, _ := os.Hostname()
		about := map[string]any{
			"version":            version.Current(),
			"started_at":         h.startedAt.UTC(),
			"agent":              ag.Name,
			"slot_status":        slots,
			"nodes_online":       online,
			"nodes_total":        len(nodes),
			"pending_approvals":  len(pendingAprs),
			"telemetry":          reuse,
			"unread_threads":     unread,
			"runtime_config":     ownerDefaults(h.GetRuntimeConfig(r.Context())),
			"public_hub_url":     h.getPublicHubURL(),
			"listen_addr":        h.cfg.ListenAddr,
			"listen_addrs":       h.listenAddrs(),
			"is_loopback_listen": isLoopback,
			"detected_urls":      detectedURLs,
			"hostname":           hn,
		}
		if since := ownBuildSince(r.Context(), h); !since.IsZero() {
			about["version_since"] = since
		}
		writeJSON(w, http.StatusOK, about)
	})

	configHandlers(h, mux)

	mux.HandleFunc("/api/v1/nodes", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		list, err := h.store.ListNodes(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for i := range list {
			h.enrichNode(r.Context(), &list[i])
		}
		writeJSON(w, http.StatusOK, map[string]any{"nodes": list})
	})

	mux.HandleFunc("POST /api/v1/nodes/{device}/upgrade", h.deviceUpgrade)
	mux.HandleFunc("POST /api/v1/nodes/{device}/restart", deviceRestart(h))
	mux.HandleFunc("GET /api/v1/nodes/{device}/sessions", deviceSessions(h))
	mux.HandleFunc("POST /api/v1/nodes/{device}/sessions", deviceSessions(h))
	mux.HandleFunc("POST /api/v1/nodes/{device}/sessions/filing", fileDeviceSessions(h))
	mux.HandleFunc("GET /api/v1/nodes/{device}/sessions/{source}/{session}", sessionWords(h))
	mux.HandleFunc("GET /api/v1/projects/{project}/sessions", allSessions(h))
	mux.HandleFunc("GET /api/v1/device-sessions", allSessions(h))
	mux.HandleFunc("/api/v1/nodes/pair/tokens", h.handleCreatePairToken)
	mux.HandleFunc("/api/v1/nodes/pair/exchange", h.handlePairExchange)
	mux.HandleFunc("/api/v1/nodes/pair/install.sh", h.handleGetPairingInstallScript)
	mux.HandleFunc("/api/v1/nodes/pair/binary/", h.handleDownloadPairingBinary)

	mux.HandleFunc("/api/v1/nodes/pair", h.handlePair)

	mux.HandleFunc("/api/v1/nodes/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/nodes/")
		parts := strings.Split(strings.Trim(path, "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			http.NotFound(w, r)
			return
		}
		ref := parts[0]
		node, err := h.store.GetNode(r.Context(), domain.NodeID(ref))
		if err != nil {
			node, err = h.store.GetNodeByName(r.Context(), ref)
			if err != nil {
				http.Error(w, "node not found", http.StatusNotFound)
				return
			}
		}

		if len(parts) == 1 {
			switch r.Method {
			case http.MethodGet:
				h.enrichNode(r.Context(), &node)
				sessions, _ := h.store.ListSessionsByNode(r.Context(), node.ID, 25)
				threadTitles := make(map[domain.ThreadID]string)
				items := make([]nodeSessionItem, 0, len(sessions))
				for _, s := range sessions {
					title, ok := threadTitles[s.ThreadID]
					if !ok {
						if th, tErr := h.store.GetThread(r.Context(), s.ThreadID); tErr == nil {
							title = feishu.CleanThreadTitle(th.Title)
						}
						threadTitles[s.ThreadID] = title
					}
					items = append(items, nodeSessionItem{
						Session:     s,
						ThreadTitle: title,
						Title:       title,
					})
				}
				writeJSON(w, http.StatusOK, map[string]any{"node": node, "sessions": items})
			case http.MethodPatch, http.MethodPut:
				var body struct {
					Name      string            `json:"name"`
					Labels    map[string]string `json:"labels"`
					Turns     *int              `json:"turns"`
					Automatic bool              `json:"auto_turns"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					http.Error(w, "invalid json", http.StatusBadRequest)
					return
				}
				if body.Turns != nil || body.Automatic {
					turns := 0
					if body.Turns != nil {
						if body.Automatic || *body.Turns < 1 {
							http.Error(w, say.T("参数错误"), http.StatusBadRequest)
							return
						}
						turns = *body.Turns
					}
					if err := setDeviceTurns(r.Context(), h, node.ID, turns); err != nil {
						http.Error(w, err.Error(), http.StatusBadRequest)
						return
					}
				}
				if err := h.store.UpdateNodeMeta(r.Context(), node.ID, strings.TrimSpace(body.Name), body.Labels); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				updated, _ := h.store.GetNode(r.Context(), node.ID)
				h.enrichNode(r.Context(), &updated)
				h.bus.Publish("node.updated", map[string]any{"node_id": updated.ID})
				writeJSON(w, http.StatusOK, updated)
			case http.MethodDelete:
				force := strings.EqualFold(r.URL.Query().Get("force"), "true") || r.URL.Query().Get("force") == "1"
				if !force && h.nodes.hasConnection(node.ID) {
					http.Error(w, "cannot remove an online node; pass ?force=true to disconnect and remove", http.StatusConflict)
					return
				}
				if err := h.store.DeleteNode(r.Context(), node.ID); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				h.nodes.DisconnectNode(node.ID) // last, for a device that came back meanwhile
				h.circuit.ResetNode(node.ID)
				h.bus.Publish("node.updated", map[string]any{"node_id": node.ID, "deleted": true})
				writeJSON(w, http.StatusOK, map[string]any{"deleted": node.ID})
			default:
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			}
			return
		}

		if len(parts) == 2 && parts[1] == "refresh-catalog" && r.Method == http.MethodPost {
			if _, err := h.nodes.RequestRefreshCatalog(r.Context(), node.ID); err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			h.circuit.ResetNode(node.ID)
			forgetRefusedModels(r.Context(), h, node)
			updated, err := h.store.GetNode(r.Context(), node.ID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			h.enrichNode(r.Context(), &updated)
			writeJSON(w, http.StatusOK, updated)
			return
		}
		http.NotFound(w, r)
	})

	tierRoutes(h, mux)

	mux.HandleFunc("/api/v1/chat/send", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req SendRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Prompt) == "" {
			http.Error(w, "prompt required", http.StatusBadRequest)
			return
		}
		res, err := h.submitWeb(r.WithContext(timed(context.WithoutCancel(r.Context()))), req, req.AutoRoute && req.ThreadID == "") // refreshing the page must not drop what it sent
		if err != nil {
			sendFailure(w, r, h, err)
			return
		}
		if res.ThreadID != "" {
			h.bus.Publish("thread.updated", map[string]any{"thread_id": res.ThreadID, "session_id": res.SessionID})
		}
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("/api/v1/intake/send", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req SendRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Prompt) == "" {
			http.Error(w, "prompt required", http.StatusBadRequest)
			return
		}
		res, err := h.submitWeb(r.WithContext(timed(context.WithoutCancel(r.Context()))), req, true)
		if err != nil {
			sendFailure(w, r, h, err)
			return
		}
		if res.ThreadID != "" {
			h.bus.Publish("thread.updated", map[string]any{"thread_id": res.ThreadID, "session_id": res.SessionID})
		}
		writeJSON(w, http.StatusOK, res)
	})

	routeHandlers(h, mux)
	followupHandlers(h, mux)
	deskRoutes(h, mux)
	fileHandlers(h, mux)

	mux.HandleFunc("/api/v1/sessions/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/")
		parts := strings.Split(strings.Trim(path, "/"), "/")
		if len(parts) == 3 && parts[1] == "worktree" {
			switch parts[2] {
			case "diff":
				h.HandleSessionWorktreeDiff(w, r, domain.SessionID(parts[0]))
				return
			case "merge":
				h.HandleSessionWorktreeMerge(w, r, domain.SessionID(parts[0]))
				return
			case "clean":
				h.HandleSessionWorktreeClean(w, r, domain.SessionID(parts[0]))
				return
			}
		}
		if len(parts) == 2 && parts[1] == "undo" {
			h.HandleSessionUndo(w, r, domain.SessionID(parts[0]))
			return
		}
		http.NotFound(w, r)
	})

	terminalRoutes(h, mux)
	webTerminalRoutes(h, mux)
	triggerRoutes(h, mux)
	publishingRoutes(h, mux)
	feishuRoutes(h, mux)
	profileRoutes(h, mux)
	groupRoutes(h, mux)
	choiceRoutes(h, mux)

	threadHandlers(h, mux)

	mux.HandleFunc("/api/v1/projects", h.projectsHandler)
	mux.HandleFunc("/api/v1/projects/draft", h.projectDraftHandler)
	mux.HandleFunc("/api/v1/projects/filing", filingHandler(h))
	mux.HandleFunc("/api/v1/projects/merge", mergeProjects(h))
	mux.HandleFunc("/api/v1/projects/spares", projectSpares(h))
	mux.HandleFunc("/api/v1/projects/map", h.repositoryMapHandler)
	mux.HandleFunc("/api/v1/projects/map/change", h.changeRepository)
	mux.HandleFunc("/api/v1/projects/repositories", h.repositoryHandler)
	mux.HandleFunc("/api/v1/projects/browse", h.browseProject)
	missionHandlers(h, mux)

	mux.HandleFunc("/api/v1/approvals", func(w http.ResponseWriter, r *http.Request) {
		st := r.URL.Query().Get("status")
		list, err := h.store.ListApprovals(r.Context(), st)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"approvals": approvalViews(h, list)})
	})

	mux.HandleFunc("/api/v1/approvals/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/approvals/")
		parts := strings.Split(strings.Trim(path, "/"), "/")
		if len(parts) != 2 || parts[1] != "resolve" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Approved bool   `json:"approved"`
			Resolver string `json:"resolver"`
			Note     string `json:"note"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		if h.isNonLoopbackListener() && !isLoopbackRemoteAddr(r.RemoteAddr) {
			// The middleware already verified this header. Do not attribute a
			// remote collaborator's decision to the owner supplied in the body.
			body.Resolver = strings.TrimSpace(r.Header.Get("X-Alex-Principal"))
		} else if body.Resolver == "" {
			body.Resolver = "owner"
		}
		saved, err := h.resolveApprovalWithSource(r.Context(), domain.ApprovalID(parts[0]), body.Approved, body.Resolver, "web", body.Note, false)
		if err != nil {
			code := http.StatusBadRequest
			if errors.Is(err, store.ErrApprovalClosed) {
				code = http.StatusConflict
			}
			if errors.Is(err, store.ErrApprovalExpired) || errors.Is(err, store.ErrApprovalStopped) {
				code = http.StatusGone
			}
			http.Error(w, err.Error(), code)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"approval_id": parts[0], "approved": body.Approved, "saved": saved})
	})

	mux.HandleFunc("/api/v1/capabilities", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"capabilities": adapter.BuildCapabilitiesMatrix()})
	})

	mux.HandleFunc("GET /api/v1/settings/daily", h.dailyFeedback)
	mux.HandleFunc("PUT /api/v1/settings/daily", h.dailyFeedback)
	mux.HandleFunc("GET /api/v1/telemetry/day", usageOfDay(h))
	mux.HandleFunc("/api/v1/telemetry/usage", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		rng := r.URL.Query().Get("range")
		if strings.TrimSpace(rng) == "" {
			rng = "7d"
		}
		source := r.URL.Query().Get("begun_by")
		if !slices.Contains([]string{"", "owner", "alex", "schedule", "other", "unknown"}, source) {
			http.Error(w, say.T("请检查用量的发起人筛选条件"), http.StatusBadRequest)
			return
		}
		owner := h.ownerWorkspace(r)
		if source != "" && !owner {
			http.Error(w, say.T("请在本人网页查看用量明细"), http.StatusForbidden)
			return
		}
		rep, err := h.store.UsageByOrigin(r.Context(), rng, h.now(), source)
		if !owner {
			rep.ByWork = nil
		} else {
			for i, row := range rep.ByWork {
				rep.ByWork[i].Label = plainLabel(feishu.CleanThreadTitle(row.Label), 128)
			}
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, rep)
	})

	mux.HandleFunc("/api/v1/telemetry", func(w http.ResponseWriter, r *http.Request) {
		sum, err := h.store.GetTelemetrySummary(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, sum)
	})

	mux.HandleFunc("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		if q == "" {
			http.Error(w, "q required", http.StatusBadRequest)
			return
		}
		hits, err := searchHistory(r.Context(), h.store, q, 20, 30, "") // two lines on a phone still show the match
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"hits": hits})
	})

	if h.assets != nil {
		mux.HandleFunc("/api/v1/assets", h.assets.HandleUpload)
		mux.HandleFunc("/api/v1/assets/", func(w http.ResponseWriter, r *http.Request) {
			if strings.TrimSpace(r.Header.Get("Authorization")) != "" && !h.isValidNodeBearer(r) {
				http.Error(w, "invalid node credentials", http.StatusUnauthorized)
				return
			}
			h.assets.HandleDownload(w, r, domain.VisibilityPrivate)
		})
	}

	// Who may sign in from another machine. Registered by the owner on this one.
	mux.HandleFunc("/api/v1/principals", func(w http.ResponseWriter, r *http.Request) {
		actor, err := h.ResolveRequestPrincipal(r.Context(), r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodGet:
			list, err := h.ListPrincipals(r.Context())
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"principals": redactPrincipals(list)})
		case http.MethodPost:
			var req struct {
				Principal
				Hash *string `json:"token_hash"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&req); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			if req.Hash != nil {
				req.TokenHash = *req.Hash
			}
			saved, err := h.upsertPrincipal(r.Context(), actor, req.Principal, req.Hash != nil)
			if err != nil {
				code := http.StatusBadRequest
				if strings.Contains(err.Error(), ErrPrincipalForbidden.Error()) {
					code = http.StatusForbidden
				}
				http.Error(w, err.Error(), code)
				return
			}
			writeJSON(w, http.StatusOK, redactPrincipals([]Principal{saved})[0])
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	// P1: Budget hard cap & consecutive usage_unknown auto-pause routes.
	mux.HandleFunc("/api/v1/budget", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, h.GetBudgetStatus(r.Context()))
		case http.MethodPatch:
			var cfg BudgetConfig
			if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			st, err := h.UpdateBudgetConfig(r.Context(), cfg)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusOK, st)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/api/v1/budget/resume", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		st, err := h.ResumeBudget(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, st)
	})

	patrolRoutes(h, mux)

	// v0.4.0: Litestream incremental WAL backup status & config (strictly excludes cache/sag2.db).
	mux.HandleFunc("/api/v1/backup/litestream/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, h.LitestreamStatus(r.Context()))
	})
	mux.HandleFunc("/api/v1/backup/litestream/config", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var cfg LitestreamConfig
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		st, err := h.SaveLitestreamConfig(r.Context(), cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, st)
	})

	// Serve embedded React Web ADE with SPA fallback (keeps /mcp 403 and /api/* isolated).
	mux.Handle("/", webui.Handler())

	return mux
}

func (h *Hub) isValidNodeBearer(r *http.Request) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	tok := strings.TrimPrefix(auth, "Bearer ")
	nodeIDHdr := strings.TrimSpace(r.Header.Get("X-Alex-Node-ID"))
	nodeName := strings.TrimSpace(r.Header.Get("X-Alex-Node-Name"))
	if tok == "" || auth == tok || (nodeIDHdr == "" && nodeName == "") {
		return false
	}
	var (
		n   domain.Node
		err error
	)
	if nodeIDHdr != "" {
		n, err = h.store.GetNode(r.Context(), domain.NodeID(nodeIDHdr))
	}
	if (err != nil || nodeIDHdr == "") && nodeName != "" {
		n, err = h.store.GetNodeByName(r.Context(), nodeName)
	}
	if err != nil || n.AuthTokenHash == "" {
		return false
	}
	got := store.HashToken(tok)
	return subtle.ConstantTimeCompare([]byte(got), []byte(n.AuthTokenHash)) == 1
}

type nodeSessionItem struct {
	domain.Session
	ThreadTitle string `json:"thread_title,omitempty"`
	Title       string `json:"title,omitempty"`
}

func (h *Hub) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/assets/") && h.isValidNodeBearer(r) || h.fromItsDevice(r, detaches(r)) {
			next.ServeHTTP(w, r)
			return
		}
		host := r.Host
		if hOnly, _, err := net.SplitHostPort(host); err == nil {
			host = hOnly
		}
		if !h.isAllowedHost(host) {
			http.Error(w, fmt.Sprintf("host %q rejected (anti-DNS-rebinding)", r.Host), http.StatusForbidden)
			return
		}
		if orig := r.Header.Get("Origin"); orig != "" {
			if !h.isAllowedOrigin(orig, host) {
				http.Error(w, fmt.Sprintf("origin %q rejected", orig), http.StatusForbidden)
				return
			}
		}
		if servePlanVisitor(h, w, r, next) {
			return
		}
		if g := h.cfg.PrivateWeb; g != nil {
			checked, ok := g.check(w, r)
			if !ok {
				return
			}
			r = checked
		}
		if err := h.authorizeRemoteRequest(r); err != nil {
			w.Header().Set("X-Alex-Access", "login-required")
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if r = r.WithContext(context.WithValue(r.Context(), asked{}, whoSends(h, r))); atTheDoor(h, w, r) {
			if strings.HasPrefix(r.URL.Path, "/api/v1/") && r.URL.Path != "/api/v1/events" && !strings.HasPrefix(r.URL.Path, "/api/v1/health") {
				start := time.Now()
				defer func() { h.health.observe(requestTime, time.Since(start)) }()
			}
			next.ServeHTTP(w, r)
		}
	})
}

func (h *Hub) isAllowedOrigin(orig, reqHost string) bool {
	u, err := url.Parse(orig)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	origHost := u.Hostname()
	if isLoopbackBindHost(origHost) {
		return true
	}
	if pub := h.getPublicHubURL(); pub != "" {
		if pu, pErr := url.Parse(pub); pErr == nil && pu.Host != "" {
			if strings.EqualFold(u.Scheme, pu.Scheme) && strings.EqualFold(origHost, pu.Hostname()) {
				return true
			}
		}
	}
	if reqHost != "" && strings.EqualFold(origHost, reqHost) && h.isAllowedHost(origHost) {
		return true
	}
	return false
}

func (h *Hub) isAllowedHost(host string) bool {
	if gate := h.cfg.PrivateWeb; gate != nil && strings.EqualFold(host, (&url.URL{Host: gate.host}).Hostname()) {
		return true
	}
	if host == "" {
		return true
	}
	for _, allowed := range h.cfg.AllowedHosts {
		if strings.EqualFold(host, allowed) {
			return true
		}
	}
	if pub := h.getPublicHubURL(); pub != "" {
		if pu, err := url.Parse(pub); err == nil && strings.EqualFold(host, pu.Hostname()) {
			return true
		}
	}
	if h.isNonLoopbackListener() {
		if parsed, err := netip.ParseAddr(host); err == nil {
			parsed = parsed.Unmap()
			for _, localIP := range LocalInterfaceIPs() {
				if localIP == parsed {
					return true
				}
			}
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
