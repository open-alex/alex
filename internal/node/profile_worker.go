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
	"github.com/open-alex/alex/internal/collab"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

var modelLabel = regexp.MustCompile("^[A-Za-z0-9_.:/-]{1,120}$")

func (d *Daemon) serveNative(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	defer func() { <-d.dirSlots }()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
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
		reply.Error = wireError(-32602, say.Errorf("无法执行本机画像操作"))
	}
	_ = d.writeWire(ctx, c, reply)
}

func (d *Daemon) profileVerdict(ctx context.Context, q collab.VerdictRequest) collab.Verdict {
	fail := func(m string) collab.Verdict { return collab.Verdict{Harness: q.Harness, Problem: m} }
	if d.grant == nil || !slices.Contains([]string{"codex", "cc"}, q.Harness) || len(q.Materials) == 0 || len(q.Proposals) > len(collab.Topics) || len(q.ID) < 8 {
		return fail(say.T("需要已授权的独立工作区"))
	}
	for i, s := range q.Materials {
		if s.Ref != i+1 || !collab.SafeMaterial(s.Text) {
			return fail(say.T("材料不符合筛选要求"))
		}
	}
	marker := filepath.Join(d.cfg.NodeDir, "review-"+collab.ID(q.ID))
	file, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		var v collab.Verdict
		if b, e := os.ReadFile(marker); e == nil && json.Unmarshal(b, &v) == nil {
			return v
		}
		return fail(say.T("已有调用，结果待核对"))
	}
	if err != nil {
		return fail(say.T("无法保存调用记录"))
	}
	defer func() { _ = file.Close() }()
	v := d.runProfileModel(ctx, q)
	b, _ := json.Marshal(v)
	if _, err = file.Write(b); err != nil || file.Sync() != nil {
		return fail(say.T("调用回执待核对"))
	}
	return v
}

func (d *Daemon) runProfileModel(ctx context.Context, q collab.VerdictRequest) collab.Verdict {
	v := collab.Verdict{Harness: q.Harness, Problem: say.T("模型不可用或未返回可核对结果")}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	got, err := d.askOnce(ctx, protocol.AskOnceParams{Harness: domain.HarnessKind(q.Harness), Prompt: q.Prompt()})
	if modelLabel.MatchString(got.Model) {
		v.Model = got.Model
	}
	v.Input, v.Cached, v.Output = got.Input, got.Cached, got.Output
	if ctx.Err() != nil {
		v.Problem = say.T("模型超时，结果待核对")
		return v
	}
	answer := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(got.Text, "```json"), "```"))
	if err == nil && v.Model != "" && v.Model != "default" && v.Input+v.Output != 0 && q.Parse(answer, &v) {
		v.Problem = ""
	}
	return v
}
