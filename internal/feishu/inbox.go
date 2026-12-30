package feishu

import "github.com/open-alex/alex/internal/say"

var (
	NeverStarted  = say.Later("Alex 刚才重启，这条没处理完。请再发一次。")
	ResultUnknown = say.Later("没做完就断了，执行结果未确认，不会自动重做。先核对做到了哪一步，要接着做就说「继续」。")
)
