package feishu

import (
	"time"

	"github.com/open-alex/alex/internal/say"
)

// Patience is how long a picture waits for the words that go with it.
// Leaving the album and typing a short question on a phone takes about that
// long, and without the question nobody can tell what the picture is for.
const Patience = 10 * time.Second

// OnlyParts is what the model hears when nothing was said about a picture.
var OnlyParts = say.Later("请查看随消息提交的附件。")

// CannotRead says so when a message is of a kind that nothing can be made of.
func CannotRead(kind string) string {
	switch kind {
	case "", "text", "post", "image", "file", "interactive":
		return ""
	case "audio":
		return say.T("我还听不了语音，这句没有办。请打字说一遍。")
	case "media":
		return say.T("我还看不了视频，这条没有办。请用文字、图片或文件发给我。")
	}
	return say.T("这种消息我还看不了，这条没有办。请用文字、图片或文件发给我。")
}
