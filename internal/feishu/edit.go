package feishu

import "time"

// LookAgainFor is how long a message in a group is looked up again after it was
// sent.
const LookAgainFor = 10 * time.Minute
