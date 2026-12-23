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
}

type AskOnceResult struct {
	Text   string `json:"text"`
	Model  string `json:"model,omitempty"`
	Input  int64  `json:"input_tokens"`
	Cached int64  `json:"cached_input_tokens"`
	Output int64  `json:"output_tokens"`
}
