package hub

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
)

// No download address, install path or command comes from the browser. Its
// digest identifies the exact program offered when the owner opened the page.
type upgradeRequest struct {
	Action string `json:"action"`
	SHA256 string `json:"sha256"`
	From   string `json:"from"`
	// Interrupt is his consent to cut off what runs: the turns he was shown, and whether
	// each was to go on by itself. Without it only an idle device is upgraded.
	Interrupt map[string]bool `json:"interrupt"`
}
type upgradePlan struct {
	State    string `json:"state"`
	Platform string `json:"platform"`
	// Hint is the platform the device's own os and arch labels name. It only decides
	// which packages are put in front of the owner, never what may be installed.
	Hint string `json:"hint,omitempty"`
	// Remote says whether the owner can upgrade this device from here at all:
	// "on" it opted in, "off" it reports its platform but was not started with
	// --allow-update, "old" it reports nothing, so it predates remote upgrades.
	// Empty while it is not connected.
	Remote   string                   `json:"remote,omitempty"`
	Version  string                   `json:"version"`
	Commit   string                   `json:"commit"`
	Target   version.Info             `json:"target"`
	Packages []domain.BootstrapTarget `json:"packages"`
	// Interrupt is there while the device is at work.
	Interrupt *interruption `json:"interrupt,omitempty"`
}

// A launch directory can be inside a project. Do not trust its bin/releases
// for remote installs. Prefer the Hub program for its own architecture.
func (h *Hub) upgradePrograms() []resolvedBootstrapTarget {
	var out []resolvedBootstrapTarget
	if !version.Release(version.Version, version.Commit) {
		return out
	}
	for _, p := range supportedBootstrapPlatforms {
		var paths []string
		if !h.cfg.DisableSelfBinaryBootstrap && p.goos == runtime.GOOS && p.goarch == runtime.GOARCH {
			if exe, e := os.Executable(); e == nil {
				paths = append(paths, exe)
			}
		}
		add := func(dir string) {
			if dir != "" {
				paths = append(paths, filepath.Join(dir, "alex-"+p.goos+"-"+p.goarch))
			}
		}
		add(h.cfg.ReleasesDir)
		if h.cfg.HomeDir != "" {
			add(filepath.Join(h.cfg.HomeDir, "releases"))
		}
		for _, path := range paths {
			f, err := version.OpenProgram(path)
			if err != nil {
				continue
			}
			art, err := h.hashFileCached(path)
			matches := err == nil && art.size <= protocol.MaxProgramSize && art.build.Version == version.Version && art.build.Commit == version.Commit &&
				version.MatchesRelease(f, p.goos, p.goarch, art.build.Version, art.build.Commit)
			_ = f.Close()
			if matches {
				out = append(out, resolvedBootstrapTarget{path: path, meta: domain.BootstrapTarget{GOOS: p.goos, GOARCH: p.goarch, Version: art.build.Version, Commit: art.build.Commit, SHA256: art.sha256, SizeBytes: art.size}})
				break
			}
		}
	}
	return out
}

// platformHint turns the labels a device registered with into one of the platforms
// a package exists for. The device sets os and arch itself each time it connects,
// but a label proves nothing about what runs there: do not let it choose an install.
func platformHint(labels map[string]string) string {
	goos, arch := strings.ToLower(strings.TrimSpace(labels["os"])), strings.ToLower(strings.TrimSpace(labels["arch"]))
	switch goos {
	case "macos", "mac", "osx":
		goos = "darwin"
	}
	switch arch {
	case "x86_64", "x86-64":
		arch = "amd64"
	case "aarch64":
		arch = "arm64"
	}
	if isSupportedBootstrapTarget(goos, arch) {
		return goos + "/" + arch
	}
	return ""
}

func (h *Hub) upgradeBusy(ctx context.Context, id domain.NodeID) bool {
	s := h.slots.Status(id)
	if s.Queued+s.Active+s.WaitingApproval != 0 {
		return true
	}
	turns, err := h.store.LiveTurns(ctx, "")
	for _, turn := range turns {
		if turn.Item.NodeID == id {
			return true
		}
	}
	return err != nil
}

