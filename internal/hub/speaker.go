package hub

import (
	"context"
	"net/http"
	"strings"
)

// speaker is who says something to Alex. Whoever lets it in fills this in once,
// from what the connection proved. It stays with the words while they wait, after
// a restart, when a schedule comes round and when another executor takes over.
// No request can name it. Without a name it is somebody Alex does not know.
type speaker struct {
	Name  string `json:"name,omitempty"`  // theOwner, itself, or somebody else: "cli", "principal:ops", "feishu", "model"
	Helps bool   `json:"helps,omitempty"` // a model that is carrying out what the owner said
}

const (
	theOwner = "owner"
	itself   = "alex" // a step that Alex takes for a goal of the owner's, and a schedule of his
)

// whoSays is who says a sentence now. If a Feishu account proved that it was the
// owner, the account may not be his any more.
func whoSays(ctx context.Context, h *Hub, req SendRequest) speaker {
	if req.ownerBinding == "" {
		return req.by
	}
	if h.verifiedOwner(ctx, req.ownerBinding) {
		return speaker{Name: theOwner}
	}
	return speaker{}
}

// fromRequest is who sends a request over HTTP. binding is what proves that it
// is the owner's own page. His name on anything else does not make it his word.
func fromRequest(h *Hub, r *http.Request, binding string) speaker {
	if binding != "" {
		return speaker{Name: theOwner}
	}
	if name := author(h, r); name != theOwner {
		return speaker{Name: name}
	}
	return speaker{Name: "cli"}
}

// fromFeishu is who writes there. binding is empty unless it is the owner in his
// private chat.
func fromFeishu(binding string) speaker {
	if binding == "" {
		return speaker{Name: "feishu"}
	}
	return speaker{Name: theOwner}
}

// ofStep is who asked for a step of a goal. Alex takes the others itself.
func ofStep(entry, author string, revision int, advance bool) speaker {
	switch {
	case entry != "":
		return speaker{Name: theOwner}
	case advance || revision != 0:
		return speaker{Name: itself}
	}
	if !strings.HasPrefix(author, "principal:") { // earlier versions let anybody sign as the owner
		author = "cli"
	}
	return speaker{Name: author}
}
