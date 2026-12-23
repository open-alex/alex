package hub

import (
	"context"
	"encoding/json"

	"slices"
	"sort"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/collab"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// Keep the lookup from anonymous model references to source locations in the
// Hub. The only long-lived result is a checked paraphrase with its citations.
func (s nativeJob) materials(extracts [][]collab.Extract, now time.Time) (collab.VerdictRequest, []collab.Evidence) {
	var req collab.VerdictRequest
	var refs []collab.Evidence
	sessions := map[string]int{}
	seen := map[string]bool{}
	for k, d := range s.Decisions {
		if d != "" {
			req.Excluded = append(req.Excluded, k)
		}
	}
	for _, f := range s.Findings {
		if f.Conflict {
			req.Excluded = append(req.Excluded, f.Key)
		}
	}
	sort.Strings(req.Excluded)
	for i, rows := range extracts {
		if s.Sources[i].Inventory.Problem != "" {
			continue
		}
		for _, x := range rows {
			if seen[x.Turn] || x.Turn == "" || x.Session == "" || x.Line <= 0 || !collab.SafeMaterial(x.Text) || store.RedactAndBoundPreview(x.Text, len(x.Text)) != x.Text {
				continue
			}
			seen[x.Turn] = true
			if sessions[x.Session] == 0 {
				sessions[x.Session] = len(sessions) + 1
			}
			req.Materials = append(req.Materials, collab.Material{Ref: len(refs) + 1, Session: sessions[x.Session], AgeDays: int((now.Unix() - x.At) / 86400), Text: x.Text})
			refs = append(refs, collab.Evidence{Session: x.Session, Turn: x.Turn, Scope: s.Sources[i].key(), Line: x.Line, At: x.At})
		}
	}
	return req, refs
}

func (s *nativeJob) synthesize(ctx context.Context, h *Hub, extracts [][]collab.Extract) {
	req, refs := s.materials(extracts, h.now())
	s.MaterialCount = len(refs)
	old := s.Receipts
	s.Receipts = nil
	s.Reviewed = false
	b, _ := json.Marshal(req)
	digest := domain.ComputeHash(collab.ReaderVersion, string(b))
	if len(refs) == 0 {
		s.Status = "partial"
		return
	}
	h.profileProgress(ctx, *s, say.T("已从各个来源去重筛选出 %d 条本人输入，正在由 Codex 归纳。仅保留摘要和来源位置。", len(refs)))
	for i, r := range s.Reviewers {
		if ctx.Err() != nil {
			return
		}
		req.Harness = r.Harness
		var receipt modelReceipt
		if !s.Fresh && digest == s.Digest && len(old) == 2 && old[0].nativeReviewer == s.Reviewers[0] && old[1].nativeReviewer == s.Reviewers[1] && old[i].Result.Problem == "" {
			receipt = old[i]
			receipt.Reused = true
		} else {
			receipt = h.judgeNative(ctx, s.ID, r, req)
		}
		if i == 0 {
			var valid []collab.Proposal
			for _, p := range receipt.Result.Proposals {
				if collab.SafeSummary(p, req.Materials) && !slices.Contains(req.Excluded, p.Key) && store.RedactAndBoundPreview(p.Summary, len(p.Summary)) == p.Summary {
					valid = append(valid, p)
				}
			}
			receipt.Result.Proposals = valid
			req.Proposals = valid
		}
		s.Receipts = append(s.Receipts, receipt)
		if receipt.Result.Problem != "" {
			break
		}
		if i == 0 {
			if len(req.Proposals) == 0 {
				break
			}
			h.native.Lock()
			if h.native.active == s.ID {
				_ = h.saveNative(ctx, *s)
				h.profileProgress(ctx, *s, say.T("Codex 提交了 %d 项摘要，正在由 Claude Code 对照来源复核。", len(req.Proposals)))
			}
			h.native.Unlock()
		}
	}
	s.Digest = digest
	if len(s.Receipts) == 2 {
		a, b := s.Receipts[0], s.Receipts[1]
		s.Reviewed = a.Node != b.Node && a.Result.Problem == "" && b.Result.Problem == "" && a.Result.Model != "" && b.Result.Model != "" && !strings.EqualFold(a.Result.Model, b.Result.Model)
	}
	if !s.Reviewed {
		return
	}
	s.acceptSummaries(req, refs)
}

func (s *nativeJob) acceptSummaries(req collab.VerdictRequest, refs []collab.Evidence) {
	var checked []collab.Finding
	for _, p := range req.Proposals {
		if !s.agree(p.Key) || !collab.SafeSummary(p, req.Materials) || len(req.Materials) != len(refs) || slices.Contains(req.Excluded, p.Key) {
			continue
		}
		t, _ := collab.Lookup(p.Key)
		f := collab.Finding{Key: p.Key, Label: p.Summary, Kind: t.Kind, Grade: "长期偏好", First: 1 << 62}
		sessions := map[string]bool{}
		for _, id := range p.Refs {
			e := refs[id-1]
			e.Topic = p.Key
			f.Samples = append(f.Samples, e)
			if !slices.Contains(f.Sources, e.Scope) {
				f.Sources = append(f.Sources, e.Scope)
			}
			sessions[e.Session] = true
			f.Last = max(f.Last, e.At)
			f.First = min(f.First, e.At)
		}
		f.Sessions = len(sessions)
		f.Support = len(f.Samples)
		if f.Sessions < 2 {
			continue
		}
		if f.Kind == "关注" || f.Kind == "工具" {
			f.Grade = "近期关注"
		} else if f.Support < 3 || f.Last-f.First < 7*86400 {
			continue
		}
		checked = append(checked, f)
	}
	if len(checked) == 0 {
		s.Reviewed = false
		return
	}
	for _, f := range s.Summaries {
		if s.Decisions[f.Key] == "pin" {
			checked = append(checked, f)
		}
	}
	s.Summaries = checked
}

func (s *nativeJob) applySummaries(now time.Time) {
	if len(s.Summaries) == 0 {
		return
	}
	cutoff := now.Add(-time.Duration(s.Days) * 24 * time.Hour).Unix()
	s.Summaries = slices.DeleteFunc(s.Summaries, func(f collab.Finding) bool {
		return f.Last < cutoff || s.Decisions[f.Key] == "forget" || slices.ContainsFunc(f.Sources, func(key string) bool {
			return !slices.ContainsFunc(s.Sources, func(src nativeSource) bool { return src.key() == key })
		})
	})
	var out []collab.Finding
	for _, f := range s.Summaries {
		if !slices.ContainsFunc(s.Findings, func(old collab.Finding) bool { return old.Key == f.Key && old.Conflict }) {
			out = append(out, f)
		}
	}
	for _, f := range s.Findings {
		if !slices.ContainsFunc(out, func(v collab.Finding) bool { return v.Key == f.Key }) {
			out = append(out, f)
		}
	}
	s.Findings = out
}

func (s nativeJob) isSummary(key string) bool {
	return slices.ContainsFunc(s.Summaries, func(f collab.Finding) bool { return f.Key == key })
}
