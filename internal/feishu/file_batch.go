package feishu

import "time"

// File grouping has an absolute limit from the first upload. Files queued
// through an outage cannot become a fresh batch when they arrive together.
const FileWindow = time.Minute

func WithinFileWindow(first, next time.Time) bool {
	return !first.IsZero() && !next.Before(first) && next.Sub(first) < FileWindow
}

// Persist only timing, never file names, content, URLs or old words. The
// existing inbound row identifies the verified owner, bot, DM and topic.
type FileIssue struct {
	Sent   time.Time `json:"sent"`
	Failed time.Time `json:"failed"`
}
