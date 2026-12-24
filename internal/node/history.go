package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/history"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// Codex gives up on a tool after a minute. What was not reached by then is said.
const readingLimit = 45 * time.Second

// apart puts a turn into empty folders of its own, whatever the device lets
// other turns touch. This process reads the history, the executor never does.
func (d *Daemon) apart(p *protocol.DispatchCommandParams) (*Daemon, error) {
	base, err := filepath.EvalSymlinks(d.cfg.NodeDir)
	if err == nil {
		base, err = filepath.Abs(filepath.Join(base, "apart", domain.ComputeHash(string(p.SessionID))[:24]))
	}
	if err != nil {
		return nil, err
	}
	grant := &protocol.WorkspaceGrant{Work: filepath.Join(base, "work"), Scratch: filepath.Join(base, "scratch")}
	for _, dir := range []string{grant.Work, grant.Scratch} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	p.CWD, p.ScopeRoots, p.ObserveRepo, p.WorktreeMode = grant.Work, []string{grant.Work}, "", ""
	p.Skills, p.SkillDigest = nil, ""
	if p.Harness != domain.HarnessFake {
		p.SkillDigest = protocol.SkillDigest(nil)
	}
	return &Daemon{cfg: DaemonConfig{NodeDir: d.cfg.NodeDir}, grant: grant}, nil
}

// pastWords is what the owner said on this device, read once for a turn, so that
// a sentence keeps its number.
type pastWords struct {
	mu    sync.Mutex
	read  bool
	found history.Found
	seen  history.Seen
}

func (w *pastWords) answer(ctx context.Context, d *Daemon, r protocol.MCPProxyRequest, days int) protocol.MCPProxyResponse {
	var q struct{ Page, Around int }
	if days <= 0 || json.Unmarshal(r.Arguments, &q) != nil {
		return protocol.MCPProxyResponse{Reason: say.T("请求无效")}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.read {
		reading, cancel := context.WithTimeout(ctx, readingLimit)
		w.found = history.Read(reading, time.Now().AddDate(0, 0, -days))
		cancel()
		w.read = ctx.Err() == nil
	}
	text, seen := w.found.Page(q.Page)
	if q.Around > 0 {
		text = w.found.Around(ctx, q.Around)
	} else if seen.Lines >= w.seen.Lines {
		w.seen = seen
	}
	// The owner may have changed his mind since. Nothing is handed out before the
	// Hub has said that he still agrees, and it hears only how much there was.
	counts, _ := json.Marshal(w.seen)
	answer := d.forwardMCP(ctx, protocol.MCPProxyRequest{SessionID: r.SessionID, ToolName: r.ToolName, Arguments: counts})
	if answer.Allowed {
		answer.Result, _ = json.Marshal(text)
	}
	return answer
}
