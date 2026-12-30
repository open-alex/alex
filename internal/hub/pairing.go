package hub

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
)

const (
	defaultPairingTTLSec = 600
	minPairingTTLSec     = 60
	maxPairingTTLSec     = 3600
	pairRatePerSec       = 1.0
	pairRateBurst        = 10.0
)

type bootstrapPlatform struct {
	goos   string
	goarch string
}

var supportedBootstrapPlatforms = []bootstrapPlatform{
	{"darwin", "arm64"},
	{"darwin", "amd64"},
	{"linux", "amd64"},
	{"linux", "arm64"},
}

func isSupportedBootstrapTarget(goos, goarch string) bool {
	for _, p := range supportedBootstrapPlatforms {
		if p.goos == goos && p.goarch == goarch {
			return true
		}
	}
	return false
}

type tokenBucket struct {
	tokens float64
	last   time.Time
}

type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*tokenBucket
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{buckets: make(map[string]*tokenBucket)}
}

func (rl *rateLimiter) allow(key string, now time.Time) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(rl.buckets) > 4096 {
		cutoff := now.Add(-10 * time.Minute)
		for k, b := range rl.buckets {
			if b.last.Before(cutoff) {
				delete(rl.buckets, k)
			}
		}
	}
	b, ok := rl.buckets[key]
	if !ok {
		rl.buckets[key] = &tokenBucket{tokens: pairRateBurst - 1, last: now}
		return true
	}
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens = min(pairRateBurst, b.tokens+elapsed*pairRatePerSec)
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

type cachedArtifact struct {
	path    string
	modNano int64
	size    int64
	sha256  string
	build   version.Info
}

type resolvedBootstrapTarget struct {
	meta domain.BootstrapTarget
	path string
}

func randomPrefixedToken(prefix string) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

func sanitizePublicHubURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, " \t\r\n\x00") {
		return "", fmt.Errorf("public_hub_url must not contain whitespace or control characters")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("invalid public_hub_url %q", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("public_hub_url scheme must be http or https")
	}
	return trimmed, nil
}

func sanitizeSingleLine(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", "", "\n", "", "\x00", "").Replace(s))
}

func extractBearer(hdr string) string {
	hdr = strings.TrimSpace(hdr)
	if len(hdr) < 7 || !strings.EqualFold(hdr[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(hdr[7:])
}

func resolveClientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr)); err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func parseListenHostPort(listenAddr string) (host, port string) {
	port = "9740"
	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		return "127.0.0.1", port
	}
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, port
	}
	if p != "" {
		port = p
	}
	return h, port
}

func isLoopbackBindHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return addr.IsLoopback()
	}
	return false
}

// LocalInterfaceIPs returns non-loopback IPv4/IPv6 addresses assigned to local interfaces.
func LocalInterfaceIPs() []netip.Addr {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []netip.Addr
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip == nil {
			continue
		}
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			continue
		}
		addr = addr.Unmap()
		if addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsMulticast() || addr.IsUnspecified() {
			continue
		}
		out = append(out, addr)
	}
	return out
}

// DetectHostURLs is DetectListenURLs for a single listen address.
func DetectHostURLs(listenAddr string) ([]string, bool) {
	return DetectListenURLs([]string{listenAddr})
}

