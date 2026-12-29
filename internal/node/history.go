package node

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
	not   []int       // conversations that the reader found to be somebody else's
	given map[int]int // sentences on each page that was handed out
}

func (w *pastWords) answer(ctx context.Context, d *Daemon, r protocol.MCPProxyRequest, days int) protocol.MCPProxyResponse {
	var q struct {
		Page, Around int
		List         bool
		Not          []int
	}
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
	not, given := w.not, maps.Clone(w.given)
	if q.Not != nil && !slices.Equal(q.Not, not) {
		not, given = q.Not, nil // the pages are others now
	}
	text, seen := w.found.Page(q.Page, not)
	switch {
	case q.Around > 0:
		text = w.found.Around(ctx, q.Around)
	case q.List:
		text, _ = w.found.List(q.Page)
	default:
		if given == nil {
			given = map[int]int{}
		}
		if n := max(1, q.Page); n <= seen.Pages {
			given[n] = seen.Lines
		}
		text += "\n" + unseen(seen.Pages, given)
	}
	seen.Lines = 0
	for _, n := range given {
		seen.Lines += n
	}
	// The owner may have changed his mind since. Nothing is handed out before the
	// Hub has said that he still agrees, and it hears only how much there was.
	counts, _ := json.Marshal(seen)
	answer := d.forwardMCP(ctx, protocol.MCPProxyRequest{SessionID: r.SessionID, ToolName: r.ToolName, Arguments: counts})
	if answer.Allowed {
		w.not, w.given = not, given
		answer.Result, _ = json.Marshal(text)
	}
	return answer
}

// unseen reminds a reader of the pages it has not asked for.
func unseen(pages int, given map[int]int) string {
	var left []string
	for n := 1; n <= pages; n++ {
		if _, ok := given[n]; !ok {
			left = append(left, strconv.Itoa(n))
		}
	}
	if len(left) == 0 {
		return "每一页都看过了。"
	}
	return "还没看的页：" + strings.Join(left, "、") + "。"
}
