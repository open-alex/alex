package protocol

import (
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// MethodAnswerOutsider has an executor on the device answer somebody who is not
// the owner, or him in front of others. It never goes through MethodDispatchCommand:
// what is dispatched runs in the owner's own environment, whatever is wrong with it.
const MethodAnswerOutsider = "hub.answer_outsider"

// MethodLeaveOutsider ends what runs for a conversation, and with Close takes
// away all that the device kept of it.
const MethodLeaveOutsider = "hub.leave_outsider"

// MethodHisLogins asks which of some addresses the owner signs in to an executor
// of the device with. The device compares, so the Hub never gets to know what his
// address is, and a login that changed counts from the next question on. An error
// means that it cannot be told.
const MethodHisLogins = "hub.his_logins"

type HisLoginsParams struct {
	Addresses []string `json:"addresses"`
}

type HisLoginsResult struct {
	His []bool `json:"his"` // for each of the addresses
}

// OutsiderParams is one question. Sent again with the same CommandID it gets the
// answer that is being worked on or was given already. Of Turn only who is asked
// what counts; where it works and what it may do comes from Asked alone.
type OutsiderParams struct {
	Asked Asked                 `json:"asked"`
	Turn  DispatchCommandParams `json:"turn"`
	// Before is what was said so far, for an executor that cannot go on with a
	// conversation of its own.
	Before string        `json:"before,omitempty"`
	Limit  time.Duration `json:"limit"`
}

type OutsiderResult struct {
	Text    string   `json:"text"`
	Ref     string   `json:"ref,omitempty"` // what the executor calls the conversation
	Model   string   `json:"model,omitempty"`
	Input   int64    `json:"input_tokens"`
	Cached  int64    `json:"cached_input_tokens"`
	Output  int64    `json:"output_tokens"`
	CostUSD *float64 `json:"cost_usd,omitempty"` // nil if unknown. Claude reports the session total.
	// Failed is why there is no answer. It is for the owner and never for the group.
	Failed string            `json:"failed,omitempty"`
	Class  domain.ErrorClass `json:"class,omitempty"`
	Resets int64             `json:"resets_at,omitempty"` // when its quota is back, if it said so and it is for all models
}

type LeaveOutsiderParams struct {
	ThreadID domain.ThreadID `json:"thread_id"`
	Close    bool            `json:"close,omitempty"`
}
