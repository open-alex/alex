package node

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	maxOutsiderTime = 10 * time.Minute
	keepAnswer      = time.Hour          // for a Hub that was away when it came
	keepRoom        = 7 * 24 * time.Hour // after the last question
)

// outsiderTurn is one question of somebody else's that is being answered, or was.
type outsiderTurn struct {
	question string
	stop     context.CancelFunc
	over     chan struct{}
	ended    time.Time
	out      protocol.OutsiderResult
}

// answerOutsider takes a question on once, however often it is sent, and does not
// depend on the connection it came by. A conversation has one room, so another
// question ends what still runs there.
func (d *Daemon) answerOutsider(q protocol.OutsiderParams) (any, error) {
	id, thread := q.Turn.CommandID, q.Turn.ThreadID
	if id == "" || thread == "" || q.Turn.SessionID == "" || q.Asked.By != protocol.ByOutsider {
		return nil, errors.New("not a question of an outsider")
	}
	d.mu.Lock()
	for last := d.outsiders[thread]; last != nil && last.question != id; last = d.outsiders[thread] {
		d.mu.Unlock()
		last.stop()
		<-last.over
		d.mu.Lock()
		if d.outsiders[thread] == last {
			delete(d.outsiders, thread)
		}
	}
	turn := d.outsiders[thread]
	if turn == nil {
		if d.closed {
			d.mu.Unlock()
			return nil, say.Errorf("设备程序正在退出，请稍后再发")
		}
		for other, t := range d.outsiders {
			if !t.ended.IsZero() && time.Since(t.ended) > keepAnswer {
				delete(d.outsiders, other)
			}
		}
		limit := q.Limit
		if limit <= 0 || limit > maxOutsiderTime {
			limit = maxOutsiderTime
		}
		device := d.runCtx
		if device == nil {
			device = context.Background()
		}
		ctx, stop := context.WithTimeout(device, limit)
		turn = &outsiderTurn{question: id, stop: stop, over: make(chan struct{})}
		d.outsiders[thread] = turn
		d.jobs.start(protocol.Activity{Kind: protocol.MethodAnswerOutsider, Class: protocol.WorkAgain}, func() {
			defer stop()
			out := d.inRoom(ctx, q)
			d.mu.Lock()
			turn.out, turn.ended = out, time.Now()
			d.mu.Unlock()
			close(turn.over)
		})
	}
	d.mu.Unlock()
	<-turn.over
	return turn.out, nil
}

// leaveOutsider ends what runs for a conversation, and may forget it.
func (d *Daemon) leaveOutsider(q protocol.LeaveOutsiderParams) (any, error) {
	d.mu.Lock()
	turn := d.outsiders[q.ThreadID]
	d.mu.Unlock()
	if turn != nil {
		turn.stop()
		<-turn.over
	}
	if q.Close && q.ThreadID != "" {
		home, err := roomOf(q.ThreadID)
		if err != nil {
			return nil, err
		}
		return struct{}{}, closeRoom(protocol.Boundary{Home: home})
	}
	return struct{}{}, nil
}

