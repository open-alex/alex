package feishu

import "github.com/open-alex/alex/internal/say"

// ErrCardLost is for a card whose sentence cannot be found. The latest one of the
// conversation may be another, and doing that again may do harm.
var ErrCardLost = RefusalError(say.Later("找不到这张卡片是哪句话的，可能已经撤回或挪走了。要做就再说一次。"))
