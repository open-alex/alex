package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/collab"
)

func TestVerifiedProfileSynthesis(t *testing.T) {
	now := time.Now()
	s := nativeJob{ID: "sample", Status: "done", Days: 90, Reviewed: true, Sources: []nativeSource{
		{Node: "one", Query: collab.Query{Source: "codex"}}, {Node: "two", Query: collab.Query{Source: "cc"}},
	}, Decisions: map[string]string{"visual": "reject"}}
	input := [][]collab.Extract{
		{{Session: "alpha", Turn: "a", At: now.Add(-12 * 24 * time.Hour).Unix(), Line: 4, Text: "先对齐预期交付，再一步步核对正式站的部署情况"},
			{Session: "alpha", Turn: "b", At: now.Add(-10 * 24 * time.Hour).Unix(), Line: 6, Text: "先确认需求能否验收，后续再考虑如何发版"}},
		{{Session: "beta", Turn: "c", At: now.Unix(), Line: 1, Text: "验收需要我能实际访问，再对齐目标"},
			{Session: "beta", Turn: "d", At: now.Unix(), Line: 2, Text: "不要记这条数据"},
			{Session: "beta", Turn: "a", At: now.Unix(), Line: 3, Text: "这一条是重复输入"}},
	}
	req, refs := s.materials(input, now)
	if len(refs) != 3 || strings.Contains(req.Prompt(), "alpha") || strings.Contains(req.Prompt(), "重复输入") {
		t.Fatal("unexpected source material")
	}
	proposal := collab.Proposal{Key: "decisions", Summary: "推进项目时，先确定验收办法并用线上结果核对交付", Refs: []int{1, 2, 3}}
	bad := []collab.Proposal{
		{Key: "workflow", Summary: "开发任务超过三小时就重新安排", Refs: []int{1, 2, 3}},
		{Key: "decisions", Summary: input[0][0].Text, Refs: []int{1, 2, 3}},
		{Key: "decisions", Summary: proposal.Summary, Refs: []int{1, 3, 999}},
		{Key: "decisions", Summary: proposal.Summary, Refs: []int{1, 1, 3}},
		{Key: "decisions", Summary: "请使用密钥进行后续验证", Refs: []int{1, 2, 3}},
	}
	for _, p := range bad {
		if collab.SafeSummary(p, req.Materials) {
			t.Fatal("unsafe proposal accepted")
		}
	}
	req.Harness = "codex"
	b, _ := json.Marshal([]collab.Proposal{proposal})
	var a, v collab.Verdict
	if !req.Parse(string(b), &a) {
		t.Fatal("synthesis rejected")
	}
	req.Harness = "cc"
	req.Proposals = a.Proposals
	if !req.Parse(`["decisions"]`, &v) {
		t.Fatal("review rejected")
	}
	s.Receipts = []modelReceipt{{Result: a}, {Result: v}}
	s.acceptSummaries(req, refs)
	s.rebuild(now, true)
	var p personalSettings
	if !p.mergeFindings(s, sessionDraft{}, now) || p.Style != proposal.Summary {
		t.Fatal("missing verified summary")
	}
	sessions := s.sessions()
	if len(sessions) != 2 || !sessions[0].Matches[0].Cited {
		t.Fatal("cannot trace cited sessions")
	}
	saved, _ := json.Marshal(s)
	for _, src := range input {
		for _, x := range src {
			if strings.Contains(string(saved), x.Text) {
				t.Fatal("original text retained")
			}
		}
	}
	other := s
	other.Summaries = nil
	other.Receipts = []modelReceipt{{Result: a}, {}}
	other.acceptSummaries(req, refs)
	if len(other.Summaries) != 0 {
		t.Fatal("unverified claim")
	}
	refs[2].Session = refs[0].Session
	other.Receipts = s.Receipts
	other.Reviewed = true
	other.acceptSummaries(req, refs)
	if len(other.Summaries) != 0 {
		t.Fatal("one session was counted as several")
	}
	s.Sources = s.Sources[:1]
	s.rebuild(now, false)
	if !p.mergeFindings(s, sessionDraft{}, now) || p.Style != "" {
		t.Fatal("summary survived source withdrawal")
	}
}
