package hub

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
)

func (r noteRig) tool(name string, args map[string]any) map[string]any {
	r.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		r.Fatal(err)
	}
	out, err := r.h.gateway.execute(r.Context(), domain.Session{}, domain.Thread{AgentID: r.agent.ID}, domain.TrustDomainOwner, name, raw)
	if err != nil {
		r.Fatal(err)
	}
	raw, _ = json.Marshal(out)
	var said map[string]any
	if err = json.Unmarshal(raw, &said); err != nil {
		r.Fatal(err)
	}
	return said
}

// What is written down goes to disk, into backups and into later conversations, so
// a credential must not get there. How to reach somebody is no credential.
func TestNoCredentialIsWrittenDown(t *testing.T) {
	r := newNoteRig(t)
	const key, word = "sk-" + "abcdefghijklmnopqrstuvwx", "Tr0ub4dor&3"
	said := r.tool("alex_kb_write", map[string]any{"kind": "doc", "title": "网关 " + key, "content": "入口在 /ops，找 lin@example.com。密码：" + word, "source_ref": "https://example.com/doc?key=" + word})
	if note, _ := said["note"].(string); !strings.Contains(note, "[REDACTED]") {
		t.Errorf("the model does not hear that something was left out: %v", said)
	}
	if said = r.tool("alex_kb_write", map[string]any{"kind": "doc", "title": "值班", "content": "周一轮换"}); said["note"] != nil {
		t.Errorf("nothing was left out here: %v", said)
	}
	if w := webCall(t, r.h, "POST", "/api/v1/settings/memories", map[string]string{"title": "测试机", "content": "令牌是 " + key}, nil); w.Code != 200 || strings.Contains(w.Body.String(), key) {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
	var all strings.Builder
	dir := r.h.gateway.sag2().KnowledgeDir()
	if err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		all.Write(raw)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if text := all.String(); strings.Contains(text, key) || strings.Contains(text, word) {
		t.Errorf("a credential is on disk:\n%s", text)
	} else if !strings.Contains(text, "入口在 /ops，找 lin@example.com") || !strings.Contains(text, "令牌是 [REDACTED]") {
		t.Errorf("more than the credential is gone:\n%s", text)
	}
}

// Nobody has to open the trash for it to be cleared.
func TestTheTrashIsClearedOnItsOwn(t *testing.T) {
	r := newNoteRig(t)
	idx := r.h.gateway.sag2()
	path, err := idx.Forget(t.Context(), r.add("旧地址", "三号楼").ID)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-25 * time.Hour)
	if err = os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	r.h.StartBackground(ctx)
	waitForCondition(t, 5*time.Second, func() bool {
		_, err := os.Stat(path)
		return os.IsNotExist(err)
	}, "clear the trash")
	if _, err = idx.Generation(t.Context()); err != nil { // waits for the sweep to end
		t.Error(err)
	}
}

// The index is only a copy. Without it, or with a file edited by hand, a Hub that
// starts finds what the files say.
func TestAHubStartsWithTheKnowledgeInItsFiles(t *testing.T) {
	r := newNoteRig(t)
	kept, edited := r.add("机房", "alpha"), r.add("班车", "bravo")
	idx := r.h.gateway.sag2()
	start := func() {
		t.Helper()
		_ = r.h.gateway.sag2().Close()
		r.h.sag2Ready = false
		if _, _, err := r.h.EnsureDefaults(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	doc, err := idx.ReadDoc(t.Context(), edited.ID, domain.VisibilityPrivate)
	if err != nil {
		t.Fatal(err)
	}
	doc.Body = "charlie"
	if err = os.WriteFile(filepath.Join(idx.KnowledgeDir(), doc.Path), []byte(sag2.RenderMarkdown(doc)), 0o600); err != nil {
		t.Fatal(err)
	}
	start()
	for query, want := range map[string]string{"alpha": kept.ID, "charlie": edited.ID} {
		if said, _ := json.Marshal(r.tool("alex_kb_search", map[string]any{"query": query})); !strings.Contains(string(said), want) {
			t.Errorf("%s is not found after an edit: %s", query, said)
		}
	}
	for _, end := range []string{"", "-wal", "-shm"} {
		if err = os.Remove(idx.DBPath() + end); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	start()
	if said, _ := json.Marshal(r.tool("alex_kb_search", map[string]any{"query": "alpha"})); !strings.Contains(string(said), kept.ID) {
		t.Errorf("not found without the old index: %s", said)
	}
}
