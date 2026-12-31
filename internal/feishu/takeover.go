package feishu

import "github.com/open-alex/alex/internal/domain"

// Unclear is how a step ends whose turn broke off before the executor told its
// result. It may have been done, in part or in full.
const Unclear = string(domain.SessionOutcomeUnknown)
