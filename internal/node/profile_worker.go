package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/collab"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

var modelLabel = regexp.MustCompile("^[A-Za-z0-9_.:/-]{1,120}$")

func (d *Daemon) serveNative(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	defer func() { <-d.dirSlots }()
	ctx, cancel := context.WithTimeout(ctx, 110*time.Second)
	defer cancel()
	reply := protocol.WireMessage{ID: msg.ID}
	switch msg.Method {
	case collab.Method:
		var q collab.Query
		if json.Unmarshal(msg.Params, &q) == nil {
			path, err := collab.Location(q.Source)
			if err == nil {
				inventory := collab.Read(ctx, path, d.cfg.NodeDir, q, time.Now())
				reply.Result, _ = json.Marshal(inventory)
			}
		}
	case collab.ModelMethod:
		var q collab.VerdictRequest
		if json.Unmarshal(msg.Params, &q) == nil {
			v := d.profileVerdict(ctx, q)
			reply.Result, _ = json.Marshal(v)
		}
	}
	if reply.Result == nil {
		reply.Error = &protocol.WireError{Code: -32602, Message: "无法执行本机画像操作"}
	}
	_ = d.writeWire(ctx, c, reply)
}

func (d *Daemon) profileVerdict(ctx context.Context, q collab.VerdictRequest) collab.Verdict {
	fail := func(m string) collab.Verdict { return collab.Verdict{Harness: q.Harness, Problem: m} }
	if d.grant == nil || !slices.Contains([]string{"codex", "cc"}, q.Harness) || len(q.Stats) == 0 || len(q.Stats) > len(collab.Topics) || len(q.ID) < 8 {
		return fail("需要已授权的独立工作区")
	}
	for _, s := range q.Stats {
		if _, ok := collab.Lookup(s.Key); !ok || s.Support < 0 || s.Against < 0 || s.Sessions < 0 || s.Days < 0 {
			return fail("统计项无效")
		}
	}
	marker := filepath.Join(d.cfg.NodeDir, "review-"+collab.ID(q.ID))
	file, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		var v collab.Verdict
		if b, e := os.ReadFile(marker); e == nil && json.Unmarshal(b, &v) == nil {
			return v
		}
		return fail("已有调用，结果待核对")
	}
	if err != nil {
		return fail("无法保存调用记录")
	}
	defer func() { _ = file.Close() }()
	v := d.runProfileModel(ctx, q)
	b, _ := json.Marshal(v)
	if _, err = file.Write(b); err != nil || file.Sync() != nil {
		return fail("调用回执待核对")
	}
	return v
}

func (d *Daemon) runProfileModel(ctx context.Context, q collab.VerdictRequest) collab.Verdict {
	v := collab.Verdict{Harness: q.Harness, Problem: "模型不可用或未返回可核对结果"}
	if d.grant == nil {
		return v
	}
	tmp, e := os.MkdirTemp("", "alex-review-")
	if e != nil {
		return v
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	tmp, e = filepath.EvalSymlinks(tmp)
	if e != nil {
		return v
	}
	cwd := filepath.Join(tmp, "work")
	scratch := filepath.Join(tmp, "scratch")
	if os.Mkdir(cwd, 0700) != nil || os.Mkdir(scratch, 0700) != nil {
		return v
	}
	worker := Daemon{cfg: DaemonConfig{NodeDir: tmp}, grant: &protocol.WorkspaceGrant{Work: cwd, Scratch: scratch}}
	p := protocol.DispatchCommandParams{SessionID: domain.SessionID(domain.NewID("ses")), SkillDigest: protocol.SkillDigest(nil), Harness: domain.HarnessKind(q.Harness)}
	env := BuildCleanEnv(os.Environ(), nil)
	var ad protocol.HarnessAdapter
	grant := worker.grant
	switch q.Harness {
	case "cc":
		env, e = worker.managedText(&p, env)
		ad = adapter.NewClaudeAdapter("", "")
	case "codex":
		env, grant, e = worker.managedCodex(p, cwd, env)
		ad = adapter.NewCodexAdapter("", "")
	default:
		return v
	}
	if e != nil {
		return v
	}
	ctx, cancel := context.WithTimeout(ctx, 95*time.Second)
	defer cancel()
	defer func() { _ = ad.Close(context.WithoutCancel(ctx)) }()
	if ad.StartOrResume(ctx, protocol.AdapterStartRequest{ProfileReview: true, SessionID: p.SessionID, Harness: p.Harness, PermissionMode: domain.PermPlan, Grant: grant, CWD: cwd, CleanEnv: env, UserPrompt: collab.Prompt(q.Stats)}) != nil {
		return v
	}
	var answer string
	for {
		select {
		case <-ctx.Done():
			v.Problem = "模型超时，结果待核对"
			return v
		case ev, ok := <-ad.Events():
			if !ok {
				return v
			}
			switch ev.Kind {
			case "error", "tool_started", "approval":
				return v
			case "message":
				answer = ev.Text
			case "usage":
				if modelLabel.MatchString(ev.Model) {
					v.Model = ev.Model
				}
				v.Input += ev.InputTokens
				v.Cached += ev.CachedTokens
				v.Output += ev.OutputTokens
			case "completed":
				answer = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(answer), "```json"), "```"))
				var list []string
				if v.Model == "" || v.Model == "default" || v.Input+v.Output == 0 || json.Unmarshal([]byte(answer), &list) != nil || list == nil {
					return v
				}
				for _, key := range list {
					if !slices.ContainsFunc(q.Stats, func(s collab.Stat) bool { return s.Key == key }) {
						return v
					}
				}
				v.Accepted = list
				v.Problem = ""
				return v
			}
		}
	}
}
