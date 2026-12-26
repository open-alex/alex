package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// MaxLedgerTokens is the hard token ceiling for injecting WorkingStateLedger into a session turn.
	MaxLedgerTokens = 500
	// MaxReportTokens is the hard token ceiling for what a subtask reports to another model.
	MaxReportTokens = 4000
	// ReportHeadTokens and ReportTailTokens keep the beginning and end of large task outputs.
	ReportHeadTokens = 800
	ReportTailTokens = 800
	// MaxMessageBytes is what one message may hold, about 170,000 Chinese characters. No
	// model says that much in one go; it keeps a program that runs wild from filling the page.
	MaxMessageBytes = 512 << 10
	// MaxSpokenBytes is where Alex stops listening to a program that writes on and on. It
	// fits into a frame between a device and the Hub.
	MaxSpokenBytes = 4 << 20
)

// WorkingStateLedger captures compact, high-signal continuity state (MiniMax-inspired external ledger).
type WorkingStateLedger struct {
	MissionID      MissionID `json:"mission_id,omitempty"`
	RevisionNo     int       `json:"revision_no,omitempty"`
	Objective      string    `json:"objective"`
	MilestonesDone []string  `json:"milestones_done,omitempty"`
	ActiveTask     string    `json:"active_task,omitempty"`
	Blockers       []string  `json:"blockers,omitempty"`
	NextAction     string    `json:"next_action,omitempty"`
	KeyFiles       []string  `json:"key_files,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
	Constraints    []string  `json:"constraints,omitempty"`
	Criteria       []string  `json:"criteria,omitempty"` // what tells that it is done, see Reached
	More           string    `json:"more,omitempty"`     // how much of the last two is left out
}

const maxNamed = 10 // constraints and criteria that a turn is told

// Reached marks one of the criteria as done.
func Reached(criterion string) string { return "（已完成）" + criterion }

// EstimateTokens provides a deterministic conservative token estimate (CJK & ASCII safe).
// Roughly 1 token ~= 3.5 ASCII bytes or 1.5 CJK runes.
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	cjk := 0
	ascii := 0
	for _, r := range s {
		if r > 0x2E80 {
			cjk++
		} else {
			ascii += utf8.RuneLen(r)
		}
	}
	toks := cjk + (ascii+3)/4
	if toks == 0 && len(s) > 0 {
		return 1
	}
	return toks
}

// RenderBounded serializes the WorkingStateLedger into JSON guaranteed to stay <= MaxLedgerTokens.
// It trims historical milestones and extra file pointers first, preserving Objective, Blockers, and NextAction.
// What the owner named goes last, criteria before constraints, and it says how many are missing.
func (l WorkingStateLedger) RenderBounded() (string, int) {
	clone := WorkingStateLedger{
		MissionID:  l.MissionID,
		RevisionNo: l.RevisionNo,
		Objective:  truncateRunes(l.Objective, 450),
		ActiveTask: truncateRunes(l.ActiveTask, 200),
		NextAction: truncateRunes(l.NextAction, 240),
		LastError:  truncateRunes(l.LastError, 240),
	}
	if len(l.Blockers) > 0 {
		maxB := min(3, len(l.Blockers))
		for _, b := range l.Blockers[:maxB] {
			clone.Blockers = append(clone.Blockers, truncateRunes(b, 140))
		}
	}
	if len(l.MilestonesDone) > 0 {
		start := max(0, len(l.MilestonesDone)-4)
		for _, m := range l.MilestonesDone[start:] {
			clone.MilestonesDone = append(clone.MilestonesDone, truncateRunes(m, 100))
		}
	}
	if len(l.KeyFiles) > 0 {
		maxF := min(5, len(l.KeyFiles))
		clone.KeyFiles = append(clone.KeyFiles, l.KeyFiles[:maxF]...)
	}

	name := func(constraints, criteria, runes int) {
		clone.Constraints, clone.Criteria, clone.More = shortened(l.Constraints[:constraints], runes), shortened(l.Criteria[:criteria], runes), ""
		if n := len(l.Constraints) + len(l.Criteria) - constraints - criteria; n > 0 {
			clone.More = fmt.Sprintf("约束和完成标准还有 %d 条，用 alex_mission_status 看", n)
		}
	}
	constraints := min(maxNamed, len(l.Constraints))
	criteria := min(maxNamed-constraints, len(l.Criteria))
	name(constraints, criteria, 200)

	marshal := func(v WorkingStateLedger) (string, int) {
		b, _ := json.Marshal(v)
		s := string(b)
		return s, EstimateTokens(s)
	}

	out, toks := marshal(clone)
	for toks > MaxLedgerTokens && len(clone.MilestonesDone) > 0 {
		clone.MilestonesDone = clone.MilestonesDone[1:]
		out, toks = marshal(clone)
	}
	for toks > MaxLedgerTokens && len(clone.KeyFiles) > 0 {
		clone.KeyFiles = clone.KeyFiles[:len(clone.KeyFiles)-1]
		out, toks = marshal(clone)
	}
	for toks > MaxLedgerTokens && utf8.RuneCountInString(clone.Objective) > 120 {
		clone.Objective = truncateRunes(clone.Objective, max(120, utf8.RuneCountInString(clone.Objective)*3/4))
		out, toks = marshal(clone)
	}
	for toks > MaxLedgerTokens && len(clone.Blockers) > 1 {
		clone.Blockers = clone.Blockers[:len(clone.Blockers)-1]
		out, toks = marshal(clone)
	}
	if toks > MaxLedgerTokens {
		clone.MilestonesDone = nil
		clone.KeyFiles = nil
		clone.LastError = truncateRunes(clone.LastError, 100)
		clone.NextAction = truncateRunes(clone.NextAction, 120)
		clone.Objective = truncateRunes(clone.Objective, 120)
		out, toks = marshal(clone)
	}
	for toks > MaxLedgerTokens {
		name(constraints, criteria, 100)
		out, toks = marshal(clone)
		if criteria > 0 {
			criteria--
		} else if constraints > 0 {
			constraints--
		} else {
			break
		}
	}
	return out, toks
}

func shortened(list []string, runes int) (out []string) {
	for _, it := range list {
		out = append(out, truncateRunes(it, runes))
	}
	return out
}

// BoundTaskReport enforces the <= 4000 token ceiling on subtask outputs by keeping head+tail excerpts
// plus a transcript_ref pointer to the full artifact.
func BoundTaskReport(fullOutput string, transcriptRef string) (summary string, truncated bool, tokens int) {
	tok := EstimateTokens(fullOutput)
	if tok <= MaxReportTokens {
		return fullOutput, false, tok
	}
	head := takeHeadTokens(fullOutput, ReportHeadTokens)
	tail := takeTailTokens(fullOutput, ReportTailTokens)
	ref := transcriptRef
	if ref == "" {
		ref = "(transcript_ref_unassigned)"
	}
	summary = fmt.Sprintf(
		"%s\n\n...[truncated by Alex report bound: total ~%d tokens; full log at %s]...\n\n%s",
		head, tok, ref, tail,
	)
	toks := EstimateTokens(summary)
	if toks > MaxReportTokens {
		// Defensive secondary shrink if dense symbols inflate token count.
		summary = fmt.Sprintf("%s\n\n...[truncated %s]...\n\n%s",
			takeHeadTokens(fullOutput, 500), ref, takeTailTokens(fullOutput, 500))
		toks = EstimateTokens(summary)
	}
	return summary, true, toks
}

// ComputeHash returns a stable SHA-256 hex digest for byte-identical prefix comparison.
func ComputeHash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	if maxRunes <= 3 {
		return string(r[:maxRunes])
	}
	return string(r[:maxRunes-3]) + "..."
}

func takeHeadTokens(s string, budget int) string {
	r := []rune(s)
	low, high := 0, len(r)
	for low < high {
		mid := (low + high + 1) / 2
		if EstimateTokens(string(r[:mid])) <= budget {
			low = mid
		} else {
			high = mid - 1
		}
	}
	return strings.TrimRight(string(r[:low]), "\n\r ")
}

func takeTailTokens(s string, budget int) string {
	r := []rune(s)
	low, high := 0, len(r)
	for low < high {
		mid := (low + high + 1) / 2
		if EstimateTokens(string(r[len(r)-mid:])) <= budget {
			low = mid
		} else {
			high = mid - 1
		}
	}
	return strings.TrimLeft(string(r[len(r)-low:]), "\n\r ")
}