// DetectListenURLs returns the Hub URLs other machines can try and whether the
// Hub listens on loopback only. Tailscale CGNAT (100.64.0.0/10) is ordered
// ahead of RFC1918 LAN IPv4 addresses.
//
// Loopback only: every local interface is listed as a suggestion for a rebind.
// A wildcard bind lists every local interface. A bind to specific addresses
// lists only those, because nothing else is reachable.
func DetectListenURLs(listenAddrs []string) ([]string, bool) {
	type bind struct{ host, port string }
	var binds []bind
	loopback := true
	for _, a := range listenAddrs {
		if strings.TrimSpace(a) == "" {
			continue
		}
		host, port := parseListenHostPort(a)
		binds = append(binds, bind{host, port})
		if !isLoopbackBindHost(host) {
			loopback = false
		}
	}
	if len(binds) == 0 {
		host, port := parseListenHostPort("")
		binds = append(binds, bind{host, port})
	}
	tailscalePrefix := netip.MustParsePrefix("100.64.0.0/10")
	benchmarkFakeIP := netip.MustParsePrefix("198.18.0.0/15")
	rfc1918 := []netip.Prefix{
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
	}

	var tsURLs, lanURLs, otherURLs []string
	seen := make(map[string]struct{})
	add := func(addr netip.Addr, port string) {
		if !addr.Is4() || benchmarkFakeIP.Contains(addr) {
			return
		}
		u := fmt.Sprintf("http://%s:%s", addr.String(), port)
		if _, dup := seen[u]; dup {
			return
		}
		seen[u] = struct{}{}
		switch {
		case tailscalePrefix.Contains(addr):
			tsURLs = append(tsURLs, u)
		case rfc1918[0].Contains(addr) || rfc1918[1].Contains(addr) || rfc1918[2].Contains(addr):
			lanURLs = append(lanURLs, u)
		default:
			otherURLs = append(otherURLs, u)
		}
	}
	locals := LocalInterfaceIPs()
	if loopback {
		for _, addr := range locals {
			add(addr, binds[0].port)
		}
	} else {
		for _, b := range binds {
			if isLoopbackBindHost(b.host) {
				continue
			}
			ip, err := netip.ParseAddr(b.host)
			if err != nil || ip.IsUnspecified() {
				// Wildcard or a host name we cannot map to one interface.
				for _, addr := range locals {
					add(addr, b.port)
				}
				continue
			}
			add(ip.Unmap(), b.port)
		}
	}
	out := make([]string, 0, len(tsURLs)+len(lanURLs)+len(otherURLs))
	out = append(out, tsURLs...)
	out = append(out, lanURLs...)
	out = append(out, otherURLs...)
	return out, loopback
}

func (h *Hub) releaseSearchDirs() []string {
	var dirs []string
	seen := make(map[string]struct{})
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" {
			return
		}
		if abs, err := filepath.Abs(d); err == nil {
			d = abs
		}
		if _, ok := seen[d]; ok {
			return
		}
		seen[d] = struct{}{}
		dirs = append(dirs, d)
	}
	add(h.cfg.ReleasesDir)
	if h.cfg.HomeDir != "" {
		add(filepath.Join(h.cfg.HomeDir, "releases"))
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		add(filepath.Join(filepath.Dir(exe), "releases"))
	}
	add(filepath.Join("bin", "releases"))
	return dirs
}

func (h *Hub) hashFileCached(path string) (cachedArtifact, error) {
	info, err := os.Stat(path)
	if err != nil {
		return cachedArtifact{}, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 {
		return cachedArtifact{}, fmt.Errorf("not a regular non-empty file: %s", path)
	}
	modNano := info.ModTime().UnixNano()
	h.mu.Lock()
	if c, ok := h.artifactCache[path]; ok && c.modNano == modNano && c.size == info.Size() && c.sha256 != "" {
		h.mu.Unlock()
		return c, nil
	}
	h.mu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		return cachedArtifact{}, err
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	n, err := io.Copy(sum, f)
	if err != nil {
		return cachedArtifact{}, err
	}
	a := cachedArtifact{path: path, modNano: modNano, size: n, sha256: hex.EncodeToString(sum.Sum(nil)), build: version.Of(f)}
	h.mu.Lock()
	h.artifactCache[path] = a
	h.mu.Unlock()
	return a, nil
}

// probeBootstrapTargets finds one program for each platform. The first one wins
// unless a later one is the very build this Hub runs.
func (h *Hub) probeBootstrapTargets() []resolvedBootstrapTarget {
	var out []resolvedBootstrapTarget
	for _, p := range supportedBootstrapPlatforms {
		var files []string
		for _, dir := range h.releaseSearchDirs() {
			files = append(files, filepath.Join(dir, fmt.Sprintf("alex-%s-%s", p.goos, p.goarch)))
		}
		if p.goos == runtime.GOOS && p.goarch == runtime.GOARCH && !h.cfg.DisableSelfBinaryBootstrap {
			if exe, err := os.Executable(); err == nil {
				files = append(files, exe)
			}
		}
		var best cachedArtifact
		for _, file := range files {
			a, err := h.hashFileCached(file)
			if err == nil && (best.path == "" || a.build.Commit == version.Commit && best.build.Commit != version.Commit) {
				best = a
			}
		}
		if best.path != "" {
			out = append(out, resolvedBootstrapTarget{path: best.path, meta: domain.BootstrapTarget{
				GOOS: p.goos, GOARCH: p.goarch, Version: best.build.Version, Commit: best.build.Commit, SHA256: best.sha256, SizeBytes: best.size,
			}})
		}
	}
	return out
}

func setBootstrapSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func writeBootstrapProblem(w http.ResponseWriter, status int, code string) {
	setBootstrapSecurityHeaders(w)
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":   code,
		"status": status,
		"title":  http.StatusText(status),
	})
}

