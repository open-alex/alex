package node

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func TestStageAttachmentsAndTraversalGuard(t *testing.T) {
	var gotAuth, gotNode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotNode = r.Header.Get("X-Alex-Node-Name")
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("FAKEPNG"))
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/node"
	nodeDir := t.TempDir()
	staged, stageDir, err := stageAttachments(
		context.Background(),
		wsURL,
		nodeDir,
		"nod_1",
		"mbp",
		"alex_node_tok",
		"ses_stage",
		[]protocol.AttachmentRef{
			{ID: "ast_123", Name: "../evil/photo.png", ContentType: "image/png", SizeBytes: 7},
		},
	)
	if err != nil {
		t.Fatalf("stageAttachments: %v", err)
	}
	if gotAuth != "Bearer alex_node_tok" || gotNode != "mbp" {
		t.Fatalf("unexpected headers: auth=%q node=%q", gotAuth, gotNode)
	}
	if len(staged) != 1 || staged[0].Name != "photo.png" || !strings.HasPrefix(staged[0].LocalPath, stageDir) {
		t.Fatalf("unexpected staged attachment: %+v dir=%q", staged, stageDir)
	}
	data, err := os.ReadFile(staged[0].LocalPath)
	if err != nil || string(data) != "FAKEPNG" {
		t.Fatalf("staged content mismatch: %q err=%v", string(data), err)
	}
	info, _ := os.Stat(staged[0].LocalPath)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 staged file perm, got %#o", info.Mode().Perm())
	}
	if !strings.HasPrefix(filepath.Clean(staged[0].LocalPath), filepath.Join(nodeDir, "tmp", "assets", "ses_stage")) {
		t.Fatalf("staged path escaped session tmp/assets dir: %s", staged[0].LocalPath)
	}

	// Traversal attachment ID MUST be rejected.
	if _, _, err := stageAttachments(context.Background(), wsURL, nodeDir, "nod_1", "mbp", "alex_node_tok", "ses_stage",
		[]protocol.AttachmentRef{{ID: "../secret", Name: "x.png"}}); err == nil {
		t.Fatal("expected traversal attachment ID rejected")
	}
}
