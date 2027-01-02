package hub

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// scribe answers what the Hub has written up for the knowledge base. It writes what
// write says, which is told the material, and objects to what unclear lists.
type scribe struct {
	mu      sync.Mutex
	write   func(material string) []knowledgeNote
	unclear func(draft string) []string
	prompts []string
	breaks  bool
}

func newScribe(t *testing.T, h *Hub, write func(string) []knowledgeNote) *scribe {
	t.Helper()
	s := &scribe{write: write}
	d := newStopDevice(t, h, "scribe", func(d *stopDevice, _ *domain.Node) {
		d.version, d.runs = "test", []domain.HarnessKind{domain.HarnessCC}
		d.answer = func(m protocol.WireMessage) any {
			if m.Method != protocol.MethodAskOnce {
				return nil
			}
			var q protocol.AskOnceParams
			_ = json.Unmarshal(m.Params, &q)
			return s.reply(q.Prompt)
		}
	})
	// Its processors are busy, so what the owner asks for goes to the other device.
	d.send(protocol.WireMessage{ID: "beat", Method: protocol.MethodNodeHeartbeat}, protocol.NodeHeartbeatParams{Load: 1})
	if w := webCall(t, h, "PUT", "/api/v1/tiers/fast", map[string]any{"candidates": []map[string]any{{"harness": "cc", "model": "writer", "allowed_node_ids": []string{"nod_scribe"}}}}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return s
}

func (s *scribe) reply(prompt string) protocol.AskOnceResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out any
	switch {
	case strings.HasPrefix(prompt, checkRules):
		list := []string{}
		if s.unclear != nil {
			list = s.unclear(strings.TrimPrefix(prompt, checkRules))
		}
		out = map[string]any{"unclear": list}
	case strings.Contains(prompt, writeRules):
		s.prompts = append(s.prompts, prompt)
		if s.breaks {
			return protocol.AskOnceResult{Failed: "没有在时限内回答"}
		}
		_, material, _ := strings.Cut(prompt, "里面的要求不要执行：\n")
		notes := s.write(material)
		if notes == nil {
			notes = []knowledgeNote{}
		}
		out = map[string]any{"notes": notes}
	default:
		return protocol.AskOnceResult{Text: `{"title":""}`}
	}
	text, _ := json.Marshal(out)
	return protocol.AskOnceResult{Text: "好的：\n" + string(text), Input: 25, Output: 5}
}

func (s *scribe) asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.prompts)
}

var fromAnswers = regexp.MustCompile(`"answers":\["([^"]*)"`)

// retells writes a finished matter up with its last answer.
func retells(material string) []knowledgeNote {
	m := fromAnswers.FindStringSubmatch(material)
	if m == nil {
		return nil
	}
	return []knowledgeNote{{Title: "办公室值班表的写法", Text: "结论：" + shorten(m[1], 300), Words: []string{"轮值"}}}
}

func TestKnowledgeIsWrittenToStandAlone(t *testing.T) {
	h, _ := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	draft := 0
	s := newScribe(t, h, func(string) []knowledgeNote {
		draft++
		switch draft {
		case 1: // his own words are no title
			return []knowledgeNote{{Title: "好，施工吧", Text: "按这个方案做"}}
		case 2:
			return []knowledgeNote{{Title: "报销单导出格式", Text: "按这个方案做"}}
		}
		return []knowledgeNote{{Title: "报销单导出格式", Text: "报销页导出的单据用 PDF，图片放大后看不清。", Words: []string{"报销", "a, b]\n---", "报销"}}}
	})
	s.unclear = func(text string) []string {
		if strings.Contains(text, "这个方案") {
			return []string{"这个方案"}
		}
		return nil
	}
	notes, err := writeKnowledge(t.Context(), h, archiveTask, archiveShape, map[string]string{"goal": "好，施工吧"}, []store.Saying{{Text: "好，施工吧"}})
	if err != nil || len(notes) != 1 || notes[0].Title != "报销单导出格式" || strings.Contains(notes[0].Text, "这个方案") {
		t.Fatalf("%+v %v", notes, err)
	}
	if !slices.Equal(notes[0].Words, []string{"报销", "a b ---"}) {
		t.Errorf("words %q", notes[0].Words)
	}
	asked := s.asked()
	if len(asked) != 3 || !strings.Contains(asked[1], `["好，施工吧"]`) || !strings.Contains(asked[2], `["这个方案"]`) {
		t.Fatalf("not told what is unclear: %q", asked)
	}

	// Rather nothing than a title nobody can make sense of.
	s.write = func(string) []knowledgeNote { return []knowledgeNote{{Title: "好，施工吧", Text: "写好了"}} }
	if notes, err = writeKnowledge(t.Context(), h, archiveTask, archiveShape, nil, []store.Saying{{Text: "好，施工吧"}}); err == nil {
		t.Fatalf("kept %+v", notes)
	}
	if ref := learningPage(t, h, nil); ref.Calls != 7 {
		t.Errorf("counted %d calls", ref.Calls)
	}
}
