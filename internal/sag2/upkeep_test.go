package sag2

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	t.Cleanup(func() { _ = s.Close() })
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

// said is what the page shows of a document's earlier versions, the latest first.
func (s *shelf) said(id string) (old []string) {
	s.Helper()
	all, err := s.Inventory(s.Context(), "a")
	if err != nil {
		s.Fatal(err)
	}
	for _, d := range all {
		if d.Status == "superseded" && d.ReplacedBy == id {
			old = append(old, d.Content)
		}
	}
	return old
}

// onDisk lists the files that still have a text, those in the trash included.
func (s *shelf) onDisk(text string) (files []string) {
	s.Helper()
	if err := filepath.WalkDir(s.KnowledgeDir(), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if strings.Contains(string(raw), text) {
			files = append(files, path)
		}
		return err
	}); err != nil {
		s.Fatal(err)
	}
	return files
}

// Writing over a document keeps its ID, so what links to it still does, and keeps
// what it said before.
func TestWritingOverKeepsTheOldText(t *testing.T) {
	s := newShelf(t)
	s.write("mem_from", "值班", "先看 [[mem_at]]")
	s.write("mem_at", `"新"地址`, "在三号楼")
	s.write("mem_at", `"新"地址`, "在五号楼")
	s.write("mem_at", `"新"地址`, "在五号楼") // says nothing new
	s.write("mem_at", `"新"地址`, "在七号楼")
	check := func() {
		t.Helper()
		if d, err := s.ReadDoc(t.Context(), "mem_at", domain.VisibilityPrivate); err != nil || d.Body != "在七号楼" || d.Title != `"新"地址` || d.Status != "active" {
			t.Errorf("%+v %v", d, err)
		}
		if old := s.said("mem_at"); !slices.Equal(old, []string{"在五号楼", "在三号楼"}) {
			t.Errorf("earlier versions: %q", old)
		}
		if links, err := s.Links(t.Context(), "mem_from", 1, domain.VisibilityPrivate); err != nil || len(links) != 1 || links[0].DstDocID != "mem_at" {
			t.Errorf("the link is broken: %v %v", links, err)
		}
		if hits, err := s.OwnerMemories(t.Context(), "a", "在几号楼"); err != nil || !slices.Equal(hits, []string{"在七号楼"}) {
			t.Errorf("an old version still counts: %q %v", hits, err)
		}
	}
	check()
	if _, err := s.Rebuild(t.Context()); err != nil {
		t.Fatal(err)
	}
	check()
}

// A crash between the two files leaves neither text behind.
func TestWritingOverSurvivesACrash(t *testing.T) {
	s := newShelf(t)
	old := s.write("mem_at", "地址", "在三号楼")
	next, kept := old, old
	next.Body, kept.ID = "在五号楼", "mem_kept"
	kept.Path = docPath(kept)
	if err := s.persistReplacement(old.Path, kept, next); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s.open("cache.db")
	if d, err := s.ReadDoc(t.Context(), "mem_at", domain.VisibilityPrivate); err != nil || d.Body != "在五号楼" {
		t.Errorf("%+v %v", d, err)
	}
	if got := s.said("mem_at"); !slices.Equal(got, []string{"在三号楼"}) {
		t.Errorf("earlier versions: %q", got)
	}
}

// Whoever forgets a document means what it said before as well, whether it was
// written over or put right.
func TestForgettingTakesTheOldVersions(t *testing.T) {
	for name, revise := range map[string]func(*shelf) string{
		"written over": func(s *shelf) string { return s.write("mem_at", "地址", "在五号楼").ID },
		"put right": func(s *shelf) string {
			d, err := s.ReadDoc(s.Context(), "mem_at", domain.VisibilityPrivate)
			if err != nil {
				s.Fatal(err)
			}
			if d, err = s.Correct(s.Context(), "a", d.ID, revision(d), "在五号楼"); err != nil {
				s.Fatal(err)
			}
			return d.ID
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShelf(t)
			s.write("mem_other", "例会", "周一")
			s.write("mem_at", "地址", "在三号楼")
			id := revise(s)
			s.forget(id)
			if all, err := s.Inventory(t.Context(), "a"); err != nil || len(all) != 2 || all[1].ID != id || all[1].Status != "forgotten" {
				t.Fatalf("one of them is to be in the trash: %+v %v", all, err)
			}
			for _, path := range s.onDisk("号楼") {
				if filepath.Base(filepath.Dir(path)) != ".trash" {
					t.Error("not forgotten", path)
				}
			}
			if err := s.Restore(t.Context(), "a", id); err != nil {
				t.Fatal(err)
			}
			if old := s.said(id); !slices.Equal(old, []string{"在三号楼"}) {
				t.Errorf("taken back without what it said before: %q", old)
			}
			s.forget(id)
			d, _, err := s.trashed("a", id, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if err = s.PurgeForgotten(t.Context(), "a", id, revision(d)); err != nil {
				t.Fatal(err)
			}
			if left := s.onDisk("号楼"); len(left) != 0 {
				t.Error("not purged", left)
			}
			if left := s.onDisk("周一"); len(left) != 1 {
				t.Error("something else is gone")
			}
			// And at once, without the trash in between.
			s.write("mem_at", "地址", "在三号楼")
			if _, err = s.Purge(t.Context(), revise(s)); err != nil {
				t.Fatal(err)
			}
			if left := s.onDisk("号楼"); len(left) != 0 {
				t.Error("not purged", left)
			}
		})
	}
}