func hasForbiddenBootstrapQueryToken(q url.Values) bool {
	for k := range q {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "token", "bootstrap_token", "pairing_token", "pair_token", "auth", "access_token":
			return true
		}
	}
	return false
}

func (h *Hub) authenticatePairBootstrap(w http.ResponseWriter, r *http.Request) bool {
	setBootstrapSecurityHeaders(w)
	ip := resolveClientIP(r)
	if !h.pairBootLimiter.allow("pair_boot:"+ip, h.now()) {
		writeBootstrapProblem(w, http.StatusTooManyRequests, "rate_limited")
		return false
	}
	if hasForbiddenBootstrapQueryToken(r.URL.Query()) {
		writeBootstrapProblem(w, http.StatusBadRequest, "query_token_forbidden")
		return false
	}
	raw := extractBearer(r.Header.Get("Authorization"))
	if !strings.HasPrefix(raw, "alex_boot_") {
		writeBootstrapProblem(w, http.StatusUnauthorized, "invalid_bootstrap_token")
		return false
	}
	if err := h.store.VerifyBootstrapToken(r.Context(), store.HashToken(raw), h.now()); err != nil {
		writeBootstrapProblem(w, http.StatusUnauthorized, "invalid_bootstrap_token")
		return false
	}
	return true
}

func writePairingError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	var conflict store.PairingConflictError
	if errors.As(err, &conflict) {
		status = http.StatusConflict
	} else if errors.Is(err, store.ErrPairingTokenInvalid) {
		status = http.StatusUnauthorized
	}
	http.Error(w, err.Error(), status)
}

