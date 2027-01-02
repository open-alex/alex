package protocol

import "github.com/open-alex/alex/internal/domain"

// MethodAskOnce puts one question to an executor on the device. It gets no
// tools, no project and no memory, and nothing of it is kept.
const MethodAskOnce = "hub.ask_once"

type AskOnceParams struct {
	Harness domain.HarnessKind `json:"harness"`
	Model   string             `json:"model,omitempty"`
	Effort  string             `json:"effort,omitempty"`
	Prompt  string             `json:"prompt"`
	// Seconds is for what takes longer than sorting a sentence, such as writing one.
	Seconds int `json:"seconds,omitempty"`
	// For is what the question is about, as it is put on record. The device only tells it again.
	For domain.SessionID `json:"for,omitempty"`
}

type AskOnceResult struct {
	Text    string   `json:"text"`
	Model   string   `json:"model,omitempty"`
	Input   int64    `json:"input_tokens"`
	Cached  int64    `json:"cached_input_tokens"`
	Output  int64    `json:"output_tokens"`
	CostUSD *float64 `json:"cost_usd,omitempty"` // nil when no complete price was reported
	// Failed is why there is no answer. The question was put all the same, so the
	// tokens above are spent as far as the executor told.
	Failed string `json:"failed,omitempty"`
	// Class and ResetsAt sort that reason as for a turn, see AdapterEvent.
	Class    domain.ErrorClass `json:"class,omitempty"`
	ResetsAt int64             `json:"resets_at,omitempty"`
}
