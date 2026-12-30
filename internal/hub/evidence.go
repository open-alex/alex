package hub

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/store"
)

const (
	// evidencePatience is all that a search waits for the classifier. How long the
	// passages are matters little to the local 8B model: eight of them took it about
	// a second more than the shortest question.
	evidencePatience = 2 * time.Second
	mostPassages     = 8
	evidenceKey      = "evidence" // in classifierState.slow
)

// judgeEvidence has the classifier tell which of the passages found answer the query.
// It is given what the search may show to whoever asks, and nothing leaves this
// machine: notes go to no other address, whatever sorts the sentences. A search does
// not need it. After a late answer the next ones do not wait for a minute.
func judgeEvidence(h *Hub) sag2.EvidenceJudge {
	return func(ctx context.Context, query string, hits []sag2.SearchHit) (map[int]float64, error) {
		if len(hits) < 2 {
			return nil, nil
		}
		c := readClassifier(ctx, h)
		c.Candidates = slices.DeleteFunc(c.Candidates, func(one ClassifierCandidate) bool { return one.Endpoint == "" || !onThisDevice(one) })
		if !c.On || len(c.Candidates) == 0 {
			return nil, nil
		}
		if h.classifier.rests(evidenceKey, h.now()) {
			return nil, errors.New("the classifier was too slow a moment ago")
		}
		var found []decide.Passage
		for _, hit := range hits[:min(len(hits), mostPassages)] {
			found = append(found, decide.Passage{Title: passageWords(hit.Title, 60), Heading: passageWords(hit.Heading, 60), Text: passageWords(hit.Snippet, 240)})
		}
		within, cancel := context.WithTimeout(ctx, evidencePatience)
		defer cancel()
		v, err := choose(within, h, c, decide.Evidence(passageWords(query, 200), found))
		if err != nil {
			if within.Err() != nil && ctx.Err() == nil {
				h.classifier.rest(evidenceKey, h.now())
			}
			return nil, err
		}
		return decide.Answering(v.Answer), nil
	}
}

func passageWords(text string, most int) string {
	return shorten(strings.Join(strings.Fields(store.RedactAndBoundPreview(text, 1600)), " "), most)
}