// handlePair adds a device and hands out its token right away.
func (h *Hub) handlePair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Name    string            `json:"name"`
		Token   string            `json:"token"`
		Labels  map[string]string `json:"labels"`
		Replace bool              `json:"replace"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" {
		http.Error(w, "name required", http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if _, err := h.store.PairingPlace(r.Context(), req.Name, "", req.Replace, h.nodes.hasConnection); err != nil {
		writePairingError(w, err)
		return
	}
	token := strings.TrimSpace(req.Token)
	if token == "" {
		var err error
		if token, err = randomPrefixedToken("alex_node_"); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	n := domain.Node{
		ID:            domain.NodeID(domain.NewID("nod")),
		Name:          req.Name,
		Labels:        req.Labels,
		AuthTokenHash: store.HashToken(token),
		Status:        domain.NodeOffline,
	}
	if err := h.store.UpsertNode(r.Context(), n); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	saved, _ := h.store.GetNodeByName(r.Context(), req.Name)
	_ = h.store.UpdateNodeAuthTokenHash(r.Context(), saved.ID, n.AuthTokenHash)
	h.bus.Publish("node.updated", map[string]any{"node_id": saved.ID, "online": false})
	host := r.Host
	if host == "" {
		host = "127.0.0.1:9740"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ID":         saved.ID,
		"Name":       saved.Name,
		"node":       saved,
		"token":      token,
		"up_command": fmt.Sprintf("alex node up --name %s --hub ws://%s/ws/node --token %s", saved.Name, host, token),
	})
}

func (h *Hub) handleCreatePairToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		NodeName   string `json:"node_name"`
		NodeID     string `json:"node_id"`
		TTLSeconds int    `json:"ttl_seconds"`
		Replace    bool   `json:"replace"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	nodeName := strings.TrimSpace(req.NodeName)
	if nodeName == "" {
		http.Error(w, "node_name required", http.StatusBadRequest)
		return
	}
	replaces, err := h.store.PairingPlace(r.Context(), nodeName, strings.TrimSpace(req.NodeID), req.Replace, h.nodes.hasConnection)
	if err != nil {
		writePairingError(w, err)
		return
	}
	ttlSec := req.TTLSeconds
	if ttlSec <= 0 {
		ttlSec = defaultPairingTTLSec
	}
	ttlSec = max(minPairingTTLSec, min(maxPairingTTLSec, ttlSec))

	pairTok, err := randomPrefixedToken("alex_pair_")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	resolvedTargets := h.probeBootstrapTargets()
	targets := make([]domain.BootstrapTarget, 0, len(resolvedTargets))
	for _, rt := range resolvedTargets {
		targets = append(targets, rt.meta)
	}

	var bootTok, bootHash, degradedReason string
	installAvail := len(targets) > 0
	if installAvail {
		bootTok, err = randomPrefixedToken("alex_boot_")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		bootHash = store.HashToken(bootTok)
	} else {
		degradedReason = "no_matching_releases"
	}

	now := h.now()
	expiresAt := now.Add(time.Duration(ttlSec) * time.Second)
	if err := h.store.CreatePairingToken(r.Context(), domain.PairingTokenRecord{
		TokenHash:          store.HashToken(pairTok),
		BootstrapTokenHash: bootHash,
		NodeName:           nodeName,
		NodeIDHint:         strings.TrimSpace(req.NodeID),
		Replaces:           replaces,
		ExpiresAt:          expiresAt,
		CreatedAt:          now,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	ver := version.Current()
	detectedURLs, isLoopback := DetectListenURLs(h.listenAddrs())
	resp := map[string]any{
		"pairing_token":               pairTok,
		"expires_at":                  expiresAt.UTC().Format(time.RFC3339),
		"ttl_seconds":                 ttlSec,
		"install_bootstrap_available": installAvail,
		"available_targets":           targets,
		"hub_version":                 ver.Version,
		"hub_commit":                  ver.Commit,
		"public_hub_url":              h.getPublicHubURL(),
		"listen_addr":                 h.cfg.ListenAddr,
		"listen_addrs":                h.listenAddrs(),
		"is_loopback_listen":          isLoopback,
		"detected_urls":               detectedURLs,
	}
	if bootTok != "" {
		resp["bootstrap_token"] = bootTok
	}
	if degradedReason != "" {
		resp["degraded_reason"] = degradedReason
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, resp)
}

func (h *Hub) handlePairExchange(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ip := resolveClientIP(r)
	if !h.pairExchangeLimiter.allow("pair_exchange:"+ip, h.now()) {
		http.Error(w, "too many pairing attempts", http.StatusTooManyRequests)
		return
	}
	var req struct {
		PairingToken string `json:"pairing_token"`
		NodeID       string `json:"node_id"`
		NodeName     string `json:"node_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	pairTok := strings.TrimSpace(req.PairingToken)
	nodeID := strings.TrimSpace(req.NodeID)
	nodeName := strings.TrimSpace(req.NodeName)
	if pairTok == "" || nodeID == "" {
		http.Error(w, "pairing_token and node_id required", http.StatusBadRequest)
		return
	}
	// Strictly reject bootstrap tokens (alex_boot_...) or any non-pairing prefix.
	if !strings.HasPrefix(pairTok, "alex_pair_") {
		http.Error(w, "invalid pairing token", http.StatusUnauthorized)
		return
	}

	nodeTok, err := randomPrefixedToken("alex_node_")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	saved, err := h.store.ConsumePairingToken(
		r.Context(),
		store.HashToken(pairTok),
		nodeID,
		nodeName,
		store.HashToken(nodeTok),
		h.now(),
		h.nodes.hasConnection,
	)
	if err != nil {
		writePairingError(w, err)
		return
	}
	hubID, _ := h.store.GetSystemState(r.Context(), "hub_instance_id")
	h.bus.Publish("node.updated", map[string]any{
		"node_id": saved.ID,
		"name":    saved.Name,
		"paired":  true,
		"online":  false,
	})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id":    saved.ID,
		"node_name":  saved.Name,
		"node_token": nodeTok,
		"hub_id":     hubID,
	})
}

func (h *Hub) handleGetPairingInstallScript(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.authenticatePairBootstrap(w, r) {
		return
	}
	resolved := h.probeBootstrapTargets()
	if len(resolved) == 0 {
		writeBootstrapProblem(w, http.StatusNotFound, "no_matching_releases")
		return
	}
	targets := make([]domain.BootstrapTarget, 0, len(resolved))
	for _, rt := range resolved {
		targets = append(targets, rt.meta)
	}
	// Never interpolate the untrusted HTTP Host header into a shell script; only use the
	// configured public_hub_url (otherwise leave DEFAULT_HUB_URL='' for caller ALEX_HUB_URL).
	defaultHubURL, _ := sanitizePublicHubURL(h.getPublicHubURL())
	ver := version.Current()
	script := renderPairingInstallScript(defaultHubURL, ver.Version, ver.Commit, targets)
	setBootstrapSecurityHeaders(w)
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(script))
}

func (h *Hub) handleDownloadPairingBinary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.authenticatePairBootstrap(w, r) {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/nodes/pair/binary/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		writeBootstrapProblem(w, http.StatusBadRequest, "invalid_target")
		return
	}
	goos, goarch := parts[0], parts[1]
	if !isSupportedBootstrapTarget(goos, goarch) {
		writeBootstrapProblem(w, http.StatusBadRequest, "invalid_target")
		return
	}
	var match *resolvedBootstrapTarget
	for _, rt := range h.probeBootstrapTargets() {
		if rt.meta.GOOS == goos && rt.meta.GOARCH == goarch {
			c := rt
			match = &c
			break
		}
	}
	if match == nil {
		writeBootstrapProblem(w, http.StatusNotFound, "artifact_unavailable")
		return
	}
	// Re-hash directly from disk before streaming so tampered binaries return 409.
	f, err := os.Open(match.path)
	if err != nil {
		writeBootstrapProblem(w, http.StatusNotFound, "artifact_unavailable")
		return
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	size, err := io.Copy(sum, f)
	if err != nil || size != match.meta.SizeBytes || hex.EncodeToString(sum.Sum(nil)) != match.meta.SHA256 {
		writeBootstrapProblem(w, http.StatusConflict, "artifact_integrity_failed")
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		writeBootstrapProblem(w, http.StatusInternalServerError, "artifact_read_failed")
		return
	}
	setBootstrapSecurityHeaders(w)
	w.Header().Set("X-Alex-Release-SHA256", match.meta.SHA256)
	w.Header().Set("X-Alex-Release-Version", sanitizeSingleLine(match.meta.Version))
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, fmt.Sprintf("alex-%s-%s", goos, goarch), time.Time{}, f)
}

func renderPairingInstallScript(defaultHubURL, ver, commit string, targets []domain.BootstrapTarget) string {
	shortRev := strings.TrimSpace(commit)
	if len(shortRev) > 7 {
		shortRev = shortRev[:7]
	}
	var cases strings.Builder
	availNames := make([]string, 0, len(targets))
	for _, t := range targets {
		key := t.GOOS + "/" + t.GOARCH
		availNames = append(availNames, key)
		fmt.Fprintf(
			&cases,
			"  %s) EXPECTED_SHA256=%s; EXPECTED_SIZE=%s; RELEASE_VERSION=%s ;;\n",
			key,
			node.ShellQuote(sanitizeSingleLine(t.SHA256)),
			node.ShellQuote(strconv.FormatInt(t.SizeBytes, 10)),
			node.ShellQuote(sanitizeSingleLine(cmp.Or(t.Version, "(unknown version)"))),
		)
	}
	availableList := strings.Join(availNames, ", ")

	var b strings.Builder
	b.Grow(3072)
	b.WriteString("#!/bin/sh\n")
	b.WriteString("set -eu\n\n")
	b.WriteString("# Rendered by Alex Hub (contains no secrets).\n")
	fmt.Fprintf(&b, "DEFAULT_HUB_URL=%s\n", node.ShellQuote(defaultHubURL))
	fmt.Fprintf(&b, "HUB_VERSION=%s\n", node.ShellQuote(sanitizeSingleLine(ver)))
	fmt.Fprintf(&b, "HUB_SHORT_REVISION=%s\n", node.ShellQuote(sanitizeSingleLine(shortRev)))
	b.WriteString("INSTALL_DIR=\"${ALEX_INSTALL_DIR:-$HOME/.local/bin}\"\n\n")
	b.WriteString("if [ -z \"${ALEX_BOOTSTRAP_TOKEN:-}\" ]; then\n")
	b.WriteString("  echo \"alex install: missing ALEX_BOOTSTRAP_TOKEN (copy the install command from Pair Dialog)\" >&2\n")
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n")
	b.WriteString("case \"$ALEX_BOOTSTRAP_TOKEN\" in\n")
	b.WriteString("  alex_boot_*) ;;\n")
	b.WriteString("  *) echo \"alex install: invalid ALEX_BOOTSTRAP_TOKEN prefix (expected alex_boot_...)\" >&2; exit 1 ;;\n")
	b.WriteString("esac\n\n")
	b.WriteString("HUB_URL=\"${ALEX_HUB_URL:-$DEFAULT_HUB_URL}\"\n")
	b.WriteString("HUB_URL=\"${HUB_URL%/}\"\n")
	b.WriteString("case \"$HUB_URL\" in\n")
	b.WriteString("  http://*|https://*) ;;\n")
	b.WriteString("  *) echo \"alex install: invalid or missing HUB_URL (set ALEX_HUB_URL to http:// or https://)\" >&2; exit 1 ;;\n")
	b.WriteString("esac\n\n")
	b.WriteString("detect_os() {\n")
	b.WriteString("  case \"$(uname -s)\" in\n")
	b.WriteString("    Darwin) echo \"darwin\" ;;\n")
	b.WriteString("    Linux)  echo \"linux\" ;;\n")
	b.WriteString("    *)      echo \"unsupported\" ;;\n")
	b.WriteString("  esac\n")
	b.WriteString("}\n")
	b.WriteString("detect_arch() {\n")
	b.WriteString("  case \"$(uname -m)\" in\n")
	b.WriteString("    arm64|aarch64) echo \"arm64\" ;;\n")
	b.WriteString("    x86_64|amd64)  echo \"amd64\" ;;\n")
	b.WriteString("    *)             echo \"unsupported\" ;;\n")
	b.WriteString("  esac\n")
	b.WriteString("}\n\n")
	b.WriteString("GOOS=\"${ALEX_GOOS:-$(detect_os)}\"\n")
	b.WriteString("GOARCH=\"${ALEX_GOARCH:-$(detect_arch)}\"\n\n")
	b.WriteString("# Apple Silicon Rosetta 2 guard: uname -m reports x86_64 inside translated shells.\n")
	b.WriteString("if [ \"$GOOS\" = \"darwin\" ] && [ \"$GOARCH\" = \"amd64\" ] && [ -z \"${ALEX_GOARCH:-}\" ]; then\n")
	b.WriteString("  if [ \"$(sysctl -n sysctl.proc_translated 2>/dev/null || echo 0)\" = \"1\" ]; then\n")
	b.WriteString("    GOARCH=\"arm64\"\n")
	b.WriteString("    echo \"alex install: detected Apple Silicon (Rosetta 2), selecting darwin/arm64.\" >&2\n")
	b.WriteString("  fi\n")
	b.WriteString("fi\n\n")
	b.WriteString("EXPECTED_SHA256=\"\"\n")
	b.WriteString("EXPECTED_SIZE=\"\"\n")
	b.WriteString("RELEASE_VERSION=\"\"\n")
	b.WriteString("case \"${GOOS}/${GOARCH}\" in\n")
	b.WriteString(cases.String())
	b.WriteString("  *)\n")
	b.WriteString("    echo \"alex install: Hub (${HUB_VERSION} ${HUB_SHORT_REVISION}) has no binary for ${GOOS}/${GOARCH}.\" >&2\n")
	fmt.Fprintf(&b, "    echo %s >&2\n", node.ShellQuote("available targets: "+availableList+". Build from source with Go or copy from a matching host."))
	b.WriteString("    exit 2\n")
	b.WriteString("    ;;\n")
	b.WriteString("esac\n\n")
	b.WriteString("mkdir -p \"$INSTALL_DIR\"\n")
	b.WriteString("TMP_BIN=\"$(mktemp \"${INSTALL_DIR}/.alex.tmp.XXXXXX\")\"\n")
	b.WriteString("cleanup() { rm -f \"$TMP_BIN\"; }\n")
	b.WriteString("trap cleanup EXIT HUP INT TERM\n\n")
	b.WriteString("BIN_URL=\"${HUB_URL}/api/v1/nodes/pair/binary/${GOOS}/${GOARCH}\"\n")
	b.WriteString("echo \"alex install: downloading alex ${RELEASE_VERSION} (${GOOS}/${GOARCH}, ${EXPECTED_SIZE} B)...\"\n\n")
	b.WriteString("if command -v curl >/dev/null 2>&1; then\n")
	b.WriteString("  printf 'header = \"Authorization: Bearer %s\"\\n' \"$ALEX_BOOTSTRAP_TOKEN\" | \\\n")
	b.WriteString("    curl -fsSL --retry 2 --connect-timeout 15 -o \"$TMP_BIN\" -K - \"$BIN_URL\"\n")
	b.WriteString("elif command -v wget >/dev/null 2>&1; then\n")
	b.WriteString("  wget -q -O \"$TMP_BIN\" --header=\"Authorization: Bearer ${ALEX_BOOTSTRAP_TOKEN}\" \"$BIN_URL\"\n")
	b.WriteString("else\n")
	b.WriteString("  echo \"alex install: neither curl nor wget is installed.\" >&2\n")
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n\n")
	b.WriteString("ACTUAL_SIZE=\"$(wc -c < \"$TMP_BIN\" | tr -d '[:space:]')\"\n")
	b.WriteString("if [ \"$ACTUAL_SIZE\" != \"$EXPECTED_SIZE\" ]; then\n")
	b.WriteString("  echo \"alex install: size mismatch (expected ${EXPECTED_SIZE}, got ${ACTUAL_SIZE}); aborting.\" >&2\n")
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n\n")
	b.WriteString("if command -v sha256sum >/dev/null 2>&1; then\n")
	b.WriteString("  ACTUAL_SHA256=\"$(sha256sum \"$TMP_BIN\" | awk '{print $1}')\"\n")
	b.WriteString("elif command -v shasum >/dev/null 2>&1; then\n")
	b.WriteString("  ACTUAL_SHA256=\"$(shasum -a 256 \"$TMP_BIN\" | awk '{print $1}')\"\n")
	b.WriteString("elif command -v openssl >/dev/null 2>&1; then\n")
	b.WriteString("  ACTUAL_SHA256=\"$(openssl dgst -sha256 \"$TMP_BIN\" | awk '{print $NF}')\"\n")
	b.WriteString("else\n")
	b.WriteString("  echo \"alex install: sha256sum/shasum/openssl not found; refusing unverified binary.\" >&2\n")
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n")
	b.WriteString("ACTUAL_SHA256=\"$(printf '%s' \"$ACTUAL_SHA256\" | tr '[:upper:]' '[:lower:]')\"\n")
	b.WriteString("if [ \"$ACTUAL_SHA256\" != \"$EXPECTED_SHA256\" ]; then\n")
	b.WriteString("  echo \"alex install: SHA-256 mismatch (expected ${EXPECTED_SHA256}, got ${ACTUAL_SHA256}); aborting.\" >&2\n")
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n\n")
	b.WriteString("chmod 0755 \"$TMP_BIN\"\n")
	b.WriteString("if ! \"$TMP_BIN\" version >/dev/null 2>&1; then\n")
	b.WriteString("  echo \"alex install: binary self-check (alex version) failed; aborting.\" >&2\n")
	b.WriteString("  exit 1\n")
	b.WriteString("fi\n\n")
	b.WriteString("if [ -n \"${ALEX_UPDATE_NODE:-}\" ] && [ -f \"${INSTALL_DIR}/alex\" ]; then\n")
	b.WriteString("  cp -f \"${INSTALL_DIR}/alex\" \"${INSTALL_DIR}/alex.previous\"\n")
	b.WriteString("fi\n")
	b.WriteString("mv -f \"$TMP_BIN\" \"${INSTALL_DIR}/alex\"\n")
	b.WriteString("trap - EXIT HUP INT TERM\n")
	b.WriteString("echo \"alex install: installed and verified -> ${INSTALL_DIR}/alex\"\n")
	// A device that is paired already keeps its pairing: the program goes on to install itself.
	b.WriteString("if [ -n \"${ALEX_UPDATE_NODE:-}\" ]; then\n")
	b.WriteString("  unset ALEX_BOOTSTRAP_TOKEN\n")
	b.WriteString("  exec \"${INSTALL_DIR}/alex\" node install --node-id \"$ALEX_UPDATE_NODE\" ${ALEX_NODE_ALLOW_UPDATE:+--allow-update} </dev/null\n")
	b.WriteString("fi\n")
	b.WriteString("quote() { printf \"'\"; printf '%s' \"$1\" | sed \"s/'/'\\\\\\\\''/g\"; printf \"'\"; }\n")
	b.WriteString("echo \"\"\n")
	b.WriteString("echo \"next: pair this device and keep it connected in the background (the web page shows this command with the pairing token filled in):\"\n")
	b.WriteString("printf '  ALEX_PAIR_TOKEN=alex_pair_... %s node install' \"$(quote \"${INSTALL_DIR}/alex\")\"\n")
	b.WriteString("[ -z \"${ALEX_NODE_ID:-}\" ] || printf ' --node-id %s' \"$(quote \"$ALEX_NODE_ID\")\"\n")
	b.WriteString("[ -z \"${ALEX_NODE_NAME:-}\" ] || printf ' --name %s' \"$(quote \"$ALEX_NODE_NAME\")\"\n")
	b.WriteString("printf ' --hub-url %s' \"$(quote \"$HUB_URL\")\"\n")
	b.WriteString("[ -z \"${ALEX_NODE_ALLOW_UPDATE:-}\" ] || printf ' --allow-update'\n")
	b.WriteString("printf '\\n\\n'\n\n")
	b.WriteString("case \":${PATH}:\" in\n")
	b.WriteString("  *\":${INSTALL_DIR}:\"*) ;;\n")
	b.WriteString("  *)\n")
	b.WriteString("    echo \"note: ${INSTALL_DIR} is not in PATH; run step 2 using ${INSTALL_DIR}/alex or export PATH=\\\"${INSTALL_DIR}:\\$PATH\\\".\"\n")
	b.WriteString("    ;;\n")
	b.WriteString("esac\n")
	return b.String()
}
