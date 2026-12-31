package feishu

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	gast "github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/util"

	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	feishuMaxPicture = 10 << 20 // https://open.feishu.cn/document/server-docs/im-v1/image/create
	MaxFile          = 30 << 20 // https://open.feishu.cn/document/server-docs/im-v1/file/create

	mostPictures = 9
	MostFiles    = 5

	PicturesWait = 12 * time.Second // an answer waits no longer for them
	SendWait     = 3 * time.Minute
)

// MarkedIn lists what an answer marks for him, and what of it a card may show: no
// document says that a table takes pictures.
func MarkedIn(md string) (marked, shows []string) {
	tables := 0
	_ = gast.Walk(ParseGFM([]byte(md)), func(n gast.Node, entering bool) (gast.WalkStatus, error) {
		if _, ok := n.(*extast.Table); ok {
			tables += map[bool]int{true: 1, false: -1}[entering]
		}
		image, ok := n.(*gast.Image)
		if !ok || !entering {
			return gast.WalkContinue, nil
		}
		if link := string(image.Destination); DevicePath(link) != "" && !slices.Contains(marked, link) {
			marked = append(marked, link)
			if tables == 0 && len(shows) < mostPictures {
				shows = append(shows, link)
			}
		}
		return gast.WalkContinue, nil
	})
	return marked, shows
}

// DevicePath is the file a link leads to next to whoever wrote it, or "".
func DevicePath(link string) string {
	for _, scheme := range []string{"file://", "file:", "sandbox:"} {
		if rest, ok := strings.CutPrefix(link, scheme); ok {
			link = rest
			break
		}
	}
	if !OnDevice(link) {
		return ""
	}
	link = string(util.UnescapePunctuations([]byte(link)))
	if plain, err := url.PathUnescape(link); err == nil {
		return plain
	}
	return link
}

var errNotForACard = errors.New("not for a card")

func FitsACard(f protocol.TurnFileResult) error {
	kind, most := PictureKind(f.Data), 12000
	if kind == "image/gif" {
		most = 2000
	}
	size, _, _ := image.DecodeConfig(bytes.NewReader(f.Data)) // nothing for a kind it does not know
	if kind == "" || node.Private(f.Name) || f.Size > feishuMaxPicture || max(size.Width, size.Height) > most {
		return errNotForACard
	}
	return nil
}

// PictureKind tells a picture by how it begins, whatever it is called.
func PictureKind(head []byte) string {
	switch kind := http.DetectContentType(head); {
	case strings.HasPrefix(kind, "image/"):
		return kind
	case bytes.HasPrefix(head, []byte("II*\x00")) || bytes.HasPrefix(head, []byte("MM\x00*")):
		return "image/tiff"
	case len(head) > 12 && slices.Contains([]string{"ftypheic", "ftypheix", "ftypmif1"}, string(head[4:12])):
		return "image/heic"
	}
	return ""
}

var (
	ErrHasIt = RefusalError(say.Later("已经发过了，就在这条对话里"))
	ErrKey   = errors.New("may hold a key")
)