func (h *Hub) planUpgrade(ctx context.Context, n domain.Node, targets []resolvedBootstrapTarget, current version.Info) (upgradePlan, *nodeConn) {
	plan := upgradePlan{Version: n.Version, Commit: n.Commit, Target: current, Packages: []domain.BootstrapTarget{}}
	h.nodes.mu.RLock()
	conn := h.nodes.conns[n.ID]
	var embedded, capable, occupied, transferring, interruptible bool
	var reported []domain.SessionID
	if conn != nil && conn.registered {
		plan.Version, plan.Commit = conn.version, conn.commit
		// Device labels can be edited, survive disconnects and include any
		// user-defined values. They confer neither authority nor a platform.
		embedded, plan.Platform = conn.inHub, conn.programPlatform
		capable = conn.updatePlatform != "" && (plan.Platform == "" || plan.Platform == conn.updatePlatform)
		if capable {
			plan.Platform = conn.updatePlatform
		}
		occupied = len(conn.reportedActive) > 0
		transferring, interruptible, reported = conn.transferring, conn.interrupts, conn.reportedActive
		switch {
		case capable:
			plan.Remote = "on"
		case conn.programPlatform != "":
			plan.Remote = "off"
		default:
			plan.Remote = "old"
		}
	} else {
		conn = nil
	}
	h.nodes.mu.RUnlock()
	// A device that does not say what it runs on still says so in its labels. Offering it
	// the Hub's own program because that is the one at hand would hand a Linux box a macOS file.
	want := plan.Platform
	if want == "" {
		plan.Hint = platformHint(n.Labels)
		want = plan.Hint
	}
	for _, one := range targets {
		if want == "" || want == one.meta.GOOS+"/"+one.meta.GOARCH {
			plan.Packages = append(plan.Packages, one.meta)
		}
	}
	switch {
	case embedded:
		plan.State = "local"
	case transferring:
		plan.State = "installing"
	case conn != nil && plan.Version == plan.Target.Version && plan.Commit == plan.Target.Commit && version.Release(plan.Version, plan.Commit):
		plan.State = "current"
	case version.Advances(plan.Target.Version, plan.Version):
		plan.State = "newer"
	case conn == nil:
		plan.State = "offline"
	case plan.Platform != "":
		if len(plan.Packages) == 0 {
			plan.State = "unavailable"
		} else if capable && version.Release(plan.Version, plan.Commit) && version.Advances(plan.Version, plan.Target.Version) && plan.Commit != plan.Target.Commit {
			plan.State = "ready"
		} else {
			plan.State = "manual"
		}
	default:
		plan.State = "unknown"
	}
	switch plan.State {
	case "ready", "manual", "unknown", "unavailable":
		if !occupied && !h.upgradeBusy(ctx, n.ID) {
			break
		}
		if cut, err := interrupts(ctx, h, n.ID, reported); err == nil {
			cut.Old = plan.State == "ready" && !interruptible
			cut.Offer = plan.State == "ready" && interruptible && !cut.blocked()
			plan.Interrupt = &cut
		}
		plan.State = "busy"
	}
	return plan, conn
}

func (h *Hub) deviceUpgrade(w http.ResponseWriter, r *http.Request) {
	setBootstrapSecurityHeaders(w)
	ctx := r.Context()
	n, err := h.store.GetNode(ctx, domain.NodeID(r.PathValue("device")))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var req upgradeRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF {
		http.Error(w, "invalid update request", http.StatusBadRequest)
		return
	}
	stopped := true
	if req.Action == "cancel" {
		stopped = h.cancelUpgrade(ctx, n.ID)
	}
	targets := h.upgradePrograms()
	plan, conn := h.planUpgrade(ctx, n, targets, version.Current())
	if !stopped { // nothing under way, or the device is already replacing its program
		writeJSON(w, http.StatusConflict, plan)
		return
	}
	if req.Action == "plan" || req.Action == "cancel" {
		writeJSON(w, http.StatusOK, plan)
		return
	}
	if req.Action == "command" {
		writeUpdateToken(ctx, h, w, n, plan)
		return
	}
	if req.Action != "install" && req.Action != "download" {
		http.Error(w, "invalid update action", http.StatusBadRequest)
		return
	}
	// He can fetch the program for a device at work, too: it does nothing to it by itself.
	ready := plan.State == "ready" || plan.State == "busy" && plan.Interrupt != nil && plan.Interrupt.Offer && plan.Interrupt.agreedTo(req.Interrupt)
	if req.From != plan.Commit || req.SHA256 == "" || plan.State == "current" || plan.State == "newer" || plan.State == "local" || plan.State == "installing" || req.Action == "install" && !ready {
		writeJSON(w, http.StatusConflict, plan)
		return
	}
	for _, one := range targets {
		item := one.meta
		if req.SHA256 != item.SHA256 || plan.Platform != "" && item.GOOS+"/"+item.GOARCH != plan.Platform {
			continue
		}
		f, e := version.OpenProgram(one.path)
		if e != nil {
			http.Error(w, "release unavailable", http.StatusConflict)
			return
		}
		handed := false
		defer func() {
			if !handed {
				_ = f.Close()
			}
		}()
		sum := sha256.New()
		size, err := io.Copy(sum, io.LimitReader(f, protocol.MaxProgramSize+1))
		if err != nil || size != item.SizeBytes || hex.EncodeToString(sum.Sum(nil)) != item.SHA256 {
			http.Error(w, "artifact integrity check failed", http.StatusConflict)
			return
		}
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			http.Error(w, "release unavailable", http.StatusConflict)
			return
		}
		if req.Action == "download" {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", "attachment; filename=alex-"+item.GOOS+"-"+item.GOARCH)
			w.Header().Set("X-Alex-Release-SHA256", item.SHA256)
			w.Header().Set("Content-Length", strconv.FormatInt(item.SizeBytes, 10))
			_, _ = io.Copy(w, f)
			return
		}
		if plan.State == "ready" {
			req.Interrupt = nil // it has become idle, and is to be so until the end
		}
		// The page follows it on the device, see upgradeOf. Leaving or reloading
		// the page does not break it off.
		handed = h.startUpgrade(ctx, n.ID, conn, item, plan.Commit, f, req.Interrupt)
		plan.State = "installing"
		if !handed {
			writeJSON(w, http.StatusConflict, plan)
			return
		}
		writeJSON(w, http.StatusAccepted, plan)
		return
	}
	http.Error(w, "release no longer available", http.StatusConflict)
}

