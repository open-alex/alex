package domain

// NoticePreferences only controls proactive cards. A reply, a scheduled
// report or something the owner asked to hear about keeps its own destination.
type NoticePreferences struct {
	RemindAgain bool        `json:"remind_again,omitempty"`
	Muted       []string    `json:"muted,omitempty"`
	Quiet       *QuietHours `json:"quiet,omitempty"`
}

type QuietHours struct {
	Enabled bool `json:"enabled"`
	NoticeHours
	Zone    string       `json:"zone,omitempty"`    // empty follows the Hub
	Weekend *NoticeHours `json:"weekend,omitempty"` // nights starting on Friday or Saturday
}

type NoticeHours struct {
	Start string `json:"start"`
	End   string `json:"end"`
}
