package hub

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
	deviceWorks
}

// deviceWorks is what else he sees before he decides.
type deviceWorks struct {
	Works     []domain.NodeWork `json:"works,omitempty"`     // that run there apart from turns
	Partial   bool              `json:"partial,omitempty"`   // the program there cannot tell them all
	Terminals int               `json:"terminals,omitempty"` // are open there, and stay
	Waits     bool              `json:"waits,omitempty"`     // it can begin by itself as soon as all of that has ended
}

func worksAt(ctx context.Context, h *Hub, c *nodeConn, id domain.NodeID) (w deviceWorks) {
	h.nodes.mu.RLock()
	w.Works, w.Partial = worksOf(h.nodes.at(c)), !c.tells
	h.nodes.mu.RUnlock()
	tellMore(ctx, h, w.Works)
	for _, t := range h.nodes.terminals.all() {
		if t.Node == id {
			w.Terminals++
		}
	}
	return w
}

func (w deviceWorks) holds() bool {
	return slices.ContainsFunc(w.Works, func(w domain.NodeWork) bool { return w.Holds })
}

// A launch directory can be inside a project. Do not trust its bin/releases
// for remote installs. Prefer the Hub program for its own architecture.
func (h *Hub) upgradePrograms() []resolvedBootstrapTarget {
	if h.upgrades.programs != nil {
		return h.upgrades.programs()
	}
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

// upgradeBusy tells whether a turn has begun there. Those that are still to begin do so
// afterwards, and lose nothing.
func (h *Hub) upgradeBusy(ctx context.Context, id domain.NodeID) bool {
	s := h.slots.Status(id)
	if s.Active+s.WaitingApproval != 0 {
		return true
	}
	turns, err := h.store.LiveTurns(ctx, "")
	for _, turn := range turns {
		if turn.Item.NodeID == id && turn.State != "queued" {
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
		reported = conn.turnsAt()
		occupied = len(reported) > 0
		transferring, interruptible = conn.transferring, conn.interrupts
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
		plan.deviceWorks = worksAt(ctx, h, conn, n.ID)
		plan.Waits = plan.State == "ready"
		if !occupied && !plan.holds() && !h.upgradeBusy(ctx, n.ID) {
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
		stopped = callOffUpgrade(ctx, h, n.ID)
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
	if req.Action == "follow" || req.Action == "unfollow" {
		err = changeKeep(ctx, h, n.ID, func(k *upkeep) { k.Follow, k.Skip = req.Action == "follow", "" })
		if err != nil {
			http.Error(w, "not saved", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, plan)
		return
	}
	if req.Action == "wait" {
		if !plan.Waits {
			writeJSON(w, http.StatusConflict, plan)
			return
		}
		if err = waitFor(ctx, h, n.ID, conn, false); err != nil {
			http.Error(w, "not saved", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusAccepted, plan)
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
	item, f, err := openPackage(targets, plan, req.SHA256)
	if err != nil {
		http.Error(w, "release unavailable", http.StatusConflict)
		return
	}
	if req.Action == "download" {
		defer func() { _ = f.Close() }()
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
	plan.State = "installing"
	if !h.startUpgrade(ctx, n.ID, conn, item, plan.Commit, f, req.Interrupt, upgradeKept{}) {
		_ = f.Close()
		writeJSON(w, http.StatusConflict, plan)
		return
	}
	if keepOf(ctx, h, n.ID).Wait != nil { // he has it now
		_ = changeKeep(ctx, h, n.ID, func(k *upkeep) { k.Wait = nil })
	}
	writeJSON(w, http.StatusAccepted, plan)
}

// openPackage finds the program that was offered and proves that it is still that one.
func openPackage(targets []resolvedBootstrapTarget, plan upgradePlan, digest string) (item domain.BootstrapTarget, f *os.File, err error) {
	for _, one := range targets {
		item = one.meta
		if digest != item.SHA256 || plan.Platform != "" && item.GOOS+"/"+item.GOARCH != plan.Platform {
			continue
		}
		if f, err = version.OpenProgram(one.path); err != nil {
			return item, nil, err
		}
		sum := sha256.New()
		size, err := io.Copy(sum, io.LimitReader(f, protocol.MaxProgramSize+1))
		if err == nil && (size != item.SizeBytes || hex.EncodeToString(sum.Sum(nil)) != item.SHA256) {
			err = errors.New("artifact integrity check failed")
		}
		if err == nil {
			_, err = f.Seek(0, io.SeekStart)
		}
		if err != nil {
			_ = f.Close()
			return item, nil, err
		}
		return item, f, nil
	}
	return item, nil, errors.New("release no longer available")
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
	var stream, sent bool
	return endProgram(ctx, h, id, c, run, agreed, lastOrder{
		method: protocol.MethodDeviceUpdate,
		wait:   programBlockWait,
		fits: func() bool {
			stream = c.updateStream && meta.SizeBytes > 0 && meta.SizeBytes <= streamLimit
			return (agreed == nil || c.interrupts) && c.updatePlatform == meta.GOOS+"/"+meta.GOARCH && c.commit == from
		},
		before: func(ctx context.Context) error {
			if sent { // once more from its beginning
				file, ok := src.(io.Seeker)
				if !ok {
					return errOnlyOnce
				}
				if _, err := file.Seek(0, io.SeekStart); err != nil {
					return err
				}
				req.Offset = 0
			}
			sent = true
			if stream {
				return h.nodes.streamProgram(ctx, c, &req, src, run, h.cfg.HomeDir)
			}
			return h.nodes.legacyProgram(ctx, c, &req, src, run)
		},
		last: func() any { return req }, // the final block commits the program
		drop: protocol.DeviceUpdate{Cancel: true},
	})
}

// lastOrder is the one after which a device program ends and comes back on another socket.
type lastOrder struct {
	method string
	fits   func() bool                     // under NodeHub.mu: this connection can take it
	before func(ctx context.Context) error // what goes ahead of it, and can be cancelled
	last   func() any
	drop   any           // takes back what went ahead
	wait   time.Duration // for one answer. 12 seconds if not said
}

// Programs that do not tell what they are at refuse while they do anything at all. So often
// the Hub tries again when what it knows of has ended.
var errOnlyOnce = errors.New("the program cannot be read a second time")

const blindTries, endPause = 3, 500 * time.Millisecond

// endProgram gives a device its last order. No turn may run there, unless he agreed to cut
// them off. Nothing new begins from here on, and what runs goes on until that order, which is
// after run.commit: as long as he can cancel, nothing has been cut off. What the device has
// to finish is waited for in any case.
func endProgram(ctx context.Context, h *Hub, id domain.NodeID, c *nodeConn, run *upgradeRun, agreed map[string]bool, order lastOrder) error {
	nh := h.nodes
	cuts := agreed != nil
	nh.mu.Lock()
	if c == nil || nh.conns[id] != c || c.inHub || c.transferring || !order.fits() {
		nh.mu.Unlock()
		return errUpdateBusy
	}
	tells := c.tells
	c.transferring = true
	nh.mu.Unlock()
	defer func() { nh.mu.Lock(); c.transferring = false; nh.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, programLimit)
	defer cancel()
	if !h.slots.fence(id, c) {
		return errUpdateBusy
	}
	ended, carried := false, false
	defer func() {
		if ended {
			return
		}
		if carried {
			clean, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer stop()
			_, _ = nh.callOn(clean, id, c, order.method, order.drop, time.Second)
		}
		if h.slots.cancelSwitch(id, c) {
			startQueued(context.WithoutCancel(ctx), h, id)
		}
	}()
	stands := func() error {
		nh.mu.RLock()
		reported := c.turnsAt()
		nh.mu.RUnlock()
		if !cuts {
			if len(reported) > 0 || h.upgradeBusy(ctx, id) {
				return errUpdateBusy
			}
			return nil
		}
		now, err := interrupts(ctx, h, id, reported)
		if err == nil && !now.agreedTo(agreed) {
			err = errUpdateChanged
		}
		return err
	}
	again := func(err error, try int) bool { // it is at something that it has to finish first
		return errors.Is(err, errUpdateJobs) && tells || try < blindTries && (errors.Is(err, errUpdateJobs) || errors.Is(err, errUpdateBusy))
	}
	var was error // what it said the last time
	for try := 0; ; try++ {
		if err := stands(); err != nil {
			return err
		}
		if order.before != nil && (!tells || !carried) {
			if !tells {
				if err := holdsNothing(ctx, nh, c, run); err != nil {
					return err
				}
			}
			carried = true
			err := order.before(ctx)
			switch {
			case errors.Is(err, errOnlyOnce):
				return was
			case err != nil && !tells && again(err, try) && pausedFor(ctx, endPause):
				was = err
				continue
			case err != nil:
				return err
			}
		}
		if err := holdsNothing(ctx, nh, c, run); err != nil {
			return err
		}
		if err := stands(); err != nil {
			return err
		}
		if !run.commit() {
			return context.Canceled
		}
		if !h.slots.seal(id, c) {
			return errUpdateBusy
		}
		// No later turn may reach this socket until we know it explicitly refused the
		// switch. Lost replies require a new registration, even if the old program is
		// still running.
		reply, err := nh.callOn(ctx, id, c, order.method, order.last(), cmp.Or(order.wait, 12*time.Second))
		err = updateReply(reply, err)
		if again(err, try) && h.slots.unseal(id, c) {
			was = err
			run.reopen()
			if pausedFor(ctx, endPause) {
				continue
			}
		}
		var refused *protocol.WireError
		if errors.Is(err, errUpdateBusy) || errors.Is(err, errUpdateJobs) || errors.As(err, &refused) || errors.Is(err, errOldDevice) || errors.Is(err, errNodeOffline) {
			return err
		}
		// Close only the socket to which the last order went. This also
		// forces reconciliation if we lost the confirmation at the boundary.
		ended = true
		_ = c.conn.CloseNow()
		if err != nil {
			return errNoReply
		}
		return nil
	}
}

func pausedFor(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// holdsNothing waits until a device has finished what must not be cut off. An older one refuses
// while it does anything, so there it waits for all that the Hub asked of it.
func holdsNothing(ctx context.Context, nh *NodeHub, c *nodeConn, run *upgradeRun) error {
	for step := ""; ; {
		nh.mu.RLock()
		gone := nh.conns[c.nodeID] != c
		works := worksOf(nh.at(c))
		if c.tells {
			works = slices.DeleteFunc(works, func(w domain.NodeWork) bool { return !w.Holds })
		}
		nh.mu.RUnlock()
		switch {
		case gone:
			return fmt.Errorf("node %q %w", c.nodeID, errNodeOffline)
		case len(works) == 0:
			if step != "" {
				run.at(step)
			}
			return nil
		case step == "":
			step = run.at(domain.UpgradeSettle)
		}
		if !pausedFor(ctx, 200*time.Millisecond) {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return errUpdateJobs
			}
			return ctx.Err()
		}
	}
}
