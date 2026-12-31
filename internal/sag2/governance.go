package sag2

import (
	"context"
	"encoding/json"
	"errors"

	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// The ledger is outside both the derived cache and the tree replaced by an
// offline restore. Git versions only opaque IDs and digests. It never retains
// plaintext knowledge, titles, account identifiers or personal messages.
type changeRecord struct {
	Action   string    `json:"action"`
	Digest   string    `json:"digest"`
	Recorded time.Time `json:"recorded"`
}

func ledgerPath(dir string) string { return filepath.Clean(dir) + ".audit" }
func ledgerName(id string) string  { return domain.ComputeHash("knowledge", id) + ".json" }

// change is a document and what it says now. Without a digest it says nothing any more.
type change struct{ id, digest string }

func recordChange(ctx context.Context, dir, action string, changes ...change) error {
	if len(changes) == 0 {
		return nil
	}
	ledger := ledgerPath(dir)
	if info, err := os.Lstat(ledger); err == nil && !info.IsDir() {
		return errors.New("invalid knowledge ledger")
	}
	if err := os.MkdirAll(ledger, 0700); err != nil {
		return err
	}
	files := []string{"--"}
	for _, c := range changes {
		raw, err := json.Marshal(changeRecord{action, c.digest, time.Now().UTC()})
		if err != nil {
			return err
		}
		if err = atomicWriteFile(filepath.Join(ledger, ledgerName(c.id)), raw, 0600); err != nil {
			return err
		}
		files = append(files, ledgerName(c.id))
	}
	// No user configuration, templates, external filters, hooks or remotes.
	if st, e := os.Lstat(filepath.Join(ledger, ".git")); e == nil && !st.IsDir() {
		return errors.New("invalid local history")
	}
	run := func(args ...string) error {
		// Keep automatic maintenance inside the ledger write. Otherwise a
		// detached Git can still modify the ledger after the lock is released.
		config := []string{
			"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "commit.gpgSign=false",
			"-c", "maintenance.autoDetach=false", "-c", "gc.autoDetach=false",
		}
		cmd := exec.CommandContext(ctx, "git", append(config, args...)...)
		cmd.Dir = ledger
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + ledger, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_AUTHOR_NAME=Alex", "GIT_AUTHOR_EMAIL=knowledge@example.invalid", "GIT_COMMITTER_NAME=Alex", "GIT_COMMITTER_EMAIL=knowledge@example.invalid"}
		return cmd.Run()
	}
	if _, e := os.Stat(filepath.Join(ledger, ".git", "HEAD")); errors.Is(e, os.ErrNotExist) {
		if err := run("init", "-q", "--template="); err != nil {
			return err
		}
	}
	if err := run(append([]string{"add"}, files...)...); err != nil {
		return err
	}
	return run(append([]string{"commit", "-qm", "knowledge: " + action}, files...)...)
}

func (idx *Index) record(ctx context.Context, id, action, digest string) error {
	return idx.recordAll(ctx, action, change{id, digest})
}

func (idx *Index) recordAll(ctx context.Context, action string, changes ...change) error {
	if err := recordChange(ctx, idx.knowledgeDir, action, changes...); err != nil {
		return say.Errorf("知识已变更，无法写入本地审计记录，请先核对: %w", err)
	}
	return nil
}

// ValidateRestore compares each incoming active document to the latest local
// receipt. A fresh destination has no local authority over other machines'
// changes. An earlier snapshot must never resurrect a superseded or forgotten fact.
func ValidateRestore(existing, incoming string) error {
	ledger := ledgerPath(existing)
	if st, err := os.Lstat(ledger); err == nil && !st.IsDir() {
		return errors.New("invalid knowledge ledger")
	}
	return filepath.WalkDir(incoming, func(path string, f fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".md") {
			return nil
		}
		if !f.Type().IsRegular() {
			return errors.New("unexpected knowledge file")
		}
		rel, err := filepath.Rel(incoming, path)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		doc := ParseMarkdown(string(b), strings.TrimSuffix(f.Name(), ".md"), inferAgentFromRel(rel))
		if doc.ID != safeFilePart(doc.ID) || strings.HasPrefix(doc.ID, ".") {
			return errors.New("invalid knowledge ID")
		}
		raw, err := os.ReadFile(filepath.Join(ledger, ledgerName(doc.ID)))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil {
			var r changeRecord
			if json.Unmarshal(raw, &r) != nil || r.Action == "purge" || r.Action == "forget" || r.Digest != revision(doc) {
				return say.Errorf("备份包含已撤销或版本不一致的知识，已阻止覆盖；请在独立目录核对差异")
			}
		}
		if doc.Status != "active" {
			return nil
		}
		if _, e := os.Lstat(filepath.Join(existing, ".trash", doc.ID+".md")); !errors.Is(e, os.ErrNotExist) {
			return say.Errorf("备份包含已忘记的记录，请在独立目录核对")
		}
		if old, e := os.ReadFile(filepath.Join(existing, rel)); e == nil {
			prev := ParseMarkdown(string(old), doc.ID, doc.AgentID)
			if prev.ID == doc.ID && (prev.Status != "active" || prev.VisibilityRank > doc.VisibilityRank) {
				return say.Errorf("恢复会重新启用旧知识或扩大可见范围，已阻止覆盖")
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		return nil
	})
}

// SweepForgotten deletes what was forgotten so long ago that it can no longer be
// taken back, see trashed. It touches nothing but the trash.
func (idx *Index) SweepForgotten(ctx context.Context, now time.Time) (int, error) {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	root, err := os.OpenRoot(idx.knowledgeDir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()
	if st, e := root.Lstat(".trash"); errors.Is(e, fs.ErrNotExist) {
		return 0, nil
	} else if e != nil || !st.IsDir() {
		return 0, errors.New("invalid trash directory")
	}
	files, err := fs.ReadDir(root.FS(), ".trash")
	if err != nil {
		return 0, err
	}
	var gone []change
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".md")
		st, e := f.Info()
		if !ok || e != nil || !st.Mode().IsRegular() || now.Before(st.ModTime().Add(undoWindow)) {
			continue
		}
		if e = root.Remove(filepath.Join(".trash", f.Name())); e != nil {
			err = errors.Join(err, e)
			continue
		}
		gone = append(gone, change{id: id})
	}
	return len(gone), errors.Join(err, idx.recordAll(ctx, "expire", gone...))
}

func (idx *Index) PurgeForgotten(ctx context.Context, agent, id, version string) error {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	d, _, err := idx.trashed(agent, id, time.Now())
	if err != nil || revision(d) != version {
		return say.Errorf("记录不属于本人或已发生变化")
	}
	var active int
	if err = idx.reader.QueryRowContext(ctx, "SELECT count(*) FROM sag2_docs WHERE id=?", id).Scan(&active); err != nil || active != 0 {
		return say.Errorf("请先核对原文状态")
	}
	report, err := idx.purge(ctx, id)
	if err != nil {
		return err
	}
	if !slices.Contains(report.RemovedFiles, filepath.Join(idx.knowledgeDir, ".trash", id+".md")) {
		return say.Errorf("未能核实清理结果")
	}
	return nil
}

// ArchiveOnce respects the independent local ledger even when a restored
// Hub database predates the archive and its later removal. The same lock
// protects forgetting, restoring and writing. Only an explicit restore can
// bring an old document back.
func (idx *Index) ArchiveOnce(ctx context.Context, doc Document) (bool, error) {
	if doc.Kind != "archive" || doc.ID == "" || doc.ID != safeFilePart(doc.ID) || doc.AgentID == "" || doc.AgentID == "shared" || doc.VisibilityRank != domain.VisibilityPrivate || doc.TrustOrigin != domain.TrustDomainOwner {
		return false, errors.New("invalid private archive")
	}
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	if err := idx.ready(); err != nil {
		return false, err
	}
	for _, file := range []string{
		filepath.Join(idx.knowledgeDir, ".trash", doc.ID+".md"),
		filepath.Join(idx.knowledgeDir, docPath(doc)),
		filepath.Join(ledgerPath(idx.knowledgeDir), ledgerName(doc.ID)),
	} {
		if _, err := os.Lstat(file); err == nil {
			if file == filepath.Join(idx.knowledgeDir, docPath(doc)) {
				// The Markdown rename can precede a crash in the index transaction.
				if _, _, e := idx.rebuild(ctx, false); e != nil {
					return false, e
				}
				existing, e := idx.ReadDoc(ctx, doc.ID, domain.VisibilityPrivate)
				if e != nil {
					return false, e
				}
				if existing.Kind != "archive" || existing.AgentID != doc.AgentID || existing.SourceRef != doc.SourceRef || existing.VisibilityRank != domain.VisibilityPrivate {
					return false, errors.New("archive source changed")
				}
			}
			return false, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	_, _, err := idx.writeDoc(ctx, withoutSecrets(doc), 1, "")
	return err == nil, err
}
