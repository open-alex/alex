package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestDeriveConciseTitlePreservesObjectClause(t *testing.T) {
	got := deriveConciseTitle("在 build-node 上用 cli 列出已授权仓库并按项目分类注册")
	if !strings.HasPrefix(got, "在 build-node 上用 cli") {
		t.Fatalf("expected object-clause prompt to keep leading context, got %q", got)
	}
	framed := deriveConciseTitle("帮我在 Alex 项目（org/app）中修复登录页样式")
	if framed != "修复登录页样式" {
		t.Fatalf("expected framing stripped to 修复登录页样式, got %q", framed)
	}
	repoFramed := deriveConciseTitle("在 backend-api 仓库里补充健康检查")
	if repoFramed != "补充健康检查" {
		t.Fatalf("expected repo framing stripped, got %q", repoFramed)
	}
}

func TestIngestEventUsesActiveDefaultSpace(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := NewService(st, obs.NewMetrics())
	scope := domain.DefaultAuthScope()
	saved, _, err := eng.IngestEvent(ctx, scope, domain.Event{
		Source:  "bridge.chat",
		Kind:    "im.message.received",
		Summary: "hello",
	})
	if err != nil {
		t.Fatalf("IngestEvent: %v", err)
	}
	want := eng.ResolveDefaultSpaceID(ctx, scope)
	if saved.SpaceID != want {
		t.Fatalf("expected space_id %q, got %q", want, saved.SpaceID)
	}
}
