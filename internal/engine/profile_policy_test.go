package engine

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestProfileAnalysisRequiresNewRemoteEvidence(t *testing.T) {
	t.Parallel()
	first := domain.SourceProfileSnapshot{Fetched: true, OK: true, RevisionKey: strings.Repeat("1", 40), DefaultBranch: "main"}
	delta := first
	delta.RevisionKey = strings.Repeat("2", 40)
	delta.StructuralDrift = true
	delta.DiffFilesChanged = 2
	delta.DiffCommitsCount = 1
	delta.DiffStatSummary = "go.mod | +1"
	small, bad, local, missing, wrong := delta, delta, delta, delta, delta
	small.StructuralDrift = false
	bad.FetchError = "failed"
	local.Fetched = false
	missing.DiffStatSummary = ""
	wrong.DefaultBranch = "other"
	repo := domain.Repository{VCSType: "git", DefaultBranch: "main"}
	old := first.RevisionKey
	for _, tc := range []struct {
		name, seen, base, mode string
		snap                   domain.SourceProfileSnapshot
		want                   string
	}{
		{"invalid base", old, "HEAD", "deep", delta, "missing_delta"},
		{"unchanged after forced fetch", old, old, "deep", first, "already_analyzed"},
		{"initial", "", "", "auto", first, ""},
		{"already verified", old, old, "deep", first, "already_analyzed"},
		{"unchanged draft", old, "", "auto", first, "no_new_push"},
		{"structural changes", old, old, "auto", delta, ""},
		{"repeated structural changes", delta.RevisionKey, old, "auto", delta, "no_new_push"},
		{"new small change", old, old, "auto", small, "facts_only"},
		{"failed fetch", old, old, "auto", bad, "remote_unverified"},
		{"local HEAD", old, old, "deep", local, "remote_unverified"},
		{"lost baseline", old, old, "auto", missing, "missing_delta"},
		{"other branch", old, old, "auto", wrong, "branch_mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := profileAnalysis(repo, tc.seen, tc.base, tc.snap, tc.mode); got != tc.want {
				t.Fatalf("have %q want %q", got, tc.want)
			}
		})
	}
	repo.DeepProfileRevision = old
	for _, prompt := range []string{buildDeepProfileStep1Prompt(repo, delta), buildDeepProfileStep2Prompt(repo, delta)} {
		if !strings.Contains(prompt, delta.DiffStatSummary) || !strings.Contains(prompt, old+".."+delta.RevisionKey) || strings.Contains(prompt, "Required Deliverables") {
			t.Fatal("unexpected full profile request", prompt)
		}
	}
}
