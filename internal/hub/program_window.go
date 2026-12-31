package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// Count the bytes after WebSocket compression, before downstream TLS and
// proxies. The interval also includes any heartbeats sharing the connection.
type socketMeter struct {
	http.ResponseWriter
	bytes atomic.Int64
}

type meteredConn struct {
	net.Conn
	bytes *atomic.Int64
}

func (m *socketMeter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, err := http.NewResponseController(m.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	if err = rw.Flush(); err != nil {
		_ = c.Close()
		return nil, nil, err
	}
	counted := &meteredConn{c, &m.bytes}
	rw.Writer.Reset(counted)
	return counted, rw, nil
}

func (m *meteredConn) Write(b []byte) (int, error) {
	n, err := m.Conn.Write(b)
	m.bytes.Add(int64(n))
	return n, err
}

func updateReply(reply json.RawMessage, err error, cuts bool) error {
	if err != nil {
		var refused *protocol.WireError
		if errors.As(err, &refused) {
			if cuts && refused.Code == protocol.CodeInUse {
				return errUpdateJobs
			}
			if refused.Code == protocol.CodeBusy && !strings.HasPrefix(refused.Message, protocol.UpdateRejected) {
				return errUpdateBusy
			}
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

const programWindow = 4

// Write in order, release the socket between frames, and count progress
// only through the oldest acknowledged frame. Never pipeline the commit.
func (nh *NodeHub) programFrames(ctx context.Context, c *nodeConn, mode string, window int, start, end int64, send func(string, int64, int64) error, progress func(int64), cuts bool) (err error) {
	type frame struct {
		call *rpcCall
		end  int64
	}
	pending := make([]frame, 0, window)
	began := time.Now()
	var write, wait time.Duration
	var wire int64
	if c.meter != nil {
		wire = c.meter.bytes.Load()
	}
	acked := start
	defer func() {
		for _, f := range pending {
			nh.dropPendingRPC(f.call.id)
		}
		if c.meter != nil {
			wire = c.meter.bytes.Load() - wire
		}
		log.Printf("alex hub: update node=%q mode=%s window=%d start=%d acked=%d wire=%d write=%s wait=%s elapsed=%s err=%v", c.nodeID, mode, window, start, acked-start, wire, write.Round(time.Millisecond), wait.Round(time.Millisecond), time.Since(began).Round(time.Millisecond), err)
	}()
	for pos := start; pos < end || len(pending) > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		if pos < end && len(pending) < window {
			next := min(pos+programBlock, end)
			call, e := nh.beginRPC(c.nodeID, c, protocol.MethodDeviceUpdate)
			if e != nil {
				return e
			}
			pending = append(pending, frame{call, next})
			at := time.Now()
			e = send(call.id, pos, next)
			write += time.Since(at)
			if e != nil {
				return e
			}
			pos = next
			continue
		}
		f := pending[0]
		at := time.Now()
		reply, e := f.call.wait(ctx, programBlockWait)
		wait += time.Since(at)
		pending = pending[1:]
		if e = updateReply(reply, e, cuts); e != nil {
			return e
		}
		acked = f.end
		progress(acked)
	}
	return nil
}

func (nh *NodeHub) legacyProgram(ctx context.Context, c *nodeConn, req *protocol.DeviceUpdate, src io.Reader, run *upgradeRun) error {
	buf := make([]byte, programBlock)
	send := func(id string, start, end int64) error {
		q := *req
		q.Offset, q.Block = start, buf[:end-start]
		if _, err := io.ReadFull(src, q.Block); err != nil {
			return err
		}
		return nh.sendChecked(ctx, c, id, protocol.MethodDeviceUpdate, q)
	}
	progress := func(n int64) { req.Offset = n; run.sent(n) }
	// Start conservatively on old devices. A refusal at the first block
	// costs no extra frames and the two rates can be compared on one link.
	first := min(req.Target.SizeBytes, 4*programBlock)
	if err := nh.programFrames(ctx, c, "json", 1, 0, first, send, progress, req.Interrupt); err != nil || first == req.Target.SizeBytes {
		return err
	}
	return nh.programFrames(ctx, c, "json", programWindow, first, req.Target.SizeBytes, send, progress, req.Interrupt)
}
