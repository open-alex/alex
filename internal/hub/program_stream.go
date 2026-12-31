package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/program"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/version"
)

// Bound simultaneous encoder memory. Larger programs use the streaming
// legacy sender without a second copy. The normal device limit still applies.
const streamLimit = 96 << 20

var prepareStream = make(chan struct{}, 1)

func programBase(home string, src io.Reader, q *protocol.DeviceUpdate) []byte {
	f, ok := src.(*os.File)
	if !ok || len(q.FromCommit) != 40 || !isSupportedBootstrapTarget(q.Target.GOOS, q.Target.GOARCH) {
		return nil
	}
	if _, err := hex.DecodeString(q.FromCommit); err != nil {
		return nil
	}
	// A version number can name two different builds. Look up the device's
	// exact build, then allow the adjacent file left by older deployments.
	if home != "" {
		name := "alex-" + q.Target.GOOS + "-" + q.Target.GOARCH + ".base-" + q.FromCommit
		if b := readProgramBase(filepath.Join(home, "releases", name), q); b != nil {
			return b
		}
	}
	return readProgramBase(f.Name()+".previous", q)
}

func readProgramBase(path string, q *protocol.DeviceUpdate) []byte {
	previous, err := version.OpenProgram(path)
	if err != nil {
		return nil
	}
	defer func() { _ = previous.Close() }()
	st, err := previous.Stat()
	if err != nil || st.Size() > streamLimit || st.Size() <= 0 {
		return nil
	}
	v := version.Of(previous)
	if v.Commit != q.FromCommit || !version.MatchesRelease(previous, q.Target.GOOS, q.Target.GOARCH, v.Version, v.Commit) {
		return nil
	}
	b := make([]byte, st.Size())
	if _, err = io.ReadFull(previous, b); err != nil {
		return nil
	}
	return b
}

func streamDigest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func encodeProgram(ctx context.Context, target, base []byte) ([]byte, string, error) {
	if base != nil {
		delta, err := program.Encode(ctx, target, base)
		if err != nil {
			return nil, "", err
		}
		if len(delta) < len(target)/3 {
			return delta, streamDigest(base), nil
		}
		full, err := program.Encode(ctx, target, nil)
		if err == nil && len(delta) < len(full) {
			return delta, streamDigest(base), nil
		}
		return full, "", err
	}
	full, err := program.Encode(ctx, target, nil)
	return full, "", err
}

func (nh *NodeHub) streamProgram(ctx context.Context, c *nodeConn, q *protocol.DeviceUpdate, src io.Reader, run *upgradeRun, home string) error {
	var target []byte
	for attempt := 0; attempt < 2; attempt++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case prepareStream <- struct{}{}:
		}
		start := time.Now()
		var base []byte
		if attempt == 0 {
			target = make([]byte, q.Target.SizeBytes)
			if _, err := io.ReadFull(src, target); err != nil {
				<-prepareStream
				return err
			}
			if !run.fullOnly {
				base = programBase(home, src, q)
			}
		}
		data, hash, err := encodeProgram(ctx, target, base)
		<-prepareStream
		if err != nil {
			return err
		}
		if len(data) >= len(target) {
			run.mu.Lock()
			run.view.Size, run.view.Sent = q.Target.SizeBytes, 0
			run.mu.Unlock()
			return nh.legacyProgram(ctx, c, q, bytes.NewReader(target), run)
		}
		offer := protocol.StageProgram{Target: q.Target, FromCommit: q.FromCommit, Interrupt: q.Interrupt, Base: hash, Size: int64(len(data)), SHA256: streamDigest(data)}
		mode := "zstd"
		if hash != "" {
			mode = "delta"
		}
		log.Printf("alex hub: update node=%q mode=%s payload=%d prepare=%s", c.nodeID, mode, len(data), time.Since(start).Round(time.Millisecond))
		err = nh.sendStream(ctx, c, offer, data, mode, run)
		if err == nil {
			q.Offset = q.Target.SizeBytes
			return nil
		}
		var refused *protocol.WireError
		if hash == "" || !errors.As(err, &refused) || refused.Code != protocol.CodeNeedFull {
			return err
		}
		run.fullOnly = true
		log.Printf("alex hub: update node=%q retrying with full program", c.nodeID)
	}
	return errNoReply
}

func (nh *NodeHub) sendStream(ctx context.Context, c *nodeConn, q protocol.StageProgram, data []byte, mode string, run *upgradeRun) error {
	reply, err := nh.callOn(ctx, c.nodeID, c, protocol.MethodStageProgram, q, programBlockWait)
	if err = updateReply(reply, err, q.Interrupt); err != nil {
		return err
	}
	var ack protocol.StageReply
	if json.Unmarshal(reply, &ack) != nil || ack.Offset < 0 || ack.Offset >= q.Size {
		return errNoReply
	}
	run.mu.Lock()
	run.view.Size, run.view.Sent = q.Size, ack.Offset
	run.mu.Unlock()
	send := func(id string, start, end int64) error {
		frame := protocol.ProgramFrame(id, start, data[start:end])
		c.wmu.Lock()
		defer c.wmu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTime(len(frame)))
		defer cancel()
		if err := c.conn.Write(wctx, websocket.MessageBinary, frame); err != nil {
			// Write can fail before the reader retires the old socket.
			return fmt.Errorf("%w: %w", errNodeOffline, err)
		}
		return nil
	}
	return nh.programFrames(ctx, c, mode, programWindow, ack.Offset, q.Size, send, run.sent, q.Interrupt)
}
