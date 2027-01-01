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
	"time"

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
	begins atomic.Int64 // those of them that hand a turn to its executor
}

func (j *nodeJobs) Go(work func()) {
	j.active.Add(1)
	j.WaitGroup.Go(func() {
		defer j.active.Add(-1)
		work()
	})
}

// begin is Go for a turn on its way to its executor. It can be cut off like the turn.
func (j *nodeJobs) begin(work func()) {
	j.begins.Add(1)
	j.active.Add(1)
	j.WaitGroup.Go(func() {
		defer j.begins.Add(-1) // after active, so that others never counts it
		defer j.active.Add(-1)
		work()
	})
}

// others counts what nobody goes on with after a restart.
func (j *nodeJobs) others() int64 {
	begins := j.begins.Load()
	return j.active.Load() - begins
}

// settle gives short work, like a look at the changes of a turn, the time to end. It is
// called by the reader, so nothing new comes in meanwhile.
func (j *nodeJobs) settle(ctx context.Context) {
	for until := time.Now().Add(jobsSettle); j.others() > 0 && time.Now().Before(until) && ctx.Err() == nil; {
		time.Sleep(20 * time.Millisecond)
	}
}

const jobsSettle = 3 * time.Second

var ErrProgramUpdated = errors.New("restart after updating this device")

// errInPlace: the Hub and this device start the same file, and a release has replaced it
// already. What is left to do is to restart.
var errInPlace = errors.New("the program is in place")
var errBusyUpdating = errors.New("node is not idle")
var errJobsRunning = errors.New("node does something that cannot be cut off")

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
	d.stage.discard()
	var q protocol.DeviceUpdate
	exe, err := os.Executable()
	if err != nil || msg.ID == "" || json.Unmarshal(msg.Params, &q) != nil {
		d.update.discard()
		return d.report(ctx, c, msg.ID, errors.New("invalid update frame"))
	}
	if q.Interrupt && !q.Cancel {
		d.jobs.settle(ctx)
	}
	// This is serialized with incoming dispatches. Recheck before every
	// block including the final empty block, which replaces the program.
	d.mu.Lock()
	switch {
	case d.updatePlatform(version.Current()) == "" || d.conn != c || d.nodeID == "":
		err = errors.New("updates disabled")
	case q.Cancel:
		d.update.discard()
	default:
		if err = d.mayEnd(q.Interrupt); err == nil {
			err = d.update.receive(exe, q, version.Current())
		}
	}
	inPlace := errors.Is(err, errInPlace)
	if inPlace {
		err = nil
	}
	replaced := err == nil && !q.Cancel && len(q.Block) == 0
	if replaced {
		d.closed = true
	}
	d.mu.Unlock()
	if err != nil {
		d.update.discard()
		if code := whyNotEnd(err); code != 0 {
			return d.writeWire(ctx, c, protocol.WireMessage{ID: msg.ID, Error: wireError(code, err)})
		}
		return d.report(ctx, c, msg.ID, rejectedUpdate(err))
	}
	reply := d.report(ctx, c, msg.ID, nil)
	if inPlace { // alex.previous is not from this update, so it is no way back
		return ErrRestart
	}
	if replaced {
		return ErrProgramUpdated
	}
	return reply
}

// The owner reads the cause on the page. Where the program is on this device is
// left out: an error of a file carries its path, its cause does not.
func rejectedUpdate(err error) error {
	var cause syscall.Errno
	if errors.As(err, &cause) {
		err = cause
	}
	return fmt.Errorf("%s: %w", protocol.UpdateRejected, err)
}

func validateProgram(q protocol.DeviceUpdate, from version.Info) error {
	target := q.Target
	if !version.Release(from.Version, from.Commit) || !version.Release(target.Version, target.Commit) || q.FromCommit != from.Commit ||
		!version.Advances(from.Version, target.Version) || target.Commit == from.Commit || target.GOOS != runtime.GOOS || target.GOARCH != runtime.GOARCH ||
		len(target.SHA256) != 64 || target.SizeBytes <= 0 || target.SizeBytes > protocol.MaxProgramSize || len(q.Block) > protocol.UpdateBlockSize {
		return errors.New("invalid release")
	}
	return nil
}

func (p *programTransfer) receive(exe string, q protocol.DeviceUpdate, from version.Info) error {
	target := q.Target
	if err := validateProgram(q, from); err != nil {
		return err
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
	before, err := version.OpenProgram(exe)
	if err != nil {
		return err
	}
	valid := version.MatchesRelease(before, runtime.GOOS, runtime.GOARCH, from.Version, from.Commit)
	inPlace := !valid && matchesDigest(before, target.SHA256)
	_ = before.Close()
	if inPlace {
		return errInPlace
	}
	if !valid {
		return errors.New("installed program changed")
	}
	if err = p.file.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if err = p.file.Sync(); err != nil {
		return err
	}
	staged, err := p.file.Stat()
	if err != nil {
		return err
	}
	pathInfo, err := os.Lstat(p.file.Name())
	if err != nil || !os.SameFile(staged, pathInfo) {
		return errors.New("staged program changed")
	}
	if err = p.file.Close(); err != nil {
		return err
	}
	// Refuse to replace a different file the owner saved under that name.
	if prior, e := os.Lstat(exe + ".previous"); e == nil {
		if os.SameFile(info, prior) {
			return os.Rename(p.file.Name(), exe)
		}
		backup, e := version.OpenProgram(exe + ".previous")
		if e != nil {
			return e
		}
		meta := version.Of(backup)
		valid = version.MatchesRelease(backup, runtime.GOOS, runtime.GOARCH, meta.Version, meta.Commit)
		_ = backup.Close()
		if !valid {
			return errors.New("unrecognized backup")
		}
	} else if !os.IsNotExist(e) {
		return e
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
