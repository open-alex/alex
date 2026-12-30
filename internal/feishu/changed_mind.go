package feishu

import "time"

const (
	// ChangedMindBy settles a request that nobody pressed a button for: the owner
	// said something else in its place.
	ChangedMindBy = "changed_mind"
	// The words are kept by the time this is asked, so it may take a moment longer
	// than what a sentence waits for on its way.
	MindPatience = 3 * time.Second
)