// catchUp says whether conversations have to leave something behind.
func (s *shelf) catchUp(want bool) bool {
	s.Helper()
	was, err := s.ForgottenAt(s.Context())
	if err != nil {
		s.Fatal(err)
	}
	before, err := s.Generation(s.Context())
	if err != nil {
		s.Fatal(err)
	}
	changed, err := s.CatchUp(s.Context())
	if err != nil || changed != want {
		s.Fatalf("rebuilt: %t, want %t: %v", changed, want, err)
	}
	if after, err := s.Generation(s.Context()); err != nil || (after != before) != want {
		s.Fatalf("conversations start over: %t, want %t: %v", after != before, want, err)
	}
	is, err := s.ForgottenAt(s.Context())
	if err != nil {
		s.Fatal(err)
	}
	return is.After(was)
}

func (s *shelf) finds(query string) (ids []string) {
	s.Helper()
	res, err := s.Search(s.Context(), SearchRequest{AgentID: "a", Query: query, MaxVisibilityRank: domain.VisibilityPrivate})
	if err != nil {
		s.Fatal(err)
	}
	for _, hit := range res.Hits {
		ids = append(ids, hit.DocID)
	}
	return ids
}

// The files count. An index that is lost or behind catches up when the Hub starts,
// and one that agrees with them is left alone.
func TestTheIndexCatchesUpWithTheFiles(t *testing.T) {
	s := newShelf(t)
	s.catchUp(false) // nothing there yet
	s.write("mem_at", `C:\"新"地址`, "alpha\r\n靠窗")
	s.write("mem_at", `C:\"新"地址`, "bravo")
	s.write("mem_from", "值班", "先看 [[mem_at]]")
	until := time.Now().Add(time.Hour).Format(time.RFC3339)
	d, err := s.ReadDoc(t.Context(), "mem_from", domain.VisibilityPrivate)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = s.Revise(t.Context(), "a", d.ID, revision(d), "先看 [[mem_at]] foxtrot", &until); err != nil {
		t.Fatal(err)
	}
	s.write("mem_gone", "例会", "周一")
	s.forget("mem_gone")
	s.catchUp(false) // what was written here is what is in the files

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s.open("lost.db")
	if ids := s.finds("bravo"); len(ids) != 0 {
		t.Fatal(ids)
	}
	if s.catchUp(true) {
		t.Error("nothing was forgotten")
	}
	if ids := s.finds("bravo"); len(ids) != 1 || ids[0] != "mem_at" {
		t.Errorf("found %v", ids)
	}
	if old := s.said("mem_at"); !slices.Equal(old, []string{"alpha\n靠窗"}) {
		t.Errorf("earlier versions: %q", old)
	}
	s.catchUp(false)

	// By hand: one file changed, one added with nothing said about it, one with a date nobody can read, one deleted.
	at := filepath.Join(s.KnowledgeDir(), "agents/a/memories/mem_at.md")
	raw, err := os.ReadFile(at)
	if err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{
		at: strings.Replace(string(raw), "bravo", "charlie", 1),
		filepath.Join(s.KnowledgeDir(), "agents/a/docs/plain.md"): "# 食堂\n\ndelta",
		filepath.Join(s.KnowledgeDir(), "agents/a/docs/dated.md"): "---\nvalid_until: 明年\n---\n\necho",
	} {
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Remove(filepath.Join(s.KnowledgeDir(), d.Path)); err != nil {
		t.Fatal(err)
	}
	if !s.catchUp(true) {
		t.Error("conversations go on with what is no longer there")
	}
	for word, want := range map[string]string{"charlie": "mem_at", "bravo": "", "delta": "plain", "echo": "", "foxtrot": ""} {
		if got := strings.Join(s.finds(word), " "); got != want {
			t.Errorf("%s: found %q, want %q", word, got, want)
		}
	}
	time.Sleep(1100 * time.Millisecond) // a file that does not say when it was written gives the same answer later
	s.catchUp(false)
	plain, err := s.ReadDoc(t.Context(), "plain", domain.VisibilityPrivate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Correct(t.Context(), "a", "plain", revision(plain), "三楼"); err != nil {
		t.Error("it cannot be put right on the page", err)
	}
}

// A crash after the first rename leaves an indexed document in the trash
// and its old versions where they were. Reopen before taking it back.
func TestInterruptedForgetWithManyVersions(t *testing.T) {
	s := newShelf(t)
	const id = "mem_series"
	const count = 400
	for i := 0; i <= count; i++ {
		s.write(id, "记录", time.Unix(int64(i), 0).UTC().Format(time.RFC3339))
	}
	d, err := s.ReadDoc(t.Context(), id, domain.VisibilityPrivate)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	trash := filepath.Join(s.knowledgeDir, ".trash")
	if err = os.MkdirAll(trash, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(filepath.Join(s.knowledgeDir, d.Path), filepath.Join(trash, id+".md")); err != nil {
		t.Fatal(err)
	}
	s.open("cache.db")
	if _, err = s.CatchUp(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ReadDoc(t.Context(), id, domain.VisibilityPrivate); err == nil {
		t.Fatal("forgotten document is readable")
	}
	if err = s.Restore(t.Context(), "a", id); err != nil {
		t.Fatal(err)
	}
	if got := len(s.said(id)); got != count {
		t.Fatalf("restored %d of %d versions", got, count)
	}
	s.forget(id)
	if err = s.Restore(t.Context(), "a", id); err != nil {
		t.Fatal(err)
	}
	if got := len(s.said(id)); got != count {
		t.Fatalf("second restore returned %d versions", got)
	}
}
