package hub

import (
	"strings"

	"github.com/open-alex/alex/internal/store"
)

type knownPoint struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Text   string `json:"text"`
}

// learnMaterial is what a message is understood by. Mask before slicing, so that a
// token cannot straddle the cut. The message itself has passed the secret check.
func learnMaterial(in store.LearnSource, old []store.LearnPoint, dropped []string) map[string]any {
	known := []knownPoint{}
	for i, p := range old {
		known = append(known, knownPoint{i + 1, p.Subject, shorten(p.Text, 300)})
	}
	out := map[string]any{"date": shorten(in.At, 10), "project": store.LearnSubject("", in.Project), "conversation": store.LearnSubject(in.Title, ""), "known": known}
	if len(dropped) > 0 {
		out["dropped"] = dropped
	}
	if in.Product != "" {
		out["report"] = bothEnds(in.Body, 3000)
		return out
	}
	before := []rune(store.RedactAndBoundPreview(in.Reply, len(in.Reply)+1))
	out["before"] = string(before[max(0, len(before)-1200):])
	out["said"] = bothEnds(in.Body, 3000)
	return out
}

func pointText(p store.LearnPoint) string {
	if p.Subject == "" || p.Subject == p.Text {
		return p.Text
	}
	// The project's name stands in for a title that has not been written yet. A global
	// preference may travel outside this project. That name may not.
	if p.Kind == "preference" && p.Quote == "" {
		return p.Text
	}
	return strings.TrimSpace(p.Subject) + "：" + p.Text
}
