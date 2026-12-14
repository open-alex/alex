package server

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
)

func (s *Server) handleSearchEvents(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	events, err := s.store.Events().QueryEvents(r.Context(), scope, domain.EventQuery{
		SearchText: q,
		SpaceID:    r.URL.Query().Get("space_id"),
		Limit:      100,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]openapi.EventDTO, 0, len(events))
	for _, ev := range events {
		out = append(out, toEventDTO(ev))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePresenceHeartbeat(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var body struct {
		ActiveMatterID string `json:"active_matter_id"`
	}
	if err := readJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.presence.RecordHeartbeat(scope.UserID, body.ActiveMatterID, time.Now().UTC())
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleIngestEvent(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.IngestEventRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ev := domain.Event{
		ID:         domain.NewID(),
		Source:     req.Source,
		Kind:       req.Kind,
		Summary:    req.Summary,
		TraceID:    obs.GetCorrelation(r.Context()).TraceID,
		OccurredAt: time.Now().UTC(),
	}
	if req.SpaceId != nil {
		ev.SpaceID = *req.SpaceId
	}
	if req.Visibility != nil {
		ev.Visibility = domain.Visibility(*req.Visibility)
	}
	if req.Admission != nil {
		ev.Admission = domain.EventAdmission(*req.Admission)
	}
	if req.Identity != nil {
		ev.Identity = domain.IdentityMode(*req.Identity)
	}
	if req.DedupKey != nil {
		ev.DedupKey = *req.DedupKey
	}
	if req.Payload != nil {
		raw, err := json.Marshal(*req.Payload)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid payload")
			return
		}
		ev.PayloadJSON = raw
	}
	// Opus A10 Recheck P2-B: channel bridge tokens cannot forge alert/system sources,
	// trigger incident creation via dedup_key, or invoke event-rule system-trust runs.
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil {
		ev.Source = "bridge." + cp.PluginID
		ev.Admission = domain.EventAdmissionAmbient
		ev.DedupKey = ""
		if strings.TrimSpace(ev.SpaceID) == "" && cp.DefaultSpaceID != "" {
			ev.SpaceID = cp.DefaultSpaceID
		}
	}
	saved, _, err := s.engine.IngestEvent(r.Context(), scope, ev)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.broker.Publish(scope.TenantID, saved.Kind, toEventDTO(saved))
	writeJSON(w, http.StatusAccepted, toEventDTO(saved))
}

func (s *Server) handleListEventRules(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	rules, err := s.engine.ListEventRules(r.Context(), scope)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]openapi.EventAdmissionRuleDTO, 0, len(rules))
	for _, rule := range rules {
		out = append(out, toEventAdmissionRuleDTO(rule))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateEventRule(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req openapi.CreateEventAdmissionRuleRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	priority := 100
	if req.Priority != nil {
		priority = *req.Priority
	}
	var allowlist []string
	if req.SenderAllowlist != nil {
		allowlist = *req.SenderAllowlist
	}
	created, err := s.engine.CreateEventRule(r.Context(), scope, domain.EventAdmissionRule{
		SpaceID:         optStr(req.SpaceId),
		Name:            req.Name,
		SourcePattern:   optStr(req.SourcePattern),
		KindPattern:     optStr(req.KindPattern),
		SenderAllowlist: allowlist,
		Admission:       domain.EventAdmission(req.Admission),
		Action:          domain.EventRuleAction(req.Action),
		TargetThreadID:  optStr(req.TargetThreadId),
		AgentID:         optStr(req.AgentId),
		Enabled:         enabled,
		Priority:        priority,
	})
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toEventAdmissionRuleDTO(created))
}

func (s *Server) handleDeleteEventRule(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if err := s.engine.DeleteEventRule(r.Context(), scope, r.PathValue("id")); err != nil {
		writeJSONError(w, statusForDomainErr(err), err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func toEventAdmissionRuleDTO(r domain.EventAdmissionRule) openapi.EventAdmissionRuleDTO {
	dto := openapi.EventAdmissionRuleDTO{
		Id:            r.ID,
		SpaceId:       r.SpaceID,
		Name:          r.Name,
		SourcePattern: r.SourcePattern,
		KindPattern:   r.KindPattern,
		Admission:     openapi.EventAdmissionRuleDTOAdmission(r.Admission),
		Action:        openapi.EventAdmissionRuleDTOAction(r.Action),
		Enabled:       r.Enabled,
		Priority:      r.Priority,
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
	}
	if len(r.SenderAllowlist) > 0 {
		list := append([]string(nil), r.SenderAllowlist...)
		dto.SenderAllowlist = &list
	}
	if r.TargetThreadID != "" {
		v := r.TargetThreadID
		dto.TargetThreadId = &v
	}
	if r.AgentID != "" {
		v := r.AgentID
		dto.AgentId = &v
	}
	return dto
}

func (s *Server) handleSSEStream(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	caller := s.resolveCallerAuth(r.Context(), r, scope)
	channelFilter := ""
	if cp := channelPrincipalFromCtx(r.Context()); cp != nil {
		channelFilter = cp.SourceTag
	}
	sub, unsub := s.broker.subscribe(scope.TenantID, caller.sessionID, caller.accessTokenID, channelFilter)
	defer unsub()

	// Re-check session/token after registering in broker to close the TOCTOU window where
	// revocation occurs right before Subscribe and would otherwise miss this subscriber.
	if caller.rawSession != "" {
		if _, err := s.auth.InspectSession(r.Context(), caller.rawSession); err != nil {
			writeJSONError(w, http.StatusUnauthorized, "session revoked")
			return
		}
	} else if raw := extractBearer(r.Header.Get("Authorization")); raw != "" {
		if _, err := s.auth.AuthenticateBearer(r.Context(), raw); err != nil {
			writeJSONError(w, http.StatusUnauthorized, "token revoked")
			return
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if _, err := io.WriteString(w, ": connected\n\n"); err != nil {
		return
	}
	fl.Flush()

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-sub.done:
			return
		case <-keepalive.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			fl.Flush()
		case <-sub.resyncCh:
			// Drain buffered high-volume frames so clients receive system.resync after older deltas,
			// while preserving one-shot notice/decision frames that cannot be reconstructed by refresh.
		drainLoop:
			for {
				select {
				case msg := <-sub.ch:
					if isOneShotSSENotice(msg) {
						if _, err := io.WriteString(w, msg); err != nil {
							return
						}
						fl.Flush()
					}
				default:
					break drainLoop
				}
			}
			if dropped := s.broker.takeDropped(sub); dropped > 0 {
				frame := fmt.Sprintf("data: {\"event\":\"system.resync\",\"data\":{\"reason\":\"buffer_overflow\",\"dropped\":%d}}\n\n", dropped)
				if _, err := io.WriteString(w, frame); err != nil {
					return
				}
				fl.Flush()
			}
		case msg := <-sub.ch:
			if _, err := io.WriteString(w, msg); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

func isOneShotSSENotice(frame string) bool {
	return strings.Contains(frame, `"notice":true`) ||
		strings.Contains(frame, `"event":"decision.`) ||
		strings.Contains(frame, `"event":"mcp.policy_rotated"`) ||
		strings.Contains(frame, `"event":"system.notice"`) ||
		strings.Contains(frame, `"event":"system.watchdog.`) ||
		strings.Contains(frame, `"event":"owner.dm_notice"`)
}

func (s *Server) handlePublishedHTML(w http.ResponseWriter, r *http.Request) {
	if s.hubRoot == nil {
		http.NotFound(w, r)
		return
	}
	pubID := r.PathValue("id")
	if err := fsroot.ValidateSegment(pubID); err != nil {
		http.NotFound(w, r)
		return
	}
	data, err := s.hubRoot.Root.ReadFile(filepath.Join("blobs", "published", pubID, "index.html"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(data); err != nil {
		obs.Logger(r.Context()).Debug("write published html failed", "err", err)
	}
}

type sseSub struct {
	tenantID      string
	sessionID     string
	accessTokenID string
	channelFilter string // empty for Web/Owner streams; set to SourceTag for channel bridge tokens (A11.4)
	ch            chan string
	resyncCh      chan struct{}
	done          chan struct{}
	droppedCount  int64 // guarded by sseBroker.mu
	closed        bool
}

type sseChannelResolver func(ctx context.Context, tenantID, event string, data any) []string

type sseBroker struct {
	metrics         *obs.Metrics
	channelSubs     atomic.Int32
	resolverMu      sync.RWMutex
	resolveChannels sseChannelResolver

	mu     sync.Mutex // guards subs, closed, sub.closed, and sub.droppedCount
	closed bool
	subs   map[*sseSub]struct{}
}

func newSSEBroker(m *obs.Metrics) *sseBroker {
	return &sseBroker{
		metrics: m,
		subs:    make(map[*sseSub]struct{}),
	}
}

func (b *sseBroker) SetChannelResolver(fn sseChannelResolver) {
	b.resolverMu.Lock()
	b.resolveChannels = fn
	b.resolverMu.Unlock()
}

func (b *sseBroker) Subscribe(tenantID, sessionID, accessTokenID string) (<-chan string, <-chan struct{}, func()) {
	sub, unsub := b.subscribe(tenantID, sessionID, accessTokenID, "")
	return sub.ch, sub.done, unsub
}

func (b *sseBroker) subscribe(tenantID, sessionID, accessTokenID, channelFilter string) (*sseSub, func()) {
	sub := &sseSub{
		tenantID:      tenantID,
		sessionID:     sessionID,
		accessTokenID: accessTokenID,
		channelFilter: strings.TrimSpace(channelFilter),
		ch:            make(chan string, 256),
		resyncCh:      make(chan struct{}, 1),
		done:          make(chan struct{}),
	}
	b.mu.Lock()
	if b.closed {
		sub.closed = true
		close(sub.done)
		b.mu.Unlock()
		return sub, func() {}
	}
	b.subs[sub] = struct{}{}
	if sub.channelFilter != "" {
		b.channelSubs.Add(1)
	}
	b.metrics.SSEClients.Set(float64(len(b.subs)))
	b.mu.Unlock()
	return sub, func() {
		b.mu.Lock()
		b.removeLocked(sub)
		b.mu.Unlock()
	}
}

func (b *sseBroker) takeDropped(sub *sseSub) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := sub.droppedCount
	sub.droppedCount = 0
	return n
}

func (b *sseBroker) removeLocked(sub *sseSub) {
	if _, ok := b.subs[sub]; ok {
		delete(b.subs, sub)
		if sub.channelFilter != "" {
			b.channelSubs.Add(-1)
		}
	}
	if !sub.closed {
		sub.closed = true
		close(sub.done)
	}
	b.metrics.SSEClients.Set(float64(len(b.subs)))
}

// DisconnectBySession immediately terminates open SSE streams authenticated by sessionID.
func (b *sseBroker) DisconnectBySession(tenantID, sessionID string) {
	if tenantID == "" || sessionID == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for sub := range b.subs {
		if sub.tenantID == tenantID && sub.sessionID == sessionID {
			b.removeLocked(sub)
		}
	}
}

// DisconnectByAccessToken immediately terminates open SSE streams authenticated directly by
// tokenID or by a browser session issued from tokenID.
func (b *sseBroker) DisconnectByAccessToken(tenantID, tokenID string) {
	if tenantID == "" || tokenID == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for sub := range b.subs {
		if sub.tenantID == tenantID && sub.accessTokenID == tokenID {
			b.removeLocked(sub)
		}
	}
}

// DisconnectAllSessions immediately terminates open cookie-backed SSE streams for tenantID,
// leaving Bearer-authenticated bridge streams untouched and optionally keeping exceptSessionID.
func (b *sseBroker) DisconnectAllSessions(tenantID, exceptSessionID string) {
	if tenantID == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for sub := range b.subs {
		if sub.tenantID == tenantID && sub.sessionID != "" && sub.sessionID != exceptSessionID {
			b.removeLocked(sub)
		}
	}
}

// CloseAll immediately closes every active SSE subscription and prevents new ones from blocking shutdown.
func (b *sseBroker) CloseAll() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for sub := range b.subs {
		b.removeLocked(sub)
	}
}

func (b *sseBroker) Publish(tenantID, event string, data any) {
	if tenantID == "" {
		return
	}
	cleanEvent := strings.ReplaceAll(event, "\n", "")
	raw, err := json.Marshal(struct {
		Event string `json:"event"`
		Data  any    `json:"data"`
	}{
		Event: cleanEvent,
		Data:  data,
	})
	if err != nil {
		return
	}
	frame := fmt.Sprintf("data: %s\n\n", string(raw))
	// Resolve eligible channel tags strictly OUTSIDE b.mu.Lock() so DB reads never block broker dispatch.
	var allowedChannels []string
	hasAllowedSet := false
	if b.channelSubs.Load() > 0 {
		b.resolverMu.RLock()
		resolver := b.resolveChannels
		b.resolverMu.RUnlock()
		if resolver != nil {
			allowedChannels = resolver(context.Background(), tenantID, cleanEvent, data)
			hasAllowedSet = true
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for sub := range b.subs {
		if sub.tenantID != tenantID {
			continue
		}
		if sub.channelFilter != "" && hasAllowedSet && !slices.Contains(allowedChannels, sub.channelFilter) {
			continue
		}
		select {
		case sub.ch <- frame:
		default:
			sub.droppedCount++
			if b.metrics != nil {
				b.metrics.SSEDroppedEvents.Inc()
			}
			select {
			case sub.resyncCh <- struct{}{}:
			default:
			}
		}
	}
}
