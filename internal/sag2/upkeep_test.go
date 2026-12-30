package sag2

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

type shelf struct {
	*testing.T
	*Index
	root string
}

func newShelf(t *testing.T) *shelf {
	t.Helper()
	s := &shelf{T: t, root: t.TempDir()}
	s.open("cache.db")
	t.Cleanup(func() { _ = s.Index.Close() })
	return s
}

func (s *shelf) open(db string) {
	s.Helper()
	idx, err := Open(s.Context(), filepath.Join(s.root, db), filepath.Join(s.root, "knowledge"))
	if err != nil {
		s.Fatal(err)
	}
	s.Index = idx
}

func (s *shelf) write(id, title, body string) Document {
	s.Helper()
	d, _, err := s.WriteDoc(s.Context(), Document{ID: id, AgentID: "a", Kind: "memory", Title: title, Body: body, TrustOrigin: domain.TrustDomainOwner, VisibilityRank: domain.VisibilityPrivate}, 1)
	if err != nil {
		s.Fatal(err)
	}
	return d
}

func (s *shelf) forget(id string) string {
	s.Helper()
	path, err := s.Forget(s.Context(), id)
	if err != nil {
		s.Fatal(err)
	}
	return path
}

// Forgetting can be taken back for a day. After that nothing is left on the disk.
func TestForgottenIsGoneAfterADay(t *testing.T) {
	s := newShelf(t)
	s.write("mem_old", "旧地址", "三号楼")
	s.write("mem_new", "新地址", "五号楼")
	s.write("mem_kept", "例会", "周一")
	old, fresh := s.forget("mem_old"), s.forget("mem_new")
	past := time.Now().Add(-undoWindow - time.Second)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	before, err := s.Generation(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{1, 0} {
		if n, err := s.SweepForgotten(t.Context(), time.Now()); err != nil || n != want {
			t.Fatalf("swept %d, want %d: %v", n, want, err)
		}
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("it is still on the disk", err)
	}
	if after, err := s.Generation(t.Context()); err != nil || after != before {
		t.Error("conversations start over for what they have long left behind", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("too early", err)
	}
	if err := s.Restore(t.Context(), "a", "mem_new"); err != nil {
		t.Error("it can still be taken back", err)
	}
	if _, err := s.ReadDoc(t.Context(), "mem_kept", domain.VisibilityPrivate); err != nil {
		t.Error(err)
	}
	// An old backup must not bring it back either.
	snapshot := t.TempDir()
	if err := atomicWriteFile(filepath.Join(snapshot, "agents/a/memories/mem_old.md"), []byte(RenderMarkdown(Document{ID: "mem_old", AgentID: "a", Kind: "memory", Title: "旧地址", Body: "三号楼"})), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateRestore(s.KnowledgeDir(), snapshot); err == nil {
		t.Error("a backup brings it back")
	}
}