const updateTokenTTL = 30 * time.Minute

// writeUpdateToken gives the owner a token for the one line that he runs on a device which
// cannot be upgraded from here. It fetches the program and nothing else: the pairing token
// that goes on record with it is never told to anyone.
func writeUpdateToken(ctx context.Context, h *Hub, w http.ResponseWriter, n domain.Node, plan upgradePlan) {
	switch plan.State {
	case "current", "newer", "local", "installing":
		writeJSON(w, http.StatusConflict, plan)
		return
	}
	fetch, err := randomPrefixedToken("alex_boot_")
	if err != nil {
		http.Error(w, "no token", http.StatusInternalServerError)
		return
	}
	untold, err := randomPrefixedToken("alex_pair_")
	if err != nil {
		http.Error(w, "no token", http.StatusInternalServerError)
		return
	}
	now := h.now()
	expires := now.Add(updateTokenTTL)
	if err := h.store.CreatePairingToken(ctx, domain.PairingTokenRecord{
		TokenHash: store.HashToken(untold), BootstrapTokenHash: store.HashToken(fetch),
		NodeName: n.Name, NodeIDHint: string(n.ID), ExpiresAt: expires, CreatedAt: now,
	}); err != nil {
		http.Error(w, "no token", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{
		"bootstrap_token": fetch, "public_hub_url": h.getPublicHubURL(), "expires_at": expires.UTC().Format(time.RFC3339),
	})
}

var (
	errUpdateBusy    = errors.New("device busy during update")
	errUpdateJobs    = errors.New("device does something that cannot be cut off")
	errUpdateChanged = errors.New("what runs is not what he agreed to cut off")
)

// A device may be on a slow link, behind a proxy and a gateway. So the program goes in small
// blocks, and what has to arrive in time is a block, not the whole program. A device takes
// any block up to protocol.UpdateBlockSize, older programs too.
const (
	programBlock     = 256 << 10
	programBlockWait = 90 * time.Second
	programLimit     = time.Hour
)

// pushProgram replaces the program of an idle device, or of one whose turns he agreed to
// cut off, see endProgram.
func (h *Hub) pushProgram(ctx context.Context, id domain.NodeID, c *nodeConn, meta domain.BootstrapTarget, from string, src io.Reader, run *upgradeRun, agreed map[string]bool) (err error) {
	req := protocol.DeviceUpdate{Target: meta, FromCommit: from, Interrupt: agreed != nil}
	began := time.Now()
	defer func() {
		log.Printf("alex hub: program %s for node %q: %d of %d bytes in %s: %v", meta.Version, id, req.Offset, meta.SizeBytes, time.Since(began).Round(time.Second), err)
	}()
	return endProgram(ctx, h, id, c, run, agreed, lastOrder{
		method: protocol.MethodDeviceUpdate,
		wait:   programBlockWait,
		limit:  programLimit,
		fits: func() bool {
			return (agreed == nil || c.interrupts) && c.updatePlatform == meta.GOOS+"/"+meta.GOARCH && c.commit == from
		},
		before: func(ctx context.Context, ask func(any) error) error {
			buf := make([]byte, programBlock)
			for req.Offset < meta.SizeBytes {
				select {
				case <-ctx.Done():
					return ctx.Err()
				default:
				}
				req.Block = buf[:min(int64(len(buf)), meta.SizeBytes-req.Offset)]
				if _, err := io.ReadFull(src, req.Block); err != nil {
					return err
				}
				if err := ask(req); err != nil {
					return err
				}
				req.Offset += int64(len(req.Block))
				run.sent(req.Offset)
			}
			req.Block = nil
			return nil
		},
		last: func() any { return req }, // the final block commits the program
		drop: protocol.DeviceUpdate{Cancel: true},
	})
}

// lastOrder is the one after which a device program ends and comes back on another socket.
type lastOrder struct {
	method string
	fits   func() bool                                          // under NodeHub.mu: this connection can take it
	before func(ctx context.Context, ask func(any) error) error // what goes ahead of it, and can be cancelled
	last   func() any
	drop   any // takes back what went ahead
	// How long one answer may take, and all of it. 12 seconds and 2 minutes if not said.
	wait, limit time.Duration
}

// endProgram gives a device its last order. It has to be idle, unless he agreed to cut off the
// turns that run there. These run on until that order, which is after run.commit: as long as
// he can cancel, nothing has been cut off.
func endProgram(ctx context.Context, h *Hub, id domain.NodeID, c *nodeConn, run *upgradeRun, agreed map[string]bool, order lastOrder) error {
	nh := h.nodes
	cuts := agreed != nil
	nh.mu.Lock()
	if c == nil || nh.conns[id] != c || c.inHub || c.transferring || !cuts && len(c.reportedActive) > 0 || !order.fits() {
		nh.mu.Unlock()
		return errUpdateBusy
	}
	c.transferring = true
	nh.mu.Unlock()
	defer func() { nh.mu.Lock(); c.transferring = false; nh.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(order.limit, 2*time.Minute))
	defer cancel()
	sent := false
	if cuts {
		// Nothing new may begin from here on, or he would never have agreed to all of it.
		if !h.slots.fence(id, c) {
			return errUpdateBusy
		}
		defer func() {
			if !sent && h.slots.cancelSwitch(id, c) {
				startQueued(context.WithoutCancel(ctx), h, id)
			}
		}()
	}
	stands := func() error {
		if !cuts {
			if h.upgradeBusy(ctx, id) {
				return errUpdateBusy
			}
			return nil
		}
		nh.mu.RLock()
		reported := c.reportedActive
		nh.mu.RUnlock()
		now, err := interrupts(ctx, h, id, reported)
		if err == nil && !now.agreedTo(agreed) {
			err = errUpdateChanged
		}
		return err
	}
	if cuts {
		if err := stands(); err != nil {
			return err
		}
	}
	ask := func(what any) error {
		reply, err := nh.callOn(ctx, id, c, order.method, what, cmp.Or(order.wait, 12*time.Second))
		if err != nil {
			var refused *protocol.WireError
			// A device that turns the program down answers with the same code, so
			// only its words tell a full disk from a turn that is running.
			switch {
			case !errors.As(err, &refused):
			case cuts && refused.Code == protocol.CodeInUse:
				return errUpdateJobs
			case refused.Code == protocol.CodeBusy && !strings.HasPrefix(refused.Message, protocol.UpdateRejected):
				return errUpdateBusy
			}
			return err
		}
		var ack struct {
			OK bool `json:"ok"`
		}
		if json.Unmarshal(reply, &ack) != nil || !ack.OK {
			return errNoReply
		}
		return nil
	}
	if order.before != nil {
		defer func() {
			if sent {
				return
			}
			clean, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer stop()
			_, _ = nh.callOn(clean, id, c, order.method, order.drop, time.Second)
		}()
		if err := order.before(ctx, ask); err != nil {
			return err
		}
	}
	if err := stands(); err != nil {
		return err
	}
	if !run.commit() {
		return context.Canceled
	}
	if cuts && !h.slots.seal(id, c) || !cuts && !h.slots.beginSwitch(id, c) {
		return errUpdateBusy
	}
	// No later turn may reach this socket until we know it explicitly refused the
	// switch. Lost replies require a new registration, even if the old program is
	// still running.
	sent = true
	err := ask(order.last())
	var refused *protocol.WireError
	switch {
	case errors.Is(err, errUpdateBusy), errors.Is(err, errUpdateJobs), errors.As(err, &refused), errors.Is(err, errOldDevice), errors.Is(err, errNodeOffline):
		if h.slots.cancelSwitch(id, c) {
			startQueued(context.WithoutCancel(ctx), h, id)
		}
	default:
		// Close only the socket to which the last order went. This also
		// forces reconciliation if we lost the confirmation at the boundary.
		_ = c.conn.CloseNow()
		if err != nil {
			return errNoReply
		}
	}
	return err
}
