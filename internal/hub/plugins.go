package hub

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
)

const (
	principalsStateKey = "principals_registry"
	pluginsStateKey    = "plugins_registry"

	RoleOwner        = "owner"
	RoleCollaborator = "collaborator"
	RoleViewer       = "viewer"
)

// ErrPrincipalForbidden is returned when a non-Owner principal attempts a restricted action (G34).
var ErrPrincipalForbidden = errors.New("principal not authorized for restricted action")

// Principal represents an identity authorized against Hub plugin/tool policies (G34).
type Principal struct {
	ID             string   `json:"id"`
	Role           string   `json:"role"` // "owner" | "collaborator" | "viewer"
	TokenHash      string   `json:"token_hash,omitempty"`
	AllowedPlugins []string `json:"allowed_plugins,omitempty"`
	AllowedTools   []string `json:"allowed_tools,omitempty"`
}

// HashPrincipalToken computes the SHA-256 hex digest stored in Principal.TokenHash.
func HashPrincipalToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

// SetRequirePrincipalAuth enforces Fail-Closed principal token authentication even for loopback requests.
// Non-loopback requests always fail closed when no verified principal token is supplied.
func (h *Hub) SetRequirePrincipalAuth(required bool) {
	h.mu.Lock()
	h.requirePrincipalAuth = required
	h.mu.Unlock()
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	if remoteAddr == "" {
		return true
	}
	host := remoteAddr
	if hOnly, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = hOnly
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func extractBearerToken(r *http.Request) string {
	if tok := strings.TrimSpace(r.Header.Get("X-Alex-Principal-Token")); tok != "" {
		return tok
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

// InstalledPlugin records a Hub-authorized plugin manifest and its owning Node.
type InstalledPlugin struct {
	node.PluginManifest
	NodeID domain.NodeID `json:"node_id,omitempty"`
}

func (h *Hub) ListPrincipals(ctx context.Context) ([]Principal, error) {
	raw, err := h.store.GetSystemState(ctx, principalsStateKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return []Principal{}, nil
	}
	var out []Principal
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// redactPrincipals returns copies safe for API responses: the stored token hash is a
// credential verifier and stays server-side. It remains accepted as request input.
func redactPrincipals(in []Principal) []Principal {
	out := make([]Principal, len(in))
	for i, p := range in {
		p.TokenHash = ""
		out[i] = p
	}
	return out
}

func (h *Hub) UpsertPrincipal(ctx context.Context, actor Principal, target Principal) (Principal, error) {
	return h.upsertPrincipal(ctx, actor, target, target.TokenHash != "")
}

// Public reads redact the verifier. Saving the returned role or tool list
// must not revoke an existing token. Explicit token_hash:"" still revokes.
func (h *Hub) upsertPrincipal(ctx context.Context, actor Principal, target Principal, replaceHash bool) (Principal, error) {
	if actor.Role != RoleOwner {
		return Principal{}, fmt.Errorf("%w: only owner may manage principals", ErrPrincipalForbidden)
	}
	target.ID = strings.TrimSpace(target.ID)
	target.Role = strings.ToLower(strings.TrimSpace(target.Role))
	if target.ID == "" {
		return Principal{}, fmt.Errorf("principal id required")
	}
	if target.Role != RoleOwner && target.Role != RoleCollaborator && target.Role != RoleViewer {
		return Principal{}, fmt.Errorf("invalid principal role %q (owner|collaborator|viewer)", target.Role)
	}
	h.pluginMu.Lock()
	defer h.pluginMu.Unlock()

	list, err := h.ListPrincipals(ctx)
	if err != nil {
		return Principal{}, err
	}
	updated := false
	for i := range list {
		if list[i].ID == target.ID {
			if !replaceHash {
				target.TokenHash = list[i].TokenHash
			}
			list[i] = target
			updated = true
			break
		}
	}
	if !updated {
		list = append(list, target)
	}
	b, err := json.Marshal(list)
	if err != nil {
		return Principal{}, err
	}
	if err := h.store.SetSystemState(ctx, principalsStateKey, string(b)); err != nil {
		return Principal{}, err
	}
	return target, nil
}

// listenAddrs returns every address the Hub is bound to. ListenAddrs wins;
// ListenAddr is the single-address fallback.
func (h *Hub) listenAddrs() []string {
	out := make([]string, 0, len(h.cfg.ListenAddrs)+1)
	for _, a := range h.cfg.ListenAddrs {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		if a := strings.TrimSpace(h.cfg.ListenAddr); a != "" {
			out = append(out, a)
		}
	}
	return out
}

// isNonLoopbackListener reports whether any bound address is reachable from
// another machine. One such listener is enough: with loopback plus an overlay
// address, remote peers must still authenticate.
func (h *Hub) isNonLoopbackListener() bool {
	for _, a := range h.listenAddrs() {
		bindHost, _ := parseListenHostPort(a)
		if !isLoopbackBindHost(bindHost) {
			return true
		}
	}
	return false
}

// ResolveRequestPrincipal determines the authenticated Principal from DB registry.
// Never trusts a client-supplied role header; unknown X-Alex-Principal IDs fail closed.
// When SetRequirePrincipalAuth(true) is set, OR when Hub listens on a non-loopback address
// and the peer RemoteAddr is non-loopback, callers MUST present a valid principal bearer token.
// Single-owner loopback callers without headers remain seamless.
func (h *Hub) ResolveRequestPrincipal(ctx context.Context, r *http.Request) (Principal, error) {
	if isWebOwner(r) {
		return Principal{ID: "owner", Role: RoleOwner}, nil
	}
	h.mu.Lock()
	strict := h.requirePrincipalAuth
	h.mu.Unlock()
	enforceAuth := strict || (h.isNonLoopbackListener() && !isLoopbackRemoteAddr(r.RemoteAddr))
	loopback := isLoopbackRemoteAddr(r.RemoteAddr)
	token := extractBearerToken(r)
	pid := strings.TrimSpace(r.Header.Get("X-Alex-Principal"))

	if pid == "" {
		if enforceAuth {
			return Principal{}, fmt.Errorf("%w: principal authentication required", ErrPrincipalForbidden)
		}
		return Principal{ID: "owner", Role: RoleOwner}, nil
	}
	if pid == "owner" && !enforceAuth && loopback && token == "" {
		return Principal{ID: "owner", Role: RoleOwner}, nil
	}
	list, err := h.ListPrincipals(ctx)
	if err != nil {
		return Principal{}, err
	}
	for _, p := range list {
		if p.ID != pid {
			continue
		}
		if p.TokenHash != "" || enforceAuth {
			if token == "" || p.TokenHash == "" {
				return Principal{}, fmt.Errorf("%w: bearer token required for principal %q", ErrPrincipalForbidden, pid)
			}
			gotHash := HashPrincipalToken(token)
			if subtle.ConstantTimeCompare([]byte(gotHash), []byte(p.TokenHash)) != 1 {
				return Principal{}, fmt.Errorf("%w: invalid token for principal %q", ErrPrincipalForbidden, pid)
			}
		}
		return p, nil
	}
	return Principal{}, fmt.Errorf("%w: unknown principal %q", ErrPrincipalForbidden, pid)
}

// AuthorizePluginAction enforces Multi-Principal RBAC for plugin installs and tool invocations (G34).
func AuthorizePluginAction(p Principal, action, pluginID, toolName string, restricted bool) error {
	if p.Role == RoleOwner {
		return nil
	}
	if action == "install" || action == "manage_principals" {
		return fmt.Errorf("%w: role %q cannot %s", ErrPrincipalForbidden, p.Role, action)
	}
	if p.Role == RoleViewer {
		return fmt.Errorf("%w: viewer role cannot invoke plugin tools", ErrPrincipalForbidden)
	}
	if restricted {
		return fmt.Errorf("%w: principal %q (%s) denied restricted tool/plugin %q", ErrPrincipalForbidden, p.ID, p.Role, pluginID)
	}
	if len(p.AllowedPlugins) > 0 && !containsString(p.AllowedPlugins, pluginID) {
		return fmt.Errorf("%w: plugin %q not in principal %q allowlist", ErrPrincipalForbidden, pluginID, p.ID)
	}
	if toolName != "" && len(p.AllowedTools) > 0 && !containsString(p.AllowedTools, toolName) {
		return fmt.Errorf("%w: tool %q not in principal %q allowlist", ErrPrincipalForbidden, toolName, p.ID)
	}
	return nil
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == "*" || item == target {
			return true
		}
	}
	return false
}

func (h *Hub) ListPlugins(ctx context.Context) ([]InstalledPlugin, error) {
	raw, err := h.store.GetSystemState(ctx, pluginsStateKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return []InstalledPlugin{}, nil
	}
	var out []InstalledPlugin
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// RegisterPlugin installs a plugin manifest into the Hub registry (Owner only, G34).
func (h *Hub) RegisterPlugin(ctx context.Context, actor Principal, pl InstalledPlugin) (InstalledPlugin, error) {
	if err := AuthorizePluginAction(actor, "install", pl.ID, "", pl.Restricted); err != nil {
		return InstalledPlugin{}, err
	}
	if strings.TrimSpace(pl.ID) == "" || strings.TrimSpace(pl.Version) == "" {
		return InstalledPlugin{}, fmt.Errorf("plugin id and version required")
	}
	h.pluginMu.Lock()
	defer h.pluginMu.Unlock()

	list, err := h.ListPlugins(ctx)
	if err != nil {
		return InstalledPlugin{}, err
	}
	updated := false
	for i := range list {
		if list[i].ID == pl.ID && list[i].Version == pl.Version {
			list[i] = pl
			updated = true
			break
		}
	}
	if !updated {
		list = append(list, pl)
	}
	b, err := json.Marshal(list)
	if err != nil {
		return InstalledPlugin{}, err
	}
	if err := h.store.SetSystemState(ctx, pluginsStateKey, string(b)); err != nil {
		return InstalledPlugin{}, err
	}
	return pl, nil
}

// InvokePlugin validates Multi-Principal authorization before permitting a plugin tool call (G34).
func (h *Hub) InvokePlugin(ctx context.Context, actor Principal, pluginID, toolName string) (InstalledPlugin, error) {
	list, err := h.ListPlugins(ctx)
	if err != nil {
		return InstalledPlugin{}, err
	}
	for _, pl := range list {
		if pl.ID == pluginID {
			if err := AuthorizePluginAction(actor, "invoke", pl.ID, toolName, pl.Restricted); err != nil {
				return InstalledPlugin{}, err
			}
			return pl, nil
		}
	}
	return InstalledPlugin{}, fmt.Errorf("plugin %q not found", pluginID)
}
