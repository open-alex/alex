package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// HandIn is where finished work in a project goes once it is committed. Without one it
// stays in the repository on the device. Only the owner's own page writes it: it allows
// a model to push.
type HandIn struct {
	To  string `json:"to"`
	How string `json:"how,omitempty"` // in the owner's words, what to do for a release
}

const (
	HandInPR      = "pr"
	HandInRelease = "release"

	longestHow = 2000
)

// SetHandIn keeps it for a project. Without a place to go, the work stays where it is.
func (s *Store) SetHandIn(ctx context.Context, project string, in HandIn) error {
	in.How = strings.TrimSpace(in.How)
	value := ""
	switch in.To {
	case "":
	case HandInPR, HandInRelease:
		switch {
		case in.To == HandInPR:
			in.How = ""
		case in.How == "":
			return say.Errorf("请写明怎么上线")
		case utf8.RuneCountInString(in.How) > longestHow:
			return say.Errorf("怎么上线最多写 %d 个字", longestHow)
		}
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		value = string(raw)
	default:
		return say.Errorf("请选择做完以后怎么交")
	}
	res, err := s.writer.ExecContext(ctx, `UPDATE projects SET handin_json=? WHERE id=?`, value, project)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return say.Errorf("项目不存在")
	}
	return nil
}

// ProjectOfThread names the project a conversation is filed under, if it is.
func (s *Store) ProjectOfThread(ctx context.Context, tid domain.ThreadID) (id string, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT project_id FROM threads WHERE id=?`, tid).Scan(&id)
	return id, err
}

// UnpushedProducts lists commits that were only on their device when it was asked last.
func (s *Store) UnpushedProducts(ctx context.Context, since time.Time) ([]Product, error) {
	return s.products(ctx, productFields, `WHERE unpushed=1 AND state='committed' AND repository<>'' AND changed_at>=?`, dueTime(since))
}

// Pushed notes that a remote has the commit by now.
func (s *Store) Pushed(ctx context.Context, product string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE products SET unpushed=0 WHERE id=?`, product)
	return err
}