// inRoom runs one turn for somebody else. Everything it gets comes from its
// boundary, nothing from this device: not the environment that executorEnv
// makes, not the managed skills, and not the owner's adapter with its programs.
func (d *Daemon) inRoom(ctx context.Context, q protocol.OutsiderParams) (out protocol.OutsiderResult) {
	fail := func(class domain.ErrorClass, err error) protocol.OutsiderResult {
		out.Text, out.Class, out.Failed = "", class, protocol.ScrubReport(err.Error())
		switch ctx.Err() {
		case context.DeadlineExceeded:
			out.Class, out.Failed = domain.ErrTimeout, say.T("没有在时限内回答")
		case context.Canceled:
			out.Class, out.Failed = domain.ErrNotRun, say.T("回答到一半被停下了")
		}
		return out
	}
	p := q.Turn
	ad := d.outsiderAdapter(p.Harness)
	if ad == nil {
		return fail(domain.ErrNotRun, say.Errorf("这台设备上没有这个执行器"))
	}
	b, err := d.boundaryFor(p, q.Asked, false, nil)
	if err != nil {
		return fail(domain.ErrPolicyBlocked, err)
	}
	if err = sweepRooms(time.Now().Add(-keepRoom)); err != nil {
		Log.Printf("%q cannot clear old rooms: %v", d.cfg.NodeName, err)
	}
	env, err := d.enterRoom(ctx, b, p.Harness, p.Model, q.Asked.Repos, os.Environ())
	if err != nil {
		return fail(domain.ErrNotReady, err)
	}
	defer func() {
		if err := errors.Join(ad.Close(context.WithoutCancel(ctx)), leaveRoom(b)); err != nil {
			Log.Printf("%q left something in a room: %v", d.cfg.NodeName, err)
		}
	}()
	if !roomKnows(b, p.ResumeRef) {
		p.ResumeRef, p.LedgerBlock = "", strings.TrimSpace(q.Before+"\n\n"+p.LedgerBlock)
	}
	var socket *UDSServer
	if len(b.Alex) > 0 {
		path, err := ShortSocketPath(d.cfg.ShimSocketSeed + "|outsider|" + string(p.ThreadID))
		if err != nil {
			return fail(domain.ErrNotReady, err)
		}
		socket, err = StartUDSServer(ctx, path, func(ctx context.Context, r protocol.MCPProxyRequest) protocol.MCPProxyResponse {
			if r.SessionID != p.SessionID || !b.MayCall(r.ToolName) {
				return protocol.MCPProxyResponse{Reason: "no such tool here"}
			}
			return d.askHub(ctx, r)
		})
		if err != nil {
			return fail(domain.ErrNotReady, err)
		}
		defer func() { _ = socket.Close() }()
	}
	// groupTools only grants the pair when the profile has an active read.
	// Each answer starts a fresh process, so no revision tracking is needed.
	external := 0
	if b.MayCall("alex_extension_list") && b.MayCall("alex_extension_call") {
		external = 1
	}
	err = ad.StartOrResume(ctx, protocol.AdapterStartRequest{
		ExtRevision: external,
		Outsider:    &b, SessionID: p.SessionID, Harness: p.Harness, Model: p.Model, Effort: p.Effort, PermissionMode: domain.PermPlan, CWD: b.Work,
		ResumeRef: p.ResumeRef, PrefixBlock: p.PrefixBlock, LedgerBlock: p.LedgerBlock, UserPrompt: p.UserPrompt, MCPSocketPath: socket.Path(), CleanEnv: env,
	})
	if err != nil {
		return fail(domain.ErrNotRun, err)
	}
	var usage replyUsage
	for {
		select {
		case <-ctx.Done():
			return fail("", ctx.Err())
		case ev, ok := <-ad.Events():
			switch {
			case !ok:
				return fail(domain.ErrProtocol, say.Errorf("没回答就退出了"))
			case ev.Kind == "error":
				if ev = adapter.AsUsedUp(ev); ev.ResetsFor == "" {
					out.Resets = ev.ResetsAt
				}
				return fail(ev.ErrorClass, errors.New(ev.ErrorMessage))
			case ev.Kind == "approval": // nobody is there to answer
				return fail(domain.ErrPolicyBlocked, say.Errorf("它要做的事需要有人同意，在群里没有人能同意"))
			case ev.Kind == "started":
				out.Ref = ev.CLISessionID
			case ev.Kind == "message":
				out.Text = strings.TrimSpace(ev.Text)
			case ev.Kind == "usage":
				out.Model = ev.Model
				out.Input, out.Cached, out.Output, out.CostUSD = usage.add(p.Harness, ev)
			case ev.Kind == "completed" && out.Text == "":
				return fail(domain.ErrProtocol, say.Errorf("没有回答"))
			case ev.Kind == "completed":
				return out
			}
		}
	}
}

// hisLogins tells which of some addresses the owner signs in with. What follows
// on an address behind a dot may be the next sentence.
func (d *Daemon) hisLogins(ctx context.Context) func(protocol.HisLoginsParams) (any, error) {
	return func(q protocol.HisLoginsParams) (any, error) {
		d.mu.Lock()
		programs := slices.Collect(maps.Values(d.cfg.Adapters))
		d.mu.Unlock()
		env := BuildCleanEnv(os.Environ(), nil)
		out := protocol.HisLoginsResult{His: make([]bool, len(q.Addresses))}
		for _, program := range programs {
			his, err := adapter.SignedInWith(ctx, program, env)
			if err != nil {
				return nil, err
			}
			for i, one := range q.Addresses {
				if his != "" && strings.HasPrefix(strings.ToLower(one)+".", strings.ToLower(his)+".") {
					out.His[i] = true
				}
			}
		}
		return out, nil
	}
}

// outsiderAdapter starts the same program as for the owner, but shares nothing
// with the conversations he has there.
func (d *Daemon) outsiderAdapter(kind domain.HarnessKind) protocol.HarnessAdapter {
	d.mu.Lock()
	own := d.cfg.Adapters[kind]
	d.mu.Unlock()
	switch own := own.(type) {
	case *adapter.ClaudeAdapter:
		return adapter.NewClaudeAdapter(own.BinaryPath, own.ShimBinPath)
	case *adapter.CodexAdapter:
		return adapter.NewCodexAdapter(own.BinaryPath, own.ShimBinPath)
	case *adapter.FakeAdapter:
		return adapter.NewFakeAdapter(own.ShimBinPath)
	}
	return nil
}
