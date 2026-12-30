package feishu

import "github.com/open-alex/alex/internal/say"

// RefusalError is a sentence that was not taken in, in words meant for the owner.
type RefusalError string

func (r RefusalError) Error() string { return say.T(string(r)) }
