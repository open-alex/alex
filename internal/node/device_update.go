package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/version"
)

// A wait group also covers work not represented by a session, e.g. undo,
// checks, commits and background answers. New jobs start under Daemon.mu.
type nodeJobs struct {
	sync.WaitGroup
	active atomic.Int64
}

func (j *nodeJobs) Go(work func()) {
	j.active.Add(1)
	j.WaitGroup.Go(func() {
		defer j.active.Add(-1)
		work()
	})
}

var ErrProgramUpdated = errors.New("restart after updating this device")
var errBusyUpdating = errors.New("node is not idle")

func (d *Daemon) updatePlatform(build version.Info) string {
	if !d.cfg.AllowUpdate || d.cfg.InHub || !version.Release(build.Version, build.Commit) {
		return ""
	}
	u, err := url.Parse(d.cfg.HubWSURL)
	if err != nil || u.Host == "" || u.User != nil || u.Scheme != "wss" && (u.Scheme != "ws" || !net.ParseIP(u.Hostname()).IsLoopback()) {
		return ""
	}
	return runtime.GOOS + "/" + runtime.GOARCH
}

// programTransfer belongs to one connection and the reader goroutine only.
// No incoming field can choose a file name, program arguments or a command.
type programTransfer struct {
	target domain.BootstrapTarget
	file   *os.File
	offset int64
}

func (p *programTransfer) discard() {
	if p.file != nil {
		_ = p.file.Close()
		_ = os.Remove(p.file.Name())
	}
	*p = programTransfer{}
}

func (d *Daemon) receiveProgram(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) error {
	var q protocol.DeviceUpdate
	exe, err := os.Executable()
	if err != nil || msg.ID == "" || json.Unmarshal(msg.Params, &q) != nil {
		d.update.discard()
		return d.report(ctx, c, msg.ID, errors.New("invalid update frame"))
	}
	// This is serialized with incoming dispatches. Recheck before every
	// block including the final empty block, which replaces the program.
	d.mu.Lock()
	switch {
	case d.updatePlatform(version.Current()) == "" || d.conn != c || d.nodeID == "":
		err = errors.New("updates disabled")
	case q.Cancel:
		d.update.discard()
	case d.closed || len(d.access) > 0 || len(d.activeCommands) > 0 || d.jobs.active.Load() > 0:
		err = errBusyUpdating
	default:
		err = d.update.receive(exe, q, version.Current())
	}
	replaced := err == nil && !q.Cancel && len(q.Block) == 0
	if replaced {
		d.closed = true
	}
	d.mu.Unlock()
	if err != nil {
		d.update.discard()
		if errors.Is(err, errBusyUpdating) {
			return d.writeWire(ctx, c, protocol.WireMessage{ID: msg.ID, Error: wireError(protocol.CodeBusy, err)})
		}
		return d.report(ctx, c, msg.ID, errors.New("device rejected the update"))
	}
	reply := d.report(ctx, c, msg.ID, nil)
	if replaced {
		return ErrProgramUpdated
	}
	return reply
}

func (p *programTransfer) receive(exe string, q protocol.DeviceUpdate, from version.Info) error {
	target := q.Target
	if !version.Release(from.Version, from.Commit) || !version.Release(target.Version, target.Commit) || q.FromCommit != from.Commit ||
		!version.Advances(from.Version, target.Version) || target.Commit == from.Commit || target.GOOS != runtime.GOOS || target.GOARCH != runtime.GOARCH ||
		len(target.SHA256) != 64 || target.SizeBytes <= 0 || target.SizeBytes > protocol.MaxProgramSize || len(q.Block) > protocol.UpdateBlockSize {
		return errors.New("invalid release")
	}
	if q.Offset == 0 && len(q.Block) > 0 {
		p.discard()
		f, err := os.CreateTemp(filepath.Dir(exe), ".alex-update-*")
		if err != nil {
			return err
		}
		p.file, p.target = f, target
	}
	if p.file == nil || target != p.target || q.Offset != p.offset || int64(len(q.Block)) > target.SizeBytes-p.offset {
		return errors.New("invalid update offset")
	}
	if len(q.Block) > 0 {
		n, err := p.file.Write(q.Block)
		p.offset += int64(n)
		return err
	}
	defer p.discard()
	if p.offset != target.SizeBytes || !version.MatchesRelease(p.file, runtime.GOOS, runtime.GOARCH, target.Version, target.Commit) {
		return errors.New("wrong program")
	}
	digest := sha256.New()
	n, err := io.Copy(digest, io.NewSectionReader(p.file, 0, target.SizeBytes))
	if err != nil || n != target.SizeBytes || hex.EncodeToString(digest.Sum(nil)) != target.SHA256 {
		return errors.New("bad program digest")
	}
	// Never replace a symlink or a file another updater already replaced.
	info, err := os.Lstat(exe)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
		return errors.New("unsafe program location")
	}
	before, err := os.Open(exe)
	if err != nil {
		return err
	}
	old := version.Of(before)
	_ = before.Close()
	if old.Version != from.Version || old.Commit != from.Commit {
		return errors.New("installed program changed")
	}
	if err = p.file.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if err = p.file.Sync(); err != nil {
		return err
	}
	if err = p.file.Close(); err != nil {
		return err
	}
	// Keep one previous program without an interval where exe is missing.
	backup := p.file.Name() + ".previous"
	if err = os.Link(exe, backup); err != nil {
		return err
	}
	if err = os.Rename(backup, exe+".previous"); err != nil {
		_ = os.Remove(backup)
		return err
	}
	return os.Rename(p.file.Name(), exe)
}

// RestartUpdated is called only by the standalone node after a clean close.
// The original process chose argv, environment and login directory.
func RestartUpdated(exe string) error {
	err := syscall.Exec(exe, os.Args, os.Environ())
	if restore := os.Rename(exe+".previous", exe); restore != nil {
		return fmt.Errorf("could not start update (%v) or restore original: %w", err, restore)
	}
	return syscall.Exec(exe, os.Args, os.Environ())
}
