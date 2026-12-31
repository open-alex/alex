package feishu

import (
	"fmt"
	"os"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// KnowsOwner is false until the owner's account is filled in. The HTTP
// sandbox has no real senders, so it goes without one.
func KnowsOwner(cfg domain.FeishuConfig) bool {
	return cfg.OwnerOpenID != "" || cfg.Mode == "http"
}

func FromOwner(cfg domain.FeishuConfig, sender string) bool {
	return KnowsOwner(cfg) && (cfg.OwnerOpenID == "" || sender == cfg.OwnerOpenID)
}

func Log(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "alex feishu: "+format+"\n", args...)
}

// RefusedDM lets the owner recognize their own message on the channel
// page and claim the account it came from, instead of hunting for an open_id.
type RefusedDM struct {
	SenderID string    `json:"sender_id"`
	Text     string    `json:"text"`
	At       time.Time `json:"at"`
	Via      string    `json:"-"`
}

// Via names the app behind the settings. It numbers accounts its own way,
// and lark-cli brings an app of its own.
func Via(cfg domain.FeishuConfig) string { return cfg.Mode + " " + cfg.AppID }

const OwnerHeardKey = "feishu_owner_heard"

// PlainInMD keeps words written by other people from styling a card or
// putting links in it.
func PlainInMD(s string) string {
	return EscapeInlineMD(stripFeishuInlineMarkdown(TruncatePlain(s, 40)))
}

type GroupNames struct {
	Names map[string]string
	At    time.Time
}
