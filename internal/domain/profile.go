package domain

import "time"

// ProfileContent is everything of a profile that has versions. What it knows
// and may use (Tools, Repos, Docs) is kept on its Agent, how it talks and
// behaves (Style, Skills) on its Persona, so two profiles can share either.
type ProfileContent struct {
	Name        string        `json:"name"`
	Solves      string        `json:"solves"`
	NotFor      string        `json:"not_for"`
	Style       string        `json:"style"`
	Skills      []string      `json:"skills"`
	Tools       []ProfileTool `json:"tools"`
	Repos       []ProfileItem `json:"repos"`
	Docs        []ProfileItem `json:"docs"`
	CodeDetails bool          `json:"code_details"`
	WaitMinutes int           `json:"wait_minutes"`
	Devices     []ProfileItem `json:"devices"`
	Models      []ModelRef    `json:"models"`
}

// ProfileTool is one tool of a connected service as it was when the owner
// picked it. Changes is his word: true unless he said it only looks things up.
type ProfileTool struct {
	Service string `json:"service"`
	Tool    string `json:"tool"`
	Digest  string `json:"digest"`
	Changes bool   `json:"changes"`
}

// ProfileItem keeps the name next to the ID, so a picked thing that is gone
// can still be told apart.
type ProfileItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type ModelRef struct {
	Harness string `json:"harness"`
	Model   string `json:"model"`
}

// ProfileBot is the Feishu application of a profile. Secret names the entry in
// the vault, never the value.
type ProfileBot struct {
	AppID  string
	Brand  string
	Owner  string
	Secret string
}

type Profile struct {
	ProfileContent
	ID        string
	AgentID   AgentID
	PersonaID PersonaID
	Bot       ProfileBot
	Enabled   bool
	Revision  int64
	UpdatedAt time.Time
}

// ProfileVersion also says with whom the profile shared either half then, and
// with whom it would if the owner went back to it now.
type ProfileVersion struct {
	ProfileContent
	Revision        int64         `json:"revision"`
	At              time.Time     `json:"at"`
	StyleWith       []ProfileItem `json:"style_with"`
	SourcesWith     []ProfileItem `json:"sources_with"`
	BackStyleWith   []ProfileItem `json:"back_style_with"`
	BackSourcesWith []ProfileItem `json:"back_sources_with"`
}
