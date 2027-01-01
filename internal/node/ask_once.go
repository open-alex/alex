package node

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// Nobody waits longer than this for a sentence to be sorted.
const askOnceLimit = 30 * time.Second

const askOnceMost = 3 * time.Minute

func (d *Daemon) serveAskOnce(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	reply := protocol.WireMessage{ID: msg.ID}
	var q protocol.AskOnceParams
	err := json.Unmarshal(msg.Params, &q)
	if err == nil {
		limit := min(max(time.Duration(q.Seconds)*time.Second, askOnceLimit), askOnceMost)
		asked, cancel := context.WithTimeout(ctx, limit)
		var got protocol.AskOnceResult
		if got, err = d.askOnce(asked, q); err == nil || got.Failed != "" {
			reply.Result, err = json.Marshal(got)
		}
		cancel()
	}
	if err != nil {
		reply.Error = wireError(-32003, err)
	}
	_ = d.writeWire(ctx, c, reply)
}

// askOnce runs an executor in an empty folder of its own. An answer that came
// with a tool call is no answer.
func (d *Daemon) askOnce(ctx context.Context, q protocol.AskOnceParams) (out protocol.AskOnceResult, err error) {
	tmp, err := os.MkdirTemp("", "alex-ask-")
	if err != nil {
		return out, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if tmp, err = filepath.EvalSymlinks(tmp); err != nil {
		return out, err
	}
	grant := &protocol.WorkspaceGrant{Work: filepath.Join(tmp, "work"), Scratch: filepath.Join(tmp, "scratch")}
	for _, dir := range []string{grant.Work, grant.Scratch} {
		if err = os.Mkdir(dir, 0700); err != nil {
			return out, err
		}
	}
	alone := Daemon{cfg: DaemonConfig{NodeDir: tmp}, grant: grant}
	p := protocol.DispatchCommandParams{SessionID: domain.SessionID(domain.NewID("ses")), SkillDigest: protocol.SkillDigest(nil), Harness: q.Harness}
	env := d.executorEnv(os.Environ())
	var ad protocol.HarnessAdapter
	if _, stand := d.cfg.Adapters[q.Harness].(*adapter.FakeAdapter); stand {
		ad = adapter.NewFakeAdapter("")
	} else {
		switch q.Harness {
		case domain.HarnessCC:
			env, err = alone.managedText(&p, env)
			ad = adapter.NewClaudeAdapter("", "")
		case domain.HarnessCodex:
			env, grant, err = alone.managedCodex(ctx, p, grant.Work, env)
			ad = adapter.NewCodexAdapter("", "")
		default:
			err = say.Errorf("这种执行器不能只回答一次，请用 Claude 或 Codex")
		}
	}
	if err != nil {
		return out, err
	}
	defer func() { _ = ad.Close(context.WithoutCancel(ctx)) }()
	err = ad.StartOrResume(ctx, protocol.AdapterStartRequest{
		OneShot: true, SessionID: p.SessionID, Harness: q.Harness, Model: q.Model, Effort: q.Effort,
		PermissionMode: domain.PermPlan, Grant: grant, CWD: filepath.Join(tmp, "work"), CleanEnv: env, UserPrompt: q.Prompt,
	})
	if err != nil {
		return out, err
	}
	defer func() {
		if err != nil {
			out.Text, out.Failed = "", err.Error()
		}
	}()
	var usage replyUsage
	for {
		select {
		case <-ctx.Done():
			return out, say.Errorf("没有在时限内回答")
		case ev, ok := <-ad.Events():
			switch {
			case !ok:
				return out, say.Errorf("没回答就退出了")
			case ev.Kind == "error":
				out.Class, out.ResetsAt = ev.ErrorClass, ev.ResetsAt
				return out, say.Errorf("执行器报错：%.200s", protocol.ScrubReport(ev.ErrorMessage))
			case ev.Kind == "tool_started" || ev.Kind == "approval":
				return out, say.Errorf("没有直接回答，想用工具")
			case ev.Kind == "message":
				out.Text = strings.TrimSpace(ev.Text)
			case ev.Kind == "usage":
				out.Model = ev.Model
				out.Input, out.Cached, out.Output, out.CostUSD = usage.add(q.Harness, ev)
			case ev.Kind == "completed":
				return out, nil
			}
		}
	}
}

// An RPC returns one receipt. Keep cumulative amounts for the Hub to compare
// across turns. A per-request sum is only known when every request was priced.
type replyUsage struct {
	input, cached, output int64
	cost                  float64
	incomplete            bool
}

func (u *replyUsage) add(kind domain.HarnessKind, ev protocol.AdapterEvent) (int64, int64, int64, *float64) {
	if kind == domain.HarnessAgy {
		u.input, u.cached, u.output = ev.InputTokens, ev.CachedTokens, ev.OutputTokens
	} else {
		u.input += ev.InputTokens
		if kind != domain.HarnessPi { // Pi already includes cache writes in input
			u.input += ev.CacheWrite
		}
		u.cached += ev.CachedTokens
		u.output += ev.OutputTokens
	}
	usd, known := protocol.UsageCost(ev.CostUSD, ev.CostReported)
	if kind == domain.HarnessCC || kind == domain.HarnessAgy {
		u.cost, u.incomplete = usd, !known
	} else {
		u.cost += usd
		u.incomplete = u.incomplete || !known
	}
	if u.incomplete || math.IsInf(u.cost, 0) {
		return u.input, u.cached, u.output, nil
	}
	return u.input, u.cached, u.output, &u.cost
}
